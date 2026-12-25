package e2e

import (
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/servertest"
)

const scimUsers = "/api/v1/scim/v2/Users"

// scimClient is an identity provider's side of user provisioning.
type scimClient struct {
	srv   *servertest.Server
	token string
}

func withSCIM(t *testing.T) (*servertest.Server, *http.Cookie, scimClient) {
	t.Helper()
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SCIM, license.SSO))
	r := call(t, srv.URL, "POST", "/api/v1/scim/token", nil, admin)
	wantStatus(t, r, http.StatusCreated)
	return srv, admin, scimClient{srv, r.Body["plain_token"].(string)}
}

func (c scimClient) do(t *testing.T, method, path string, body any) response {
	t.Helper()
	r, err := send(c.srv.URL, method, path, body, nil, map[string]string{
		"Authorization": "Bearer " + c.token, "Content-Type": "application/scim+json",
	})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (c scimClient) create(t *testing.T, body map[string]any) (id string) {
	t.Helper()
	r := c.do(t, "POST", scimUsers, body)
	wantStatus(t, r, http.StatusCreated)
	id = r.Body["id"].(string)
	if want := "http://localhost:8080" + scimUsers + "/" + id; r.Header.Get("Location") != want {
		t.Errorf("Location = %q, want %q", r.Header.Get("Location"), want)
	}
	return id
}

// find is the ids of the users a filter matches.
func (c scimClient) find(t *testing.T, filter string) []string {
	t.Helper()
	r := c.do(t, "GET", scimUsers+"?filter="+url.QueryEscape(filter), nil)
	wantStatus(t, r, http.StatusOK)
	ids := []string{}
	for _, u := range r.Body["Resources"].([]any) {
		ids = append(ids, u.(map[string]any)["id"].(string))
	}
	return ids
}

func (c scimClient) patch(t *testing.T, id string, ops ...map[string]any) response {
	t.Helper()
	return c.do(t, "PATCH", scimUsers+"/"+id, map[string]any{
		"schemas": []string{"urn:ietf:params:scim:api:messages:2.0:PatchOp"}, "Operations": ops,
	})
}

func op(op, path string, value any) map[string]any {
	m := map[string]any{"op": op, "value": value}
	if path != "" {
		m["path"] = path
	}
	return m
}

func wantSCIMError(t *testing.T, r response, status int, kind string) {
	t.Helper()
	got, _ := r.Body["scimType"].(string)
	if r.Status != status || got != kind || !strings.HasPrefix(r.Header.Get("Content-Type"), "application/scim+json") {
		t.Errorf("%d %s, want the SCIM error %d %q", r.Status, r.Raw, status, kind)
	}
}

// mainEmail is the email of the SCIM user in r.
func mainEmail(r response) any {
	return r.Body["emails"].([]any)[0].(map[string]any)["value"]
}

func adminView(t *testing.T, srv *servertest.Server, admin *http.Cookie, id string) map[string]any {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/users", nil, admin)
	wantStatus(t, r, http.StatusOK)
	for _, u := range r.Body["items"].([]any) {
		if u := u.(map[string]any); u["id"] == id {
			return u
		}
	}
	t.Fatalf("no user %s in %s", id, r.Raw)
	return nil
}

func TestSCIMAnswers402WithoutALicense(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/scim/token"}, {"POST", "/api/v1/scim/token"}, {"DELETE", "/api/v1/scim/token"},
		{"GET", scimUsers}, {"POST", scimUsers}, {"GET", scimUsers + "/x"}, {"PUT", scimUsers + "/x"},
		{"PATCH", scimUsers + "/x"}, {"DELETE", scimUsers + "/x"},
		{"GET", "/api/v1/scim/v2/ServiceProviderConfig"}, {"GET", "/api/v1/scim/v2/ResourceTypes"}, {"GET", "/api/v1/scim/v2/Schemas"},
	} {
		wantProblem(t, call(t, srv.URL, c.method, c.path, nil, admin), http.StatusPaymentRequired)
	}
}

func TestOnlyTheSCIMTokenOpensSCIMAndNothingElse(t *testing.T) {
	srv, admin, c := withSCIM(t)
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	personal := createToken(t, srv, admin, map[string]any{"name": "ci"}).Body["token"].(string)

	for _, m := range []string{"GET", "POST", "DELETE"} {
		wantProblem(t, call(t, srv.URL, m, "/api/v1/scim/token", nil, member), http.StatusForbidden)
		wantProblem(t, call(t, srv.URL, m, "/api/v1/scim/token", nil, nil), http.StatusUnauthorized)
	}
	wantProblem(t, callWithToken(t, srv.URL, "POST", "/api/v1/scim/token", nil, personal), http.StatusForbidden)
	// An admin's session or API token is not the SCIM token, nor the reverse.
	wantSCIMError(t, call(t, srv.URL, "GET", scimUsers, nil, admin), http.StatusUnauthorized, "")
	wantSCIMError(t, scimClient{srv, personal}.do(t, "GET", scimUsers, nil), http.StatusUnauthorized, "")
	wantProblem(t, callWithToken(t, srv.URL, "GET", "/api/v1/users", nil, c.token), http.StatusUnauthorized)

	wantStatus(t, c.do(t, "GET", scimUsers, nil), http.StatusOK)
	r := call(t, srv.URL, "GET", "/api/v1/scim/token", nil, admin)
	tok, _ := r.Body["token"].(map[string]any)
	if r.Body["base_url"] != "http://localhost:8080/api/v1/scim/v2" || tok["last_used_at"] == nil || !strings.HasPrefix(c.token, tok["prefix"].(string)) {
		t.Errorf("settings = %s", r.Raw)
	}
	log := call(t, srv.URL, "GET", "/api/v1/audit", nil, admin)
	if strings.Contains(r.Raw, c.token) || strings.Contains(log.Raw, c.token) {
		t.Error("the token is shown again")
	}

	// A new token replaces the old one; revoking ends it.
	next := scimClient{srv, call(t, srv.URL, "POST", "/api/v1/scim/token", nil, admin).Body["plain_token"].(string)}
	wantSCIMError(t, c.do(t, "GET", scimUsers, nil), http.StatusUnauthorized, "")
	wantStatus(t, next.do(t, "GET", scimUsers, nil), http.StatusOK)
	wantStatus(t, call(t, srv.URL, "DELETE", "/api/v1/scim/token", nil, admin), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "DELETE", "/api/v1/scim/token", nil, admin), http.StatusNotFound)
	wantSCIMError(t, next.do(t, "GET", scimUsers, nil), http.StatusUnauthorized, "")
	items, _ := auditPage(t, srv, admin, "")
	for _, a := range []string{"scim_token.created", "scim_token.revoked"} {
		if !slices.Contains(actions(items), a) {
			t.Errorf("audit log lacks %s", a)
		}
	}
}

func TestSCIMCreatesMembersAndFindsThem(t *testing.T) {
	srv, admin, c := withSCIM(t)
	id := c.create(t, map[string]any{
		"schemas":  []string{"urn:ietf:params:scim:schemas:core:2.0:User"},
		"userName": "Dana", "externalId": "00u1", "name": map[string]any{"givenName": "Dana"},
		"roles":  []any{map[string]any{"value": "admin"}}, // not the provider's to give
		"emails": []any{map[string]any{"value": "home@example.com", "type": "home"}, map[string]any{"value": "Dana@Example.com", "primary": true}},
	})
	if u := adminView(t, srv, admin, id); u["email"] != "dana@example.com" || u["role"] != "member" || u["disabled_at"] != nil {
		t.Errorf("created %v, want dana@example.com, an enabled member", u)
	}
	r := c.do(t, "GET", scimUsers+"/"+id, nil)
	if r.Body["userName"] != "Dana" || r.Body["externalId"] != "00u1" || r.Body["active"] != true || mainEmail(r) != "dana@example.com" {
		t.Errorf("user = %s", r.Raw)
	}
	off := c.create(t, map[string]any{"userName": "off@example.com", "active": false})
	if u := adminView(t, srv, admin, off); u["disabled_at"] == nil {
		t.Errorf("created %v, want disabled", u)
	}

	adminID := call(t, srv.URL, "GET", "/api/v1/me", nil, admin).Body["id"].(string)
	for filter, want := range map[string][]string{
		`userName eq "dana"`:   {id},
		`USERNAME EQ "DANA"`:   {id},
		`externalId eq "00u1"`: {id},
		`externalId eq ""`:     {},
		`emails[type eq "work"].value eq "Dana@example.com"`: {id},
		`emails.value eq "dana@example.com"`:                 {id},
		`userName eq "nobody"`:                               {},
		`userName eq "` + adminEmail + `"`:                   {adminID}, // here before the provider
	} {
		if got := c.find(t, filter); !slices.Equal(got, want) {
			t.Errorf("%s found %v, want %v", filter, got, want)
		}
	}
	for _, filter := range []string{`userName co "d"`, `title eq "x"`, `userName eq "a" or userName eq "b"`, `userName eq`} {
		wantSCIMError(t, c.do(t, "GET", scimUsers+"?filter="+url.QueryEscape(filter), nil), http.StatusBadRequest, "invalidFilter")
	}

	page := c.do(t, "GET", scimUsers+"?startIndex=2&count=1", nil)
	if page.Body["totalResults"] != 3.0 || page.Body["itemsPerPage"] != 1.0 || page.Body["startIndex"] != 2.0 {
		t.Errorf("page = %s, want the second of 3", page.Raw)
	}
	if r := c.do(t, "GET", scimUsers+"?count=0", nil); r.Body["totalResults"] != 3.0 || len(r.Body["Resources"].([]any)) != 0 {
		t.Errorf("count=0 = %s, want only the total", r.Raw)
	}

	wantSCIMError(t, c.do(t, "GET", scimUsers+"?count=many", nil), http.StatusBadRequest, "invalidValue")
	wantSCIMError(t, c.do(t, "POST", scimUsers, map[string]any{"userName": "dana", "emails": []any{map[string]any{"value": "other@example.com"}}}), http.StatusConflict, "uniqueness")
	wantSCIMError(t, c.do(t, "POST", scimUsers, map[string]any{"userName": adminEmail}), http.StatusConflict, "uniqueness")
	wantSCIMError(t, c.do(t, "POST", scimUsers, map[string]any{"userName": "not-an-email"}), http.StatusBadRequest, "invalidValue")
	wantSCIMError(t, c.do(t, "POST", scimUsers, map[string]any{}), http.StatusBadRequest, "invalidValue")
	wantSCIMError(t, c.do(t, "POST", scimUsers, []any{}), http.StatusBadRequest, "invalidSyntax")
	wantSCIMError(t, c.do(t, "GET", scimUsers+"/nope", nil), http.StatusNotFound, "")

	for _, path := range []string{"ServiceProviderConfig", "ResourceTypes", "Schemas"} {
		wantStatus(t, c.do(t, "GET", "/api/v1/scim/v2/"+path, nil), http.StatusOK)
	}
}

func TestSCIMUpdatesUsers(t *testing.T) {
	srv, admin, c := withSCIM(t)
	id := c.create(t, map[string]any{"userName": "dana@example.com"})
	c.create(t, map[string]any{"userName": "eve@example.com"})

	// The email follows the user name while they are the same.
	r := c.patch(t, id, op("Replace", "userName", "dana.b@example.com"), op("add", "externalId", "e1"), op("replace", "name.givenName", "D"))
	wantStatus(t, r, http.StatusOK)
	if r.Body["userName"] != "dana.b@example.com" || mainEmail(r) != "dana.b@example.com" || r.Body["externalId"] != "e1" {
		t.Errorf("patched = %s", r.Raw)
	}
	r = c.patch(t, id, op("replace", `emails[type eq "work"].value`, "dana@example.com"))
	if r.Body["userName"] != "dana.b@example.com" || mainEmail(r) != "dana@example.com" {
		t.Errorf("patched = %s", r.Raw)
	}
	// Without a path, and leaving the email alone now that it differs.
	r = c.patch(t, id, op("replace", "", map[string]any{"userName": "dana.c@example.com", "active": true}), map[string]any{"op": "remove", "path": "externalId"})
	if r.Body["userName"] != "dana.c@example.com" || mainEmail(r) != "dana@example.com" || r.Body["externalId"] != nil {
		t.Errorf("patched = %s", r.Raw)
	}

	for _, bad := range []struct {
		op   map[string]any
		kind string
	}{
		{op("replace", "active", "maybe"), "invalidValue"},
		{op("replace", "active", nil), "invalidValue"},
		{op("replace", "userName", ""), "invalidValue"},
		{op("replace", "emails", "nope"), "invalidValue"},
		{op("move", "userName", "x"), "invalidSyntax"},
		{map[string]any{"op": "remove", "path": "userName"}, "mutability"},
	} {
		wantSCIMError(t, c.patch(t, id, bad.op), http.StatusBadRequest, bad.kind)
	}
	wantSCIMError(t, c.patch(t, id), http.StatusBadRequest, "invalidSyntax")
	wantSCIMError(t, c.patch(t, id, op("replace", "userName", "EVE@example.com")), http.StatusConflict, "uniqueness")

	// PUT replaces, but doesn't let a disabled user in by not mentioning it.
	wantStatus(t, c.patch(t, id, op("replace", "active", false)), http.StatusOK)
	r = c.do(t, "PUT", scimUsers+"/"+id, map[string]any{"userName": "dana@example.com"})
	wantStatus(t, r, http.StatusOK)
	if r.Body["active"] != false || r.Body["userName"] != "dana@example.com" {
		t.Errorf("replaced = %s", r.Raw)
	}
	if r = c.do(t, "PUT", scimUsers+"/"+id, map[string]any{"userName": "dana@example.com", "active": true}); r.Body["active"] != true {
		t.Errorf("replaced = %s, want active", r.Raw)
	}

	items, _ := auditPage(t, srv, admin, "")
	if actor, _ := items[0]["actor"].(map[string]any); items[0]["action"] != "user.updated" || actor["display"] != "user provisioning (SCIM)" {
		t.Errorf("latest event = %v, want the update by SCIM", items[0])
	}
}

func TestDeactivatingThroughSCIMEndsSessions(t *testing.T) {
	srv, admin, c := withSCIM(t)
	// Someone who was here before is matched by email.
	_, dana := newUser(t, srv, admin, "dana@example.com", "member")
	id := c.find(t, `userName eq "dana@example.com"`)[0]

	wantStatus(t, c.patch(t, id, op("Replace", "active", "False")), http.StatusOK) // as Entra ID says it
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, dana), http.StatusUnauthorized)
	wantProblem(t, attemptLogin(t, srv, "dana@example.com", memberPassword), http.StatusUnauthorized)

	wantStatus(t, c.patch(t, id, op("replace", "active", true)), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, dana), http.StatusUnauthorized)
	login(t, srv, "dana@example.com", memberPassword)

	// The provider can't lock everyone out.
	adminID := call(t, srv.URL, "GET", "/api/v1/me", nil, admin).Body["id"].(string)
	wantSCIMError(t, c.patch(t, adminID, op("replace", "active", false)), http.StatusConflict, "")
	wantSCIMError(t, c.do(t, "DELETE", scimUsers+"/"+adminID, nil), http.StatusConflict, "")
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, admin), http.StatusOK)
}

func TestAUserDeletedThroughSCIMComesBackWithNothing(t *testing.T) {
	srv, admin, c := withSCIM(t)
	p := newIdentityProvider(t)
	wantStatus(t, putOIDC(t, srv, admin, oidcEdit(p)), http.StatusOK)
	id, boss := newUser(t, srv, admin, "boss@example.com", "admin")
	wantIn(t, srv, ssoLogin(t, srv, p, verified("old", "boss@example.com")))
	token := createToken(t, srv, boss, map[string]any{"name": "ci"}).Body["token"].(string)

	wantStatus(t, c.do(t, "DELETE", scimUsers+"/"+id, nil), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, boss), http.StatusUnauthorized)
	wantSCIMError(t, c.do(t, "GET", scimUsers+"/"+id, nil), http.StatusNotFound, "")
	wantSCIMError(t, c.do(t, "DELETE", scimUsers+"/"+id, nil), http.StatusNotFound, "")
	wantSCIMError(t, c.patch(t, id, op("replace", "active", true)), http.StatusNotFound, "")
	if got := c.find(t, `userName eq "boss@example.com"`); len(got) != 0 {
		t.Errorf("found %v after deleting", got)
	}
	if u := adminView(t, srv, admin, id); u["disabled_at"] == nil || u["role"] != "member" {
		t.Errorf("deleted user = %v, want a disabled member", u)
	}
	items, _ := auditPage(t, srv, admin, "")
	if items[0]["action"] != "user.deprovisioned" {
		t.Errorf("latest event = %v, want user.deprovisioned", items[0])
	}

	// The address is given to someone else.
	again := c.create(t, map[string]any{"userName": "boss@example.com", "externalId": "new"})
	if u := adminView(t, srv, admin, again); u["role"] != "member" || u["disabled_at"] != nil {
		t.Errorf("came back as %v, want an enabled member", u)
	}
	wantProblem(t, attemptLogin(t, srv, "boss@example.com", memberPassword), http.StatusUnauthorized)
	wantProblem(t, callWithToken(t, srv.URL, "GET", "/api/v1/me", nil, token), http.StatusUnauthorized)
	wantIn(t, srv, ssoLogin(t, srv, p, verified("new", "boss@example.com")))
	wantOut(t, srv, ssoLogin(t, srv, p, verified("old", "boss@example.com")), "other_identity")
}

func TestSCIMOnlyShutsPeopleOutOnceTheLicenseIsReadOnly(t *testing.T) {
	srv, admin, c := withSCIM(t)
	_, dana := newUser(t, srv, admin, "dana@example.com", "member")
	id := c.find(t, `userName eq "dana@example.com"`)[0]
	eve := c.create(t, map[string]any{"userName": "eve@example.com"})
	mustInstall(t, srv, admin, aLicense(time.Now().Add(-40*day), license.SCIM))

	wantStatus(t, c.do(t, "GET", scimUsers+"/"+id, nil), http.StatusOK)
	wantProblem(t, c.do(t, "POST", scimUsers, map[string]any{"userName": "new@example.com"}), http.StatusPaymentRequired)
	wantProblem(t, c.patch(t, id, op("replace", "userName", "d@example.com")), http.StatusPaymentRequired)
	wantSCIMError(t, scimClient{srv, "ffp_wrong"}.do(t, "DELETE", scimUsers+"/"+eve, nil), http.StatusUnauthorized, "")

	// Disabling works, and does nothing else on the side.
	r := c.do(t, "PUT", scimUsers+"/"+id, map[string]any{"userName": "d@example.com", "active": false})
	wantStatus(t, r, http.StatusOK)
	if r.Body["active"] != false || r.Body["userName"] != "dana@example.com" {
		t.Errorf("disabled = %s, want only active changed", r.Raw)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, dana), http.StatusUnauthorized)
	wantStatus(t, c.patch(t, id, op("replace", "active", false)), http.StatusOK) // a retry
	wantProblem(t, c.patch(t, id, op("replace", "active", true)), http.StatusPaymentRequired)
	wantStatus(t, c.patch(t, eve, op("replace", "active", false)), http.StatusOK)
	wantStatus(t, c.do(t, "DELETE", scimUsers+"/"+eve, nil), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/scim/token", nil, admin), http.StatusPaymentRequired)
}
