package flags

import (
	"context"
	"errors"
	"fmt"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// archiveChange describes one direction of setArchived.
type archiveChange struct {
	archive       bool
	doing, action string
	already       string // conflict when the flag is already in the target state
}

var (
	archiving = archiveChange{archive: true, doing: "archiving flag", action: "flag.archived", already: "flag %q is already archived"}
	restoring = archiveChange{archive: false, doing: "restoring flag", action: "flag.restored", already: "flag %q is not archived"}
)

// archiveChangeTo is the change that leaves a flag archived or not.
func archiveChangeTo(archived bool) archiveChange {
	if archived {
		return archiving
	}
	return restoring
}

// FlagChange is what archiving or restoring did: applied it at once, or, in
// a project with a protected environment, requested it (PLAN A7). Exactly
// one is set.
type FlagChange struct {
	Applied   *Flag
	Requested *ChangeRequest
}

// Archive stops serving a flag in every environment, keeping its values so
// Restore can bring it back as it was (PLAN F5).
func (s *Service) Archive(ctx context.Context, by audit.Actor, projectKey, flagKey, comment string) (FlagChange, error) {
	return s.setArchived(ctx, by, projectKey, flagKey, comment, archiving)
}

// Restore serves an archived flag again, with the values it had.
func (s *Service) Restore(ctx context.Context, by audit.Actor, projectKey, flagKey, comment string) (FlagChange, error) {
	return s.setArchived(ctx, by, projectKey, flagKey, comment, restoring)
}

// setArchived archives or restores a flag, or, when the project has a
// protected environment, requests it.
func (s *Service) setArchived(ctx context.Context, by audit.Actor, projectKey, flagKey, comment string, c archiveChange) (FlagChange, error) {
	var (
		change FlagChange
		envIDs []uuid.UUID
	)
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ref, err := s.findFlag(ctx, tx, projectKey, flagKey, true)
		if err != nil {
			return err
		}
		if ref.archived == c.archive {
			return apperr.Conflict(c.already, flagKey)
		}
		var protected bool
		if err := tx.QueryRow(ctx,
			`SELECT EXISTS (SELECT 1 FROM environments WHERE project_id = $1 AND protected)`,
			ref.projectID).Scan(&protected); err != nil {
			return err
		}
		if protected {
			cr, err := s.requestArchive(ctx, tx, by, ref, c, comment)
			change.Requested = &cr
			return err
		}
		f, ids, err := s.applyArchived(ctx, tx, by, ref, c, uuid.Nil)
		change.Applied, envIDs = &f, ids
		return err
	})
	if err != nil {
		return FlagChange{}, apperr.Wrap(c.doing, err)
	}
	s.changed(ctx, envIDs)
	return change, nil
}

// applyArchived archives or restores a locked flag. With its audit event,
// the stale marking of other requests, and the version bump and
// notification of every environment, it runs in the caller's transaction
// (SPEC §2 Rules). applying is the request being applied, or uuid.Nil for a
// direct change. It returns the flag and the environments to refresh.
func (s *Service) applyArchived(ctx context.Context, tx pgx.Tx, by audit.Actor, ref flagRef, c archiveChange, applying uuid.UUID) (Flag, []uuid.UUID, error) {
	if _, err := tx.Exec(ctx,
		`UPDATE flags SET archived_at = CASE WHEN $2 THEN now() END WHERE id = $1`, ref.flagID, c.archive); err != nil {
		return Flag{}, nil, err
	}
	f, err := readFlag(ctx, tx, ref.flagID)
	if err != nil {
		return Flag{}, nil, err
	}
	if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: c.action, TargetType: "flag", TargetID: ref.flagID, ProjectID: &ref.projectID,
		Before: archivedState{ref.archived}, After: archivedState{c.archive},
	}); err != nil {
		return Flag{}, nil, err
	}
	rows, err := tx.Query(ctx, `SELECT id FROM environments WHERE project_id = $1`, ref.projectID)
	if err != nil {
		return Flag{}, nil, err
	}
	envIDs, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return Flag{}, nil, err
	}
	// Any other request for the flag, value or archive, was made before
	// this change and is out of date (PLAN A4); none may apply after it.
	if err := s.markStale(ctx, tx, by, `cr.flag_id = $3 AND cr.id <> $4`, ref.flagID, applying); err != nil {
		return Flag{}, nil, err
	}
	return f, envIDs, bumpAndNotify(ctx, tx, envIDs)
}

// flagRef identifies a flag found by key.
type flagRef struct {
	projectID, flagID uuid.UUID
	archived          bool
}

// findFlag finds a flag, archived or not, in a project in use. With lock it
// locks the flag, and shares the project lock so no environment can be
// added meanwhile (CreateEnvironment locks the project).
func (s *Service) findFlag(ctx context.Context, tx pgx.Tx, projectKey, flagKey string, lock bool) (flagRef, error) {
	query := `SELECT p.id, f.id, f.archived_at IS NOT NULL
	            FROM flags f JOIN projects p ON p.id = f.project_id
	           WHERE p.tenant_id = $1 AND p.key = $2 AND p.archived_at IS NULL AND f.key = $3`
	if lock {
		query += ` FOR UPDATE OF f FOR SHARE OF p`
	}
	var ref flagRef
	err := tx.QueryRow(ctx, query, s.tenant.ID, projectKey, flagKey).Scan(&ref.projectID, &ref.flagID, &ref.archived)
	if errors.Is(err, pgx.ErrNoRows) {
		return flagRef{}, apperr.NotFound(fmt.Sprintf("flag %q in project %q", flagKey, projectKey))
	}
	return ref, err
}

// readFlag reads one flag with its values.
func readFlag(ctx context.Context, tx pgx.Tx, flagID uuid.UUID) (Flag, error) {
	rows, err := tx.Query(ctx, flagSelect+` WHERE f.id = $1 GROUP BY f.id`, flagID)
	if err != nil {
		return Flag{}, err
	}
	return pgx.CollectExactlyOneRow(rows, scanFlag)
}

// FlagEdit changes a flag's name, description or both; nil leaves a field as
// it is. The key and type never change (PLAN F4).
type FlagEdit struct {
	Name, Description *string
}

// GetFlag returns a flag, archived or not.
func (s *Service) GetFlag(ctx context.Context, projectKey, flagKey string) (Flag, error) {
	var f Flag
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		ref, err := s.findFlag(ctx, tx, projectKey, flagKey, false)
		if err != nil {
			return err
		}
		f, err = readFlag(ctx, tx, ref.flagID)
		return err
	})
	if err != nil {
		return Flag{}, apperr.Wrap("reading flag", err)
	}
	return f, nil
}

// EditFlag changes a flag's name or description. Neither is served to SDKs,
// so no environment's version changes. An edit that changes nothing is not
// audited.
func (s *Service) EditFlag(ctx context.Context, by audit.Actor, projectKey, flagKey string, e FlagEdit) (Flag, error) {
	var err error
	if e.Name, err = editedName(e.Name); err != nil {
		return Flag{}, err
	}
	var f Flag
	err = s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ref, err := s.findFlag(ctx, tx, projectKey, flagKey, true)
		if err != nil {
			return err
		}
		before, err := readFlag(ctx, tx, ref.flagID)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`UPDATE flags SET name = coalesce($2, name), description = coalesce($3, description) WHERE id = $1`,
			ref.flagID, e.Name, e.Description); err != nil {
			return err
		}
		if f, err = readFlag(ctx, tx, ref.flagID); err != nil {
			return err
		}
		if f.Name == before.Name && f.Description == before.Description {
			return nil
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "flag.updated", TargetType: "flag", TargetID: ref.flagID, ProjectID: &ref.projectID,
			Before: map[string]any{"name": before.Name, "description": before.Description},
			After:  map[string]any{"name": f.Name, "description": f.Description},
		})
	})
	if err != nil {
		return Flag{}, apperr.Wrap("editing flag", err)
	}
	return f, nil
}

// DeleteFlag permanently deletes an archived flag and its values. An
// archived flag isn't served, so no environment's version changes.
func (s *Service) DeleteFlag(ctx context.Context, by audit.Actor, projectKey, flagKey string) error {
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		ref, err := s.findFlag(ctx, tx, projectKey, flagKey, true)
		if err != nil {
			return err
		}
		if !ref.archived {
			return apperr.Conflict("flag %q must be archived before it can be deleted", flagKey)
		}
		before, err := readFlag(ctx, tx, ref.flagID)
		if err != nil {
			return err
		}
		// Deleting removes the flag's change requests with it; a pending
		// one (a restore) is ended first, so the audit log says how.
		if err := s.markStale(ctx, tx, by, `cr.flag_id = $3`, ref.flagID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM flags WHERE id = $1`, ref.flagID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "flag.deleted", TargetType: "flag", TargetID: ref.flagID, ProjectID: &ref.projectID, Before: before,
		})
	})
	if err != nil {
		return apperr.Wrap("deleting flag", err)
	}
	return nil
}
