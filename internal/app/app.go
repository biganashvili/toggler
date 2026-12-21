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

// Run starts the server and blocks until ctx is cancelled. It returns the
// process exit code.
func Run(ctx context.Context, getenv func(string) string, stdout *os.File) int {
	cfg, err := config.Load(getenv)
	if err != nil {
		logger := slog.New(slog.NewJSONHandler(stdout, nil))
		logger.Error("invalid configuration", "problems", strings.ReplaceAll(err.Error(), "\n", "; "))
		return 2
	}
	logger := slog.New(slog.NewJSONHandler(stdout, &slog.HandlerOptions{Level: cfg.LogLevel}))

	pool, err := pgxpool.New(ctx, cfg.DatabaseURL)
	if err != nil {
		logger.Error("invalid DATABASE_URL", "err", err)
		return 2
	}
	defer pool.Close()

	if cfg.AutoMigrate {
		if err := migrate.Run(ctx, pool, logger); err != nil {
			logger.Error("migrating the database failed", "err", err)
			return 1
		}
	} else {
		logger.Info("migrations skipped", "reason", "AUTO_MIGRATE=false")
	}

	addr := cfg.ListenAddr
	ln, err := (&net.ListenConfig{}).Listen(ctx, "tcp", addr)
	if err != nil {
		logger.Error("listen failed", "addr", addr, "err", err)
		return 1
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("ok\n"))
	})
	srv := &http.Server{Handler: logRequests(logger, mux), ReadHeaderTimeout: 10 * time.Second}

	errc := make(chan error, 1)
	go func() { errc <- srv.Serve(ln) }()
	logger.Info("listening", "addr", ln.Addr().String())

	select {
	case <-ctx.Done():
	case err := <-errc:
		logger.Error("server stopped", "err", err)
		return 1
	}
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := srv.Shutdown(shutdownCtx); err != nil && !errors.Is(err, http.ErrServerClosed) {
		logger.Error("shutdown failed", "err", err)
		return 1
	}
	logger.Info("stopped")
	return 0
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (r *statusRecorder) WriteHeader(code int) {
	r.status = code
	r.ResponseWriter.WriteHeader(code)
}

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
