// Package api serves the admin REST API under /api/v1 (SPEC §5).
package api

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"

	"github.com/biganashvili/toggler/internal/access"
	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/sdkkeys"
)

const maxBodyBytes = 1 << 20

// Services are the domain services the API exposes.
type Services struct {
	Auth     *auth.Service
	Flags    *flags.Service
	SDKKeys  *sdkkeys.Service
	Audit    *audit.Log
	Licenses *license.Store
}

// Handler serves /api/v1.
type Handler struct {
	auth         *auth.Service
	flags        *flags.Service
	sdkKeys      *sdkkeys.Service
	audit        *audit.Log
	licenses     *license.Store
	logger       *slog.Logger
	limits       limits
	secureCookie bool
	mux          *http.ServeMux
	handler      http.Handler

	ungatedWrites map[string]bool // route patterns that a read-only license lets through
}

// New returns the /api/v1 handler. secureCookie sets the session cookie's
// Secure flag. Each of extend adds a paid feature's routes.
func New(svc Services, logger *slog.Logger, secureCookie bool, extend ...func(*Host)) *Handler {
	h := &Handler{
		auth: svc.Auth, flags: svc.Flags, sdkKeys: svc.SDKKeys, audit: svc.Audit, licenses: svc.Licenses,
		logger: logger, limits: newLimits(), secureCookie: secureCookie, mux: http.NewServeMux(),
		ungatedWrites: map[string]bool{},
	}
	h.mux.HandleFunc("GET /api/v1/setup", h.setupStatus)
	h.mux.HandleFunc("POST /api/v1/setup", h.setup)
	h.mux.HandleFunc("POST /api/v1/auth/login", h.login)
	h.mux.HandleFunc("POST /api/v1/auth/logout", h.logout)
	h.mux.HandleFunc("POST /api/v1/auth/set-password", h.setPassword)
	h.mux.Handle("GET /api/v1/me", h.requireUser(h.me))
	h.mux.Handle("POST /api/v1/me/password", h.requireUser(h.changePassword))
	h.mux.Handle("GET /api/v1/tokens", h.requireUser(h.listTokens))
	h.mux.Handle("POST /api/v1/tokens", h.requireUser(h.createToken))
	h.mux.Handle("DELETE /api/v1/tokens/{id}", h.requireUser(h.revokeToken))
	h.mux.Handle("GET /api/v1/users", h.requireAdmin(h.listUsers))
	h.mux.Handle("POST /api/v1/users", h.requireAdmin(h.createUser))
	h.mux.Handle("PATCH /api/v1/users/{id}", h.requireAdmin(h.editUser))
	h.mux.Handle("POST /api/v1/users/{id}/reset-password", h.requireAdmin(h.resetPassword))
	h.mux.Handle("GET /api/v1/projects", h.requireUser(h.listProjects))
	h.mux.Handle("POST /api/v1/projects", h.require(access.Manage, h.createProject))
	h.mux.Handle("GET /api/v1/projects/{project}", h.requireUser(h.getProject))
	h.mux.Handle("PATCH /api/v1/projects/{project}", h.require(access.Manage, h.editProject))
	h.mux.Handle("POST /api/v1/projects/{project}/archive", h.requireAdmin(h.archiveProject))
	h.mux.Handle("GET /api/v1/projects/{project}/environments", h.requireUser(h.listEnvironments))
	h.mux.Handle("POST /api/v1/projects/{project}/environments", h.require(access.Manage, h.createEnvironment))
	h.mux.Handle("PATCH /api/v1/projects/{project}/environments/{env}", h.require(access.Manage, h.editEnvironment))
	h.mux.Handle("GET /api/v1/projects/{project}/flags", h.requireUser(h.listFlags))
	h.mux.Handle("POST /api/v1/projects/{project}/flags", h.require(access.Manage, h.createFlag))
	h.mux.Handle("GET /api/v1/projects/{project}/flags/{flag}", h.requireUser(h.getFlag))
	h.mux.Handle("PATCH /api/v1/projects/{project}/flags/{flag}", h.require(access.Manage, h.editFlag))
	h.mux.Handle("GET /api/v1/projects/{project}/flags/{flag}/usage", h.requireUser(h.flagUsage))
	h.mux.Handle("DELETE /api/v1/projects/{project}/flags/{flag}", h.require(access.Manage, h.deleteFlag))
	h.mux.Handle("POST /api/v1/projects/{project}/flags/{flag}/archive", h.requireEverywhere(h.archiveFlag))
	h.mux.Handle("POST /api/v1/projects/{project}/flags/{flag}/restore", h.requireEverywhere(h.restoreFlag))
	h.mux.Handle("PUT /api/v1/projects/{project}/flags/{flag}/values/{env}", h.require(access.Edit, h.setValue))
	h.mux.Handle("GET /api/v1/audit", h.requireUser(h.listAudit))
	h.mux.Handle("GET /api/v1/change-requests", h.requireUser(h.listChangeRequests))
	h.mux.Handle("GET /api/v1/change-requests/{id}", h.requireUser(h.getChangeRequest))
	h.mux.Handle("POST /api/v1/change-requests/{id}/approve", h.requireUser(h.approveChangeRequest))
	h.mux.Handle("POST /api/v1/change-requests/{id}/reject", h.requireUser(h.rejectChangeRequest))
	h.mux.Handle("POST /api/v1/change-requests/{id}/cancel", h.requireUser(h.cancelChangeRequest))
	h.mux.Handle("GET /api/v1/projects/{project}/environments/{env}/sdk-keys", h.requireAdmin(h.listSDKKeys))
	h.mux.Handle("POST /api/v1/projects/{project}/environments/{env}/sdk-keys", h.requireAdmin(h.createSDKKey))
	h.mux.Handle("POST /api/v1/projects/{project}/environments/{env}/sdk-keys/{id}/rotate", h.requireAdmin(h.rotateSDKKey))
	h.mux.Handle("DELETE /api/v1/projects/{project}/environments/{env}/sdk-keys/{id}", h.requireAdmin(h.revokeSDKKey))
	h.mux.Handle("GET /api/v1/license", h.requireUser(h.getLicense))
	h.mux.Handle("PUT /api/v1/license", h.requireAdmin(h.putLicense))
	for _, add := range extend {
		add(&Host{h})
	}
	h.handler = h.limitPerIP(h.requireLicense(problemForUnrouted(h.mux)))
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.handler.ServeHTTP(w, r) }

// setupStatus tells the UI whether to show the setup wizard.
func (h *Handler) setupStatus(w http.ResponseWriter, r *http.Request) {
	needed, err := h.auth.NeedsSetup(r.Context())
	h.respond(w, r, http.StatusOK, map[string]bool{"needed": needed}, err)
}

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
	h.respond(w, r, http.StatusCreated, u, err)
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
	var invalid *apperr.InvalidError
	var conflict *apperr.ConflictError
	var bad *apperr.BadRequestError
	switch {
	case errors.As(err, &bad):
		WriteProblem(w, http.StatusBadRequest, bad.Error())
	case errors.As(err, &invalid):
		WriteProblem(w, http.StatusUnprocessableEntity, invalid.Error())
	case errors.As(err, &conflict):
		writeProblemWith(w, http.StatusConflict, conflict.Error(), conflict.Extensions)
	case errors.Is(err, apperr.ErrForbidden):
		WriteProblem(w, http.StatusForbidden, err.Error())
	case errors.Is(err, apperr.ErrNotFound):
		WriteProblem(w, http.StatusNotFound, err.Error())
	case errors.Is(err, auth.ErrBadCredentials), errors.Is(err, auth.ErrNoSession), errors.Is(err, auth.ErrBadToken):
		WriteProblem(w, http.StatusUnauthorized, err.Error())
	default:
		h.logger.Error("request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		WriteProblem(w, http.StatusInternalServerError, "")
	}
}
