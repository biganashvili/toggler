package fakeserver_test

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/conformance/fakeserver"
	"github.com/biganashvili/toggler/internal/servertest"
)

// start runs a fake server on free ports for the test.
func start(t *testing.T) *fakeserver.Server {
	t.Helper()
	s, err := fakeserver.Start("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(s.Close)
	return s
}

type reply struct {
	Status int
	Header http.Header
	Body   []byte
}

// do sends a request. SDK requests go through the OpenAPI-checking client,
// so the fake server must answer exactly as the spec says.
func do(t *testing.T, client *http.Client, method, url string, body any, header map[string]string) reply {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, url, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	for k, v := range header {
		req.Header.Set(k, v)
	}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return reply{resp.StatusCode, resp.Header, raw}
}

func control(t *testing.T, s *fakeserver.Server, method, path string, body any) reply {
	t.Helper()
	r := do(t, http.DefaultClient, method, s.ControlURL()+path, body, nil)
	if r.Status >= 300 {
		t.Fatalf("%s %s = %d: %s", method, path, r.Status, r.Body)
	}
	return r
}

func fetch(t *testing.T, s *fakeserver.Server, key, ifNoneMatch string) reply {
	t.Helper()
	h := map[string]string{"Authorization": "Bearer " + key}
	if ifNoneMatch != "" {
		h["If-None-Match"] = ifNoneMatch
	}
	return do(t, servertest.ContractClient(t), "GET", s.SDKURL()+"/sdk/v1/flags", nil, h)
}

var pricing = map[string]any{
	"new-checkout":  map[string]any{"type": "boolean", "value": true},
	"max-upload-mb": map[string]any{"type": "number", "value": 50},
}

func TestServesTheSnapshotItIsGivenLikeTheRealServer(t *testing.T) {
	s := start(t)

	control(t, s, "PUT", "/control/snapshot", map[string]any{"flags": pricing})
	r := fetch(t, s, fakeserver.SDKKey, "")

	if r.Status != http.StatusOK {
		t.Fatalf("status %d: %s", r.Status, r.Body)
	}
	var body struct {
		Environment string
		Version     int
		Flags       map[string]struct {
			Type  string
			Value any
		}
	}
	if err := json.Unmarshal(r.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Environment != fakeserver.Environment || body.Flags["new-checkout"].Value != true ||
		body.Flags["max-upload-mb"].Value != 50.0 || len(body.Flags) != 2 {
		t.Errorf("served %s", r.Body)
	}
	if r.Header.Get("ETag") == "" || r.Header.Get("Cache-Control") != "no-cache" {
		t.Errorf("headers %v, want an ETag and Cache-Control: no-cache", r.Header)
	}

	if again := fetch(t, s, fakeserver.SDKKey, r.Header.Get("ETag")); again.Status != http.StatusNotModified {
		t.Errorf("If-None-Match with the current ETag: %d, want 304", again.Status)
	}
	control(t, s, "PUT", "/control/snapshot", map[string]any{"flags": map[string]any{}})
	changed := fetch(t, s, fakeserver.SDKKey, r.Header.Get("ETag"))
	if changed.Status != http.StatusOK || changed.Header.Get("ETag") == r.Header.Get("ETag") {
		t.Errorf("after a new snapshot: %d with ETag %s, want 200 with a new ETag", changed.Status, changed.Header.Get("ETag"))
	}
}

func TestRejectsAnyOtherKey(t *testing.T) {
	s := start(t)

	if r := fetch(t, s, "ffs_wrong", ""); r.Status != http.StatusUnauthorized {
		t.Errorf("wrong key: %d, want 401", r.Status)
	}
}

func plainFetch(t *testing.T, s *fakeserver.Server) (reply, error) {
	t.Helper()
	req, err := http.NewRequest("GET", s.SDKURL()+"/sdk/v1/flags", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeserver.SDKKey)
	resp, err := (&http.Client{Timeout: 3 * time.Second}).Do(req)
	if err != nil {
		return reply{}, err
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return reply{resp.StatusCode, resp.Header, raw}, nil
}

func TestCanBeTakenDownAndBroughtBackOnTheSameAddress(t *testing.T) {
	s := start(t)

	control(t, s, "PUT", "/control/mode", map[string]any{"sdk": "down"})
	if _, err := plainFetch(t, s); err == nil {
		t.Fatal("the SDK port still answers while down")
	}

	control(t, s, "PUT", "/control/mode", map[string]any{"sdk": "up"})
	if r := fetch(t, s, fakeserver.SDKKey, ""); r.Status != http.StatusOK {
		t.Errorf("after coming back up: %d", r.Status)
	}
}

func TestCanAnswer401ToEveryone(t *testing.T) {
	s := start(t)

	control(t, s, "PUT", "/control/mode", map[string]any{"sdk": "unauthorized"})

	if r := fetch(t, s, fakeserver.SDKKey, ""); r.Status != http.StatusUnauthorized {
		t.Errorf("status %d, want 401 even with the right key", r.Status)
	}
}

func TestCanBeSlowOrHang(t *testing.T) {
	s := start(t)

	control(t, s, "PUT", "/control/mode", map[string]any{"latency": "300ms"})
	began := time.Now()
	fetch(t, s, fakeserver.SDKKey, "")
	if took := time.Since(began); took < 300*time.Millisecond {
		t.Errorf("answered in %v with 300ms latency", took)
	}

	control(t, s, "PUT", "/control/mode", map[string]any{"latency": "hang"})
	answered := make(chan struct{})
	go func() {
		_, _ = plainFetch(t, s)
		close(answered)
	}()
	select {
	case <-answered:
		t.Fatal("answered while hanging")
	case <-time.After(500 * time.Millisecond):
	}
	control(t, s, "PUT", "/control/mode", map[string]any{"latency": "0s"})
	select {
	case <-answered:
	case <-time.After(2 * time.Second):
		t.Fatal("still hanging after latency went back to 0s")
	}
}

func TestRecordsWhatProvidersSent(t *testing.T) {
	s := start(t)
	first := fetch(t, s, fakeserver.SDKKey, "")
	fetch(t, s, fakeserver.SDKKey, first.Header.Get("ETag"))

	var got []fakeserver.Request
	if err := json.Unmarshal(control(t, s, "GET", "/control/requests", nil).Body, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0].Path != "/sdk/v1/flags" || got[0].IfNoneMatch != "" || got[1].IfNoneMatch != first.Header.Get("ETag") {
		t.Errorf("recorded %+v", got)
	}

	control(t, s, "POST", "/control/reset", nil)
	if err := json.Unmarshal(control(t, s, "GET", "/control/requests", nil).Body, &got); err != nil || len(got) != 0 {
		t.Errorf("after reset: %+v, %v", got, err)
	}
}

func TestRecordsValidUsageReportsAndRejectsOthers(t *testing.T) {
	s := start(t)
	send := func(body any) int {
		return do(t, http.DefaultClient, "POST", s.SDKURL()+"/sdk/v1/usage", body,
			map[string]string{"Authorization": "Bearer " + fakeserver.SDKKey}).Status
	}
	valid := map[string]any{
		"window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z",
		"flags": map[string]any{"new-checkout": 1834, "max-upload-mb": 12},
	}

	if got := send(valid); got != http.StatusAccepted {
		t.Errorf("valid report: %d, want 202", got)
	}
	for _, bad := range []any{
		map[string]any{"flags": map[string]any{"a": 1}},
		map[string]any{"window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z"},
		map[string]any{"window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z", "flags": map[string]any{"a": "many"}},
		map[string]any{"window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z", "flags": map[string]any{}, "extra": 1},
	} {
		if got := send(bad); got != http.StatusBadRequest {
			t.Errorf("report %v: %d, want 400", bad, got)
		}
	}

	var reports []fakeserver.UsageReport
	if err := json.Unmarshal(control(t, s, "GET", "/control/usage", nil).Body, &reports); err != nil {
		t.Fatal(err)
	}
	if len(reports) != 1 || reports[0].Flags["new-checkout"] != 1834 || reports[0].Flags["max-upload-mb"] != 12 {
		t.Errorf("recorded %+v, want only the valid report", reports)
	}
}

func decodeInto(t *testing.T, raw []byte, v any) {
	t.Helper()
	if err := json.Unmarshal(raw, v); err != nil {
		t.Fatalf("%v: %s", err, raw)
	}
}

func TestTheVersionNeverGoesBackEvenAfterAReset(t *testing.T) {
	s := start(t)
	control(t, s, "PUT", "/control/snapshot", map[string]any{"flags": pricing})
	before := fetch(t, s, fakeserver.SDKKey, "")

	control(t, s, "POST", "/control/reset", nil)
	after := fetch(t, s, fakeserver.SDKKey, before.Header.Get("ETag"))

	var b, a struct{ Version int }
	decodeInto(t, before.Body, &b)
	decodeInto(t, after.Body, &a)
	if after.Status != http.StatusOK || a.Version <= b.Version {
		t.Errorf("version %d before the reset, %d after (status %d); it must keep rising", b.Version, a.Version, after.Status)
	}
}
