package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/audit"
)

func (h *Handler) listAudit(w http.ResponseWriter, r *http.Request) {
	q, err := auditQuery(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page, err := h.audit.List(r.Context(), q)
	h.respond(w, r, http.StatusOK, page, err)
}

// auditQuery reads the audit log's filters, limit and cursor.
func auditQuery(r *http.Request) (audit.Query, error) {
	q := readQuery(r)
	aq := audit.Query{
		Query: q.page(), Project: q.str("project"), Environment: q.str("env"), Flag: q.str("flag"),
		Actor: q.str("actor"), Action: q.str("action"), From: q.time("from"), To: q.time("to"),
	}
	return aq, q.err
}
