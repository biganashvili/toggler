package api

import (
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/paging"
)

// query reads optional query parameters. A malformed one gives its default
// and is kept in err, the first only, so a handler reads them all and then
// checks err once.
type query struct {
	values url.Values
	err    error
}

func readQuery(r *http.Request) *query { return &query{values: r.URL.Query()} }

func (q *query) fail(err error) {
	if q.err == nil {
		q.err = err
	}
}

// str is the parameter's value, "" when absent.
func (q *query) str(name string) string { return q.values.Get(name) }

func (q *query) has(name string) bool { return q.values.Has(name) }

// bool reads true or false.
func (q *query) bool(name string, def bool) bool {
	switch q.values.Get(name) {
	case "":
		return def
	case "true":
		return true
	case "false":
		return false
	}
	q.fail(apperr.BadRequest("%s must be true or false", name))
	return def
}

// int reads a whole number.
func (q *query) int(name string, def int) int {
	v := q.values.Get(name)
	if v == "" {
		return def
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		q.fail(apperr.BadRequest("%s must be a whole number", name))
		return def
	}
	return n
}

// time reads an RFC 3339 time, or nil when absent.
func (q *query) time(name string) *time.Time {
	v := q.values.Get(name)
	if v == "" {
		return nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		q.fail(apperr.BadRequest("%s must be an RFC 3339 time, such as 2026-12-24T09:00:00Z", name))
		return nil
	}
	return &t
}

// page reads the limit and cursor of a paged list.
func (q *query) page() paging.Query {
	return paging.Query{Limit: q.int("limit", paging.DefaultLimit), Cursor: q.values.Get("cursor")}
}
