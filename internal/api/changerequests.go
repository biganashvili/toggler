package api

import (
	"context"
	"io"
	"net/http"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/google/uuid"
)

func (h *Handler) listChangeRequests(w http.ResponseWriter, r *http.Request) {
	paged, err := listQuery(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	q := r.URL.Query()
	page, err := h.flags.ListChangeRequests(r.Context(), flags.ChangeRequestQuery{
		Query: paged, Status: q.Get("status"), Project: q.Get("project"), Environment: q.Get("env"),
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) getChangeRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := h.changeRequestID(w, r)
	if !ok {
		return
	}
	cr, err := h.flags.GetChangeRequest(r.Context(), id)
	h.respondChangeRequest(w, r, cr, err)
}

func (h *Handler) approveChangeRequest(w http.ResponseWriter, r *http.Request) {
	h.reviewChangeRequest(w, r, h.flags.Approve)
}

func (h *Handler) rejectChangeRequest(w http.ResponseWriter, r *http.Request) {
	h.reviewChangeRequest(w, r, h.flags.Reject)
}

func (h *Handler) cancelChangeRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := h.changeRequestID(w, r)
	if !ok {
		return
	}
	cr, err := h.flags.Cancel(r.Context(), actor(r), id)
	h.respondChangeRequest(w, r, cr, err)
}

// reviewChangeRequest approves or rejects, with an optional {comment} body.
func (h *Handler) reviewChangeRequest(w http.ResponseWriter, r *http.Request,
	decide func(context.Context, audit.Actor, uuid.UUID, string) (flags.ChangeRequest, error)) {
	id, ok := h.changeRequestID(w, r)
	if !ok {
		return
	}
	comment, ok := h.optionalComment(w, r)
	if !ok {
		return
	}
	cr, err := decide(r.Context(), actor(r), id, comment)
	h.respondChangeRequest(w, r, cr, err)
}

// optionalComment reads an optional {comment} body; an empty body is no
// comment. It reports false after writing a problem.
func (h *Handler) optionalComment(w http.ResponseWriter, r *http.Request) (string, bool) {
	var in struct {
		Comment string `json:"comment"`
	}
	if r.ContentLength == 0 || r.Body == http.NoBody {
		_, _ = io.Copy(io.Discard, r.Body)
		return "", true
	}
	if !h.decode(w, r, &in) {
		return "", false
	}
	return in.Comment, true
}

func (h *Handler) respondChangeRequest(w http.ResponseWriter, r *http.Request, cr flags.ChangeRequest, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, cr)
}

// changeRequestID reads the {id} path value; one that isn't a UUID names
// no change request.
func (h *Handler) changeRequestID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, apperr.NotFound("change request"))
		return uuid.Nil, false
	}
	return id, true
}
