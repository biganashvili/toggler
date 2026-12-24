package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/auth"
)

func (h *Handler) listUsers(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	paged := q.page()
	if q.err != nil {
		h.fail(w, r, q.err)
		return
	}
	page, err := h.auth.ListUsers(r.Context(), paged)
	h.respond(w, r, http.StatusOK, page, err)
}

func (h *Handler) createUser(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Role string }
	if !h.decode(w, r, &in) {
		return
	}
	u, err := h.auth.CreateUser(r.Context(), actor(r), in.Email, in.Role)
	h.respondSecret(w, r, http.StatusCreated, u, err) // a one-time link is in the body
}

func (h *Handler) editUser(w http.ResponseWriter, r *http.Request) {
	id, ok := h.pathID(w, r, "user")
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
	h.respond(w, r, http.StatusOK, u, err)
}

func (h *Handler) resetPassword(w http.ResponseWriter, r *http.Request) {
	id, ok := h.pathID(w, r, "user")
	if !ok {
		return
	}
	link, err := h.auth.ResetPassword(r.Context(), actor(r), id)
	h.respondSecret(w, r, http.StatusOK, map[string]any{"password_link": link}, err) // a one-time link is in the body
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
	h.done(w, r, h.auth.SetPassword(r.Context(), in.Token, in.Password))
}
