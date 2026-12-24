package api

import (
	"net/http"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
)

func (h *Handler) listAudit(w http.ResponseWriter, r *http.Request) {
	paged, err := listQuery(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	from, err := timeParam(r, "from")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	to, err := timeParam(r, "to")
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page, err := h.audit.List(r.Context(), audit.Query{
		Query: paged, Project: q.Get("project"), Environment: q.Get("env"), Flag: q.Get("flag"),
		Actor: q.Get("actor"), Action: q.Get("action"), From: from, To: to,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

// timeParam reads an optional RFC 3339 time from the query.
func timeParam(r *http.Request, name string) (*time.Time, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return nil, nil
	}
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return nil, apperr.BadRequest("%s must be an RFC 3339 time, such as 2026-12-24T09:00:00Z", name)
	}
	return &t, nil
}
