package flags

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// statusCounts tallies change requests reaching each status in one
// transaction. They're counted in metrics only once it commits, so a
// rolled-back approval is never counted as applied.
type statusCounts map[string]int

type countsKey struct{}

// inTx runs fn in a transaction, giving it a ctx that tallies status
// changes, and counts them once the transaction has committed.
func (s *Service) inTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	counts := statusCounts{}
	ctx = context.WithValue(ctx, countsKey{}, counts)
	if err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error { return fn(ctx, tx) }); err != nil {
		return err
	}
	for status, n := range counts {
		s.metrics.ChangeRequests(status, n)
	}
	return nil
}

// readTx runs fn in a read-only transaction, so what it reads is
// consistent.
func (s *Service) readTx(ctx context.Context, fn func(ctx context.Context, tx pgx.Tx) error) error {
	return pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error { return fn(ctx, tx) })
}

// countStatus notes n change requests reaching status in ctx's transaction.
func countStatus(ctx context.Context, status string, n int) {
	if c, ok := ctx.Value(countsKey{}).(statusCounts); ok {
		c[status] += n
	}
}
