package sdk

import (
	"fmt"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/sdkkeys"
	"github.com/biganashvili/toggler/internal/snapshot"
)

// stream serves server-sent events (SPEC §4.2): the full snapshot on
// connect unless Last-Event-ID names the current version, the full snapshot
// again after every change, and a ": ping" comment every heartbeat. It ends
// when the client goes, the server stops, or the key stops being valid.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	hash, snap, ok := h.authenticate(r)
	if !ok {
		h.unauthorized(w)
		return
	}
	// Subscribe before reading the snapshot to send, so no change can fall
	// between the two.
	wake, cancel := h.store.Subscribe(snap.EnvironmentID)
	defer cancel()
	if snap, ok = h.store.Lookup(hash, time.Now()); !ok {
		h.unauthorized(w)
		return
	}

	defer h.metrics.StreamOpened()()

	rc := http.NewResponseController(w)
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("X-Accel-Buffering", "no") // nginx: don't buffer the stream
	w.WriteHeader(http.StatusOK)

	// The version the client has: none, unless it resumes at the current one.
	sent := int64(-1)
	if id, err := strconv.ParseInt(strings.TrimSpace(r.Header.Get("Last-Event-ID")), 10, 64); err == nil && id == snap.Version {
		sent = id
	}
	// sendIfNewer writes and flushes snap unless the client already has it.
	sendIfNewer := func(snap *snapshot.Snapshot) error {
		if snap.Version <= sent {
			return nil
		}
		if err := WriteSnapshotEvent(w, snap); err != nil {
			return err
		}
		sent = snap.Version
		return rc.Flush()
	}
	if err := sendIfNewer(snap); err != nil {
		return
	}
	if err := rc.Flush(); err != nil { // the headers, even with no event
		return
	}

	heartbeat := time.NewTicker(h.heartbeat)
	defer heartbeat.Stop()
	for {
		var err error
		select {
		case <-r.Context().Done():
			return
		case <-h.stop:
			return
		case <-heartbeat.C:
			// Nothing wakes a stream when its key reaches expires_at, so
			// each heartbeat checks the key too.
			if _, ok := h.store.Lookup(hash, time.Now()); !ok {
				return
			}
			if err = WritePing(w); err == nil {
				err = rc.Flush()
			}
		case <-wake:
			snap, ok := h.store.Lookup(hash, time.Now())
			if !ok {
				return // the key was revoked or expired, or its environment is no longer served
			}
			err = sendIfNewer(snap)
		}
		if err != nil {
			return
		}
	}
}

// WriteSnapshotEvent writes snap as one server-sent event (SPEC §4.2).
func WriteSnapshotEvent(w io.Writer, snap *snapshot.Snapshot) error {
	_, err := fmt.Fprintf(w, "event: snapshot\nid: %d\ndata: %s\n\n", snap.Version, snap.Body)
	return err
}

// WritePing writes the heartbeat comment (SPEC §4.2).
func WritePing(w io.Writer) error {
	_, err := io.WriteString(w, ": ping\n\n")
	return err
}

// authenticate finds the snapshot for the request's SDK key, which comes
// from "Authorization: Bearer <key>".
func (h *Handler) authenticate(r *http.Request) (sdkkeys.KeyHash, *snapshot.Snapshot, bool) {
	return h.lookup(bearerKey(r))
}

func (h *Handler) lookup(key string) (sdkkeys.KeyHash, *snapshot.Snapshot, bool) {
	if key == "" {
		return sdkkeys.KeyHash{}, nil, false
	}
	hash := sdkkeys.Hash(key)
	snap, ok := h.store.Lookup(hash, time.Now())
	return hash, snap, ok
}

// bearerKey reads the key from "Authorization: Bearer <key>", or returns "".
func bearerKey(r *http.Request) string {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return ""
	}
	return strings.TrimSpace(key)
}
