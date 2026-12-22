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
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	"github.com/biganashvili/toggler/internal/sdkkeys"
	"github.com/biganashvili/toggler/internal/snapshot"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

// EnvChangedChannel carries "<env_id>:<version>" for every change to what an
// environment serves.
const EnvChangedChannel = "env_changed"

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
}

// New returns a Listener; start it with Run.
func New(pool *pgxpool.Pool, store *snapshot.Store, logger *slog.Logger, interval time.Duration) *Listener {
	return &Listener{pool: pool, store: store, logger: logger, interval: interval}
}

// Ready reports whether the listener is connected and the snapshots were
// checked against the database since it connected.
func (l *Listener) Ready() bool { return l.synced.Load() }

// Run follows changes until ctx ends, reconnecting with backoff whenever the
// connection is lost.
func (l *Listener) Run(ctx context.Context) {
	delay := reconnectFirst
	for {
		connected, err := l.session(ctx)
		l.synced.Store(false)
		if ctx.Err() != nil {
			return
		}
		if connected {
			delay = reconnectFirst
		}
		l.logger.Error("change notifications lost, reconnecting", "err", err, "retry_in", delay.String())
		select {
		case <-ctx.Done():
			return
		case <-time.After(delay):
		}
		delay = min(delay*2, reconnectMax)
	}
}

// session runs one connection's life. connected reports whether it got as
// far as listening, so the caller can reset its backoff.
func (l *Listener) session(ctx context.Context) (connected bool, err error) {
	cfg := l.pool.Config().ConnConfig.Copy()
	cfg.RuntimeParams["application_name"] = ApplicationName
	conn, err := pgx.ConnectConfig(ctx, cfg)
	if err != nil {
		return false, err
	}
	defer func() { _ = conn.Close(context.Background()) }()
	for _, ch := range []string{EnvChangedChannel, sdkkeys.KeysChangedChannel} {
		if _, err := conn.Exec(ctx, "LISTEN "+pgx.Identifier{ch}.Sanitize()); err != nil {
			return false, err
		}
	}
	// Anything that changed while this copy wasn't listening is found now.
	if err := l.check(ctx); err != nil {
		return true, err
	}
	l.synced.Store(true)
	nextCheck := time.Now().Add(l.interval)
	for {
		waitCtx, cancel := context.WithDeadline(ctx, nextCheck)
		n, err := conn.WaitForNotification(waitCtx)
		cancel()
		switch {
		case err == nil:
			l.handle(ctx, n)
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

// handle reloads what one notification names. A failed reload is logged; the
// next version check repairs it.
func (l *Listener) handle(ctx context.Context, n *pgconn.Notification) {
	switch n.Channel {
	case sdkkeys.KeysChangedChannel:
		if err := l.store.ReloadKeys(ctx); err != nil {
			l.logger.Error("reloading SDK keys failed", "err", err)
		}
	case EnvChangedChannel:
		id, version, err := parse(n.Payload)
		if err != nil {
			l.logger.Warn("ignoring malformed change notification", "payload", n.Payload, "err", err)
			return
		}
		if cur, ok := l.store.Versions()[id]; ok && cur >= version {
			return // this copy made the change, or already caught up
		}
		if err := l.store.ReloadEnvironments(ctx, []uuid.UUID{id}); err != nil {
			l.logger.Error("reloading snapshot failed", "environment", id, "err", err)
		}
	}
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

func parse(payload string) (uuid.UUID, int64, error) {
	idText, versionText, ok := strings.Cut(payload, ":")
	if !ok {
		return uuid.Nil, 0, errors.New(`want "<env_id>:<version>"`)
	}
	id, err := uuid.Parse(idText)
	if err != nil {
		return uuid.Nil, 0, err
	}
	version, err := strconv.ParseInt(versionText, 10, 64)
	return id, version, err
}
