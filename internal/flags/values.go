package flags

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Value is a flag's value in one environment.
type Value struct {
	Flag        string          `json:"flag"`
	Environment string          `json:"environment"`
	Type        Type            `json:"type"`
	Value       json.RawMessage `json:"value"`
	Revision    int64           `json:"revision"` // bumped by every change (SPEC §2)
	UpdatedAt   time.Time       `json:"updated_at"`
}

// SetValue changes a flag's value in one environment. expectedRevision must
// be the revision the caller last saw; if the value changed since, nothing
// changes and the error is a conflict carrying the current value.
func (s *Service) SetValue(ctx context.Context, by audit.Actor, projectKey, flagKey, envKey string,
	raw json.RawMessage, expectedRevision int64) (Value, error) {
	var (
		v         = Value{Flag: flagKey, Environment: envKey}
		flagID    uuid.UUID
		envID     uuid.UUID
		projectID uuid.UUID
		protected bool
		archived  bool
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`SELECT p.id, f.id, f.type, f.archived_at IS NOT NULL, e.id, e.protected, v.value, v.revision, v.updated_at
			   FROM projects p
			   JOIN flags f        ON f.project_id = p.id
			   JOIN environments e ON e.project_id = p.id
			   JOIN flag_values v  ON v.flag_id = f.id AND v.environment_id = e.id
			  WHERE p.tenant_id = $1 AND p.key = $2 AND p.archived_at IS NULL
			    AND f.key = $3 AND e.key = $4
			    FOR UPDATE OF v FOR SHARE OF f, p`,
			s.tenant.ID, projectKey, flagKey, envKey).
			Scan(&projectID, &flagID, &v.Type, &archived, &envID, &protected, &v.Value, &v.Revision, &v.UpdatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound(fmt.Sprintf("flag %q in environment %q of project %q", flagKey, envKey, projectKey))
		}
		if err != nil {
			return err
		}
		// The shared locks on the flag and project wait for an archive in
		// progress, so an archived flag is seen as such and its values stay
		// as they were when it was archived; an archived project is not
		// found at all.
		if archived {
			return apperr.Conflict("flag %q is archived; restore it before changing its values", flagKey)
		}
		// A value of the wrong type is wrong whatever the revision, so it
		// is reported first.
		value, err := v.Type.normalize(raw)
		if err != nil {
			return err
		}
		// Changes in a protected environment go through change requests
		// (PLAN A3), which don't exist yet (#23). Until they do, refuse
		// rather than skip approval.
		if protected {
			return apperr.Conflict("environment %q is protected; changes to it need a change request", envKey)
		}
		if v.Revision != expectedRevision {
			return apperr.ConflictWith(map[string]any{"current": v},
				"the value changed since revision %d; it is now at revision %d", expectedRevision, v.Revision)
		}
		before := v.Value
		err = tx.QueryRow(ctx,
			`UPDATE flag_values SET value = $3, revision = revision + 1, updated_at = now(), updated_by_user_id = $4
			  WHERE flag_id = $1 AND environment_id = $2
			 RETURNING value, revision, updated_at`,
			flagID, envID, value, by.UserID).Scan(&v.Value, &v.Revision, &v.UpdatedAt)
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "flag.value.updated", TargetType: "flag", TargetID: flagID,
			ProjectID: &projectID, EnvironmentID: &envID, Before: before, After: v.Value,
		}); err != nil {
			return err
		}
		return bumpAndNotify(ctx, tx, []uuid.UUID{envID})
	})
	if err != nil {
		return Value{}, apperr.Wrap("setting flag value", err)
	}
	s.changed(ctx, []uuid.UUID{envID})
	return v, nil
}
