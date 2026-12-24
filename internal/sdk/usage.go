package sdk

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/google/uuid"
)

// MaxUsageReportBytes is the largest usage report accepted (SPEC §4.3).
const MaxUsageReportBytes = 1 << 20

// UsageReport is the body of POST /sdk/v1/usage (SPEC §4.3).
type UsageReport struct {
	WindowStart time.Time        `json:"window_start"`
	WindowEnd   time.Time        `json:"window_end"`
	Flags       map[string]int64 `json:"flags"`
}

// UsageRecorder takes the counts of accepted usage reports.
type UsageRecorder interface {
	Record(env uuid.UUID, counts map[string]int64, at time.Time)
}

// ParseUsageReport decodes and checks a usage report. The conformance fake
// server uses it too, so providers are held to exactly what the server
// accepts.
func ParseUsageReport(raw []byte) (UsageReport, error) {
	var report UsageReport
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&report); err != nil {
		return report, fmt.Errorf("not a usage report (SPEC §4.3): %w", err)
	}
	if dec.More() {
		return report, errors.New("not a usage report (SPEC §4.3): more than one JSON value")
	}
	if report.Flags == nil || report.WindowStart.IsZero() || report.WindowEnd.IsZero() || report.WindowEnd.Before(report.WindowStart) {
		return report, errors.New("a usage report needs window_start ≤ window_end and flags (SPEC §4.3)")
	}
	for key, n := range report.Flags {
		if n < 0 {
			return report, fmt.Errorf("a usage report can't count %d evaluations of %s", n, key)
		}
	}
	return report, nil
}

// usage accepts a usage report: POST /sdk/v1/usage. Counts for keys the
// environment doesn't serve are dropped here, so they never reach the buffer.
// It answers 202 before anything is written, and never touches Postgres.
func (h *Handler) usage(w http.ResponseWriter, r *http.Request) {
	_, snap, ok := h.authenticate(r)
	if !ok {
		h.unauthorized(w)
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, MaxUsageReportBytes))
	if err != nil {
		if maxErr := (*http.MaxBytesError)(nil); errors.As(err, &maxErr) {
			h.problem(w, http.StatusRequestEntityTooLarge, "a usage report can be at most 1 MB")
			return
		}
		h.problem(w, http.StatusBadRequest, "reading the usage report: "+err.Error())
		return
	}
	report, err := ParseUsageReport(raw)
	if err != nil {
		h.problem(w, http.StatusBadRequest, err.Error())
		return
	}
	known := make(map[string]int64, len(report.Flags))
	for key, n := range report.Flags {
		if _, ok := snap.Flags[key]; ok {
			known[key] = n
		}
	}
	if len(known) > 0 && h.usageRecorder != nil {
		h.usageRecorder.Record(snap.EnvironmentID, known, time.Now())
	}
	w.WriteHeader(http.StatusAccepted)
}
