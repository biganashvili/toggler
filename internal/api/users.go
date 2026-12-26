package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/apperr"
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

// changePassword is for a login session only: it replaces that session, and
// a leaked API token must not become a way to guess its owner's password.
func (h *Handler) changePassword(w http.ResponseWriter, r *http.Request) {
	if _, ok := currentToken(r); ok {
		h.fail(w, r, apperr.Forbidden("an API token can't change a password; sign in to change it"))
		return
	}
	var in struct {
		Current string `json:"current_password"`
		New     string `json:"new_password"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	// A stolen session must not allow fast guessing. The limit isn't shared
	// with login's, which anyone who knows the email can use up.
	if !allow(w, h.limits.authPerIP, clientIP(r)) || !allow(w, h.limits.passwordPerUser, currentUser(r).ID.String()) {
		return
	}
	sess, err := h.auth.ChangePassword(r.Context(), actor(r), in.Current, in.New)
	if err == nil {
		h.setSession(w, sess)
	}
	h.done(w, r, err)
}
