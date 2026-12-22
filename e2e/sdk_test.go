package e2e

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// adminSession starts a server with an admin and returns it with their cookie.
func adminSession(t *testing.T, env servertest.Env) (*servertest.Server, *http.Cookie) {
	t.Helper()
	srv := startWithAdmin(t, env)
	return srv, login(t, srv, adminEmail, adminPassword)
}

// mustCreate POSTs body to path as the admin and returns the 201 response.
func mustCreate(t *testing.T, srv *servertest.Server, c *http.Cookie, path string, body any) response {
	t.Helper()
	r := call(t, srv.URL, "POST", path, body, c)
	wantStatus(t, r, http.StatusCreated)
	return r
}

// shopProd creates project "shop" with environment "prod" and returns an SDK
// key for prod.
func shopProdSDKKey(t *testing.T, srv *servertest.Server, c *http.Cookie) string {
	t.Helper()
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop", "name": "Shop"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "prod", "name": "Production"})
	r := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil)
	key, _ := r.Body["key"].(string)
	if key == "" {
		t.Fatalf("SDK key response has no key: %s", r.Raw)
	}
	return key
}

// sdkResponse is a GET /sdk/v1/flags exchange.
type sdkResponse struct {
	Status int
	ETag   string
	Header http.Header
	Raw    []byte
}

// fetchFlags calls GET /sdk/v1/flags with an SDK key and an optional ETag.
func fetchFlags(t *testing.T, srv *servertest.Server, sdkKey, ifNoneMatch string) sdkResponse {
	t.Helper()
	req, err := http.NewRequest("GET", srv.URL+"/sdk/v1/flags", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+sdkKey)
	if ifNoneMatch != "" {
		req.Header.Set("If-None-Match", ifNoneMatch)
	}
	resp, err := servertest.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	return sdkResponse{Status: resp.StatusCode, ETag: resp.Header.Get("ETag"), Header: resp.Header, Raw: raw}
}

func TestAFlagReachesTheSDK(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags",
		map[string]any{"key": "new-checkout", "name": "New checkout", "type": "boolean", "value": true})

	r := fetchFlags(t, srv, key, "")

	if r.Status != http.StatusOK {
		t.Fatalf("status = %d, want 200; body: %s", r.Status, r.Raw)
	}
	var got map[string]any
	if err := json.Unmarshal(r.Raw, &got); err != nil {
		t.Fatalf("body is not JSON: %s", r.Raw)
	}
	flags, _ := got["flags"].(map[string]any)
	flag, _ := flags["new-checkout"].(map[string]any)
	if got["environment"] != "prod" || flag["type"] != "boolean" || flag["value"] != true || len(flags) != 1 {
		t.Fatalf("body = %s, want environment prod with new-checkout boolean true", r.Raw)
	}
	if v, ok := got["version"].(float64); !ok || v < 1 {
		t.Fatalf("version = %v, want a positive number", got["version"])
	}
}

func TestUnchangedFlagsGet304AndAChangeGetsANewETag(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)

	first := fetchFlags(t, srv, key, "")
	if first.Status != http.StatusOK || first.ETag == "" || first.Header.Get("Cache-Control") != "no-cache" {
		t.Fatalf("first fetch: status %d, ETag %q, Cache-Control %q; want 200 with an ETag and no-cache",
			first.Status, first.ETag, first.Header.Get("Cache-Control"))
	}
	if r := fetchFlags(t, srv, key, first.ETag); r.Status != http.StatusNotModified || len(r.Raw) != 0 {
		t.Fatalf("matching If-None-Match: status %d with %d body bytes, want 304 and no body", r.Status, len(r.Raw))
	}

	mustCreate(t, srv, c, "/api/v1/projects/shop/flags",
		map[string]any{"key": "new-checkout", "type": "boolean", "value": false})

	after := fetchFlags(t, srv, key, first.ETag)
	if after.Status != http.StatusOK || after.ETag == first.ETag {
		t.Fatalf("after a change: status %d, ETag %q (was %q); want 200 and a new ETag", after.Status, after.ETag, first.ETag)
	}
}

func TestUnknownAndRevokedKeysGet401(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	other := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil)
	otherKey, _ := other.Body["key"].(string)

	for name, k := range map[string]string{"unknown": "ffs_not-a-real-key", "empty": ""} {
		if r := fetchFlags(t, srv, k, ""); r.Status != http.StatusUnauthorized {
			t.Errorf("%s key: status %d, want 401", name, r.Status)
		}
	}

	revoke := call(t, srv.URL, "DELETE", fmt.Sprintf("/api/v1/projects/shop/environments/prod/sdk-keys/%s", other.Body["id"]), nil, c)
	wantStatus(t, revoke, http.StatusNoContent)

	if r := fetchFlags(t, srv, otherKey, ""); r.Status != http.StatusUnauthorized {
		t.Errorf("revoked key: status %d, want 401", r.Status)
	}
	if r := fetchFlags(t, srv, key, ""); r.Status != http.StatusOK {
		t.Errorf("the environment's other key: status %d, want 200", r.Status)
	}
}

func TestSDKKeysAreStoredOnlyAsSHA256Hashes(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)

	var hash []byte
	var prefix string
	err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		"SELECT key_hash, prefix FROM sdk_keys").Scan(&hash, &prefix)
	if err != nil {
		t.Fatal(err)
	}
	want := sha256.Sum256([]byte(key))
	if !bytes.Equal(hash, want[:]) {
		t.Error("stored key_hash is not the SHA-256 of the key")
	}
	if len(prefix) >= len(key)/2 || !strings.HasPrefix(key, prefix) {
		t.Errorf("stored prefix %q reveals too much of the key, or isn't its start", prefix)
	}
}

func TestSnapshotsAreLoadedAtBoot(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})
	before := fetchFlags(t, srv, key, "")
	srv.Stop(t)

	restarted := servertest.Start(t, env)

	after := fetchFlags(t, restarted, key, "")
	if after.Status != http.StatusOK || string(after.Raw) != string(before.Raw) || after.ETag != before.ETag {
		t.Fatalf("after restart: %d %s (ETag %s); want the same 200 body and ETag as before: %s (%s)",
			after.Status, after.Raw, after.ETag, before.Raw, before.ETag)
	}
}

func TestSDKServesWithoutPostgres(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})
	before := fetchFlags(t, srv, key, "")

	servertest.CutOffDatabase(t, env["DATABASE_URL"])

	if r := call(t, srv.URL, "GET", "/api/v1/me", nil, c); r.Status != http.StatusInternalServerError {
		t.Fatalf("admin API with the database cut off: status %d, want 500 (proves the cut-off works)", r.Status)
	}
	after := fetchFlags(t, srv, key, "")
	if after.Status != http.StatusOK || string(after.Raw) != string(before.Raw) {
		t.Fatalf("SDK with the database cut off: %d %s, want 200 %s", after.Status, after.Raw, before.Raw)
	}
	if r := fetchFlags(t, srv, key, before.ETag); r.Status != http.StatusNotModified {
		t.Fatalf("SDK 304 with the database cut off: status %d", r.Status)
	}
}
