package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/google/uuid"
)

// respond writes v as JSON with status, or the problem for err.
func (h *Handler) respond(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, status, v)
}

// respondSecret is respond for a body holding a secret shown once, such as
// a plain key or a one-time link: it must not be cached.
func (h *Handler) respondSecret(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	if err == nil {
		w.Header().Set("Cache-Control", "no-store")
	}
	h.respond(w, r, status, v, err)
}

// done answers 204 No Content, or the problem for err.
func (h *Handler) done(w http.ResponseWriter, r *http.Request, err error) {
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// respondChange answers 200 with what a change did at once, or 202 with the
// change request it became (SPEC §5).
func respondChange[T any](h *Handler, w http.ResponseWriter, r *http.Request, c flags.Change[T], err error) {
	switch {
	case err != nil:
		h.fail(w, r, err)
	case c.Requested != nil:
		writeJSON(w, http.StatusAccepted, c.Requested)
	default:
		writeJSON(w, http.StatusOK, c.Applied)
	}
}

// pathID reads the {id} path value. One that isn't a UUID names no such
// thing, so it gets the same 404 as an unknown one; what names the thing,
// such as "user". It reports false after writing the problem.
func (h *Handler) pathID(w http.ResponseWriter, r *http.Request, what string) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, apperr.NotFound(what))
		return uuid.Nil, false
	}
	return id, true
}
