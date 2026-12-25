package api

import (
	"context"
	"io"
	"net/http"

	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/google/uuid"
)

func (h *Handler) listChangeRequests(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	paged := q.page()
	if q.err != nil {
		h.fail(w, r, q.err)
		return
	}
	page, err := h.flags.ListChangeRequests(r.Context(), flags.ChangeRequestQuery{
		Query: paged, Status: q.str("status"), Project: q.str("project"), Environment: q.str("env"),
	})
	h.respond(w, r, http.StatusOK, page, err)
}

func (h *Handler) getChangeRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := h.pathID(w, r, "change request")
	if !ok {
		return
	}
	cr, err := h.flags.GetChangeRequest(r.Context(), id)
	h.respond(w, r, http.StatusOK, cr, err)
}

func (h *Handler) approveChangeRequest(w http.ResponseWriter, r *http.Request) {
	h.reviewChangeRequest(w, r, h.flags.Approve)
}

func (h *Handler) rejectChangeRequest(w http.ResponseWriter, r *http.Request) {
	h.reviewChangeRequest(w, r, h.flags.Reject)
}

func (h *Handler) cancelChangeRequest(w http.ResponseWriter, r *http.Request) {
	id, ok := h.pathID(w, r, "change request")
	if !ok {
		return
	}
	cr, err := h.flags.Cancel(r.Context(), actor(r), id)
	h.respond(w, r, http.StatusOK, cr, err)
}

// reviewChangeRequest approves or rejects, with an optional {comment} body.
func (h *Handler) reviewChangeRequest(w http.ResponseWriter, r *http.Request,
	decide func(context.Context, audit.Actor, uuid.UUID, string) (flags.ChangeRequest, error)) {
	id, ok := h.pathID(w, r, "change request")
	if !ok {
		return
	}
	if currentUser(r).CustomRole != nil {
		// What a request is for never changes, so reading it first is safe.
		cr, err := h.flags.GetChangeRequest(r.Context(), id)
		if err == nil {
			err = h.mayReview(r, cr)
		}
		if err != nil {
			h.fail(w, r, err)
			return
		}
	}
	comment, ok := h.optionalComment(w, r)
	if !ok {
		return
	}
	cr, err := decide(r.Context(), actor(r), id, comment)
	h.respond(w, r, http.StatusOK, cr, err)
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
