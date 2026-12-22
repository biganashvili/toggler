// Package sdk serves the endpoints providers call (SPEC §4). Every answer
// comes from the in-memory snapshot store, never from Postgres.
package sdk

import (
	"net/http"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/sdkkeys"
	"github.com/biganashvili/toggler/internal/snapshot"
)

// ProblemWriter writes an RFC 9457 problem response.
type ProblemWriter func(w http.ResponseWriter, status int, detail string)

// Handler serves /sdk/v1.
type Handler struct {
	store   *snapshot.Store
	problem ProblemWriter
	mux     *http.ServeMux
}

// New returns the /sdk/v1 handler.
func New(store *snapshot.Store, problem ProblemWriter) *Handler {
	h := &Handler{store: store, problem: problem, mux: http.NewServeMux()}
	h.mux.HandleFunc("GET /sdk/v1/flags", h.flags)
	return h
}

func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) { h.mux.ServeHTTP(w, r) }

// flags serves the environment's snapshot, or 304 if the caller has it.
func (h *Handler) flags(w http.ResponseWriter, r *http.Request) {
	snap, ok := h.authenticate(r)
	if !ok {
		w.Header().Set("WWW-Authenticate", `Bearer realm="sdk"`)
		h.problem(w, http.StatusUnauthorized, "missing, unknown, revoked or expired SDK key")
		return
	}
	w.Header().Set("ETag", snap.ETag)
	w.Header().Set("Cache-Control", "no-cache")
	if etagMatches(r.Header.Get("If-None-Match"), snap.ETag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(snap.Body)
}

func (h *Handler) authenticate(r *http.Request) (*snapshot.Snapshot, bool) {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") || key == "" {
		return nil, false
	}
	return h.store.Lookup(sdkkeys.Hash(strings.TrimSpace(key)), time.Now())
}

// etagMatches reports whether an If-None-Match header names etag.
func etagMatches(header, etag string) bool {
	for _, candidate := range strings.Split(header, ",") {
		c := strings.TrimSpace(candidate)
		if c == "*" || strings.TrimPrefix(c, "W/") == etag {
			return true
		}
	}
	return false
}
