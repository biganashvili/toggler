// Package paging pages lists by cursor (SPEC §5): each page holds items
// ordered by a unique key, and the cursor is the last key, encoded.
package paging

import (
	"encoding/base64"

	"github.com/google/uuid"

	"github.com/biganashvili/toggler/internal/apperr"
)

// Limits on a page's size.
const (
	DefaultLimit = 100
	MaxLimit     = 500
)

// Page is one page of a list.
type Page[T any] struct {
	Items      []T     `json:"items"`
	NextCursor *string `json:"next_cursor"` // nil on the last page
}

// Query selects one page of a list ordered by key.
type Query struct {
	Limit  int    // 1 to MaxLimit
	Cursor string // a Page.NextCursor, or empty for the first page
}

// After checks the query and returns the key the page starts after. Callers
// fetch up to Limit+1 items with a key greater than it, for Of.
func (q Query) After() (string, error) {
	if q.Limit < 1 || q.Limit > MaxLimit {
		return "", apperr.BadRequest("limit must be between 1 and %d", MaxLimit)
	}
	key, err := base64.RawURLEncoding.DecodeString(q.Cursor)
	if err != nil {
		return "", apperr.BadRequest("cursor is not one this server gave out")
	}
	return string(key), nil
}

// BeforeID is After for lists ordered by UUIDv7 id, newest first: callers
// fetch items with an id less than it, or from the newest when it is nil.
func (q Query) BeforeID() (*uuid.UUID, error) {
	after, err := q.After()
	if err != nil || after == "" {
		return nil, err
	}
	id, err := uuid.Parse(after)
	if err != nil {
		return nil, apperr.BadRequest("cursor is not one this server gave out")
	}
	return &id, nil
}

// Of turns up to q.Limit+1 items, ordered by key, into a page.
func Of[T any](items []T, q Query, key func(T) string) Page[T] {
	page := Page[T]{Items: items}
	if page.Items == nil {
		page.Items = []T{}
	}
	if len(items) > q.Limit {
		page.Items = items[:q.Limit]
		next := base64.RawURLEncoding.EncodeToString([]byte(key(page.Items[q.Limit-1])))
		page.NextCursor = &next
	}
	return page
}
