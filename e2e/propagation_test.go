package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/propagate"
	"github.com/biganashvili/toggler/internal/servertest"
)

// twoCopies starts two server copies on one database, sets up the admin
// through copy A and returns both with an admin session.
func twoCopies(t *testing.T, env servertest.Env) (a, b *servertest.Server, c *http.Cookie) {
	t.Helper()
	copies := servertest.StartMany(t, env, 2)
	a, b = copies[0], copies[1]
	wantStatus(t, attemptSetup(t, a, adminEmail), http.StatusCreated)
	return a, b, login(t, a, adminEmail, adminPassword)
}

// servedValue is what srv serves for flag under sdkKey, or nil if the key
// isn't accepted (yet) or the flag isn't served.
func servedValue(t *testing.T, srv *servertest.Server, sdkKey, flag string) any {
	t.Helper()
	r := fetchFlags(t, srv, sdkKey, "")
	if r.Status != http.StatusOK {
		return nil
	}
	var body struct {
		Flags map[string]struct{ Value any } `json:"flags"`
	}
	if err := json.Unmarshal(r.Raw, &body); err != nil {
		t.Fatal(err)
	}
	f, ok := body.Flags[flag]
	if !ok {
		return nil
	}
	return f.Value
}

// within reports how long it took until srv served want for flag, failing
// the test if that took longer than limit.
func within(t *testing.T, limit time.Duration, srv *servertest.Server, sdkKey, flag string, want any) time.Duration {
	t.Helper()
	start := time.Now()
	var got any
	for time.Since(start) < limit {
		if got = servedValue(t, srv, sdkKey, flag); got == want {
			return time.Since(start)
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatalf("after %v, %s serves %s = %v, want %v", limit, srv.URL, flag, got, want)
	return 0
}

func TestAChangeThroughOneCopyIsServedByAnotherWithinASecond(t *testing.T) {
	// The version check is far away, so only notifications can do this.
	a, b, c := twoCopies(t, servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1h"))

	key := shopProdSDKKey(t, a, c)
	mustCreate(t, a, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	within(t, time.Second, b, key, "new-checkout", false)

	wantStatus(t, setValue(t, a, c, "new-checkout", "prod", true, 1), http.StatusOK)
	within(t, time.Second, b, key, "new-checkout", true)
}

// changeBehindTheServersBack sets a value and bumps the version like a real
// change, but sends no notification: a notification that was lost.
func changeBehindTheServersBack(t *testing.T, databaseURL, flag, env string, value any) {
	t.Helper()
	v, err := json.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	db := servertest.Connect(t, databaseURL)
	ctx := context.Background()
	if _, err := db.Exec(ctx,
		`UPDATE flag_values SET value = $1, revision = revision + 1
		  WHERE flag_id = (SELECT id FROM flags WHERE key = $2)
		    AND environment_id = (SELECT id FROM environments WHERE key = $3)`, v, flag, env); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `UPDATE environments SET version = version + 1 WHERE key = $1`, env); err != nil {
		t.Fatal(err)
	}
}

func TestTheVersionCheckCatchesAMissedNotification(t *testing.T) {
	env := servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1s")
	a, b, c := twoCopies(t, env)
	key := shopProdSDKKey(t, a, c)
	mustCreate(t, a, c, "/api/v1/projects/shop/flags", map[string]any{"key": "max-upload-mb", "type": "number", "value": 50})
	within(t, time.Second, b, key, "max-upload-mb", 50.0)

	changeBehindTheServersBack(t, env["DATABASE_URL"], "max-upload-mb", "prod", 100)

	// One interval, plus room for the check itself.
	within(t, 1500*time.Millisecond, a, key, "max-upload-mb", 100.0)
	within(t, 1500*time.Millisecond, b, key, "max-upload-mb", 100.0)
}

func TestReconnectingRunsAVersionCheckAtOnce(t *testing.T) {
	env := servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1h")
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "max-upload-mb", "type": "number", "value": 50})

	changeBehindTheServersBack(t, env["DATABASE_URL"], "max-upload-mb", "prod", 100)
	time.Sleep(300 * time.Millisecond)
	if got := servedValue(t, srv, key, "max-upload-mb"); got != 50.0 {
		t.Fatalf("serves %v before any check, want 50 (nothing should have noticed yet)", got)
	}

	// Drop the listening connection; the copy reconnects and checks.
	tag, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE application_name = $1`, propagate.ApplicationName)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("terminating the listener: %v (%d rows)", err, tag.RowsAffected())
	}
	within(t, 2*time.Second, srv, key, "max-upload-mb", 100.0)
}

func TestRevokingAKeyThroughOneCopyStopsItOnAnother(t *testing.T) {
	a, b, c := twoCopies(t, servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1h"))
	shopProdSDKKey(t, a, c)
	issued := mustCreate(t, a, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil)
	key, id := issued.Body["key"].(string), issued.Body["id"].(string)
	waitForStatus(t, b, key, http.StatusOK)

	wantStatus(t, call(t, a.URL, "DELETE", "/api/v1/projects/shop/environments/prod/sdk-keys/"+id, nil, c), http.StatusNoContent)

	waitForStatus(t, b, key, http.StatusUnauthorized)
}

// waitForStatus waits up to a second for srv to answer GET /sdk/v1/flags
// with key with the given status.
func waitForStatus(t *testing.T, srv *servertest.Server, key string, want int) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for {
		got := fetchFlags(t, srv, key, "").Status
		if got == want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("after 1s, %s answers the key with %d, want %d", srv.URL, got, want)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
