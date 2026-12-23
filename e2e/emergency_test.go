package e2e

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"sync/atomic"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

const webhookSecret = "s3cret-for-tests"

// delivery is one webhook POST the receiver got.
type delivery struct {
	Signature string
	Body      []byte
}

// webhookReceiver points env's EMERGENCY_WEBHOOK_URL at a test server that
// answers 500 to the first failFirst POSTs and 204 after, and delivers each
// POST it gets.
func webhookReceiver(t *testing.T, env servertest.Env, failFirst int) <-chan delivery {
	t.Helper()
	got := make(chan delivery, 16)
	var n atomic.Int32
	rcv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		got <- delivery{Signature: r.Header.Get("X-Signature"), Body: body}
		if int(n.Add(1)) <= failFirst {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(rcv.Close)
	env["EMERGENCY_WEBHOOK_URL"] = rcv.URL
	env["EMERGENCY_WEBHOOK_SECRET"] = webhookSecret
	return got
}

// nextDelivery waits up to within for the next webhook POST, checks its
// signature, and returns its decoded body.
func nextDelivery(t *testing.T, got <-chan delivery, within time.Duration) map[string]any {
	t.Helper()
	select {
	case d := <-got:
		mac := hmac.New(sha256.New, []byte(webhookSecret))
		mac.Write(d.Body)
		if want := "sha256=" + hex.EncodeToString(mac.Sum(nil)); d.Signature != want {
			t.Errorf("X-Signature = %q, want %q", d.Signature, want)
		}
		var body map[string]any
		if err := json.Unmarshal(d.Body, &body); err != nil {
			t.Fatalf("webhook body %s: %v", d.Body, err)
		}
		return body
	case <-time.After(within):
		t.Fatalf("no webhook within %v", within)
		return nil
	}
}

// emergencyAudit returns whether the latest audit event with action is an
// emergency, and its reason.
func emergencyAudit(t *testing.T, env servertest.Env, action string) (bool, *string) {
	t.Helper()
	var emergency bool
	var reason *string
	if err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		`SELECT emergency, reason FROM audit_events WHERE action = $1 ORDER BY created_at DESC LIMIT 1`,
		action).Scan(&emergency, &reason); err != nil {
		t.Fatal(err)
	}
	return emergency, reason
}

// noMoreDeliveries fails the test if the receiver gets another POST within
// wait.
func noMoreDeliveries(t *testing.T, got <-chan delivery, wait time.Duration, why string) {
	t.Helper()
	select {
	case d := <-got:
		t.Errorf("%s: %s", why, d.Body)
	case <-time.After(wait):
	}
}

func setValueWith(t *testing.T, srv *servertest.Server, c *http.Cookie, body map[string]any) response {
	t.Helper()
	return call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod", body, c)
}

func override(t *testing.T, srv *servertest.Server, c *http.Cookie, body map[string]any) response {
	t.Helper()
	return call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod?emergency=true", body, c)
}

func TestAnAdminCanOverrideAProtectedValueAtOnceWithAReason(t *testing.T) {
	env := servertest.DefaultEnv(t)
	hooks := webhookReceiver(t, env, 0)
	srv, admin, member, key := protectedShop(t, env, 2)
	pending := requestChange(t, srv, member, true, 1)

	wantProblem(t, override(t, srv, member, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123"}), http.StatusForbidden)
	wantProblem(t, override(t, srv, member, map[string]any{"value": true}), http.StatusForbidden) // whatever else is wrong
	// A reason without emergency=true, or a comment with it, would be lost.
	wantProblem(t, setValueWith(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123"}), http.StatusUnprocessableEntity)
	wantProblem(t, override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123", "comment": "x"}), http.StatusUnprocessableEntity)
	wantProblem(t, override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1}), http.StatusUnprocessableEntity)
	wantProblem(t, override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "  "}), http.StatusUnprocessableEntity)
	wantProblem(t, override(t, srv, admin, map[string]any{"value": true, "expected_revision": 7, "reason": "incident #123"}), http.StatusConflict)

	before := time.Now()
	r := override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123"})
	wantStatus(t, r, http.StatusOK)
	if r.Body["value"] != true || r.Body["revision"] != 2.0 {
		t.Errorf("override answered %s, want value true at revision 2", r.Raw)
	}
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != true {
		t.Errorf("served %v after the override, want true at once", got)
	}
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+pending.Body["id"].(string), nil, admin)
	if got.Body["status"] != "stale" {
		t.Errorf("the pending request = %s, want stale", got.Raw)
	}

	if emergency, reason := emergencyAudit(t, env, "flag.value.updated"); !emergency || reason == nil || *reason != "incident #123" {
		t.Errorf("audit emergency %v reason %v, want true and the reason", emergency, reason)
	}

	body := nextDelivery(t, hooks, 5*time.Second)
	at, _ := time.Parse(time.RFC3339Nano, body["at"].(string))
	if s := body["at"].(string); s[len(s)-1] != 'Z' {
		t.Errorf("webhook at %q, want UTC", s)
	}
	delete(body, "at")
	want := map[string]any{
		"event": "flag.emergency_override", "project": "shop", "environment": "prod", "flag": "new-checkout",
		"before": false, "after": true, "actor": "admin@example.com", "reason": "incident #123",
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("webhook body %v, want %v", body, want)
	}
	if at.Before(before.Add(-time.Second)) || at.After(time.Now().Add(time.Second)) {
		t.Errorf("webhook at %v, want about now", at)
	}
}

func TestAFailingWebhookIsRetriedTwiceWithBackoff(t *testing.T) {
	env := servertest.DefaultEnv(t)
	hooks := webhookReceiver(t, env, 2)
	srv, admin, _, _ := protectedShop(t, env, 1)

	start := time.Now()
	r := override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123"})
	wantStatus(t, r, http.StatusOK)
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("the override took %v; delivery must not hold it up", took)
	}

	var bodies []string
	var times []time.Time
	for range 3 {
		b := nextDelivery(t, hooks, 5*time.Second)
		raw, _ := json.Marshal(b)
		bodies, times = append(bodies, string(raw)), append(times, time.Now())
	}
	if bodies[0] != bodies[1] || bodies[1] != bodies[2] {
		t.Errorf("tries sent different bodies: %v", bodies)
	}
	if gap := times[1].Sub(times[0]); gap < 900*time.Millisecond {
		t.Errorf("second try %v after the first, want about 1s", gap)
	}
	if gap := times[2].Sub(times[1]); gap < 1900*time.Millisecond {
		t.Errorf("third try %v after the second, want about 2s", gap)
	}
	noMoreDeliveries(t, hooks, 1500*time.Millisecond, "a fourth try after a success")
}

func TestAnUnreachableWebhookNeverBlocksTheOverride(t *testing.T) {
	env := servertest.DefaultEnv(t)
	env["EMERGENCY_WEBHOOK_URL"] = "http://127.0.0.1:1/unreachable"
	env["EMERGENCY_WEBHOOK_SECRET"] = webhookSecret
	srv, admin, _, key := protectedShop(t, env, 1)

	start := time.Now()
	wantStatus(t, override(t, srv, admin, map[string]any{"value": true, "expected_revision": 1, "reason": "incident #123"}), http.StatusOK)
	if took := time.Since(start); took > 500*time.Millisecond {
		t.Errorf("the override took %v with the webhook unreachable", took)
	}
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != true {
		t.Errorf("served %v, want true", got)
	}
}

func TestTurningProtectionOffNeedsAReasonIsAnEmergencyAndLeavesRequestsOpen(t *testing.T) {
	env := servertest.DefaultEnv(t)
	hooks := webhookReceiver(t, env, 0)
	srv, admin, member, key := protectedShop(t, env, 1)
	pending := requestChange(t, srv, member, true, 1)
	path := "/api/v1/projects/shop/environments/prod"

	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"protected": false, "reason": "x"}, member), http.StatusForbidden)
	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"protected": false}, admin), http.StatusUnprocessableEntity)

	r := call(t, srv.URL, "PATCH", path, map[string]any{"protected": false, "reason": "approvers on leave"}, admin)
	wantStatus(t, r, http.StatusOK)
	if r.Body["protected"] != false {
		t.Errorf("after turning protection off = %s", r.Raw)
	}

	body := nextDelivery(t, hooks, 5*time.Second)
	delete(body, "at")
	want := map[string]any{
		"event": "environment.protection_disabled", "project": "shop", "environment": "prod",
		"actor": "admin@example.com", "reason": "approvers on leave",
	}
	if !reflect.DeepEqual(body, want) {
		t.Errorf("webhook body %v, want %v", body, want)
	}
	if emergency, reason := emergencyAudit(t, env, "environment.protection_changed"); !emergency || reason == nil || *reason != "approvers on leave" {
		t.Errorf("audit emergency %v reason %v, want true and the reason", emergency, reason)
	}

	// The request stays open and can still be approved; new changes apply
	// directly.
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+pending.Body["id"].(string), nil, admin)
	if got.Body["status"] != "pending" {
		t.Fatalf("pending request after unprotecting = %s, want still pending", got.Raw)
	}
	wantStatus(t, crAction(t, srv, admin, pending, "approve"), http.StatusOK)
	if v := servedFlags(t, srv, key)["new-checkout"].Value; v != true {
		t.Errorf("served %v after approving, want true", v)
	}
	wantStatus(t, setValue(t, srv, member, "new-checkout", "prod", false, 2), http.StatusOK)

	// Turning it back on, or changing approvals, is no emergency.
	wantStatus(t, call(t, srv.URL, "PATCH", path, map[string]any{"protected": true, "reason": "back to normal"}, admin), http.StatusOK)
	var emergencies int
	if err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		`SELECT count(*) FROM audit_events WHERE emergency`).Scan(&emergencies); err != nil {
		t.Fatal(err)
	}
	if emergencies != 1 {
		t.Errorf("%d emergency audit events, want only turning protection off", emergencies)
	}
	noMoreDeliveries(t, hooks, 500*time.Millisecond, "a webhook for turning protection on")
}
