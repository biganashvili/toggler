// Package api serves the admin REST API under /api/v1 (SPEC §5).
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/biganashvili/toggler/internal/auth"
)

const maxBodyBytes = 1 << 20

// Handler serves /api/v1.
type Handler struct {
	auth         *auth.Service
	logger       *slog.Logger
	limits       limits
	secureCookie bool
	mux          *http.ServeMux
	handler      http.Handler
}

// New returns the /api/v1 handler. secureCookie sets the session cookie's
// Secure flag.
func New(authSvc *auth.Service, logger *slog.Logger, secureCookie bool) *Handler {
	h := &Handler{auth: authSvc, logger: logger, limits: newLimits(), secureCookie: secureCookie, mux: http.NewServeMux()}
	h.mux.HandleFunc("POST /api/v1/setup", h.setup)
	h.mux.HandleFunc("POST /api/v1/auth/login", h.login)
	h.mux.HandleFunc("POST /api/v1/auth/logout", h.logout)
	h.mux.Handle("GET /api/v1/me", h.requireUser(h.me))
	h.handler = h.limitPerIP(problemForUnrouted(h.mux))
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

func (h *Handler) setup(w http.ResponseWriter, r *http.Request) {
	var in struct{ Email, Password string }
	if !h.decode(w, r, &in) {
		return
	}
	// Setup hashes a password, so it shares login's per-IP limit.
	if !allow(w, h.limits.authPerIP, clientIP(r)) {
		return
	}
	u, err := h.auth.Setup(r.Context(), in.Email, in.Password)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, u)
}

// problemForUnrouted answers requests that match no route (404, or 405 with
// an Allow header) with problem+json instead of the mux's plain text.
func problemForUnrouted(mux *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, pattern := mux.Handler(r); pattern != "" {
			mux.ServeHTTP(w, r)
			return
		}
		rec := &unroutedRecorder{header: http.Header{}, status: http.StatusNotFound}
		mux.ServeHTTP(rec, r)
		if allowed := rec.header.Get("Allow"); allowed != "" {
			w.Header().Set("Allow", allowed)
		}
		detail := "no such endpoint"
		if rec.status == http.StatusMethodNotAllowed {
			detail = "method not allowed on this endpoint"
		}
		WriteProblem(w, rec.status, detail)
	})
}

// unroutedRecorder captures the mux's 404/405 status and headers, dropping its body.
type unroutedRecorder struct {
	header http.Header
	status int
}

func (u *unroutedRecorder) Header() http.Header         { return u.header }
func (u *unroutedRecorder) Write(b []byte) (int, error) { return len(b), nil }
func (u *unroutedRecorder) WriteHeader(status int)      { u.status = status }

// decode reads a JSON request body into v, writing a problem and returning
// false if it can't.
func (h *Handler) decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != "application/json" {
		WriteProblem(w, http.StatusUnsupportedMediaType, "the request body must be application/json")
		return false
	}
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxBodyBytes))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		WriteProblem(w, http.StatusBadRequest, "the request body is not valid JSON for this endpoint")
		return false
	}
	return true
}

// fail maps a service error to a problem response.
func (h *Handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var invalid *auth.InvalidInputError
	switch {
	case errors.As(err, &invalid):
		WriteProblem(w, http.StatusUnprocessableEntity, invalid.Error())
	case errors.Is(err, auth.ErrAlreadySetUp):
		WriteProblem(w, http.StatusConflict, err.Error())
	case errors.Is(err, auth.ErrBadCredentials), errors.Is(err, auth.ErrNoSession):
		WriteProblem(w, http.StatusUnauthorized, err.Error())
	default:
		h.logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		WriteProblem(w, http.StatusInternalServerError, "")
	}
}
