// Package app wires the server together and runs it until it is told to stop.
package app

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/config"
	"github.com/biganashvili/toggler/internal/migrate"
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

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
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
	srv := &http.Server{Handler: newHandler(logger), ReadHeaderTimeout: 10 * time.Second}
	serveErr := make(chan error, 1)
	go func() { serveErr <- srv.Serve(ln) }()
	logger.Info("listening", "addr", ln.Addr().String())

	code := exitOK
	if err := startup(ctx, cfg, pool, logger); err != nil {
		if ctx.Err() == nil {
			logger.Error("startup failed", "err", err)
			code = exitFailure
		}
	} else {
		logger.Info("started")
		select {
		case <-ctx.Done():
		case err := <-serveErr:
			logger.Error("server stopped", "err", err)
			code = exitFailure
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("shutdown failed", "err", err)
		code = exitFailure
	}
	logger.Info("stopped")
	return code
}

// startup does the work that must finish before the server is fully started.
func startup(ctx context.Context, cfg config.Config, pool *pgxpool.Pool, logger *slog.Logger) error {
	if !cfg.AutoMigrate {
		logger.Info("migrations skipped", "reason", "AUTO_MIGRATE=false")
		return nil
	}
	return migrate.Run(ctx, pool, logger)
}

func newHandler(logger *slog.Logger) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	return logRequests(logger, mux)
}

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
