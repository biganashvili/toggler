package flags

import (
	"context"

	"github.com/biganashvili/toggler/internal/notify"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Every change to what an environment serves bumps the environment's version
// and notifies every server copy, inside the change's own transaction
// (SPEC §2 Rules; ADR-0006). The caller records the audit event in the same
// transaction.

// bumpAndNotify finishes a change to existing environments.
func bumpAndNotify(ctx context.Context, tx pgx.Tx, envIDs []uuid.UUID) error {
	if _, err := tx.Exec(ctx,
		`UPDATE environments SET version = version + 1 WHERE id = ANY($1)`, envIDs); err != nil {
		return err
	}
	return notify.EnvironmentsChanged(ctx, tx, envIDs)
}

// notifyNew announces new environments at their first version, 1, without a
// bump: there is no older snapshot of them for the version to supersede.
func notifyNew(ctx context.Context, tx pgx.Tx, envIDs []uuid.UUID) error {
	return notify.EnvironmentsChanged(ctx, tx, envIDs)
}
