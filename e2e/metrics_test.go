package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// scrape reads srv's /metrics into series → value, keyed as the text format
// writes them, e.g. `ff_sdk_requests_total{endpoint="/sdk/v1/flags",status="200"}`.
func scrape(t *testing.T, srv *servertest.Server) map[string]float64 {
	t.Helper()
	resp, err := servertest.Client().Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /metrics = %d", resp.StatusCode)
	}
	out := map[string]float64{}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		line := sc.Text()
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		i := strings.LastIndexByte(line, ' ')
		v, err := strconv.ParseFloat(line[i+1:], 64)
		if err != nil {
			t.Fatalf("metrics line %q: %v", line, err)
		}
		out[line[:i]] = v
	}
	return out
}

// wantMetric fails the test unless srv reports series = want within limit.
func wantMetric(t *testing.T, srv *servertest.Server, limit time.Duration, series string, want float64) {
	t.Helper()
	var got float64
	var ok bool
	deadline := time.Now().Add(limit)
	for {
		got, ok = scrape(t, srv)[series]
		if ok && got == want {
			return
		}
		if time.Now().After(deadline) {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if !ok {
		t.Fatalf("%s missing from /metrics after %v, want %v", series, limit, want)
	}
	t.Fatalf("%s = %v after %v, want %v", series, got, limit, want)
}

func TestMetricsCountSDKRequestsStreamsAndSnapshots(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})

	first := fetchFlags(t, srv, key, "")
	if first.Status != http.StatusOK {
		t.Fatalf("GET /sdk/v1/flags = %d %s", first.Status, first.Raw)
	}
	if r := fetchFlags(t, srv, key, first.ETag); r.Status != http.StatusNotModified {
		t.Fatalf("with the ETag = %d, want 304", r.Status)
	}
	if r := fetchFlags(t, srv, "sdk-wrong", ""); r.Status != http.StatusUnauthorized {
		t.Fatalf("with a wrong key = %d, want 401", r.Status)
	}
	r, err := send(srv.URL, "POST", "/ofrep/v1/evaluate/flags/new-checkout", map[string]any{"context": map[string]any{}}, nil,
		map[string]string{"Authorization": "Bearer " + key})
	if err != nil {
		t.Fatal(err)
	}
	wantStatus(t, r, http.StatusOK)

	m := scrape(t, srv)
	for series, want := range map[string]float64{
		`ff_sdk_requests_total{endpoint="/sdk/v1/flags",status="200"}`: 1,
		`ff_sdk_requests_total{endpoint="/sdk/v1/flags",status="304"}`: 1,
		`ff_sdk_requests_total{endpoint="/sdk/v1/flags",status="401"}`: 1,
		// By route, not path: one series however many flags there are.
		`ff_sdk_requests_total{endpoint="/ofrep/v1/evaluate/flags/{key}",status="200"}`: 1,
		`ff_sse_connections`:         0,
		`ff_webhook_failures_total`:  0,
		`ff_notify_reconnects_total`: 0,
	} {
		if got, ok := m[series]; !ok || got != want {
			t.Errorf("%s = %v (present: %v), want %v", series, got, ok, want)
		}
	}
	var body struct{ Version float64 }
	if err := json.Unmarshal(first.Raw, &body); err != nil {
		t.Fatal(err)
	}
	if got := m[`ff_snapshot_version{env="shop/prod"}`]; got != body.Version {
		t.Errorf(`ff_snapshot_version{env="shop/prod"} = %v, want %v, the served version`, got, body.Version)
	}
	if m["ff_snapshot_reload_seconds_count"] < 1 {
		t.Errorf("ff_snapshot_reload_seconds_count = %v, want reloads counted", m["ff_snapshot_reload_seconds_count"])
	}
	if _, ok := m["go_goroutines"]; !ok {
		t.Error("the Go runtime's metrics are missing")
	}

	s := openStream(t, srv, key, "")
	s.next(t, 2*time.Second)
	wantMetric(t, srv, 2*time.Second, "ff_sse_connections", 1)
	_ = s.resp.Body.Close()
	wantMetric(t, srv, 2*time.Second, "ff_sse_connections", 0)
	wantMetric(t, srv, 2*time.Second, `ff_sdk_requests_total{endpoint="/sdk/v1/stream",status="200"}`, 1)
}

func TestMetricsCountChangeRequestsByStatus(t *testing.T) {
	// Every request below but the last is settled well within the TTL.
	env := servertest.DefaultEnv(t).With("CHANGE_REQUEST_TTL", "3s").With("CHANGE_REQUEST_EXPIRY_INTERVAL", "100ms")
	srv, admin, member, _ := protectedShop(t, env, 1)

	applied := requestChange(t, srv, member, true, 1)
	requestChange(t, srv, admin, true, 1) // goes stale when the first applies
	wantStatus(t, crAction(t, srv, admin, applied, "approve"), http.StatusOK)
	wantStatus(t, crAction(t, srv, admin, requestChange(t, srv, member, false, 2), "reject"), http.StatusOK)
	wantStatus(t, crAction(t, srv, member, requestChange(t, srv, member, false, 2), "cancel"), http.StatusOK)
	requestChange(t, srv, member, false, 2) // left to expire

	for status, want := range map[string]float64{"pending": 5, "applied": 1, "stale": 1, "rejected": 1, "cancelled": 1} {
		wantMetric(t, srv, time.Second, `ff_change_requests_total{status="`+status+`"}`, want)
	}
	wantMetric(t, srv, 5*time.Second, `ff_change_requests_total{status="expired"}`, 1)
}

func TestMetricsCountWebhookFailuresAndListenerReconnects(t *testing.T) {
	env := servertest.DefaultEnv(t)
	env["EMERGENCY_WEBHOOK_URL"] = "http://127.0.0.1:1/unreachable"
	env["EMERGENCY_WEBHOOK_SECRET"] = webhookSecret
	srv, admin, _, _ := protectedShop(t, env, 1)

	wantStatus(t, override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123"}), http.StatusOK)
	// Three tries, 1 s then 2 s apart, before it counts as failed.
	wantMetric(t, srv, 6*time.Second, "ff_webhook_failures_total", 1)

	waitUntil(t, 2*time.Second, "ready", func() bool { return readyz(t, srv) == http.StatusOK })
	tag, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		  WHERE application_name = $1 AND datname = current_database()`, listenerName)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("terminating the listener: %v (%d rows)", err, tag.RowsAffected())
	}
	wantMetric(t, srv, 2*time.Second, "ff_notify_reconnects_total", 1)
}

func TestMetricsAreServedBeforeStartupFinishes(t *testing.T) {
	// No database to migrate: startup keeps retrying, /metrics still answers.
	env := servertest.DefaultEnv(t).With("DATABASE_URL", "postgres://nobody@127.0.0.1:1/none?sslmode=disable&connect_timeout=1")
	srv := servertest.Launch(t, env)
	if _, ok := scrape(t, srv)["ff_sse_connections"]; !ok {
		t.Error("ff_sse_connections missing before startup finished")
	}
}

func TestMetricsCanBeTurnedOff(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t).With("METRICS_ENABLED", "false"))
	resp, err := servertest.Client().Get(srv.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Errorf("GET /metrics with METRICS_ENABLED=false = %d %s, want 404", resp.StatusCode, body)
	}
}
