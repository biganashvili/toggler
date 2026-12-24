// Package usage records how often providers evaluate each flag (PLAN F7,
// SPEC §4.3). Reports are added to an in-memory buffer, so the SDK endpoint
// never waits on Postgres, and the buffer is written to flag_usage_daily
// every FlushInterval. Rows older than the retention period are deleted
// (PLAN S3).
package usage

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	// FlushInterval is how often the buffer is written (SPEC §4.3).
	FlushInterval = 10 * time.Second
	// RetentionInterval is how often old rows are deleted.
	RetentionInterval = time.Hour
)

// key is one flag_usage_daily row.
type key struct {
	env  uuid.UUID
	flag string // the flag key; the write finds its id
	day  time.Time
}

type total struct {
	evaluations int64
	last        time.Time
}

// Recorder buffers usage and writes it to the database.
type Recorder struct {
	pool *pgxpool.Pool
	log  *slog.Logger

	mu     sync.Mutex
	buffer map[key]total
	write  sync.Mutex // one write at a time, so totals are never added twice
}

// NewRecorder returns an empty Recorder. Call Run to start writing.
func NewRecorder(pool *pgxpool.Pool, log *slog.Logger) *Recorder {
	return &Recorder{pool: pool, log: log, buffer: map[key]total{}}
}

// Record adds one report's counts for an environment, received at at. The
// caller has dropped keys the environment doesn't serve, so the buffer only
// ever holds real flags.
func (r *Recorder) Record(env uuid.UUID, counts map[string]int64, at time.Time) {
	at = at.UTC()
	day := time.Date(at.Year(), at.Month(), at.Day(), 0, 0, 0, 0, time.UTC)
	r.mu.Lock()
	defer r.mu.Unlock()
	for flag, n := range counts {
		if n <= 0 {
			continue
		}
		k := key{env, flag, day}
		t := r.buffer[k]
		t.evaluations = saturatingAdd(t.evaluations, n)
		t.last = at
		r.buffer[k] = t
	}
}

// Run writes the buffer every FlushInterval until ctx ends. Call Flush after
// the HTTP server has stopped to write what is left.
func (r *Recorder) Run(ctx context.Context) {
	t := time.NewTicker(FlushInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			if err := r.Flush(ctx); err != nil && ctx.Err() == nil {
				r.log.Error("writing usage failed; keeping it for the next try", "err", err)
			}
		}
	}
}

// Flush writes the buffer. If the write fails, its totals go back into the
// buffer for the next one.
func (r *Recorder) Flush(ctx context.Context) error {
	r.write.Lock()
	defer r.write.Unlock()
	r.mu.Lock()
	batch := r.buffer
	r.buffer = map[key]total{}
	r.mu.Unlock()
	if len(batch) == 0 {
		return nil
	}
	if err := r.store(ctx, batch); err != nil {
		r.mu.Lock()
		for k, t := range batch {
			cur := r.buffer[k]
			cur.evaluations = saturatingAdd(cur.evaluations, t.evaluations)
			if t.last.After(cur.last) {
				cur.last = t.last
			}
			r.buffer[k] = cur
		}
		r.mu.Unlock()
		return err
	}
	return nil
}

// store adds a batch to flag_usage_daily in one statement. Keys that name no
// flag in the environment's project, such as one deleted since, are skipped.
func (r *Recorder) store(ctx context.Context, batch map[key]total) error {
	n := len(batch)
	envs, flags := make([]uuid.UUID, 0, n), make([]string, 0, n)
	days, counts, lasts := make([]time.Time, 0, n), make([]int64, 0, n), make([]time.Time, 0, n)
	for k, t := range batch {
		envs, flags, days = append(envs, k.env), append(flags, k.flag), append(days, k.day)
		counts, lasts = append(counts, t.evaluations), append(lasts, t.last)
	}
	_, err := r.pool.Exec(ctx, `
		INSERT INTO flag_usage_daily (flag_id, environment_id, day, evaluations, last_evaluated_at)
		SELECT f.id, e.id, b.day, b.evaluations, b.last
		  FROM unnest($1::uuid[], $2::text[], $3::date[], $4::bigint[], $5::timestamptz[])
		       AS b(env, flag, day, evaluations, last)
		  JOIN environments e ON e.id = b.env
		  JOIN flags f ON f.project_id = e.project_id AND f.key = b.flag
		ON CONFLICT (flag_id, environment_id, day) DO UPDATE
		   SET evaluations = least(flag_usage_daily.evaluations::numeric + EXCLUDED.evaluations, 9223372036854775807)::bigint,
		       last_evaluated_at = greatest(flag_usage_daily.last_evaluated_at, EXCLUDED.last_evaluated_at)`,
		envs, flags, days, counts, lasts)
	return err
}

// Retain deletes rows older than days every RetentionInterval until ctx
// ends. Startup runs the first pass itself. Every copy runs it; deleting
// twice does no harm.
func Retain(ctx context.Context, pool *pgxpool.Pool, days int, log *slog.Logger) {
	t := time.NewTicker(RetentionInterval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		if err := DeleteOld(ctx, pool, days, time.Now()); err != nil && ctx.Err() == nil {
			log.Error("deleting old usage failed", "err", err)
		}
	}
}

// DeleteOld deletes the rows that fall outside the last days days, counting
// today (UTC) as the first.
func DeleteOld(ctx context.Context, pool *pgxpool.Pool, days int, now time.Time) error {
	_, err := pool.Exec(ctx, `DELETE FROM flag_usage_daily WHERE day < $1::date`, FirstDay(now, days))
	return err
}

// FirstDay is the oldest UTC day kept when days days are kept up to now.
func FirstDay(now time.Time, days int) time.Time {
	now = now.UTC()
	return time.Date(now.Year(), now.Month(), now.Day()-(days-1), 0, 0, 0, 0, time.UTC)
}

func saturatingAdd(a, b int64) int64 {
	if s := a + b; s >= a {
		return s
	}
	return 1<<63 - 1
}
