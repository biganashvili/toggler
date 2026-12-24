package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/audit"
)

func (h *Handler) listAudit(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	aq := audit.Query{
		Query: q.page(), Project: q.str("project"), Environment: q.str("env"), Flag: q.str("flag"),
		Actor: q.str("actor"), Action: q.str("action"), From: q.time("from"), To: q.time("to"),
	}
	if q.err != nil {
		h.fail(w, r, q.err)
		return
	}
	page, err := h.audit.List(r.Context(), aq)
	h.respond(w, r, http.StatusOK, page, err)
}
