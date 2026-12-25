package api

import (
	"context"
	"net/http"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/license"
)

// Host is what the paid features (/ee) get to add their routes with, so
// that this package never depends on them (ADR-0001).
type Host struct{ h *Handler }

// HandlePublic adds a route anyone may call.
func (x *Host) HandlePublic(pattern string, f http.HandlerFunc) { x.handle(pattern, f) }

// HandleAdmin adds a route only admins may call.
func (x *Host) HandleAdmin(pattern string, f http.HandlerFunc) {
	x.handle(pattern, x.h.requireAdmin(f))
}

// HandleUngatedWrite is HandlePublic for a write that must partly go on while
// the license is read-only: logging in, and shutting people out. f must check
// Writable before it does anything more.
func (x *Host) HandleUngatedWrite(pattern string, f http.HandlerFunc) {
	x.handle(pattern, f)
	x.h.ungatedWrites[pattern] = true
}

// handle adds a route given as "METHOD /path". requireLicense gates by path,
// so one outside the paid paths would be free by accident: the server
// refuses to start with it.
func (x *Host) handle(pattern string, next http.Handler) {
	_, path, _ := strings.Cut(pattern, " ")
	if _, paid := paidFeature(path); !paid {
		panic("a paid route outside the licensed paths: " + pattern)
	}
	x.h.mux.Handle(pattern, next)
}

// Decode reads a JSON body into v, or writes a problem and returns false.
func (x *Host) Decode(w http.ResponseWriter, r *http.Request, v any) bool { return x.h.decode(w, r, v) }

// Respond writes v as JSON with status, or the problem for err.
func (x *Host) Respond(w http.ResponseWriter, r *http.Request, status int, v any, err error) {
	x.h.respond(w, r, status, v, err)
}

// Done answers 204, or the problem for err.
func (x *Host) Done(w http.ResponseWriter, r *http.Request, err error) { x.h.done(w, r, err) }

// Actor is who is making the request, for the audit log.
func (x *Host) Actor(r *http.Request) audit.Actor { return actor(r) }

// AuditQuery reads the filters GET /audit takes, so an export selects what
// the log shows.
func (x *Host) AuditQuery(r *http.Request) (audit.Query, error) { return auditQuery(r) }

// StartSession gives the browser the session's cookie.
func (x *Host) StartSession(w http.ResponseWriter, sess auth.Session) { x.h.setSession(w, sess) }

// SecureCookies reports whether cookies get the Secure flag (ADR-0013).
func (x *Host) SecureCookies() bool { return x.h.secureCookie }

// AllowSignIn counts a sign-in attempt against login's per-IP limit,
// writing a 429 problem and returning false if none is left.
func (x *Host) AllowSignIn(w http.ResponseWriter, r *http.Request) bool {
	return allow(w, x.h.limits.authPerIP, clientIP(r))
}

// Writable reports whether the license lets feature change things now. The
// gate already refuses writes by method; this is for a GET that would
// write, for HandleUngatedWrite, and for work in the background.
func (x *Host) Writable(ctx context.Context, feature license.Feature) (bool, error) {
	cur, err := x.h.licenses.Current(ctx)
	if err != nil || cur == nil {
		return false, err
	}
	return license.AccessTo(&cur.License, feature, time.Now()) == license.Available, nil
}
