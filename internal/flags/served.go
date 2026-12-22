package flags

import (
	"context"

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
	return notify(ctx, tx, envIDs)
}

// notify sends "<env_id>:<version>" for each environment. A new environment
// is notified at its first version, 1, without a bump: there is no older
// snapshot of it for the version to supersede.
func notify(ctx context.Context, tx pgx.Tx, envIDs []uuid.UUID) error {
	_, err := tx.Exec(ctx,
		`SELECT pg_notify('env_changed', id::text || ':' || version) FROM environments WHERE id = ANY($1)`, envIDs)
	return err
}
