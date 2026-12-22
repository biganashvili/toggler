package api

import (
	"context"
	"net/http"
	"time"

	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
)

// SessionCookie is the name of the browser session cookie.
const SessionCookie = "toggler_session"

type userKey struct{}

func (h *Handler) login(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Password string }
	if !h.decode(w, r, &in) {
		return
	}
	// Both limits are checked before the costly password hash.
	if !allow(w, h.limits.authPerIP, clientIP(r)) || !allow(w, h.limits.loginPerEmail, auth.CanonicalEmail(in.Email)) {
		return
	}
	u, sess, err := h.auth.Login(r.Context(), in.Email, in.Password)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	c := h.sessionCookie(sess.Token)
	c.Expires = sess.ExpiresAt
	c.MaxAge = max(1, int(time.Until(sess.ExpiresAt).Seconds()))
	http.SetCookie(w, c)
	writeJSON(w, http.StatusOK, u)
}

func (h *Handler) logout(w http.ResponseWriter, r *http.Request) {
	if err := h.auth.Logout(r.Context(), sessionToken(r)); err != nil {
		h.fail(w, r, err)
		return
	}
	c := h.sessionCookie("")
	c.MaxAge = -1
	http.SetCookie(w, c)
	w.WriteHeader(http.StatusNoContent)
}

// sessionCookie is the session cookie with its hardening attributes (PLAN S5).
func (h *Handler) sessionCookie(value string) *http.Cookie {
	return &http.Cookie{
		Name:     SessionCookie,
		Value:    value,
		Path:     "/",
		HttpOnly: true,
		Secure:   h.secureCookie,
		SameSite: http.SameSiteLaxMode,
	}
}

// sessionToken is the session cookie's value, or "".
func sessionToken(r *http.Request) string {
	if c, err := r.Cookie(SessionCookie); err == nil {
		return c.Value
	}
	return ""
}

func (h *Handler) me(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, currentUser(r))
}

// requireAdmin is requireUser, then 403 for anyone but admins.
func (h *Handler) requireAdmin(next http.HandlerFunc) http.Handler {
	return h.requireUser(func(w http.ResponseWriter, r *http.Request) {
		if currentUser(r).Role != auth.RoleAdmin {
			WriteProblem(w, http.StatusForbidden, "only admins can do this")
			return
		}
		next(w, r)
	})
}

// requireUser answers 401 unless the request carries a valid session.
func (h *Handler) requireUser(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		u, err := h.auth.Authenticate(r.Context(), sessionToken(r))
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if !allow(w, h.limits.apiPerUser, u.ID.String()) {
			return
		}
		next(w, r.WithContext(context.WithValue(r.Context(), userKey{}, u)))
	})
}

// currentUser is the user requireUser put on the request.
func currentUser(r *http.Request) auth.User {
	u, _ := r.Context().Value(userKey{}).(auth.User)
	return u
}

// actor is who is making this request, for the audit log.
func actor(r *http.Request) audit.Actor {
	u := currentUser(r)
	return audit.Actor{Type: audit.ActorUser, ID: u.ID, UserID: u.ID, Display: u.Email}
}
