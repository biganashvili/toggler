// Package fakeserver is the server the provider conformance suite runs
// providers against (PLAN T10; SPEC §7.3). Its SDK port answers like the
// real server, built from the same snapshot encoding; its control port lets
// scenarios change what it serves and how it fails, and shows what providers
// sent.
package fakeserver

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/biganashvili/toggler/internal/sdk"
	"github.com/biganashvili/toggler/internal/snapshot"
	"github.com/google/uuid"
)

// What the fake server serves.
const (
	SDKKey      = "ffs_conformance"
	Environment = "conformance"
)

// EnvironmentID is the served environment's ID, as in its ETags.
var EnvironmentID = uuid.MustParse("01000000-0000-7000-8000-00000000c0f0")

// Mode values.
const (
	Up           = "up"           // SDK port or streams: serving normally
	Down         = "down"         // SDK port: refuses connections
	Unauthorized = "unauthorized" // SDK port: every request gets 401
	Refuse       = "refuse"       // streams: /sdk/v1/stream answers 503
	Hang         = "hang"         // latency: never answer
	NoLatency    = "0s"
)

// Mode is how the SDK port behaves. Zero fields in an update leave the
// current value unchanged.
type Mode struct {
	SDK     string `json:"sdk,omitempty"`     // up, down or unauthorized
	Latency string `json:"latency,omitempty"` // delay before answering, e.g. "2s"; "hang" never answers; "0s" for none
	Stream  string `json:"stream,omitempty"`  // up, or "refuse": /sdk/v1/stream answers 503
}

// Request is one SDK request the fake server received.
type Request struct {
	Method      string    `json:"method"`
	Path        string    `json:"path"`
	IfNoneMatch string    `json:"if_none_match,omitempty"`
	LastEventID string    `json:"last_event_id,omitempty"`
	At          time.Time `json:"at"`
}

// Server is a running fake server.
type Server struct {
	sdkAddr string
	control *http.Server
	ctlURL  string

	modeMu   sync.Mutex // serializes mode changes, which may reopen the port
	mu       sync.Mutex // guards everything below
	snap     *snapshot.Snapshot
	mode     Mode
	changed  chan struct{} // closed and replaced whenever snapshot or mode changes
	requests []Request
	usage    []json.RawMessage
	streams  map[chan struct{}]struct{} // closing one drops that stream
	sdk      *http.Server               // nil while down
}

// heartbeat is the ": ping" interval on streams, as on the real server.
const heartbeat = 25 * time.Second

// Start runs the fake server: the SDK API on sdkAddr and the control API on
// controlAddr. Either may use port 0; the SDK port keeps the port it got
// across down and up.
func Start(sdkAddr, controlAddr string) (*Server, error) {
	s := &Server{changed: make(chan struct{}), streams: map[chan struct{}]struct{}{},
		mode: Mode{SDK: Up, Latency: NoLatency, Stream: Up}}
	s.resetLocked()
	ln, err := listen(sdkAddr)
	if err != nil {
		return nil, err
	}
	s.sdkAddr = ln.Addr().String()
	s.serveSDK(ln)

	cl, err := listen(controlAddr)
	if err != nil {
		s.Close()
		return nil, err
	}
	s.ctlURL = "http://" + cl.Addr().String()
	s.control = &http.Server{Handler: s.controlRoutes(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = s.control.Serve(cl) }()
	return s, nil
}

// SDKURL is the base URL providers use.
func (s *Server) SDKURL() string { return "http://" + s.sdkAddr }

// ControlURL is the base URL of the control API.
func (s *Server) ControlURL() string { return s.ctlURL }

// Close stops both ports.
func (s *Server) Close() {
	s.mu.Lock()
	sdkSrv := s.sdk
	s.sdk = nil
	s.dropStreamsLocked()
	s.mu.Unlock()
	if sdkSrv != nil {
		_ = sdkSrv.Close()
	}
	if s.control != nil {
		_ = s.control.Close()
	}
}

func (s *Server) serveSDK(ln net.Listener) {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /sdk/v1/flags", s.flags)
	mux.HandleFunc("GET /sdk/v1/stream", s.stream)
	mux.HandleFunc("POST /sdk/v1/usage", s.usageReport)
	srv := &http.Server{Handler: s.record(mux), ReadHeaderTimeout: 10 * time.Second}
	s.sdk = srv
	go func() { _ = srv.Serve(ln) }()
}

// resetLocked empties the snapshot and the records. The version keeps
// increasing, so a provider never sees it go backwards. Holds s.mu.
func (s *Server) resetLocked() {
	version := int64(1)
	if s.snap != nil {
		version = s.snap.Version + 1
	}
	s.snap = mustSnapshot(version, nil)
	s.requests = nil
	s.usage = nil
}

func mustSnapshot(version int64, flags map[string]snapshot.Flag) *snapshot.Snapshot {
	snap, err := snapshot.New(EnvironmentID, Environment, version, flags)
	if err != nil {
		panic(err) // flags are raw JSON already checked by the decoder
	}
	return snap
}

// notifyLocked wakes everything waiting for a change. Holds s.mu.
func (s *Server) notifyLocked() {
	close(s.changed)
	s.changed = make(chan struct{})
}

func (s *Server) dropStreamsLocked() int {
	n := len(s.streams)
	for ch := range s.streams {
		close(ch)
		delete(s.streams, ch)
	}
	return n
}

// record logs every SDK request as it arrives.
func (s *Server) record(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.requests = append(s.requests, Request{
			Method: r.Method, Path: r.URL.Path, At: time.Now(),
			IfNoneMatch: r.Header.Get("If-None-Match"), LastEventID: r.Header.Get("Last-Event-ID"),
		})
		s.mu.Unlock()
		next.ServeHTTP(w, r)
	})
}

// gate applies the current mode before an SDK answer. It reports false if
// the request was answered (401) or abandoned.
func (s *Server) gate(w http.ResponseWriter, r *http.Request) bool {
	for {
		s.mu.Lock()
		mode, changed := s.mode, s.changed
		s.mu.Unlock()
		if mode.Latency == Hang {
			select {
			case <-changed: // the mode may have changed; look again
				continue
			case <-r.Context().Done():
				return false
			}
		}
		if d, err := time.ParseDuration(mode.Latency); err == nil && d > 0 {
			select {
			case <-time.After(d):
			case <-r.Context().Done():
				return false
			}
		}
		if mode.SDK == Unauthorized || !authorized(r) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="sdk"`)
			problem(w, http.StatusUnauthorized, "missing, unknown, revoked or expired SDK key")
			return false
		}
		return true
	}
}

func authorized(r *http.Request) bool {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	return ok && strings.EqualFold(scheme, "Bearer") && strings.TrimSpace(key) == SDKKey
}

func (s *Server) current() *snapshot.Snapshot {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snap
}

func (s *Server) flags(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	snap := s.current()
	w.Header().Set("ETag", snap.ETag)
	w.Header().Set("Cache-Control", "no-cache")
	for _, c := range strings.Split(r.Header.Get("If-None-Match"), ",") {
		if c = strings.TrimSpace(c); c == "*" || strings.TrimPrefix(c, "W/") == snap.ETag {
			w.WriteHeader(http.StatusNotModified)
			return
		}
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(snap.Body)
}

func (s *Server) stream(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	s.mu.Lock()
	if s.mode.Stream == Refuse {
		s.mu.Unlock()
		problem(w, http.StatusServiceUnavailable, "streaming refused by the conformance scenario")
		return
	}
	drop := make(chan struct{})
	s.streams[drop] = struct{}{}
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.streams, drop)
		s.mu.Unlock()
	}()

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	sent := int64(-1)
	if id, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("Last-Event-ID")), 10, 64); err == nil && id == s.current().Version {
		sent = id
	}
	ping := time.NewTicker(heartbeat)
	defer ping.Stop()
	for {
		s.mu.Lock()
		snap, changed := s.snap, s.changed
		s.mu.Unlock()
		if snap.Version > sent {
			if sdk.WriteSnapshotEvent(w, snap) != nil {
				return
			}
			sent = snap.Version
		}
		if rc.Flush() != nil {
			return
		}
		select {
		case <-r.Context().Done():
			return
		case <-drop:
			return
		case <-changed:
		case <-ping.C:
			if sdk.WritePing(w) != nil {
				return
			}
		}
	}
}

// UsageReport is the body of POST /sdk/v1/usage (SPEC §4.3).
type UsageReport struct {
	WindowStart time.Time        `json:"window_start"`
	WindowEnd   time.Time        `json:"window_end"`
	Flags       map[string]int64 `json:"flags"`
}

func (s *Server) usageReport(w http.ResponseWriter, r *http.Request) {
	if !s.gate(w, r) {
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if err != nil {
		problem(w, http.StatusRequestEntityTooLarge, "the body can be at most 1 MB")
		return
	}
	var report UsageReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&report); err != nil {
		problem(w, http.StatusBadRequest, "not a usage report (SPEC §4.3): "+err.Error())
		return
	}
	if report.Flags == nil || report.WindowStart.IsZero() || report.WindowEnd.IsZero() || report.WindowEnd.Before(report.WindowStart) {
		problem(w, http.StatusBadRequest, "a usage report needs window_start ≤ window_end and flags (SPEC §4.3)")
		return
	}
	s.mu.Lock()
	s.usage = append(s.usage, raw)
	s.mu.Unlock()
	w.WriteHeader(http.StatusAccepted)
}

func problem(w http.ResponseWriter, status int, detail string) {
	w.Header().Set("Content-Type", "application/problem+json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]any{
		"type": "about:blank", "title": http.StatusText(status), "status": status, "detail": detail,
	})
}

// controlRoutes is the API scenarios use.
func (s *Server) controlRoutes() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("PUT /control/snapshot", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Flags map[string]snapshot.Flag `json:"flags"`
		}
		if !decode(w, r, &in) {
			return
		}
		for key, f := range in.Flags {
			if f.Type == "" || len(f.Value) == 0 {
				http.Error(w, fmt.Sprintf("flag %q needs a type and a value", key), http.StatusBadRequest)
				return
			}
		}
		s.mu.Lock()
		s.snap = mustSnapshot(s.snap.Version+1, in.Flags)
		version := s.snap.Version
		s.notifyLocked()
		s.mu.Unlock()
		reply(w, map[string]any{"version": version})
	})
	mux.HandleFunc("PUT /control/mode", func(w http.ResponseWriter, r *http.Request) {
		var in Mode
		if !decode(w, r, &in) {
			return
		}
		if err := s.setMode(in); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, s.mode)
	})
	mux.HandleFunc("POST /control/drop-streams", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		n := s.dropStreamsLocked()
		s.mu.Unlock()
		reply(w, map[string]any{"dropped": n})
	})
	mux.HandleFunc("GET /control/requests", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, append([]Request{}, s.requests...))
	})
	mux.HandleFunc("GET /control/usage", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		reply(w, append([]json.RawMessage{}, s.usage...))
	})
	mux.HandleFunc("POST /control/reset", func(w http.ResponseWriter, r *http.Request) {
		if err := s.setMode(Mode{SDK: Up, Latency: NoLatency, Stream: Up}); err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		s.mu.Lock()
		s.dropStreamsLocked()
		s.resetLocked()
		s.notifyLocked()
		s.mu.Unlock()
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// ValidMode checks a mode update's values.
func ValidMode(in Mode) error {
	switch in.SDK {
	case "", Up, Down, Unauthorized:
	default:
		return fmt.Errorf("sdk must be up, down or unauthorized, not %q", in.SDK)
	}
	switch in.Stream {
	case "", Up, Refuse:
	default:
		return fmt.Errorf("stream must be up or refuse, not %q", in.Stream)
	}
	if in.Latency != "" && in.Latency != Hang {
		if d, err := time.ParseDuration(in.Latency); err != nil || d < 0 {
			return fmt.Errorf(`latency must be a duration such as "2s", or hang; got %q`, in.Latency)
		}
	}
	return nil
}

// setMode applies a mode update, opening or closing the SDK port as needed.
func (s *Server) setMode(in Mode) error {
	if err := ValidMode(in); err != nil {
		return err
	}
	s.modeMu.Lock()
	defer s.modeMu.Unlock()

	// Close or reopen the port without holding s.mu, which every request
	// takes: reopening may wait for the OS to release the port.
	s.mu.Lock()
	running := s.sdk
	if in.SDK == Down {
		s.sdk = nil
		s.dropStreamsLocked()
	}
	s.mu.Unlock()
	if in.SDK == Down && running != nil {
		_ = running.Close() // closes the listener and every open connection
	}
	if in.SDK != "" && in.SDK != Down && running == nil {
		ln, err := listenAgain(s.sdkAddr)
		if err != nil {
			return fmt.Errorf("reopening the SDK port: %w", err)
		}
		s.mu.Lock()
		s.serveSDK(ln)
		s.mu.Unlock()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if in.SDK != "" {
		s.mode.SDK = in.SDK
	}
	if in.Latency != "" {
		s.mode.Latency = in.Latency
	}
	if in.Stream != "" {
		s.mode.Stream = in.Stream
	}
	s.notifyLocked()
	return nil
}

func listen(addr string) (net.Listener, error) {
	return (&net.ListenConfig{}).Listen(context.Background(), "tcp", addr)
}

// listenAgain reopens addr, retrying briefly while the OS releases it.
func listenAgain(addr string) (net.Listener, error) {
	var err error
	for range 50 {
		var ln net.Listener
		if ln, err = listen(addr); err == nil {
			return ln, nil
		}
		time.Sleep(20 * time.Millisecond)
	}
	return nil, err
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil && !errors.Is(err, io.EOF) {
		http.Error(w, "invalid JSON: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

func reply(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}
