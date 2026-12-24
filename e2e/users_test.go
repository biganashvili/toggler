package e2e

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

const memberPassword = "member-password-1"

// linkToken checks a password link response and returns its token.
func linkToken(t *testing.T, r response) string {
	t.Helper()
	link, _ := r.Body["password_link"].(map[string]any)
	url, _ := link["url"].(string)
	prefix := "http://localhost:8080/set-password#token="
	if !strings.HasPrefix(url, prefix) || link["expires_at"] == nil {
		t.Fatalf("password_link = %v, want a %s... URL with expires_at", link, prefix)
	}
	if cc := r.Header.Get("Cache-Control"); cc != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store: the response carries a one-time link", cc)
	}
	return strings.TrimPrefix(url, prefix)
}

func setPassword(t *testing.T, srv *servertest.Server, token, password string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/auth/set-password", map[string]string{"token": token, "password": password}, nil)
}

// createUser has the admin create a user and returns the user's id and
// password link token.
func createUser(t *testing.T, srv *servertest.Server, admin *http.Cookie, email, role string) (id, token string) {
	t.Helper()
	r := mustCreate(t, srv, admin, "/api/v1/users", map[string]any{"email": email, "role": role})
	return r.Body["id"].(string), linkToken(t, r)
}

// newUser creates a user who has set memberPassword and signed in.
func newUser(t *testing.T, srv *servertest.Server, admin *http.Cookie, email, role string) (id string, c *http.Cookie) {
	t.Helper()
	id, token := createUser(t, srv, admin, email, role)
	wantStatus(t, setPassword(t, srv, token, memberPassword), http.StatusNoContent)
	return id, login(t, srv, email, memberPassword)
}

func TestAnAdminCreatesAUserWhoSetsTheirPasswordThroughTheLink(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))

	r := mustCreate(t, srv, admin, "/api/v1/users", map[string]any{"email": "Dana@Example.com", "role": "member"})
	if r.Body["email"] != "dana@example.com" || r.Body["role"] != "member" {
		t.Errorf("created %s, want dana@example.com as member", r.Raw)
	}
	token := linkToken(t, r)
	// No password yet: nothing to sign in with.
	wantProblem(t, attemptLogin(t, srv, "dana@example.com", memberPassword), http.StatusUnauthorized)

	wantProblem(t, setPassword(t, srv, token, "short"), http.StatusUnprocessableEntity)
	wantStatus(t, setPassword(t, srv, token, memberPassword), http.StatusNoContent)
	c := login(t, srv, "dana@example.com", memberPassword)
	me := call(t, srv.URL, "GET", "/api/v1/me", nil, c)
	if me.Body["role"] != "member" {
		t.Errorf("/me = %s, want role member", me.Raw)
	}

	// The link works once.
	wantProblem(t, setPassword(t, srv, token, "another-password-2"), http.StatusBadRequest)
	wantProblem(t, setPassword(t, srv, "not-a-token", memberPassword), http.StatusBadRequest)
}

func TestCreatingAUserRejectsBadInput(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	createUser(t, srv, admin, "dana@example.com", "member")

	for _, tc := range []struct {
		body   map[string]any
		status int
	}{
		{map[string]any{"email": "DANA@example.com", "role": "member"}, http.StatusConflict},
		{map[string]any{"email": "not an email", "role": "member"}, http.StatusUnprocessableEntity},
		{map[string]any{"email": "eve@example.com", "role": "owner"}, http.StatusUnprocessableEntity},
		{map[string]any{"email": "eve@example.com", "role": "member", "password": "x"}, http.StatusBadRequest},
	} {
		wantProblem(t, call(t, srv.URL, "POST", "/api/v1/users", tc.body, admin), tc.status)
	}
}

func TestMembersManageFlagsButNotUsersOrSDKKeys(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, admin)
	adminID := call(t, srv.URL, "GET", "/api/v1/me", nil, admin).Body["id"].(string)
	_, member := newUser(t, srv, admin, "dana@example.com", "member")

	// Projects, environments, flags and values: allowed.
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"POST", "/api/v1/projects", map[string]any{"key": "blog"}},
		{"GET", "/api/v1/projects", nil},
		{"PATCH", "/api/v1/projects/shop", map[string]any{"name": "Web shop"}},
		{"POST", "/api/v1/projects/shop/environments", map[string]any{"key": "staging"}},
		{"PATCH", "/api/v1/projects/shop/environments/staging", map[string]any{"position": 1}},
		{"POST", "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false}},
		{"PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod", map[string]any{"value": true, "expected_revision": 1}},
		{"POST", "/api/v1/projects/shop/flags/new-checkout/archive", nil},
		{"GET", "/api/v1/projects/shop/flags?archived=true", nil},
	} {
		if r := call(t, srv.URL, req.method, req.path, req.body, member); r.Status >= 300 {
			t.Errorf("member %s %s = %d, want success: %s", req.method, req.path, r.Status, r.Raw)
		}
	}

	// Users, SDK keys and archiving a project: admin only.
	for _, req := range []struct {
		method, path string
		body         any
	}{
		{"GET", "/api/v1/users", nil},
		{"POST", "/api/v1/users", map[string]any{"email": "eve@example.com", "role": "admin"}},
		{"PATCH", "/api/v1/users/" + adminID, map[string]any{"disabled": true}},
		{"POST", "/api/v1/users/" + adminID + "/reset-password", nil},
		{"GET", "/api/v1/projects/shop/environments/prod/sdk-keys", nil},
		{"POST", "/api/v1/projects/shop/environments/prod/sdk-keys", nil},
		{"POST", "/api/v1/projects/shop/environments/prod/sdk-keys/" + adminID + "/rotate", nil},
		{"DELETE", "/api/v1/projects/shop/environments/prod/sdk-keys/" + adminID, nil},
		{"POST", "/api/v1/projects/blog/archive", nil},
	} {
		wantProblem(t, call(t, srv.URL, req.method, req.path, req.body, member), http.StatusForbidden)
	}
}

func editUser(t *testing.T, srv *servertest.Server, admin *http.Cookie, id string, body map[string]any) response {
	t.Helper()
	return call(t, srv.URL, "PATCH", "/api/v1/users/"+id, body, admin)
}

func TestADisabledUserCannotSignInAndTheirSessionsEnd(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	id, member := newUser(t, srv, admin, "dana@example.com", "member")

	r := editUser(t, srv, admin, id, map[string]any{"disabled": true})
	wantStatus(t, r, http.StatusOK)
	if r.Body["disabled_at"] == nil {
		t.Errorf("disabled user = %s, want disabled_at set", r.Raw)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, member), http.StatusUnauthorized)
	wantProblem(t, attemptLogin(t, srv, "dana@example.com", memberPassword), http.StatusUnauthorized)

	// Enabling again needs a new sign-in: the old sessions ended for good.
	wantStatus(t, editUser(t, srv, admin, id, map[string]any{"disabled": false}), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, member), http.StatusUnauthorized)
	login(t, srv, "dana@example.com", memberPassword)
}

func TestARoleChangeTakesEffectOnTheNextRequest(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	id, member := newUser(t, srv, admin, "dana@example.com", "member")
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/users", nil, member), http.StatusForbidden)

	r := editUser(t, srv, admin, id, map[string]any{"role": "admin"})
	wantStatus(t, r, http.StatusOK)
	if r.Body["role"] != "admin" {
		t.Errorf("edited user = %s, want role admin", r.Raw)
	}
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/users", nil, member), http.StatusOK)

	wantProblem(t, editUser(t, srv, admin, id, map[string]any{"role": "owner"}), http.StatusUnprocessableEntity)
	wantProblem(t, editUser(t, srv, admin, "00000000-0000-0000-0000-000000000000", map[string]any{"role": "member"}), http.StatusNotFound)
	wantProblem(t, editUser(t, srv, admin, "not-a-uuid", map[string]any{"role": "member"}), http.StatusNotFound)
}

func TestTheLastEnabledAdminCannotBeDemotedOrDisabled(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	adminID := call(t, srv.URL, "GET", "/api/v1/me", nil, admin).Body["id"].(string)

	wantProblem(t, editUser(t, srv, admin, adminID, map[string]any{"role": "member"}), http.StatusConflict)
	wantProblem(t, editUser(t, srv, admin, adminID, map[string]any{"disabled": true}), http.StatusConflict)

	// A disabled admin doesn't count.
	otherID, _ := newUser(t, srv, admin, "eve@example.com", "admin")
	wantStatus(t, editUser(t, srv, admin, otherID, map[string]any{"disabled": true}), http.StatusOK)
	wantProblem(t, editUser(t, srv, admin, adminID, map[string]any{"role": "member"}), http.StatusConflict)

	// With another enabled admin, either may step down.
	wantStatus(t, editUser(t, srv, admin, otherID, map[string]any{"disabled": false}), http.StatusOK)
	wantStatus(t, editUser(t, srv, admin, adminID, map[string]any{"role": "member"}), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/users", nil, admin), http.StatusForbidden)
}

func resetPassword(t *testing.T, srv *servertest.Server, admin *http.Cookie, id string) string {
	t.Helper()
	r := call(t, srv.URL, "POST", "/api/v1/users/"+id+"/reset-password", nil, admin)
	wantStatus(t, r, http.StatusOK)
	return linkToken(t, r)
}

func TestAResetStopsTheOldPasswordAndSessionsAtOnce(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	id, member := newUser(t, srv, admin, "dana@example.com", "member")

	first := resetPassword(t, srv, admin, id)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, member), http.StatusUnauthorized)
	wantProblem(t, attemptLogin(t, srv, "dana@example.com", memberPassword), http.StatusUnauthorized)

	// A newer link replaces the older one.
	second := resetPassword(t, srv, admin, id)
	wantProblem(t, setPassword(t, srv, first, "new-password-123"), http.StatusBadRequest)
	wantStatus(t, setPassword(t, srv, second, "new-password-123"), http.StatusNoContent)
	login(t, srv, "dana@example.com", "new-password-123")

	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/users/00000000-0000-0000-0000-000000000000/reset-password", nil, admin), http.StatusNotFound)
}

func TestPasswordLinksExpire(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t).With("PASSWORD_LINK_TTL", "1s"))
	_, token := createUser(t, srv, admin, "dana@example.com", "member")

	time.Sleep(1100 * time.Millisecond)
	wantProblem(t, setPassword(t, srv, token, memberPassword), http.StatusBadRequest)
}

func TestADisabledUsersLinkIsRefused(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	id, token := createUser(t, srv, admin, "dana@example.com", "member")
	wantStatus(t, editUser(t, srv, admin, id, map[string]any{"disabled": true}), http.StatusOK)
	wantProblem(t, setPassword(t, srv, token, memberPassword), http.StatusBadRequest)

	// Enabling the user again doesn't bring the link back.
	wantStatus(t, editUser(t, srv, admin, id, map[string]any{"disabled": false}), http.StatusOK)
	wantProblem(t, setPassword(t, srv, token, memberPassword), http.StatusBadRequest)
}

func TestUserChangesAreAuditedWithoutSecrets(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	id, _ := newUser(t, srv, admin, "dana@example.com", "member")
	wantStatus(t, editUser(t, srv, admin, id, map[string]any{"role": "admin"}), http.StatusOK)
	resetPassword(t, srv, admin, id)

	for action, by := range map[string]string{
		"user.created": adminEmail, "user.password_set": "dana@example.com",
		"user.updated": adminEmail, "user.password_reset": adminEmail,
	} {
		rows := auditRows(t, env["DATABASE_URL"], action)
		if len(rows) != 1 || rows[0].ActorDisplay != by {
			t.Errorf("audit %s = %+v, want one row by %s", action, rows, by)
			continue
		}
		if strings.Contains(string(rows[0].After), "token") || strings.Contains(string(rows[0].After), "password") {
			t.Errorf("audit %s records a secret: %s", action, rows[0].After)
		}
	}
	if rows := auditRows(t, env["DATABASE_URL"], "user.updated"); len(rows) == 1 &&
		(string(rows[0].Before) != `{"role": "member", "disabled": false}` || string(rows[0].After) != `{"role": "admin", "disabled": false}`) {
		t.Errorf("user.updated before %s after %s, want member → admin", rows[0].Before, rows[0].After)
	}
}

func TestUsersAreListedByEmail(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	createUser(t, srv, admin, "zoe@example.com", "member")
	createUser(t, srv, admin, "bob@example.com", "admin")

	r := call(t, srv.URL, "GET", "/api/v1/users?limit=2", nil, admin)
	wantStatus(t, r, http.StatusOK)
	var emails []string
	for _, u := range r.Body["items"].([]any) {
		emails = append(emails, u.(map[string]any)["email"].(string))
	}
	if strings.Join(emails, ",") != "admin@example.com,bob@example.com" || r.Body["next_cursor"] == nil {
		t.Fatalf("first page %v (next %v), want admin@, bob@ and a next page", emails, r.Body["next_cursor"])
	}
	r = call(t, srv.URL, "GET", "/api/v1/users?limit=2&cursor="+r.Body["next_cursor"].(string), nil, admin)
	wantStatus(t, r, http.StatusOK)
	if items := r.Body["items"].([]any); len(items) != 1 || items[0].(map[string]any)["email"] != "zoe@example.com" || r.Body["next_cursor"] != nil {
		t.Errorf("second page = %s, want only zoe@ and no next page", r.Raw)
	}
}

func TestTwoAdminsDemotingEachOtherAtOnceLeaveOneAdmin(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	adminID := call(t, srv.URL, "GET", "/api/v1/me", nil, admin).Body["id"].(string)
	otherID, other := newUser(t, srv, admin, "eve@example.com", "admin")

	for round := range 30 {
		demotions := []<-chan response{
			goCall(t, srv.URL, "PATCH", "/api/v1/users/"+otherID, map[string]any{"role": "member"}, admin),
			goCall(t, srv.URL, "PATCH", "/api/v1/users/"+adminID, map[string]any{"role": "member"}, other),
		}
		statuses := map[int]int{}
		for _, d := range demotions {
			statuses[(<-d).Status]++
		}
		// Whichever went first wins. The other is refused: 409 if both got
		// past sign-in (the last-admin guard), 403 if its sender was already
		// demoted. Never a failure, and never both.
		if statuses[http.StatusOK] != 1 || statuses[http.StatusConflict]+statuses[http.StatusForbidden] != 1 {
			t.Fatalf("round %d: statuses %v, want one 200 and one 409 or 403", round, statuses)
		}
		// Promote whoever was demoted again, through the remaining admin.
		for _, c := range []*http.Cookie{admin, other} {
			for _, id := range []string{adminID, otherID} {
				call(t, srv.URL, "PATCH", "/api/v1/users/"+id, map[string]any{"role": "admin"}, c)
			}
		}
	}
}
