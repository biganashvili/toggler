package flags

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/jackc/pgx/v5"
)

// Paging limits for lists (SPEC §5: lists are paginated by cursor).
const (
	DefaultLimit = 100
	MaxLimit     = 500
)

// FlagQuery selects one page of a project's flags.
type FlagQuery struct {
	ListQuery
	Archived bool // only archived flags, instead of only the others
}

// Page is one page of a list.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"` // nil on the last page
}

// ListQuery selects one page of a list ordered by key.
type ListQuery struct {
	Limit  int    // 1 to MaxLimit
	Cursor string // a Page.NextCursor, or empty for the first page
}

// after checks the query and returns the key the page starts after.
func (q ListQuery) after() (string, error) {
	if q.Limit < 1 || q.Limit > MaxLimit {
		return "", apperr.BadRequest("limit must be between 1 and %d", MaxLimit)
	}
	return decodeCursor(q.Cursor)
}

// pageOf turns up to limit+1 rows, ordered by key, into a page.
func pageOf[T any](items []T, limit int, key func(T) string) Page[T] {
	page := Page[T]{Items: items}
	if page.Items == nil {
		page.Items = []T{}
	}
	if len(items) > limit {
		page.Items = items[:limit]
		next := encodeCursor(key(page.Items[limit-1]))
		page.NextCursor = &next
	}
	return page
}

// ListFlags returns one page of a project's flags, ordered by key.
func (s *Service) ListFlags(ctx context.Context, projectKey string, q FlagQuery) (Page[Flag], error) {
	after, err := q.after()
	if err != nil {
		return Page[Flag]{}, err
	}
	rows, err := s.pool.Query(ctx, flagSelect+`
		  JOIN projects p ON p.id = f.project_id
		  WHERE p.tenant_id = $5 AND p.key = $1 AND p.archived_at IS NULL AND (f.archived_at IS NOT NULL) = $2 AND f.key > $3
		  GROUP BY f.id
		  ORDER BY f.key
		  LIMIT $4`,
		projectKey, q.Archived, after, q.Limit+1, s.tenant.ID)
	if err != nil {
		return Page[Flag]{}, wrap("listing flags", err)
	}
	items, err := pgx.CollectRows(rows, scanFlag)
	if err != nil {
		return Page[Flag]{}, wrap("listing flags", err)
	}
	if len(items) == 0 {
		// An empty page is either a project with no such flags or no
		// project at all; only the second is a 404.
		if err := s.projectExists(ctx, projectKey); err != nil {
			return Page[Flag]{}, wrap("listing flags", err)
		}
	}
	return pageOf(items, q.Limit, func(f Flag) string { return f.Key }), nil
}

// flagSelect reads flags with their values by environment key; callers add
// WHERE, GROUP BY f.id and ordering.
const flagSelect = `
	SELECT f.id, f.key, f.name, f.description, f.type, f.created_at, f.archived_at,
	       coalesce(jsonb_object_agg(e.key, v.value) FILTER (WHERE e.key IS NOT NULL), '{}')
	  FROM flags f
	  LEFT JOIN flag_values v  ON v.flag_id = f.id
	  LEFT JOIN environments e ON e.id = v.environment_id`

func scanFlag(row pgx.CollectableRow) (Flag, error) {
	var f Flag
	var values []byte
	err := row.Scan(&f.ID, &f.Key, &f.Name, &f.Description, &f.Type, &f.CreatedAt, &f.ArchivedAt, &values)
	if err != nil {
		return Flag{}, err
	}
	return f, json.Unmarshal(values, &f.Values)
}

// projectExists reports NotFound unless this tenant has the project in use.
func (s *Service) projectExists(ctx context.Context, key string) error {
	var exists bool
	err := s.pool.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1 FROM projects WHERE tenant_id = $1 AND key = $2 AND archived_at IS NULL)`,
		s.tenant.ID, key).Scan(&exists)
	if err == nil && !exists {
		err = apperr.NotFound(fmt.Sprintf("project %q", key))
	}
	return err
}

// Cursors are opaque to clients: the last key of the page, encoded.
func encodeCursor(key string) string { return base64.RawURLEncoding.EncodeToString([]byte(key)) }

func decodeCursor(cursor string) (string, error) {
	key, err := base64.RawURLEncoding.DecodeString(cursor)
	if err != nil {
		return "", apperr.BadRequest("cursor is not one this server gave out")
	}
	return string(key), nil
}
