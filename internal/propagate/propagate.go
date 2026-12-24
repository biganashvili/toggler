// Package propagate keeps this server copy's snapshots in step with changes
// made through any copy (PLAN T5; SPEC §3; ADR-0006).
//
// A dedicated connection LISTENs for changes and reloads what they name.
// NOTIFY doesn't guarantee delivery, so a version check compares every
// environment's version with memory: at once whenever the connection is
// (re)established, and every interval after that.
package propagate

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync/atomic"
	"time"

	"github.com/biganashvili/toggler/internal/metrics"
	"github.com/biganashvili/toggler/internal/notify"
	"github.com/biganashvili/toggler/internal/snapshot"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// ApplicationName names the listening connection in pg_stat_activity.
const ApplicationName = "toggler change listener"

// Reconnect backoff: doubles from the first delay up to the maximum.
const (
	reconnectFirst = 100 * time.Millisecond
	reconnectMax   = 30 * time.Second
)

// Listener follows changes for one Store.
type Listener struct {
	pool     *pgxpool.Pool
	store    *snapshot.Store
	logger   *slog.Logger
	interval time.Duration // between version checks
	synced   atomic.Bool   // listening, and the last version check succeeded
	metrics  *metrics.Metrics
}

// New returns a Listener; start it with Run. Reconnects are counted in m,
// which may be nil.
func New(pool *pgxpool.Pool, store *snapshot.Store, logger *slog.Logger, interval time.Duration, m *metrics.Metrics) *Listener {
	return &Listener{pool: pool, store: store, logger: logger, interval: interval, metrics: m}
}

// Ready reports whether the listener is connected and the snapshots were
// checked against the database since it connected.
func (l *Listener) Ready() bool { return l.synced.Load() }

// Run follows changes until ctx ends, reconnecting with backoff whenever the
// connection is lost.
func (l *Listener) Run(ctx context.Context) {
	delay := reconnectFirst
	for {
		synced, err := l.session(ctx)
		l.synced.Store(false)
		if ctx.Err() != nil {
			return
		}
		// Back off from scratch only after a session that got in sync, so
		// a check that fails every time doesn't reconnect in a tight loop.
		if synced {
			delay = reconnectFirst
		}
		l.metrics.NotifyReconnected()
		l.logger.Error("change notifications lost, reconnecting", "err", err, "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, reconnectMax)
	}
}

// session runs one connection's life. synced reports whether it got as far
// as a successful version check.
func (l *Listener) session(ctx context.Context) (synced bool, err error) {
	cfg := l.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = ApplicationName
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	for _, ch := range []string{notify.EnvChanged, notify.KeysChanged} {
		if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{ch}.Sanitize()); err != nil {
			return false, err
		}
	}
	// Anything that changed while this copy wasn't listening is found now.
	if err := l.check(ctx); err != nil {
		return false, err
	}
	l.synced.Store(true)
	nextCheck := time.Now().Add(l.interval)
	for {
		waitCtx, cancel := context.WithDeadline(ctx, nextCheck)
		n, err := conn.WaitForNotification(waitCtx)
		cancel()
		switch {
		case err == nil:
			// A reload that fails ends the session: reconnecting checks
			// everything again within moments, instead of serving stale
			// flags until the next interval.
			if err := l.handle(ctx, n); err != nil {
				return true, err
			}
		case ctx.Err() != nil:
			return true, ctx.Err()
		case errors.Is(err, context.DeadlineExceeded):
			if err := l.check(ctx); err != nil {
				return true, err
			}
			nextCheck = time.Now().Add(l.interval)
		default:
			return true, err
		}
	}
}

// handle reloads what one notification names.
func (l *Listener) handle(ctx context.Context, n *pgconn.Notification) error {
	switch n.Channel {
	case notify.KeysChanged:
		return l.store.ReloadKeys(ctx)
	case notify.EnvChanged:
		id, version, err := notify.ParseEnvChanged(n.Payload)
		if err != nil {
			l.logger.Warn("ignoring malformed change notification", "payload", n.Payload, "err", err)
			return nil
		}
		if cur, ok := l.store.Version(id); ok && cur >= version {
			return nil // this copy made the change, or already caught up
		}
		return l.store.ReloadEnvironments(ctx, []uuid.UUID{id})
	}
	return nil
}

// check reloads every environment whose version differs from memory, drops
// ones no longer served, and rereads the SDK keys.
func (l *Listener) check(ctx context.Context) error {
	rows, err := l.pool.Query(ctx,
		`SELECT e.id, e.version FROM environments e JOIN projects p ON p.id = e.project_id WHERE p.archived_at IS NULL`)
	if err != nil {
		return fmt.Errorf("version check: %w", err)
	}
	type envVersion struct {
		ID      uuid.UUID
		Version int64
	}
	current, err := pgx.CollectRows(rows, pgx.RowToStructByPos[envVersion])
	if err != nil {
		return fmt.Errorf("version check: %w", err)
	}
	inMemory := l.store.Versions()
	var stale []uuid.UUID
	for _, e := range current {
		if v, ok := inMemory[e.ID]; !ok || v != e.Version {
			stale = append(stale, e.ID)
		}
		delete(inMemory, e.ID)
	}
	for id := range inMemory { // no longer served: reloading drops them
		stale = append(stale, id)
	}
	if len(stale) > 0 {
		l.logger.Info("version check found changes", "environments", len(stale))
		if err := l.store.ReloadEnvironments(ctx, stale); err != nil {
			return err
		}
	}
	return l.store.ReloadKeys(ctx)
}
