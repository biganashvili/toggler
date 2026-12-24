package sdk

import (
	"encoding/json"
	"net/http"
	"slices"

	"github.com/biganashvili/toggler/internal/snapshot"
)

// OFREP, the OpenFeature Remote Evaluation Protocol (SPEC §4.4), lets a
// generic OpenFeature provider use the server with no Toggler provider. Each
// evaluation reads the in-memory snapshot. Version one has no targeting, so
// the evaluation context in the request body is accepted and never read, and
// every value is STATIC, with the environment's key as the variant.

// ofrepEvaluation is one successful evaluation.
type ofrepEvaluation struct {
	Key      string          `json:"key"`
	Value    json.RawMessage `json:"value"`
	Reason   string          `json:"reason"`
	Variant  string          `json:"variant"`
	Metadata struct{}        `json:"metadata"`
}

func evaluation(snap *snapshot.Snapshot, key string, f snapshot.Flag) ofrepEvaluation {
	return ofrepEvaluation{Key: key, Value: f.Value, Reason: "STATIC", Variant: snap.Environment}
}

// ofrepFlag evaluates one flag: POST /ofrep/v1/evaluate/flags/{key}.
func (h *Handler) ofrepFlag(w http.ResponseWriter, r *http.Request) {
	snap, ok := h.ofrepAuthenticate(r)
	if !ok {
		h.unauthorized(w)
		return
	}
	key := r.PathValue("key")
	w.Header().Set("Cache-Control", "no-cache")
	f, found := snap.Flags[key]
	if !found {
		writeJSON(w, http.StatusNotFound, struct {
			Key       string `json:"key"`
			ErrorCode string `json:"errorCode"`
		}{key, "FLAG_NOT_FOUND"})
		return
	}
	writeJSON(w, http.StatusOK, evaluation(snap, key, f))
}

// ofrepFlags evaluates every flag: POST /ofrep/v1/evaluate/flags. The
// snapshot's ETag names the result, so If-None-Match gets 304 until a change.
func (h *Handler) ofrepFlags(w http.ResponseWriter, r *http.Request) {
	snap, ok := h.ofrepAuthenticate(r)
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
	keys := make([]string, 0, len(snap.Flags))
	for key := range snap.Flags {
		keys = append(keys, key)
	}
	slices.Sort(keys)
	flags := make([]ofrepEvaluation, 0, len(keys))
	for _, key := range keys {
		flags = append(flags, evaluation(snap, key, snap.Flags[key]))
	}
	writeJSON(w, http.StatusOK, struct {
		Flags []ofrepEvaluation `json:"flags"`
	}{flags})
}

// ofrepAuthenticate finds the snapshot for the SDK key, which OFREP
// providers send as "Authorization: Bearer <key>" or "X-API-Key: <key>".
func (h *Handler) ofrepAuthenticate(r *http.Request) (*snapshot.Snapshot, bool) {
	key := bearerKey(r)
	if key == "" {
		key = r.Header.Get("X-API-Key")
	}
	_, snap, ok := h.lookup(key)
	return snap, ok
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	body, err := json.Marshal(v)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_, _ = w.Write(body)
}
