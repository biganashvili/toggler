package sdk

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/sdkkeys"
)

// stream serves server-sent events (SPEC §4.2): the full snapshot on
// connect unless Last-Event-ID names the current version, the full snapshot
// again after every change, and a ": ping" comment every heartbeat. It ends
// when the client goes, the server stops, or the key stops being valid.
func (h *Handler) stream(w http.ResponseWriter, r *http.Request) {
	hash, ok := keyHash(r)
	if !ok {
		h.unauthorized(w)
		return
	}
	snap, ok := h.store.Lookup(hash, time.Now())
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
	if snap.Version != sent {
		if _, err := fmt.Fprintf(w, "event: snapshot\nid: %d\ndata: %s\n\n", snap.Version, snap.Body); err != nil {
			return
		}
		sent = snap.Version
	}
	if err := rc.Flush(); err != nil {
		return
	}

	heartbeat := time.NewTicker(h.heartbeat)
	defer heartbeat.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-h.stop:
			return
		case <-heartbeat.C:
			if _, err := fmt.Fprint(w, ": ping\n\n"); err != nil {
				return
			}
		case <-wake:
			snap, ok := h.store.Lookup(hash, time.Now())
			if !ok {
				return // the key was revoked or expired, or its environment is no longer served
			}
			if snap.Version <= sent {
				continue
			}
			if _, err := fmt.Fprintf(w, "event: snapshot\nid: %d\ndata: %s\n\n", snap.Version, snap.Body); err != nil {
				return
			}
			sent = snap.Version
		}
		if err := rc.Flush(); err != nil {
			return
		}
	}
}

// keyHash reads the SDK key from "Authorization: Bearer <key>".
func keyHash(r *http.Request) (sdkkeys.KeyHash, bool) {
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	key = strings.TrimSpace(key)
	if !ok || !strings.EqualFold(scheme, "Bearer") || key == "" {
		return sdkkeys.KeyHash{}, false
	}
	return sdkkeys.Hash(key), true
}
