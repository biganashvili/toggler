package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
	"github.com/jackc/pgx/v5"
)

// listen subscribes to env_changed on the server's database.
func listen(t *testing.T, databaseURL string) *pgx.Conn {
	t.Helper()
	conn := servertest.Connect(t, databaseURL)
	if _, err := conn.Exec(context.Background(), "LISTEN env_changed"); err != nil {
		t.Fatal(err)
	}
	return conn
}

// nextNotification waits briefly for one env_changed payload; "" if none.
func nextNotification(t *testing.T, conn *pgx.Conn, wait time.Duration) string {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), wait)
	defer cancel()
	n, err := conn.WaitForNotification(ctx)
	if err != nil {
		return ""
	}
	return n.Payload
}

type auditRow struct {
	Action, ActorType, ActorDisplay string
	Before, After                   json.RawMessage
}

func auditRows(t *testing.T, databaseURL, action string) []auditRow {
	t.Helper()
	rows, err := servertest.Connect(t, databaseURL).Query(context.Background(),
		`SELECT action, actor_type, actor_display, coalesce(before, 'null'), coalesce(after, 'null')
		   FROM audit_events WHERE action = $1 ORDER BY created_at`, action)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, pgx.RowToStructByPos[auditRow])
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func snapshotVersion(t *testing.T, srv *servertest.Server, sdkKey string) int {
	t.Helper()
	var body struct{ Version int }
	if err := json.Unmarshal(fetchFlags(t, srv, sdkKey, "").Raw, &body); err != nil {
		t.Fatal(err)
	}
	return body.Version
}

func TestAValueChangeIsVersionedAuditedAndNotifiedTogether(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	prod := mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "prod"})
	key := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil).Body["key"].(string)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	conn := listen(t, env["DATABASE_URL"])
	versionBefore := snapshotVersion(t, srv, key)

	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", true, 1), http.StatusOK)

	versionAfter := snapshotVersion(t, srv, key)
	if versionAfter != versionBefore+1 {
		t.Errorf("snapshot version %d → %d, want +1", versionBefore, versionAfter)
	}
	want := fmt.Sprintf("%s:%d", prod.Body["id"], versionAfter)
	if got := nextNotification(t, conn, 2*time.Second); got != want {
		t.Errorf("env_changed payload = %q, want %q", got, want)
	}
	rows := auditRows(t, env["DATABASE_URL"], "flag.value.updated")
	if len(rows) != 1 || rows[0].ActorType != "user" || rows[0].ActorDisplay != adminEmail ||
		string(rows[0].Before) != "false" || string(rows[0].After) != "true" {
		t.Fatalf("audit rows = %+v, want one flag.value.updated by %s from false to true", rows, adminEmail)
	}

	// A rejected change leaves no trace.
	wantProblem(t, setValue(t, srv, c, "new-checkout", "prod", false, 1), http.StatusConflict)
	if got := nextNotification(t, conn, 300*time.Millisecond); got != "" {
		t.Errorf("a rejected change notified %q", got)
	}
	if n := len(auditRows(t, env["DATABASE_URL"], "flag.value.updated")); n != 1 {
		t.Errorf("a rejected change was audited: %d rows", n)
	}
	if v := snapshotVersion(t, srv, key); v != versionAfter {
		t.Errorf("a rejected change moved the version to %d", v)
	}
}

func TestCreatingFlagsAndEnvironmentsIsAuditedAndNotified(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	conn := listen(t, env["DATABASE_URL"])

	prod := mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "prod"})
	if got, want := nextNotification(t, conn, 2*time.Second), fmt.Sprintf("%s:1", prod.Body["id"]); got != want {
		t.Errorf("environment created: notified %q, want %q", got, want)
	}

	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})
	if got, want := nextNotification(t, conn, 2*time.Second), fmt.Sprintf("%s:2", prod.Body["id"]); got != want {
		t.Errorf("flag created: notified %q, want %q", got, want)
	}

	for _, action := range []string{"project.created", "environment.created", "flag.created"} {
		if rows := auditRows(t, env["DATABASE_URL"], action); len(rows) != 1 || rows[0].ActorDisplay != adminEmail {
			t.Errorf("audit %s = %+v, want one row by %s", action, rows, adminEmail)
		}
	}
}

func TestRevokingAKeyTwiceIsAuditedOnce(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "prod"})
	id := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil).Body["id"].(string)

	for range 2 {
		r := call(t, srv.URL, "DELETE", "/api/v1/projects/shop/environments/prod/sdk-keys/"+id, nil, c)
		if r.Status >= 300 {
			t.Fatalf("revoke = %d: %s", r.Status, r.Raw)
		}
	}
	if rows := auditRows(t, env["DATABASE_URL"], "sdk_key.revoked"); len(rows) != 1 {
		t.Errorf("revoking twice wrote %d audit rows, want 1", len(rows))
	}
}

func TestArchiveAndRestoreAreVersionedAuditedAndNotifiedInEveryEnvironment(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	prod := mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "prod"})
	staging := mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	conn := listen(t, env["DATABASE_URL"])

	for i, action := range []string{"archive", "restore"} {
		wantStatus(t, flagAction(t, srv, c, "new-checkout", action), http.StatusOK)
		// Both environments were at version 2 after the flag was created.
		version := 3 + i
		got := map[string]bool{nextNotification(t, conn, 2*time.Second): true, nextNotification(t, conn, 2*time.Second): true}
		for _, e := range []response{prod, staging} {
			if want := fmt.Sprintf("%s:%d", e.Body["id"], version); !got[want] {
				t.Errorf("%s notified %v, want %s among them", action, got, want)
			}
		}
	}
	for _, a := range []struct{ action, before, after string }{
		{"flag.archived", `{"archived": false}`, `{"archived": true}`},
		{"flag.restored", `{"archived": true}`, `{"archived": false}`},
	} {
		rows := auditRows(t, env["DATABASE_URL"], a.action)
		if len(rows) != 1 || rows[0].ActorDisplay != adminEmail || string(rows[0].Before) != a.before || string(rows[0].After) != a.after {
			t.Errorf("audit %s = %+v, want one row by %s from %s to %s", a.action, rows, adminEmail, a.before, a.after)
		}
	}

	// A refused archive leaves no trace.
	wantStatus(t, flagAction(t, srv, c, "new-checkout", "archive"), http.StatusOK)
	nextNotification(t, conn, 2*time.Second)
	nextNotification(t, conn, 2*time.Second)
	wantProblem(t, flagAction(t, srv, c, "new-checkout", "archive"), http.StatusConflict)
	if got := nextNotification(t, conn, 300*time.Millisecond); got != "" {
		t.Errorf("a refused archive notified %q", got)
	}
	if n := len(auditRows(t, env["DATABASE_URL"], "flag.archived")); n != 2 {
		t.Errorf("flag.archived rows = %d, want 2: a refused archive was audited", n)
	}
}

func TestEditingAndDeletingAreAuditedButServeNothingNew(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	path := "/api/v1/projects/shop/flags/new-checkout"

	version := snapshotVersion(t, srv, key)
	wantStatus(t, call(t, srv.URL, "PATCH", path, map[string]any{"name": "New checkout"}, c), http.StatusOK)
	wantStatus(t, call(t, srv.URL, "PATCH", path, map[string]any{"name": "New checkout"}, c), http.StatusOK) // no change
	if v := snapshotVersion(t, srv, key); v != version {
		t.Errorf("editing moved the snapshot version %d → %d", version, v)
	}
	wantStatus(t, flagAction(t, srv, c, "new-checkout", "archive"), http.StatusOK)
	version = snapshotVersion(t, srv, key)
	wantStatus(t, call(t, srv.URL, "DELETE", path, nil, c), http.StatusNoContent)
	if v := snapshotVersion(t, srv, key); v != version {
		t.Errorf("deleting an archived flag moved the snapshot version %d → %d", version, v)
	}

	edits := auditRows(t, env["DATABASE_URL"], "flag.updated")
	if len(edits) != 1 || string(edits[0].Before) != `{"name": "new-checkout", "description": ""}` ||
		string(edits[0].After) != `{"name": "New checkout", "description": ""}` {
		t.Errorf("audit flag.updated = %+v, want one rename from new-checkout to New checkout", edits)
	}
	if rows := auditRows(t, env["DATABASE_URL"], "flag.deleted"); len(rows) != 1 || rows[0].ActorDisplay != adminEmail {
		t.Errorf("audit flag.deleted = %+v, want one row by %s", rows, adminEmail)
	}
}
