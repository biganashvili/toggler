package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/google/uuid"
)

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	q, err := listQuery(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page, err := h.auth.ListUsers(r.Context(), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Role string }
	if !h.decode(w, r, &in) {
		return
	}
	u, err := h.auth.CreateUser(r.Context(), actor(r), in.Email, in.Role)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the one-time link is in the body
	writeJSON(w, http.StatusCreated, u)
}

func (h *Handler) editUser(w http.ResponseWriter, r *http.Request) {
	id, ok := h.userID(w, r)
	if !ok {
		return
	}
	var in struct {
		Role     *string `json:"role"`
		Disabled *bool   `json:"disabled"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	u, err := h.auth.EditUser(r.Context(), actor(r), id, auth.UserEdit{Role: in.Role, Disabled: in.Disabled})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := h.userID(w, r)
	if !ok {
		return
	}
	link, err := h.auth.ResetPassword(r.Context(), actor(r), id)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the one-time link is in the body
	writeJSON(w, http.StatusOK, map[string]any{"password_link": link})
}

func (h *Handler) setPassword(w http.ResponseWriter, r *http.Request) {
	var in struct{ Token, Password string }
	if !h.decode(w, r, &in) {
		return
	}
	// Setting a password hashes it, so it shares login's per-IP limit.
	if !allow(w, h.limits.authPerIP, clientIP(r)) {
		return
	}
	if err := h.auth.SetPassword(r.Context(), in.Token, in.Password); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

// userID reads the {id} path value; an id that isn't a UUID names no user.
func (h *Handler) userID(w http.ResponseWriter, r *http.Request) (uuid.UUID, bool) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, apperr.NotFound("user"))
		return uuid.Nil, false
	}
	return id, true
}
