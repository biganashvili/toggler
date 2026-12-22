package flags

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// servingChanged finishes a change to what environments serve, inside its
// transaction (SPEC §2 Rules): bump each environment's version unless it is
// new, then notify every server copy with "<env_id>:<version>". The audit
// event is recorded by the caller in the same transaction.
func servingChanged(ctx context.Context, tx pgx.Tx, envIDs []uuid.UUID, bump bool) error {
	if bump {
		if _, err := tx.Exec(ctx,
			`UPDATE environments SET version = version + 1 WHERE id = ANY($1)`, envIDs); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx,
		`SELECT pg_notify('env_changed', id::text || ':' || version) FROM environments WHERE id = ANY($1)`, envIDs)
	return err
}
