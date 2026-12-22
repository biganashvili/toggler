package flags

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Paging limits for lists (SPEC §5: lists are paginated by cursor).
const (
	DefaultLimit = 100
	MaxLimit     = 500
)

// FlagQuery selects one page of a project's flags.
type FlagQuery struct {
	Archived bool   // only archived flags, instead of only the others
	Limit    int    // 1 to MaxLimit
	Cursor   string // a FlagPage.NextCursor, or empty for the first page
}

// FlagPage is one page of flags, by key.
type FlagPage struct {
	Items      []Flag  `json:"items"`
	NextCursor *string `json:"next_cursor"` // nil on the last page
}

// ListFlags returns one page of a project's flags, ordered by key.
func (s *Service) ListFlags(ctx context.Context, projectKey string, q FlagQuery) (FlagPage, error) {
	if q.Limit < 1 || q.Limit > MaxLimit {
		return FlagPage{}, apperr.BadRequest("limit must be between 1 and %d", MaxLimit)
	}
	after, err := decodeCursor(q.Cursor)
	if err != nil {
		return FlagPage{}, err
	}
	projectID, err := s.projectID(ctx, projectKey)
	if err != nil {
		return FlagPage{}, err
	}
	rows, err := s.pool.Query(ctx, flagSelect+`
		  WHERE f.project_id = $1 AND (f.archived_at IS NOT NULL) = $2 AND f.key > $3
		  GROUP BY f.id
		  ORDER BY f.key
		  LIMIT $4`,
		projectID, q.Archived, after, q.Limit+1)
	if err != nil {
		return FlagPage{}, wrap("listing flags", err)
	}
	items, err := pgx.CollectRows(rows, scanFlag)
	if err != nil {
		return FlagPage{}, wrap("listing flags", err)
	}
	page := FlagPage{Items: items}
	if len(items) > q.Limit {
		page.Items = items[:q.Limit]
		next := encodeCursor(page.Items[q.Limit-1].Key)
		page.NextCursor = &next
	}
	return page, nil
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

// projectID finds a project of this tenant that is in use, by key.
func (s *Service) projectID(ctx context.Context, key string) (uuid.UUID, error) {
	var id uuid.UUID
	err := s.pool.QueryRow(ctx,
		`SELECT id FROM projects WHERE tenant_id = $1 AND key = $2 AND archived_at IS NULL`,
		s.tenant.ID, key).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, apperr.NotFound(fmt.Sprintf("project %q", key))
	}
	return id, err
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
