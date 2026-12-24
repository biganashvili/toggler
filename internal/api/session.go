package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
)

// SessionCookie is the name of the browser session cookie.
const SessionCookie = "toggler_session"

type userKey struct{}

// tokenKey holds the API token a request authenticated with, if any.
type tokenKey struct{}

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
	h.setSession(w, sess)
	writeJSON(w, http.StatusOK, u)
}

// setSession gives the browser the session's cookie.
func (h *Handler) setSession(w http.ResponseWriter, sess auth.Session) {
	c := h.sessionCookie(sess.Token)
	c.Expires = sess.ExpiresAt
	c.MaxAge = max(1, int(time.Until(sess.ExpiresAt).Seconds()))
	http.SetCookie(w, c)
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

// requireUser answers 401 unless the request carries a valid session, or
// an API token in "Authorization: Bearer", which acts as its owner (PLAN A6).
// A request with an Authorization header is judged by it alone.
func (h *Handler) requireUser(next http.HandlerFunc) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ctx := r.Context()
		var (
			u   auth.User
			err error
		)
		if header, ok := r.Header["Authorization"]; ok {
			plain, found := strings.CutPrefix(strings.Join(header, ","), "Bearer ")
			if !found {
				err = auth.ErrBadToken
			} else {
				var t auth.Token
				if u, t, err = h.auth.AuthenticateToken(ctx, strings.TrimSpace(plain)); err == nil {
					ctx = context.WithValue(ctx, tokenKey{}, t)
				}
			}
		} else {
			u, err = h.auth.Authenticate(ctx, sessionToken(r))
		}
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if !allow(w, h.limits.apiPerUser, u.ID.String()) {
			return
		}
		next(w, r.WithContext(context.WithValue(ctx, userKey{}, u)))
	})
}

// currentUser is the user requireUser put on the request.
func currentUser(r *http.Request) auth.User {
	u, _ := r.Context().Value(userKey{}).(auth.User)
	return u
}

// currentToken is the API token the request authenticated with, if any.
func currentToken(r *http.Request) (auth.Token, bool) {
	t, ok := r.Context().Value(tokenKey{}).(auth.Token)
	return t, ok
}

// actor is who is making this request, for the audit log. Through a token,
// the token is the actor; it acts as its owner, whose email is shown so the
// log's actor filter finds both (PLAN A6).
func actor(r *http.Request) audit.Actor {
	u := currentUser(r)
	if t, ok := currentToken(r); ok {
		return audit.Actor{Type: audit.ActorAPIToken, ID: t.ID, UserID: u.ID, Display: u.Email}
	}
	return audit.Actor{Type: audit.ActorUser, ID: u.ID, UserID: u.ID, Display: u.Email}
}
