package e2e

import (
	"context"
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// expiringEnv is DefaultEnv with change requests that expire after ttl,
// swept every 100ms.
func expiringEnv(t *testing.T, ttl time.Duration) servertest.Env {
	t.Helper()
	return servertest.DefaultEnv(t).
		With("CHANGE_REQUEST_TTL", ttl.String()).
		With("CHANGE_REQUEST_EXPIRY_INTERVAL", "100ms")
}

// awaitCRStatus polls change request id as c until it has status want.
func awaitCRStatus(t *testing.T, srv *servertest.Server, c *http.Cookie, id, want string) response {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		r := call(t, srv.URL, "GET", "/api/v1/change-requests/"+id, nil, c)
		wantStatus(t, r, http.StatusOK)
		if r.Body["status"] == want {
			return r
		}
		if time.Now().After(deadline) {
			t.Fatalf("change request %s is %v after 10s, want %s", id, r.Body["status"], want)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestAForgottenChangeRequestExpiresAndCantBeApproved(t *testing.T) {
	env := expiringEnv(t, 2*time.Second)
	srv, admin, member, sdkKey := protectedShop(t, env, 1)

	forgotten := requestChange(t, srv, member, true, 1)
	cancelled := requestChange(t, srv, member, true, 1)
	wantStatus(t, crAction(t, srv, member, cancelled, "cancel"), http.StatusOK)
	created, _ := time.Parse(time.RFC3339Nano, forgotten.Body["created_at"].(string))
	expires, _ := time.Parse(time.RFC3339Nano, forgotten.Body["expires_at"].(string))
	if d := expires.Sub(created); d < 1900*time.Millisecond || d > 2100*time.Millisecond {
		t.Errorf("expires_at - created_at = %v, want CHANGE_REQUEST_TTL (2s)", d)
	}

	r := awaitCRStatus(t, srv, admin, forgotten.Body["id"].(string), "expired")
	if got, _ := time.Parse(time.RFC3339Nano, r.Body["expires_at"].(string)); !got.Equal(expires) {
		t.Errorf("expires_at changed to %v when it expired", got)
	}
	wantProblem(t, crAction(t, srv, admin, forgotten, "approve"), http.StatusConflict)
	wantProblem(t, crAction(t, srv, admin, forgotten, "reject"), http.StatusConflict)
	wantProblem(t, crAction(t, srv, member, forgotten, "cancel"), http.StatusConflict)
	if got := servedFlags(t, srv, sdkKey)["new-checkout"].Value; got != false {
		t.Errorf("served %v, want false: an expired request changes nothing", got)
	}

	// Only pending requests expire; the cancelled one stays cancelled.
	if r := call(t, srv.URL, "GET", "/api/v1/change-requests/"+cancelled.Body["id"].(string), nil, admin); r.Body["status"] != "cancelled" {
		t.Errorf("cancelled request is now %v", r.Body["status"])
	}
	// Listed with its status, and audited once, by Toggler itself.
	list := call(t, srv.URL, "GET", "/api/v1/change-requests?status=expired", nil, admin)
	wantStatus(t, list, http.StatusOK)
	if items := list.Body["items"].([]any); len(items) != 1 {
		t.Errorf("?status=expired lists %d requests, want 1", len(items))
	}
	rows := auditRows(t, env["DATABASE_URL"], "change_request.expired")
	if len(rows) != 1 || rows[0].ActorType != "system" || rows[0].ActorDisplay != "Toggler" {
		t.Errorf("change_request.expired = %+v, want one event by the system", rows)
	}
}

func TestSeveralCopiesExpireEachRequestOnce(t *testing.T) {
	env := expiringEnv(t, 3*time.Second)
	srv, admin, member, _ := protectedShop(t, env, 1)
	// Two more copies sweep the same database, every 100ms like the first.
	servertest.StartMany(t, env, 2)

	const n = 8
	ids := make([]string, n)
	for i := range ids {
		ids[i] = requestChange(t, srv, member, i%2 == 0, 1).Body["id"].(string)
	}
	for _, id := range ids {
		awaitCRStatus(t, srv, admin, id, "expired")
	}

	var events, distinct int
	if err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		`SELECT count(*), count(DISTINCT target_id) FROM audit_events WHERE action = 'change_request.expired'`).Scan(&events, &distinct); err != nil {
		t.Fatal(err)
	}
	if events != n || distinct != n {
		t.Errorf("%d change_request.expired events for %d requests, want exactly one each of %d", events, distinct, n)
	}
}
