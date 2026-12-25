// Package app wires the server together and runs it until it is told to stop.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"os"
	"runtime/debug"
	"strings"
	"sync/atomic"
	"time"

	"github.com/biganashvili/toggler/internal/api"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/config"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/memlimit"
	"github.com/biganashvili/toggler/internal/metrics"
	"github.com/biganashvili/toggler/internal/migrate"
	"github.com/biganashvili/toggler/internal/propagate"
	"github.com/biganashvili/toggler/internal/sdk"
	"github.com/biganashvili/toggler/internal/sdkkeys"
	"github.com/biganashvili/toggler/internal/snapshot"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/biganashvili/toggler/internal/tracing"
	"github.com/biganashvili/toggler/internal/usage"
	"github.com/biganashvili/toggler/internal/webhook"
	"github.com/biganashvili/toggler/web"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Process exit codes.
const (
	exitOK      = 0
	exitFailure = 1 // the server could not start or stopped unexpectedly
	exitConfig  = 2 // the configuration is invalid
)

// Run starts the server and blocks until ctx is cancelled. It returns the
// process exit code.
//
// The HTTP listener starts before migrations so /healthz answers as long as
// the process runs, even while a copy waits for another copy's migrations.
// "started" is logged once migrations are done.
//
// Each of extensions adds a paid feature (/ee) to the API. Only cmd/server
// names them, so nothing else depends on /ee (ADR-0001).
func Run(ctx context.Context, getenv func(string) string, stdout *os.File, extensions ...Extension) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		logger := slog.New(slog.NewJSONHandler(stdout, nil))
		logger.Error("invalid configuration", "problems", strings.ReplaceAll(err.Error(), "\n", "; "))
		return exitConfig
	}
	logger := slog.New(slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
	if limit := memlimit.Set(getenv); limit > 0 {
		logger.Info("staying within the container's memory limit", "go_limit_mib", limit>>20)
	}
	if !cfg.SecureCookies() {
		logger.Warn("session cookies are not Secure: PUBLIC_URL is plain http",
			"public_url", cfg.PublicURL.String(), "fix", "serve over https and set PUBLIC_URL to the https address")
	}

	// Metrics are off with METRICS_ENABLED=false: nil records nothing.
	var m *metrics.Metrics
	if cfg.MetricsEnabled {
		m = metrics.New()
	}
	tr, err := tracing.New(ctx, cfg.OTLPEndpoint, buildVersion())
	if err != nil {
		logger.Error("setting up tracing failed", "endpoint", cfg.OTLPEndpoint, "err", err)
		return exitConfig
	}
	if cfg.OTLPEndpoint != "" {
		logger.Info("tracing on", "endpoint", cfg.OTLPEndpoint)
	}

	poolCfg, err := pgxpool.ParseConfig(cfg.DatabaseURL)
	if err != nil {
		logger.Error("invalid DATABASE_URL", "err", err)
		return exitConfig
	}
	poolCfg.ConnConfig.Tracer = tr.QueryTracer()
	pool, err := pgxpool.NewWithConfig(ctx, poolCfg)
	if err != nil {
		logger.Error("invalid DATABASE_URL", "err", err)
		return exitConfig
	}
	defer pool.Close()

	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", cfg.ListenAddr)
	if err != nil {
		logger.Error("listen failed", "addr", cfg.ListenAddr, "err", err)
		return exitFailure
	}
	routes := newRoutes(logger, m)
	srv := &http.Server{Handler: tr.Handler(logRequests(logger, routes)), ReadHeaderTimeout: 10 * time.Second}
	// Shutdown waits for open requests, and streams never finish on their
	// own: end them however the server stops.
	stopStreams := make(chan struct{})
	srv.RegisterOnShutdown(func() { close(stopStreams) })
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	logger.Info("listening", "addr", ln.Addr().String(), "version", buildVersion())

	s := &server{
		cfg: cfg, pool: pool, logger: logger, metrics: m, routes: routes, stopStreams: stopStreams,
		webhooks: webhook.New(cfg.EmergencyWebhookURL, cfg.EmergencyWebhookSecret, logger, m),
		usage:    usage.NewRecorder(pool, logger),

		extensions: extensions,
	}
	go s.startWithRetry(ctx)

	code := exitOK
	select {
	case <-ctx.Done():
	case err := <-serveErr:
		logger.Error("server stopped", "err", err)
		code = exitFailure
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("shutdown failed", "err", err)
		code = exitFailure
	}
	// No usage report can arrive any more: write what is buffered.
	if err := s.usage.Flush(shutdownCtx); err != nil {
		logger.Error("writing usage at shutdown failed; it is lost", "err", err)
	}
	// An emergency already happened; give its webhook the rest of the
	// shutdown time to get out.
	s.webhooks.Wait(shutdownCtx)
	if err := tr.Shutdown(shutdownCtx); err != nil {
		logger.Error("sending the last spans at shutdown failed", "err", err)
	}
	logger.Info("stopped")
	return code
}

// Startup retry backoff: doubles from the first delay up to the maximum.
const (
	startupRetryFirst = 1 * time.Second
	startupRetryMax   = 30 * time.Second
)

// server is what Run sets up before startup: what startup builds the
// handlers from, and the parts that outlive any one startup attempt.
type server struct {
	cfg         config.Config
	pool        *pgxpool.Pool
	logger      *slog.Logger
	metrics     *metrics.Metrics // nil when METRICS_ENABLED=false
	routes      *routes
	stopStreams <-chan struct{} // closed when the HTTP server shuts down
	webhooks    *webhook.Sender
	usage       *usage.Recorder
	extensions  []Extension
}

// Extension adds one paid feature's routes to the API.
type Extension func(Deps, *api.Host)

// Deps are the parts of the server an Extension builds on.
type Deps struct {
	Pool      *pgxpool.Pool
	Tenant    tenants.Tenant
	Auth      *auth.Service
	PublicURL *url.URL
	Logger    *slog.Logger
	// Background adds work to run from when the server has started until the
	// context it gets ends.
	Background func(func(context.Context))
}

// startWithRetry runs startup until it succeeds or ctx ends, so a database
// that is down or not yet migrated at boot doesn't stop the process. /api/v1
// answers 503 until then; "started" is logged when it succeeds.
func (s *server) startWithRetry(ctx context.Context) {
	delay := startupRetryFirst
	for {
		h, err := s.startup(ctx)
		if err == nil {
			s.runBackground(ctx, h)
			s.routes.handlers.Store(h)
			s.logger.Info("started")
			return
		}
		if ctx.Err() != nil {
			return
		}
		s.logger.Error("startup failed, retrying", "err", err, "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, startupRetryMax)
	}
}

// runBackground starts the work that goes on until ctx ends: following
// changes, writing usage, deleting old usage, expiring change requests and
// what the extensions do.
func (s *server) runBackground(ctx context.Context, h *handlers) {
	go h.changes.Run(ctx)
	go s.usage.Run(ctx)
	go usage.Retain(ctx, s.pool, s.cfg.UsageRetentionDays, s.logger)
	go h.flags.ExpireRequestsEvery(ctx, s.cfg.ChangeRequestSweep, s.logger)
	for _, work := range h.background {
		go work(ctx)
	}
}

// handlers are the parts of the server that need startup to have finished.
type handlers struct {
	api     http.Handler // /api/v1
	sdk     http.Handler // /sdk/v1 and /ofrep/v1
	changes *propagate.Listener
	flags   *flags.Service

	background []func(context.Context) // the extensions'
}

// startup does the work that must finish before the server is fully started,
// and returns the handlers that depend on it.
func (s *server) startup(ctx context.Context) (*handlers, error) {
	cfg, pool, logger := s.cfg, s.pool, s.logger
	if cfg.AutoMigrate {
		if err := migrate.Run(ctx, pool, logger); err != nil {
			return nil, err
		}
	} else {
		logger.Info("migrations skipped", "reason", "AUTO_MIGRATE=false")
	}
	tenant, err := tenants.EnsureDefault(ctx, pool)
	if err != nil {
		return nil, err
	}
	store := snapshot.NewStore(pool, s.metrics)
	if err := store.Load(ctx); err != nil {
		return nil, err
	}
	// Old usage goes before "started", then every hour; failing to delete it
	// is no reason not to start.
	if err := usage.DeleteOld(ctx, pool, cfg.UsageRetentionDays, time.Now()); err != nil {
		logger.Error("deleting old usage failed", "err", err)
	}
	// After a change on this copy, reload what it affects before answering.
	// If the reload fails the change is still committed; the next reload
	// picks it up.
	envChanged := func(ctx context.Context, ids []uuid.UUID) {
		if err := store.ReloadEnvironments(ctx, ids); err != nil {
			logger.Error("reloading snapshots failed", "environments", ids, "err", err)
		}
	}
	keysChanged := func(ctx context.Context) {
		if err := store.ReloadKeys(ctx); err != nil {
			logger.Error("reloading SDK keys failed", "err", err)
		}
	}
	svc := api.Services{
		Auth: auth.NewService(pool, tenant, auth.Options{
			SessionTTL: cfg.SessionTTL, PasswordLinkTTL: cfg.PasswordLinkTTL, PublicURL: cfg.PublicURL,
		}),
		Flags: flags.NewService(pool, tenant, flags.Options{
			Changed:            envChanged,
			Emergency:          func(e flags.Emergency) { s.webhooks.Send(e) },
			UsageRetentionDays: cfg.UsageRetentionDays,
			ChangeRequestTTL:   cfg.ChangeRequestTTL,
			Metrics:            s.metrics,
		}),
		SDKKeys: sdkkeys.NewService(pool, tenant, keysChanged),
		Audit:   audit.NewLog(pool, tenant),
		// Only /api/v1 gets the license. The SDK handler below must never
		// get it: a license problem can't affect flag serving (ADR-0009).
		Licenses: license.NewStore(pool, tenant),
	}
	h := &handlers{flags: svc.Flags}
	deps := Deps{
		Pool: pool, Tenant: tenant, Auth: svc.Auth, PublicURL: cfg.PublicURL, Logger: logger,
		Background: func(work func(context.Context)) { h.background = append(h.background, work) },
	}
	var extend []func(*api.Host)
	for _, add := range s.extensions {
		extend = append(extend, func(host *api.Host) { add(deps, host) })
	}
	h.api = api.New(svc, logger, cfg.SecureCookies(), extend...)
	h.sdk = sdk.New(store, api.WriteProblem, cfg.SSEHeartbeatInterval, s.stopStreams, s.usage, s.metrics)
	h.changes = propagate.New(pool, store, logger, cfg.ReconcileInterval, s.metrics)
	return h, nil
}

// routes serves /healthz at once, and /api/v1, /sdk/v1 and /ofrep/v1 once
// startup has finished (503 until then). /readyz is ready once startup has
// finished and this copy is following changes with its snapshots checked
// (PLAN O3). /metrics is served from the start, unless metrics are off (m
// nil), when it is a 404.
type routes struct {
	mux      *http.ServeMux
	handlers atomic.Pointer[handlers]
}

func newRoutes(logger *slog.Logger, m *metrics.Metrics) *routes {
	rt := &routes{mux: http.NewServeMux()}
	if m != nil {
		rt.mux.Handle("GET /metrics", m.Handler())
	}
	rt.mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	afterStartup := func(pick func(*handlers) http.Handler) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			h := rt.handlers.Load()
			if h == nil {
				w.Header().Set("Retry-After", "1")
				api.WriteProblem(w, http.StatusServiceUnavailable, "the server is starting up")
				return
			}
			pick(h).ServeHTTP(w, r)
		}
	}
	rt.mux.HandleFunc("GET /readyz", func(w http.ResponseWriter, r *http.Request) {
		h := rt.handlers.Load()
		switch {
		case h == nil:
			api.WriteProblem(w, http.StatusServiceUnavailable, "the server is starting up")
		case !h.changes.Ready():
			api.WriteProblem(w, http.StatusServiceUnavailable, "not connected to the database, or snapshots not yet checked")
		default:
			w.WriteHeader(http.StatusOK)
			_, _ = w.Write([]byte("ready\n"))
		}
	})
	rt.mux.HandleFunc("/api/v1/", afterStartup(func(h *handlers) http.Handler { return h.api }))
	rt.mux.HandleFunc("/sdk/v1/", afterStartup(func(h *handlers) http.Handler { return h.sdk }))
	rt.mux.HandleFunc("/ofrep/v1/", afterStartup(func(h *handlers) http.Handler { return h.sdk }))
	// The admin UI is static files, so it is served before startup finishes.
	// A new top-level route must also join web's serverRoutes, or a mistyped
	// path under it gets the UI page instead of a 404.
	rt.mux.Handle("/", web.Handler(web.Built()))
	return rt
}

func (rt *routes) ServeHTTP(w http.ResponseWriter, r *http.Request) { rt.mux.ServeHTTP(w, r) }

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer, e.g. to
// flush server-sent events.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// logRequests logs every request at debug level.
func logRequests(logger *slog.Logger, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
		next.ServeHTTP(rec, r)
		logger.Debug("http request", "method", r.Method, "path", r.URL.Path,
			"status", rec.status, "duration_ms", time.Since(start).Milliseconds())
	})
}

// Version is the release this binary is, such as 1.2.0. Release builds set
// it with -ldflags "-X github.com/biganashvili/toggler/internal/app.Version=...".
var Version string

// buildVersion is Version, or else the module version the binary was built
// at, such as v1.2.0 for go install, or "(devel)" for a local build.
func buildVersion() string {
	if Version != "" {
		return Version
	}
	if bi, ok := debug.ReadBuildInfo(); ok {
		return bi.Main.Version
	}
	return "unknown"
}
