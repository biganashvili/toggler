// Package sdk serves the endpoints providers call: /sdk/v1 and OFREP
// (SPEC §4). Every answer comes from the in-memory snapshot store, never from
// Postgres.
package sdk

import (
	"net/http"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/metrics"
	"github.com/biganashvili/toggler/internal/snapshot"
)

// ProblemWriter writes an RFC 9457 problem response.
type ProblemWriter func(w http.ResponseWriter, status int, detail string)

// Handler serves /sdk/v1 and /ofrep/v1.
type Handler struct {
	store     *snapshot.Store
	problem   ProblemWriter
	mux       *http.ServeMux
	heartbeat time.Duration   // between ": ping" comments on streams
	stop      <-chan struct{} // closed when the server stops, ending streams

	usageRecorder UsageRecorder // nil drops usage reports after checking them
	metrics       *metrics.Metrics
}

// New returns the /sdk/v1 and /ofrep/v1 handler. Streams end when stop is
// closed. Usage reports go to usage. Requests and open streams are counted
// in m, which may be nil.
func New(store *snapshot.Store, problem ProblemWriter, heartbeat time.Duration, stop <-chan struct{}, usage UsageRecorder, m *metrics.Metrics) *Handler {
	h := &Handler{store: store, problem: problem, mux: http.NewServeMux(), heartbeat: heartbeat, stop: stop, usageRecorder: usage, metrics: m}
	h.mux.HandleFunc("GET /sdk/v1/flags", h.flags)
	h.mux.HandleFunc("GET /sdk/v1/stream", h.stream)
	h.mux.HandleFunc("POST /sdk/v1/usage", h.usage)
	h.mux.HandleFunc("POST /ofrep/v1/evaluate/flags/{key}", h.ofrepFlag)
	h.mux.HandleFunc("POST /ofrep/v1/evaluate/flags", h.ofrepFlags)
	return h
}

// ServeHTTP serves the request and counts it by route, such as
// /ofrep/v1/evaluate/flags/{key}: the raw path would make a label value for
// every flag key. A stream is counted when it ends.
func (h *Handler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}
	h.mux.ServeHTTP(rec, r)
	endpoint := "unmatched"
	if _, path, ok := strings.Cut(r.Pattern, " "); ok { // ServeMux set it on r
		endpoint = path
	}
	h.metrics.SDKRequest(endpoint, rec.status)
}

type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

func (r *statusRecorder) WriteHeader(code int) {
	if !r.wroteHeader {
		r.status, r.wroteHeader = code, true
	}
	r.ResponseWriter.WriteHeader(code)
}

// Unwrap lets http.ResponseController reach the underlying writer, to
// flush server-sent events.
func (r *statusRecorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }

// flags serves the environment's snapshot, or 304 if the caller has it.
func (h *Handler) flags(w http.ResponseWriter, r *http.Request) {
	_, snap, ok := h.authenticate(r)
	if !ok {
		h.unauthorized(w)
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

func (h *Handler) unauthorized(w http.ResponseWriter) {
	w.Header().Set("WWW-Authenticate", `Bearer realm="sdk"`)
	h.problem(w, http.StatusUnauthorized, "missing, unknown, revoked or expired SDK key")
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
