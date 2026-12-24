package e2e

import (
	"context"
	"crypto/sha256"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// createToken creates an API token named name as c and returns the 201
// response.
func createToken(t *testing.T, srv *servertest.Server, c *http.Cookie, body map[string]any) response {
	t.Helper()
	return mustCreate(t, srv, c, "/api/v1/tokens", body)
}

// listTokens returns c's API tokens as listed.
func listTokens(t *testing.T, srv *servertest.Server, c *http.Cookie) []map[string]any {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/tokens", nil, c)
	wantStatus(t, r, http.StatusOK)
	var out []map[string]any
	for _, it := range r.Body["items"].([]any) {
		out = append(out, it.(map[string]any))
	}
	return out
}

func TestATokenIsShownOnceStoredHashedAndActsAsItsOwner(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	dana, member := newUser(t, srv, admin, "dana@example.com", "member")

	r := createToken(t, srv, member, map[string]any{"name": " CI deploys "})
	if r.Header.Get("Cache-Control") != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store: the body holds the plain token", r.Header.Get("Cache-Control"))
	}
	token, _ := r.Body["token"].(string)
	if !strings.HasPrefix(token, "fft_") || len(token) < 40 || r.Body["prefix"] != token[:8] {
		t.Fatalf("created %s, want an fft_ token with its first 8 characters as prefix", r.Raw)
	}
	if r.Body["name"] != "CI deploys" || r.Body["expires_at"] != nil || r.Body["last_used_at"] != nil || r.Body["status"] != "active" {
		t.Errorf("created %s, want CI deploys, active, never expiring, never used", r.Raw)
	}

	// Only the SHA-256 is stored.
	var stored []byte
	sum := sha256.Sum256([]byte(token))
	if err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		`SELECT token_hash FROM api_tokens WHERE id = $1`, r.Body["id"]).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	if string(stored) != string(sum[:]) {
		t.Error("stored token_hash is not the token's SHA-256")
	}

	// The token is the member: same identity, same permissions.
	me := callWithToken(t, srv.URL, "GET", "/api/v1/me", nil, token)
	wantStatus(t, me, http.StatusOK)
	if me.Body["id"] != dana || me.Body["role"] != "member" {
		t.Errorf("/me through the token = %s, want dana, a member", me.Raw)
	}
	mustCreateWithToken := callWithToken(t, srv.URL, "POST", "/api/v1/projects", map[string]any{"key": "shop"}, token)
	wantStatus(t, mustCreateWithToken, http.StatusCreated)
	wantProblem(t, callWithToken(t, srv.URL, "GET", "/api/v1/users", nil, token), http.StatusForbidden)

	// Listed by prefix only, with when it was last used.
	tokens := listTokens(t, srv, member)
	if len(tokens) != 1 || tokens[0]["id"] != r.Body["id"] || tokens[0]["last_used_at"] == nil {
		t.Fatalf("listed %v, want the one token, used", tokens)
	}
	if _, ok := tokens[0]["token"]; ok {
		t.Fatalf("a listed token carries the plain token: %v", tokens[0])
	}
	// Everyone sees only their own tokens.
	if others := listTokens(t, srv, admin); len(others) != 0 {
		t.Errorf("the admin lists %v, want none of dana's", others)
	}
}

func TestATokensChangesAreAuditedWithTheTokenAsActor(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	shopProdSDKKey(t, srv, admin)
	created := createToken(t, srv, admin, map[string]any{"name": "terraform"})
	token := created.Body["token"].(string)

	wantStatus(t, callWithToken(t, srv.URL, "POST", "/api/v1/projects/shop/flags", map[string]any{"key": "dark-mode", "type": "boolean", "value": false}, token), http.StatusCreated)

	var actorType, actorID, display string
	if err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		`SELECT actor_type, actor_id::text, actor_display FROM audit_events WHERE action = 'flag.created'`).Scan(&actorType, &actorID, &display); err != nil {
		t.Fatal(err)
	}
	if actorType != "api_token" || actorID != created.Body["id"] || display != adminEmail {
		t.Errorf("flag.created by %s %s (%s), want the token %v, shown as its owner", actorType, actorID, display, created.Body["id"])
	}
	// The audit API shows it, and filtering by the owner finds it.
	r := call(t, srv.URL, "GET", "/api/v1/audit?action=flag.created&actor="+adminEmail, nil, admin)
	wantStatus(t, r, http.StatusOK)
	items := r.Body["items"].([]any)
	if len(items) != 1 || items[0].(map[string]any)["actor"].(map[string]any)["type"] != "api_token" {
		t.Errorf("audit = %s, want the flag.created event by the token", r.Raw)
	}

	if rows := auditRows(t, env["DATABASE_URL"], "api_token.created"); len(rows) != 1 || rows[0].ActorType != "user" ||
		!strings.Contains(string(rows[0].After), `"name": "terraform"`) || strings.Contains(string(rows[0].After), token) {
		t.Errorf("api_token.created = %+v, want one by the user, naming the token and never holding it", rows)
	}
}

func TestATokenFollowsItsOwnersApprovalRules(t *testing.T) {
	srv, _, member, _ := protectedShop(t, servertest.DefaultEnv(t), 1)
	token := createToken(t, srv, member, map[string]any{"name": "ci"}).Body["token"].(string)

	// A protected environment takes a change request, not a change.
	r := callWithToken(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod",
		map[string]any{"value": true, "expected_revision": 1, "comment": "launch"}, token)
	wantStatus(t, r, http.StatusAccepted)
	if r.Body["requested_by"].(map[string]any)["email"] != "dana@example.com" {
		t.Errorf("requested by %v, want dana, the token's owner", r.Body["requested_by"])
	}
	// The token counts as its owner: no approving your own request through it.
	path := "/api/v1/change-requests/" + r.Body["id"].(string)
	wantProblem(t, callWithToken(t, srv.URL, "POST", path+"/approve", nil, token), http.StatusForbidden)
	wantProblem(t, call(t, srv.URL, "POST", path+"/approve", nil, member), http.StatusForbidden)
	// Nor emergency changes, which are for admins.
	wantProblem(t, callWithToken(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod?emergency=true",
		map[string]any{"value": true, "expected_revision": 1, "reason": "outage"}, token), http.StatusForbidden)
}

func TestRevokedExpiredAndDisabledOwnersTokensGet401(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	danaID, member := newUser(t, srv, admin, "dana@example.com", "member")
	me := func(token string) response { return callWithToken(t, srv.URL, "GET", "/api/v1/me", nil, token) }

	revoked := createToken(t, srv, member, map[string]any{"name": "revoked"})
	wantStatus(t, me(revoked.Body["token"].(string)), http.StatusOK)
	path := "/api/v1/tokens/" + revoked.Body["id"].(string)
	wantProblem(t, call(t, srv.URL, "DELETE", path, nil, admin), http.StatusNotFound) // not the admin's
	wantStatus(t, call(t, srv.URL, "DELETE", path, nil, member), http.StatusNoContent)
	wantStatus(t, call(t, srv.URL, "DELETE", path, nil, member), http.StatusNoContent) // again: nothing to do
	wantProblem(t, me(revoked.Body["token"].(string)), http.StatusUnauthorized)
	wantProblem(t, call(t, srv.URL, "DELETE", "/api/v1/tokens/not-a-uuid", nil, member), http.StatusNotFound)

	expiring := createToken(t, srv, member, map[string]any{"name": "short", "expires_in": 1})
	if expiring.Body["expires_at"] == nil {
		t.Fatalf("created %s, want an expires_at", expiring.Raw)
	}
	wantStatus(t, me(expiring.Body["token"].(string)), http.StatusOK)
	time.Sleep(1100 * time.Millisecond)
	wantProblem(t, me(expiring.Body["token"].(string)), http.StatusUnauthorized)

	states := map[string]any{}
	for _, tok := range listTokens(t, srv, member) {
		states[tok["name"].(string)] = tok["status"]
	}
	if states["revoked"] != "revoked" || states["short"] != "expired" {
		t.Errorf("listed states %v, want revoked and expired", states)
	}

	// Disabling the owner stops their tokens; enabling them again restores them.
	live := createToken(t, srv, member, map[string]any{"name": "live"}).Body["token"].(string)
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/users/"+danaID, map[string]any{"disabled": true}, admin), http.StatusOK)
	wantProblem(t, me(live), http.StatusUnauthorized)
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/users/"+danaID, map[string]any{"disabled": false}, admin), http.StatusOK)
	wantStatus(t, me(live), http.StatusOK)
}

func TestTheAuthorizationHeaderAloneDecides(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	sdkKey := shopProdSDKKey(t, srv, admin)

	for name, header := range map[string]string{
		"unknown token":  "Bearer fft_unknownunknownunknownunknownunknown0000",
		"an SDK key":     "Bearer " + sdkKey,
		"another scheme": "Basic YWRtaW46cGFzc3dvcmQ=",
		"empty bearer":   "Bearer ",
		"no scheme":      "fft_x",
	} {
		t.Run(name, func(t *testing.T) {
			// A valid session cookie doesn't rescue a bad Authorization header.
			r, err := send(srv.URL, "GET", "/api/v1/me", nil, admin, map[string]string{"Authorization": header})
			if err != nil {
				t.Fatal(err)
			}
			wantProblem(t, r, http.StatusUnauthorized)
		})
	}
}

func TestATokenCannotCreateTokensButCanListAndRevokeThem(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	created := createToken(t, srv, admin, map[string]any{"name": "bot"})
	token := created.Body["token"].(string)

	wantProblem(t, callWithToken(t, srv.URL, "POST", "/api/v1/tokens", map[string]any{"name": "successor"}, token), http.StatusForbidden)

	r := callWithToken(t, srv.URL, "GET", "/api/v1/tokens", nil, token)
	wantStatus(t, r, http.StatusOK)
	if items := r.Body["items"].([]any); len(items) != 1 {
		t.Errorf("listed %s through the token, want its one token", r.Raw)
	}
	// It can revoke itself, which is audited with the token as actor.
	wantStatus(t, callWithToken(t, srv.URL, "DELETE", "/api/v1/tokens/"+created.Body["id"].(string), nil, token), http.StatusNoContent)
	wantProblem(t, callWithToken(t, srv.URL, "GET", "/api/v1/tokens", nil, token), http.StatusUnauthorized)
}

func TestATokenNeedsANameAndASensibleExpiry(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	for _, body := range []map[string]any{
		{"name": "  "},
		{"name": strings.Repeat("x", 101)},
		{"name": "ok", "expires_in": 0},
		{"name": "ok", "expires_in": 157680001},
	} {
		wantProblem(t, call(t, srv.URL, "POST", "/api/v1/tokens", body, admin), http.StatusUnprocessableEntity)
	}
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/tokens", map[string]any{"name": "ok", "scopes": []string{"all"}}, admin), http.StatusBadRequest)
	r := createToken(t, srv, admin, map[string]any{"name": "a year", "expires_in": 365 * 24 * 3600})
	exp, err := time.Parse(time.RFC3339, r.Body["expires_at"].(string))
	if err != nil || time.Until(exp) < 364*24*time.Hour || time.Until(exp) > 366*24*time.Hour {
		t.Errorf("expires_at = %v, want a year from now", r.Body["expires_at"])
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/tokens", nil, nil), http.StatusUnauthorized)
}
