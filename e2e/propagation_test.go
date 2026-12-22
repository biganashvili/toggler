package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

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

// within fails the test unless srv serves want for flag within limit.
func within(t *testing.T, limit time.Duration, srv *servertest.Server, sdkKey, flag string, want any) {
	t.Helper()
	waitUntil(t, limit, fmt.Sprintf("serving %s = %v", flag, want), func() bool {
		return servedValue(t, srv, sdkKey, flag) == want
	})
}

// listenerName is how a server copy's change listener appears in
// pg_stat_activity, which operators see too.
const listenerName = "toggler change listener"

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

	// One interval, plus a second of room for a loaded machine.
	within(t, 2*time.Second, a, key, "max-upload-mb", 100.0)
	within(t, 2*time.Second, b, key, "max-upload-mb", 100.0)
}

func TestReconnectingRunsAVersionCheckAtOnce(t *testing.T) {
	env := servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1h")
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "max-upload-mb", "type": "number", "value": 50})
	// Ready means listening, with the first version check done.
	waitUntil(t, 2*time.Second, "ready", func() bool { return readyz(t, srv) == http.StatusOK })

	changeBehindTheServersBack(t, env["DATABASE_URL"], "max-upload-mb", "prod", 100)
	time.Sleep(300 * time.Millisecond)
	if got := servedValue(t, srv, key, "max-upload-mb"); got != 50.0 {
		t.Fatalf("serves %v before any check, want 50 (nothing should have noticed yet)", got)
	}

	// Drop the listening connection; the copy reconnects and checks.
	tag, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`SELECT pg_terminate_backend(pid) FROM pg_stat_activity
		  WHERE application_name = $1 AND datname = current_database()`, listenerName)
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
	waitUntil(t, time.Second, fmt.Sprintf("answering the key with %d", want), func() bool {
		return fetchFlags(t, srv, key, "").Status == want
	})
}

func TestANewEnvironmentAndAnArchivedProjectReachAnotherCopyWithinASecond(t *testing.T) {
	a, b, c := twoCopies(t, servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1h"))
	shopProdSDKKey(t, a, c)
	mustCreate(t, a, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})

	mustCreate(t, a, c, "/api/v1/projects/shop/environments", map[string]any{"key": "qa", "source": "prod"})
	key := mustCreate(t, a, c, "/api/v1/projects/shop/environments/qa/sdk-keys", nil).Body["key"].(string)
	within(t, time.Second, b, key, "new-checkout", true)

	wantStatus(t, call(t, a.URL, "POST", "/api/v1/projects/shop/archive", nil, c), http.StatusNoContent)
	waitUntil(t, time.Second, "copy B refusing the archived project's key", func() bool {
		return fetchFlags(t, b, key, "").Status == http.StatusUnauthorized
	})
}
