package flags

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ProjectDetail is a project with its environments, in order.
type ProjectDetail struct {
	Project
	Environments []Environment `json:"environments"`
}

// ListProjects returns one page of the tenant's projects in use, by key.
func (s *Service) ListProjects(ctx context.Context, q paging.Query) (paging.Page[Project], error) {
	after, err := q.After()
	if err != nil {
		return paging.Page[Project]{}, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT id, key, name, created_at FROM projects
		  WHERE tenant_id = $1 AND archived_at IS NULL AND key > $2
		  ORDER BY key LIMIT $3`,
		s.tenant.ID, after, q.Limit+1)
	if err != nil {
		return paging.Page[Project]{}, apperr.Wrap("listing projects", err)
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[Project])
	if err != nil {
		return paging.Page[Project]{}, apperr.Wrap("listing projects", err)
	}
	return paging.Of(items, q, func(p Project) string { return p.Key }), nil
}

// GetProject returns a project in use with its environments.
func (s *Service) GetProject(ctx context.Context, key string) (ProjectDetail, error) {
	var d ProjectDetail
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{AccessMode: pgx.ReadOnly}, func(tx pgx.Tx) error {
		var err error
		if d.Project, err = s.readProject(ctx, tx, key, false); err != nil {
			return err
		}
		d.Environments, err = environments(ctx, tx, d.ID)
		return err
	})
	if err != nil {
		return ProjectDetail{}, apperr.Wrap("reading project", err)
	}
	return d, nil
}

// ListEnvironments returns all of a project's environments, in order. A
// project has few, so the list is always one page.
func (s *Service) ListEnvironments(ctx context.Context, projectKey string) (paging.Page[Environment], error) {
	d, err := s.GetProject(ctx, projectKey)
	if err != nil {
		return paging.Page[Environment]{}, err
	}
	return paging.Page[Environment]{Items: d.Environments}, nil
}

// ProjectEdit renames a project; a nil Name leaves it as it is.
type ProjectEdit struct {
	Name *string
}

// EditProject renames a project. Its key never changes.
func (s *Service) EditProject(ctx context.Context, by audit.Actor, key string, e ProjectEdit) (Project, error) {
	name, err := editedName(e.Name)
	if err != nil {
		return Project{}, err
	}
	var p Project
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := s.readProject(ctx, tx, key, true)
		if err != nil {
			return err
		}
		p = before
		if name == nil || *name == before.Name {
			return nil
		}
		p.Name = *name
		if _, err := tx.Exec(ctx, `UPDATE projects SET name = $2 WHERE id = $1`, p.ID, p.Name); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "project.updated", TargetType: "project", TargetID: p.ID, ProjectID: &p.ID,
			Before: map[string]any{"name": before.Name}, After: map[string]any{"name": p.Name},
		})
	})
	if err != nil {
		return Project{}, apperr.Wrap("editing project", err)
	}
	return p, nil
}

// querier is a pool or a transaction.
type querier interface {
	Query(ctx context.Context, sql string, args ...any) (pgx.Rows, error)
}

// readProject reads a project of this tenant in use by key: the one place
// that says what "in use" means. With lock it locks the project.
func (s *Service) readProject(ctx context.Context, q querier, key string, lock bool) (Project, error) {
	query := `SELECT id, key, name, created_at FROM projects WHERE tenant_id = $1 AND key = $2 AND archived_at IS NULL`
	if lock {
		query += ` FOR UPDATE`
	}
	rows, err := q.Query(ctx, query, s.tenant.ID, key)
	if err != nil {
		return Project{}, err
	}
	p, err := pgx.CollectExactlyOneRow(rows, pgx.RowToStructByPos[Project])
	if errors.Is(err, pgx.ErrNoRows) {
		return Project{}, apperr.NotFound(fmt.Sprintf("project %q", key))
	}
	return p, err
}

// environments reads a project's environments in order.
func environments(ctx context.Context, tx pgx.Tx, projectID uuid.UUID) ([]Environment, error) {
	rows, err := tx.Query(ctx,
		`SELECT id, key, name, sort_order, version, created_at FROM environments
		  WHERE project_id = $1 ORDER BY sort_order, created_at`, projectID)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, pgx.RowToStructByPos[Environment])
}

// EnvironmentEdit renames an environment, moves it, or both; nil leaves a
// field as it is.
type EnvironmentEdit struct {
	Name     *string
	Position *int // 1-based place among the project's environments
}

// EditEnvironment renames or moves an environment. Moving renumbers every
// environment of the project 1..N. Neither is served to SDKs, so no
// environment's version changes.
func (s *Service) EditEnvironment(ctx context.Context, by audit.Actor, projectKey, envKey string, e EnvironmentEdit) (Environment, error) {
	name, err := editedName(e.Name)
	if err != nil {
		return Environment{}, err
	}
	var edited Environment
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		projectID, err := s.lockProject(ctx, tx, projectKey)
		if err != nil {
			return err
		}
		envs, err := environments(ctx, tx, projectID)
		if err != nil {
			return err
		}
		at := slices.IndexFunc(envs, func(env Environment) bool { return env.Key == envKey })
		if at < 0 {
			return apperr.NotFound(fmt.Sprintf("environment %q in project %q", envKey, projectKey))
		}
		before := envs[at]
		edited = before
		renamed := name != nil && *name != before.Name
		if renamed {
			edited.Name = *name
			if _, err := tx.Exec(ctx, `UPDATE environments SET name = $2 WHERE id = $1`, edited.ID, edited.Name); err != nil {
				return err
			}
		}
		moved := e.Position != nil && *e.Position != at+1
		if e.Position != nil && (*e.Position < 1 || *e.Position > len(envs)) {
			return apperr.Invalid("position", fmt.Sprintf("must be between 1 and %d", len(envs)))
		}
		if moved {
			envs = slices.Insert(slices.Delete(envs, at, at+1), *e.Position-1, before)
			for i, env := range envs {
				if _, err := tx.Exec(ctx, `UPDATE environments SET sort_order = $2 WHERE id = $1`, env.ID, i+1); err != nil {
					return err
				}
			}
			edited.SortOrder = *e.Position
		}
		if !renamed && !moved {
			return nil
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "environment.updated", TargetType: "environment", TargetID: edited.ID,
			ProjectID: &projectID, EnvironmentID: &edited.ID,
			Before: map[string]any{"name": before.Name, "sort_order": before.SortOrder},
			After:  map[string]any{"name": edited.Name, "sort_order": edited.SortOrder},
		})
	})
	if err != nil {
		return Environment{}, apperr.Wrap("editing environment", err)
	}
	return edited, nil
}

// editedName checks and trims a new name; nil means no change.
func editedName(name *string) (*string, error) {
	if name == nil {
		return nil, nil
	}
	trimmed := strings.TrimSpace(*name)
	if trimmed == "" {
		return nil, apperr.Invalid("name", "must not be blank")
	}
	return &trimmed, nil
}

// ArchiveProject stops serving every environment of a project, for good:
// its SDK keys are refused, and its key stays taken. Providers keep serving
// the values they last had.
func (s *Service) ArchiveProject(ctx context.Context, by audit.Actor, key string) error {
	var envIDs []uuid.UUID
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		projectID, err := s.lockProject(ctx, tx, key)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE projects SET archived_at = now() WHERE id = $1`, projectID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "project.archived", TargetType: "project", TargetID: projectID, ProjectID: &projectID,
		}); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `SELECT id FROM environments WHERE project_id = $1`, projectID)
		if err != nil {
			return err
		}
		if envIDs, err = pgx.CollectRows(rows, pgx.RowTo[uuid.UUID]); err != nil {
			return err
		}
		return bumpAndNotify(ctx, tx, envIDs)
	})
	if err != nil {
		return apperr.Wrap("archiving project", err)
	}
	s.changed(ctx, envIDs)
	return nil
}
