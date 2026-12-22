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

// ValueChange is what setting a value did: applied it at once, or, in a
// protected environment, requested it. Exactly one is set.
type ValueChange struct {
	Applied   *Value
	Requested *ChangeRequest
}

// valueRow is a locked flag value with where it lives.
type valueRow struct {
	projectID, flagID, envID uuid.UUID
	protected, archived      bool
	v                        Value
}

// lockValue finds a flag's value in one environment and locks it. Shared
// locks on the flag and project wait for an archive in progress, so an
// archived flag is seen as such and an archived project not at all. Every
// change to a value locks it first, before any change request, so changes
// to one value take turns.
func (s *Service) lockValue(ctx context.Context, tx pgx.Tx, where string, args ...any) (valueRow, error) {
	var r valueRow
	err := tx.QueryRow(ctx,
		`SELECT p.id, f.id, f.key, f.type, f.archived_at IS NOT NULL, e.id, e.key, e.protected, v.value, v.revision, v.updated_at
		   FROM projects p
		   JOIN flags f        ON f.project_id = p.id
		   JOIN environments e ON e.project_id = p.id
		   JOIN flag_values v  ON v.flag_id = f.id AND v.environment_id = e.id
		  WHERE p.tenant_id = $1 AND p.archived_at IS NULL AND `+where+`
		    FOR UPDATE OF v FOR SHARE OF f, p`,
		append([]any{s.tenant.ID}, args...)...).
		Scan(&r.projectID, &r.flagID, &r.v.Flag, &r.v.Type, &r.archived, &r.envID, &r.v.Environment,
			&r.protected, &r.v.Value, &r.v.Revision, &r.v.UpdatedAt)
	return r, err
}

// SetValue changes a flag's value in one environment. expectedRevision must
// be the revision the caller last saw; if the value changed since, nothing
// changes and the error is a conflict carrying the current value. In a
// protected environment the change becomes a pending change request, with
// comment, instead (PLAN A3).
func (s *Service) SetValue(ctx context.Context, by audit.Actor, projectKey, flagKey, envKey string,
	raw json.RawMessage, expectedRevision int64, comment string) (ValueChange, error) {
	var (
		change ValueChange
		envID  uuid.UUID
	)
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		r, err := s.lockValue(ctx, tx, `p.key = $2 AND f.key = $3 AND e.key = $4`, projectKey, flagKey, envKey)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound(fmt.Sprintf("flag %q in environment %q of project %q", flagKey, envKey, projectKey))
		}
		if err != nil {
			return err
		}
		if r.archived {
			return apperr.Conflict("flag %q is archived; restore it before changing its values", flagKey)
		}
		// A value of the wrong type is wrong whatever the revision, so it
		// is reported first.
		value, err := r.v.Type.normalize(raw)
		if err != nil {
			return err
		}
		if r.v.Revision != expectedRevision {
			return apperr.ConflictWith(map[string]any{"current": r.v},
				"the value changed since revision %d; it is now at revision %d", expectedRevision, r.v.Revision)
		}
		if r.protected {
			cr, err := s.requestValue(ctx, tx, by, r, value, comment)
			change.Requested = &cr
			return err
		}
		v, err := s.applyValue(ctx, tx, by, r, value, uuid.Nil)
		change.Applied, envID = &v, r.envID
		return err
	})
	if err != nil {
		return ValueChange{}, apperr.Wrap("setting flag value", err)
	}
	if change.Applied != nil {
		s.changed(ctx, []uuid.UUID{envID})
	}
	return change, nil
}

// applyValue writes a value to a locked row, audits it, marks every other
// pending request for it stale (PLAN A4) and bumps and notifies the
// environment. applying is the request being applied, or uuid.Nil.
func (s *Service) applyValue(ctx context.Context, tx pgx.Tx, by audit.Actor, r valueRow, value json.RawMessage, applying uuid.UUID) (Value, error) {
	v := r.v
	err := tx.QueryRow(ctx,
		`UPDATE flag_values SET value = $3, revision = revision + 1, updated_at = now(), updated_by_user_id = $4
		  WHERE flag_id = $1 AND environment_id = $2
		 RETURNING value, revision, updated_at`,
		r.flagID, r.envID, value, by.UserID).Scan(&v.Value, &v.Revision, &v.UpdatedAt)
	if err != nil {
		return Value{}, err
	}
	if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: "flag.value.updated", TargetType: "flag", TargetID: r.flagID,
		ProjectID: &r.projectID, EnvironmentID: &r.envID, Before: r.v.Value, After: v.Value,
	}); err != nil {
		return Value{}, err
	}
	if _, err := tx.Exec(ctx,
		`UPDATE change_requests SET status = 'stale'
		  WHERE flag_id = $1 AND environment_id = $2 AND status = 'pending' AND id <> $3`,
		r.flagID, r.envID, applying); err != nil {
		return Value{}, err
	}
	return v, bumpAndNotify(ctx, tx, []uuid.UUID{r.envID})
}
