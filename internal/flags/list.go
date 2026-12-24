package flags

import (
	"context"
	"encoding/json"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/jackc/pgx/v5"
)

// FlagQuery selects one page of a project's flags.
type FlagQuery struct {
	paging.Query
	Archived bool   // only archived flags, instead of only the others
	Search   string // only flags whose key or name contains it, in any case
	// Stale, if set, keeps only stale flags (true) or only the others
	// (false). A flag is stale when it has gone StaleDays days without an
	// evaluation, counting from its creation if it has never had one.
	Stale     *bool
	StaleDays int // the API's default is DefaultStaleDays
}

// DefaultStaleDays is how long without an evaluation makes a flag stale.
const DefaultStaleDays = 30

// ListFlags returns one page of a project's flags, ordered by key.
func (s *Service) ListFlags(ctx context.Context, projectKey string, q FlagQuery) (paging.Page[Flag], error) {
	after, err := q.After()
	if err != nil {
		return paging.Page[Flag]{}, err
	}
	// Usage older than the retention period is gone, so a longer threshold
	// would call flags stale that aren't.
	if q.StaleDays < 1 || q.StaleDays > s.usageDays {
		return paging.Page[Flag]{}, apperr.BadRequest("stale_days must be between 1 and %d (USAGE_RETENTION_DAYS)", s.usageDays)
	}
	staleBefore := time.Now().Add(-time.Duration(q.StaleDays) * 24 * time.Hour)
	rows, err := s.pool.Query(ctx, flagSelect+`
		  JOIN projects p ON p.id = f.project_id
		  WHERE p.tenant_id = $5 AND p.key = $1 AND p.archived_at IS NULL AND (f.archived_at IS NOT NULL) = $2 AND f.key > $3
		    -- strpos, not LIKE, so % and _ in a search match themselves.
		    AND ($6 = '' OR strpos(lower(f.key), lower($6)) > 0 OR strpos(lower(f.name), lower($6)) > 0)
		    AND ($7::bool IS NULL OR (coalesce(`+lastEvaluated+`, f.created_at) < $8) = $7)
		  GROUP BY f.id
		  ORDER BY f.key
		  LIMIT $4`,
		projectKey, q.Archived, after, q.Limit+1, s.tenant.ID, q.Search, q.Stale, staleBefore)
	if err != nil {
		return paging.Page[Flag]{}, apperr.Wrap("listing flags", err)
	}
	items, err := pgx.CollectRows(rows, scanFlag)
	if err != nil {
		return paging.Page[Flag]{}, apperr.Wrap("listing flags", err)
	}
	if len(items) == 0 {
		// An empty page is either a project with no such flags or no
		// project at all; only the second is a 404.
		if _, err := s.readProject(ctx, s.pool, projectKey, false); err != nil {
			return paging.Page[Flag]{}, apperr.Wrap("listing flags", err)
		}
	}
	return paging.Of(items, q.Query, func(f Flag) string { return f.Key }), nil
}

// lastEvaluated is the flag f's latest reported evaluation, or NULL.
const lastEvaluated = `(SELECT max(u.last_evaluated_at) FROM flag_usage_daily u WHERE u.flag_id = f.id)`

// flagSelect reads flags with their values and revisions by environment key; callers add
// WHERE, GROUP BY f.id and ordering.
const flagSelect = `
	SELECT f.id, f.key, f.name, f.description, f.type, f.created_at, f.archived_at,
	       coalesce(jsonb_object_agg(e.key, v.value) FILTER (WHERE e.key IS NOT NULL), '{}'),
	       coalesce(jsonb_object_agg(e.key, v.revision) FILTER (WHERE e.key IS NOT NULL), '{}'),
	       ` + lastEvaluated + `
	  FROM flags f
	  LEFT JOIN flag_values v  ON v.flag_id = f.id
	  LEFT JOIN environments e ON e.id = v.environment_id`

func scanFlag(row pgx.CollectableRow) (Flag, error) {
	var f Flag
	var values, revisions []byte
	err := row.Scan(&f.ID, &f.Key, &f.Name, &f.Description, &f.Type, &f.CreatedAt, &f.ArchivedAt, &values, &revisions, &f.LastEvaluatedAt)
	if err != nil {
		return Flag{}, err
	}
	if err := json.Unmarshal(values, &f.Values); err != nil {
		return Flag{}, err
	}
	return f, json.Unmarshal(revisions, &f.Revisions)
}
