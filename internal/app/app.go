// Package app wires the server together and runs it until it is told to stop.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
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
func Run(ctx context.Context, getenv func(string) string, stdout *os.File) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		logger := slog.New(slog.NewJSONHandler(stdout, nil))
		logger.Error("invalid configuration", "problems", strings.ReplaceAll(err.Error(), "\n", "; "))
		return exitConfig
	}
	logger := slog.New(slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))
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

	webhooks := webhook.New(cfg.EmergencyWebhookURL, cfg.EmergencyWebhookSecret, logger, m)
	usageRecorder := usage.NewRecorder(pool, logger)
	go startupWithRetry(ctx, cfg, pool, logger, routes, stopStreams, webhooks, usageRecorder, m)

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
	if err := usageRecorder.Flush(shutdownCtx); err != nil {
		logger.Error("writing usage at shutdown failed; it is lost", "err", err)
	}
	// An emergency already happened; give its webhook the rest of the
	// shutdown time to get out.
	webhooks.Wait(shutdownCtx)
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

// startupWithRetry runs startup until it succeeds or ctx ends, so a database
// that is down or not yet migrated at boot doesn't stop the process. /api/v1
// answers 503 until then; "started" is logged when it succeeds.
func startupWithRetry(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger, rt *routes,
	stopStreams <-chan struct{}, webhooks *webhook.Sender, usageRecorder *usage.Recorder, m *metrics.Metrics) {
	delay := startupRetryFirst
	for {
		h, err := startup(ctx, cfg, pool, logger, stopStreams, webhooks, usageRecorder, m)
		if err == nil {
			go h.changes.Run(ctx)
			go usageRecorder.Run(ctx)
			go usage.Retain(ctx, pool, cfg.UsageRetentionDays, logger)
			go h.flags.ExpireRequestsEvery(ctx, cfg.ChangeRequestSweep, logger)
			rt.handlers.Store(h)
			logger.Info("started")
			return
		}
		if ctx.Err() != nil {
			return
		}
		logger.Error("startup failed, retrying", "err", err, "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, startupRetryMax)
	}
}

// handlers are the parts of the server that need startup to have finished.
type handlers struct {
	api     http.Handler // /api/v1
	sdk     http.Handler // /sdk/v1 and /ofrep/v1
	changes *propagate.Listener
	flags   *flags.Service
}

// startup does the work that must finish before the server is fully started,
// and returns the handlers that depend on it.
func startup(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger,
	stopStreams <-chan struct{}, webhooks *webhook.Sender, usageRecorder *usage.Recorder, m *metrics.Metrics) (*handlers, error) {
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
	store := snapshot.NewStore(pool, m)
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
		Auth:    auth.NewService(pool, tenant, cfg.SessionTTL, cfg.PasswordLinkTTL, cfg.PublicURL),
		Flags:   flags.NewService(pool, tenant, envChanged, func(e flags.Emergency) { webhooks.Send(e) }, cfg.UsageRetentionDays, cfg.ChangeRequestTTL, m),
		SDKKeys: sdkkeys.NewService(pool, tenant, keysChanged),
		Audit:   audit.NewLog(pool, tenant),
		// Only /api/v1 gets the license. The SDK handler below must never
		// get it: a license problem can't affect flag serving (ADR-0009).
		Licenses: license.NewStore(pool, tenant),
	}
	return &handlers{
		api:     api.New(svc, logger, cfg.SecureCookies()),
		sdk:     sdk.New(store, api.WriteProblem, cfg.SSEHeartbeatInterval, stopStreams, usageRecorder, m),
		changes: propagate.New(pool, store, logger, cfg.ReconcileInterval, m),
		flags:   svc.Flags,
	}, nil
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
