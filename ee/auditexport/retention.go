package auditexport

import (
	"context"
	"log/slog"
	"time"
)

const (
	retentionInterval = time.Hour
	deleteBatch       = 10_000 // rows per statement, so a first run stays gentle
)

// retainer deletes the events the retention policy no longer keeps, at
// startup, when the policy changes, and every hour. Copies of the server may
// do so at once; the second finds nothing left.
type retainer struct {
	store    *store
	writable func(context.Context) (bool, error)
	logger   *slog.Logger
	wake     chan struct{}
}

func (t *retainer) run(ctx context.Context) {
	tick := time.NewTicker(retentionInterval)
	defer tick.Stop()
	for {
		if err := t.deleteOld(ctx); err != nil && ctx.Err() == nil {
			t.logger.Error("deleting old audit events failed", "err", err)
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-t.wake:
		}
	}
}

// deleteOld applies the policy. Without a license in force it deletes
// nothing: that can't be undone, so doubt must not cause it.
func (t *retainer) deleteOld(ctx context.Context) error {
	if days, err := t.store.retention(ctx); err != nil || days == nil {
		return err
	}
	if ok, err := t.writable(ctx); err != nil || !ok {
		return err
	}
	var total int64
	for {
		// The policy is read again in each statement, so removing or
		// lengthening it counts at once.
		done, err := t.store.pool.Exec(ctx, `
			DELETE FROM audit_events WHERE id IN (
			    SELECT a.id FROM audit_events a JOIN audit_retention r ON r.tenant_id = a.tenant_id
			    WHERE a.tenant_id = $1 AND a.created_at < now() - make_interval(days => r.days)
			    LIMIT $2)`, t.store.tenant.ID, deleteBatch)
		if err != nil {
			return err
		}
		total += done.RowsAffected()
		if done.RowsAffected() == 0 {
			break
		}
	}
	if total > 0 {
		t.logger.Info("deleted old audit events", "count", total)
	}
	return nil
}
