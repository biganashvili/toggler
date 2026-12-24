package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

const prodKeys = "/api/v1/projects/shop/environments/prod/sdk-keys"

// listKeys returns prod's SDK keys as listed.
func listKeys(t *testing.T, srv *servertest.Server, c *http.Cookie) []map[string]any {
	t.Helper()
	r := call(t, srv.URL, "GET", prodKeys, nil, c)
	wantStatus(t, r, http.StatusOK)
	var out []map[string]any
	items, _ := r.Body["items"].([]any)
	for _, it := range items {
		out = append(out, it.(map[string]any))
	}
	return out
}

func rotate(t *testing.T, srv *servertest.Server, c *http.Cookie, id string, body any) response {
	t.Helper()
	return call(t, srv.URL, "POST", prodKeys+"/"+id+"/rotate", body, c)
}

func TestAdminsListAnEnvironmentsKeysByPrefixOnly(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	first := shopProdSDKKey(t, srv, c)
	second := mustCreate(t, srv, c, prodKeys, nil)
	third := mustCreate(t, srv, c, prodKeys, nil)
	wantStatus(t, call(t, srv.URL, "DELETE", prodKeys+"/"+third.Body["id"].(string), nil, c), http.StatusNoContent)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments/staging/sdk-keys", nil)

	keys := listKeys(t, srv, c)
	if len(keys) != 3 {
		t.Fatalf("%d keys, want prod's 3: %v", len(keys), keys)
	}
	// Newest first, with each one's state.
	if keys[0]["id"] != third.Body["id"] || keys[0]["status"] != "revoked" || keys[0]["revoked_at"] == nil {
		t.Errorf("newest key %v, want the revoked one", keys[0])
	}
	if keys[1]["id"] != second.Body["id"] || keys[1]["status"] != "active" || keys[1]["expires_at"] != nil {
		t.Errorf("second key %v, want active with no end", keys[1])
	}
	for _, k := range keys {
		if _, ok := k["key"]; ok {
			t.Fatalf("a listed key carries the plain key: %v", k)
		}
		if p, _ := k["prefix"].(string); len(p) != 8 || !strings.HasPrefix(p, "ffs_") {
			t.Errorf("prefix %q, want ffs_ and 4 characters", p)
		}
	}
	if keys[2]["prefix"] != first[:8] {
		t.Errorf("oldest prefix %v, want %s", keys[2]["prefix"], first[:8])
	}
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/projects/shop/environments/nope/sdk-keys", nil, c), http.StatusNotFound)
}

func TestRotatingKeepsTheOldKeyWorkingForADayByDefault(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	old := shopProdSDKKey(t, srv, c)
	oldID := listKeys(t, srv, c)[0]["id"].(string)

	before := time.Now()
	r := rotate(t, srv, c, oldID, nil)
	wantStatus(t, r, http.StatusCreated)
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control %q, want no-store", r.Header.Get("Cache-Control"))
	}
	fresh, _ := r.Body["key"].(string)
	replaced, _ := r.Body["replaced"].(map[string]any)
	if !strings.HasPrefix(fresh, "ffs_") || fresh == old || replaced["id"] != oldID || replaced["status"] != "expiring" {
		t.Fatalf("rotation %s, want a new key replacing the old, which is expiring", r.Raw)
	}
	end, err := time.Parse(time.RFC3339Nano, replaced["expires_at"].(string))
	if err != nil || end.Before(before.Add(24*time.Hour-time.Minute)) || end.After(time.Now().Add(24*time.Hour+time.Minute)) {
		t.Fatalf("old key expires_at %v, want 24 hours from now", replaced["expires_at"])
	}

	for name, k := range map[string]string{"old": old, "new": fresh} {
		if got := fetchFlags(t, srv, k, ""); got.Status != http.StatusOK {
			t.Errorf("%s key during the changeover: status %d, want 200", name, got.Status)
		}
	}
	keys := listKeys(t, srv, c)
	if keys[0]["prefix"] != fresh[:8] || keys[0]["status"] != "active" || keys[1]["status"] != "expiring" {
		t.Errorf("keys after rotating %v, want the new active one first and the old expiring", keys)
	}

	audit := call(t, srv.URL, "GET", "/api/v1/audit?action=sdk_key.rotated", nil, c)
	if items, _ := audit.Body["items"].([]any); len(items) != 1 {
		t.Errorf("audit %s, want one sdk_key.rotated event", audit.Raw)
	}
}

func TestARotatedKeyGets401AfterItsExpiresAt(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	old := shopProdSDKKey(t, srv, c)
	r := rotate(t, srv, c, listKeys(t, srv, c)[0]["id"].(string), map[string]any{"expires_in": 1})
	wantStatus(t, r, http.StatusCreated)
	fresh := r.Body["key"].(string)

	if got := fetchFlags(t, srv, old, ""); got.Status != http.StatusOK {
		t.Fatalf("old key before expires_at: status %d, want 200", got.Status)
	}
	time.Sleep(1200 * time.Millisecond)
	if got := fetchFlags(t, srv, old, ""); got.Status != http.StatusUnauthorized {
		t.Errorf("old key after expires_at: status %d, want 401", got.Status)
	}
	if got := fetchFlags(t, srv, fresh, ""); got.Status != http.StatusOK {
		t.Errorf("new key: status %d, want 200", got.Status)
	}
	if keys := listKeys(t, srv, c); keys[1]["status"] != "expired" {
		t.Errorf("old key status %v, want expired", keys[1]["status"])
	}

	// An expired key can't be rotated again; zero ends a key at once.
	wantProblem(t, rotate(t, srv, c, listKeys(t, srv, c)[1]["id"].(string), nil), http.StatusConflict)
	wantStatus(t, rotate(t, srv, c, listKeys(t, srv, c)[0]["id"].(string), map[string]any{"expires_in": 0}), http.StatusCreated)
	if got := fetchFlags(t, srv, fresh, ""); got.Status != http.StatusUnauthorized {
		t.Errorf("key rotated with expires_in 0: status %d, want 401", got.Status)
	}
}

func TestRotatingAnExpiringKeyKeepsTheEarlierEnd(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	id := listKeys(t, srv, c)[0]["id"].(string)

	first := rotate(t, srv, c, id, map[string]any{"expires_in": 3600})
	wantStatus(t, first, http.StatusCreated)
	again := rotate(t, srv, c, id, map[string]any{"expires_in": 86400})
	wantStatus(t, again, http.StatusCreated)

	end := func(r response) any { return r.Body["replaced"].(map[string]any)["expires_at"] }
	if end(again) != end(first) {
		t.Errorf("second rotation moved expires_at from %v to %v", end(first), end(again))
	}
}

func TestRevokingAKeyStopsItAtOnceAndItCantBeRotated(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	id := listKeys(t, srv, c)[0]["id"].(string)

	// Revoking a key during its changeover ends it at once too.
	wantStatus(t, rotate(t, srv, c, id, nil), http.StatusCreated)
	wantStatus(t, call(t, srv.URL, "DELETE", prodKeys+"/"+id, nil, c), http.StatusNoContent)
	if got := fetchFlags(t, srv, key, ""); got.Status != http.StatusUnauthorized {
		t.Errorf("revoked key: status %d, want 401", got.Status)
	}
	wantProblem(t, rotate(t, srv, c, id, nil), http.StatusConflict)
}

func TestRotationRejectsBadInput(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	id := listKeys(t, srv, c)[0]["id"].(string)

	for _, body := range []any{map[string]any{"expires_in": -1}, map[string]any{"expires_in": 2592001}} {
		wantProblem(t, rotate(t, srv, c, id, body), http.StatusUnprocessableEntity)
	}
	wantProblem(t, rotate(t, srv, c, id, map[string]any{"expires_in": "1h"}), http.StatusBadRequest)
	wantProblem(t, rotate(t, srv, c, id, map[string]any{"grace": 5}), http.StatusBadRequest)
	wantProblem(t, rotate(t, srv, c, "0190c3c0-0000-7000-8000-000000000000", nil), http.StatusNotFound)
	wantProblem(t, rotate(t, srv, c, "not-a-uuid", nil), http.StatusNotFound)
	if keys := listKeys(t, srv, c); len(keys) != 1 || keys[0]["status"] != "active" {
		t.Errorf("keys after refused rotations %v, want the one active key", keys)
	}
}
