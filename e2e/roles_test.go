package e2e

import (
	"net/http"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/servertest"
)

const rolesPath = "/api/v1/roles"

// allowing is a role's grant; an empty project or env means every one.
func allowing(project, env string, permissions ...string) map[string]any {
	g := map[string]any{"project": nil, "environment": nil, "permissions": permissions}
	if project != "" {
		g["project"] = project
	}
	if env != "" {
		g["environment"] = env
	}
	return g
}

func makeRole(t *testing.T, srv *servertest.Server, admin *http.Cookie, name string, grants ...map[string]any) string {
	t.Helper()
	if grants == nil {
		grants = []map[string]any{}
	}
	return mustCreate(t, srv, admin, rolesPath, map[string]any{"name": name, "grants": grants}).Body["id"].(string)
}

func giveRole(t *testing.T, srv *servertest.Server, admin *http.Cookie, role, user string) response {
	t.Helper()
	return call(t, srv.URL, "PUT", rolesPath+"/"+role+"/users/"+user, nil, admin)
}

// withRoles starts a server licensed for roles, with project shop (dev,
// prod) and project blog (dev), each with a flag "banner".
func withRoles(t *testing.T) (srv *servertest.Server, admin *http.Cookie) {
	t.Helper()
	srv, admin = adminSession(t, servertest.DefaultEnv(t))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.Roles))
	for project, envs := range map[string][]string{"shop": {"dev", "prod"}, "blog": {"dev"}} {
		makeProject(t, srv, admin, project)
		for _, e := range envs {
			mustCreate(t, srv, admin, "/api/v1/projects/"+project+"/environments", map[string]any{"key": e})
		}
		mustCreate(t, srv, admin, "/api/v1/projects/"+project+"/flags", map[string]any{"key": "banner", "type": "string", "value": "hi"})
	}
	return srv, admin
}

func limitedUser(t *testing.T, srv *servertest.Server, admin *http.Cookie, email, role string) (string, *http.Cookie) {
	t.Helper()
	id, c := newUser(t, srv, admin, email, "member")
	wantStatus(t, giveRole(t, srv, admin, role, id), http.StatusOK)
	return id, c
}

func putValue(t *testing.T, srv *servertest.Server, c *http.Cookie, project, env, value string, revision int) response {
	t.Helper()
	return call(t, srv.URL, "PUT", "/api/v1/projects/"+project+"/flags/banner/values/"+env,
		map[string]any{"value": value, "expected_revision": revision}, c)
}

func TestARoleKeepsAUserFromChangingProd(t *testing.T) {
	srv, admin := withRoles(t)
	role := makeRole(t, srv, admin, "Shop developer", allowing("shop", "", "manage"), allowing("shop", "dev", "edit"))
	id, dana := newUser(t, srv, admin, "dana@example.com", "member")
	token := createToken(t, srv, dana, map[string]any{"name": "ci"}).Body["token"].(string)

	// Until they have the role, a member changes everything.
	wantStatus(t, putValue(t, srv, dana, "shop", "prod", "one", 1), http.StatusOK)
	r := giveRole(t, srv, admin, role, id)
	wantStatus(t, r, http.StatusOK)
	if cr, _ := r.Body["custom_role"].(map[string]any); cr["name"] != "Shop developer" || r.Body["role"] != "member" {
		t.Errorf("user = %s, want the role", r.Raw)
	}

	// It counts at once, for the open session and for API tokens.
	wantProblem(t, putValue(t, srv, dana, "shop", "prod", "two", 2), http.StatusForbidden)
	wantProblem(t, callWithToken(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/banner/values/prod",
		map[string]any{"value": "two", "expected_revision": 2}, token), http.StatusForbidden)
	wantStatus(t, putValue(t, srv, dana, "shop", "dev", "two", 1), http.StatusOK)
	wantProblem(t, putValue(t, srv, dana, "blog", "dev", "two", 1), http.StatusForbidden)

	// Manage covers the project, and nothing outside it.
	mustCreate(t, srv, dana, "/api/v1/projects/shop/flags", map[string]any{"key": "new", "type": "boolean", "value": false})
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/prod", map[string]any{"name": "Production"}, dana), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects/blog/flags", map[string]any{"key": "new", "type": "boolean", "value": false}, dana), http.StatusForbidden)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects", map[string]any{"key": "mine"}, dana), http.StatusForbidden)
	// Archiving changes what prod serves.
	wantProblem(t, flagAction(t, srv, dana, "banner", "archive"), http.StatusForbidden)
	// Admin-only stays admin-only.
	wantProblem(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/prod", map[string]any{"protected": true}, dana), http.StatusForbidden)
	// Reading stays open.
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/projects/blog/flags/banner", nil, dana), http.StatusOK)

	// Changing the role counts at once too.
	r = call(t, srv.URL, "PUT", rolesPath+"/"+role, map[string]any{"name": "Shop developer",
		"grants": []any{allowing("shop", "", "manage"), allowing("shop", "dev", "edit"), allowing("", "prod", "edit")}}, admin)
	wantStatus(t, r, http.StatusOK)
	if r.Body["users"] != 1.0 {
		t.Errorf("role = %s, want 1 user", r.Raw)
	}
	wantStatus(t, putValue(t, srv, dana, "shop", "prod", "two", 2), http.StatusOK)
	wantStatus(t, flagAction(t, srv, dana, "banner", "archive"), http.StatusOK)
	wantStatus(t, flagAction(t, srv, dana, "banner", "restore"), http.StatusOK)
}

func TestRolesDecideWhoMayReview(t *testing.T) {
	srv, admin := withRoles(t)
	protect(t, srv, admin, "prod", 1)
	reviewer := makeRole(t, srv, admin, "Prod reviewer", allowing("shop", "prod", "review"))
	developer := makeRole(t, srv, admin, "Developer", allowing("", "", "manage", "edit"), allowing("", "dev", "review"))
	_, rob := limitedUser(t, srv, admin, "rob@example.com", reviewer)
	_, dana := limitedUser(t, srv, admin, "dana@example.com", developer)
	_, eve := limitedUser(t, srv, admin, "eve@example.com", developer)

	// A reviewer can't make changes, and a developer can request but not review.
	wantProblem(t, putValue(t, srv, rob, "shop", "prod", "x", 1), http.StatusForbidden)
	request := func() string {
		r := putValue(t, srv, dana, "shop", "prod", "new", 1)
		wantStatus(t, r, http.StatusAccepted)
		return r.Body["id"].(string)
	}
	act := func(c *http.Cookie, id, action string) response {
		return call(t, srv.URL, "POST", "/api/v1/change-requests/"+id+"/"+action, nil, c)
	}
	id := request()
	wantProblem(t, act(eve, id, "approve"), http.StatusForbidden)
	wantProblem(t, act(eve, id, "reject"), http.StatusForbidden)
	wantStatus(t, act(rob, id, "reject"), http.StatusOK)
	// Withdrawing your own needs no grant.
	id = request()
	wantStatus(t, act(dana, id, "cancel"), http.StatusOK)

	// Archiving needs approval because of prod, so prod's reviewer decides.
	r := flagAction(t, srv, dana, "banner", "archive")
	wantStatus(t, r, http.StatusAccepted)
	id = r.Body["id"].(string)
	wantProblem(t, act(eve, id, "approve"), http.StatusForbidden)
	r = act(rob, id, "approve")
	wantStatus(t, r, http.StatusOK)
	if r.Body["status"] != "applied" {
		t.Errorf("request = %s, want applied", r.Raw)
	}
	wantProblem(t, act(rob, "00000000-0000-0000-0000-000000000000", "approve"), http.StatusNotFound)
}

// TestEveryWriteRefusesAUserWhoseRoleGrantsNothing goes through the API
// spec, so a write added later without a check fails here.
func TestEveryWriteRefusesAUserWhoseRoleGrantsNothing(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.Features...))
	shopProdSDKKey(t, srv, admin)
	createFlag(t, srv, admin, "banner", "hi")
	protect(t, srv, admin, "prod", 1)
	cr := setValue(t, srv, admin, "banner", "prod", "new", 1)
	wantStatus(t, cr, http.StatusAccepted)
	_, viewer := limitedUser(t, srv, admin, "dana@example.com", makeRole(t, srv, admin, "Viewer"))

	// The writes that aren't a role's business, and why.
	open := []string{
		"POST /api/v1/setup", "POST /api/v1/auth/login", "POST /api/v1/auth/logout", "POST /api/v1/auth/set-password", // anyone's
		"POST /api/v1/sso/saml/acs",                                                     // logging in
		"POST /api/v1/me/password", "POST /api/v1/tokens", "DELETE /api/v1/tokens/{id}", // their own
		"POST /api/v1/change-requests/{id}/cancel",                     // their own; others' are refused (below)
		"POST /api/v1/scim/v2/Users", "PUT /api/v1/scim/v2/Users/{id}", // only for the SCIM token
		"PATCH /api/v1/scim/v2/Users/{id}", "DELETE /api/v1/scim/v2/Users/{id}",
	}
	checked := 0
	for _, op := range servertest.Writes() {
		method, path, _ := strings.Cut(op, " ")
		if !strings.HasPrefix(path, "/api/v1/") || slices.Contains(open, op) {
			continue
		}
		path = strings.NewReplacer("{project}", "shop", "{env}", "prod", "{flag}", "banner", "{id}", cr.Body["id"].(string),
			"{user}", cr.Body["id"].(string)).Replace(path)
		if strings.Contains(path, "{") {
			t.Fatalf("%s: say what its parameters are in this test", op)
		}
		if r := call(t, srv.URL, method, path, map[string]any{}, viewer); r.Status != http.StatusForbidden {
			t.Errorf("%s = %d, want 403; body: %s", op, r.Status, r.Raw)
		}
		checked++
	}
	if checked < 25 {
		t.Errorf("checked only %d writes", checked)
	}
	wantProblem(t, crAction(t, srv, viewer, cr, "cancel"), http.StatusForbidden)
}

func TestAdminsManageRoles(t *testing.T) {
	srv, admin := withRoles(t)
	id := makeRole(t, srv, admin, " Developer ", allowing("", "dev", "edit", "edit"))
	r := call(t, srv.URL, "GET", rolesPath, nil, admin)
	wantStatus(t, r, http.StatusOK)
	items := r.Body["items"].([]any)
	if role := items[0].(map[string]any); len(items) != 1 || role["name"] != "Developer" || role["users"] != 0.0 ||
		!strings.Contains(r.Raw, `[{"project":null,"environment":"dev","permissions":["edit"]}]`) {
		t.Errorf("roles = %s", r.Raw)
	}
	wantProblem(t, call(t, srv.URL, "POST", rolesPath, map[string]any{"name": "developer", "grants": []any{}}, admin), http.StatusConflict)
	for name, g := range map[string]map[string]any{
		"unknown project":         allowing("nope", "", "edit"),
		"unknown environment":     allowing("blog", "prod", "edit"),
		"unknown permission":      allowing("shop", "", "own"),
		"no permission":           {"project": nil, "environment": nil, "permissions": []string{}},
		"manage an environment":   allowing("shop", "dev", "manage"),
		"environment of nobody's": allowing("", "qa", "review"),
	} {
		if r := call(t, srv.URL, "POST", rolesPath, map[string]any{"name": name, "grants": []any{g}}, admin); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s = %d, want 422; body: %s", name, r.Status, r.Raw)
		}
	}
	wantProblem(t, call(t, srv.URL, "POST", rolesPath, map[string]any{"name": " ", "grants": []any{}}, admin), http.StatusUnprocessableEntity)

	userID, dana := limitedUser(t, srv, admin, "dana@example.com", id)
	wantProblem(t, call(t, srv.URL, "GET", rolesPath, nil, dana), http.StatusForbidden)
	// A role in use can't go: its users would lose their limits.
	wantProblem(t, call(t, srv.URL, "DELETE", rolesPath+"/"+id, nil, admin), http.StatusConflict)
	// Disabling and enabling keeps it; an admin has none.
	wantStatus(t, editUser(t, srv, admin, userID, map[string]any{"disabled": true}), http.StatusOK)
	if r := editUser(t, srv, admin, userID, map[string]any{"disabled": false}); r.Body["custom_role"] == nil {
		t.Errorf("enabling lifted the limits: %s", r.Raw)
	}
	if r := editUser(t, srv, admin, userID, map[string]any{"role": "admin"}); r.Body["custom_role"] != nil {
		t.Errorf("an admin has a custom role: %s", r.Raw)
	}
	wantStatus(t, call(t, srv.URL, "DELETE", rolesPath+"/"+id, nil, admin), http.StatusNoContent)
	for _, method := range []string{"PUT", "DELETE"} {
		wantProblem(t, call(t, srv.URL, method, rolesPath+"/"+id, map[string]any{"name": "x", "grants": []any{}}, admin), http.StatusNotFound)
	}
	wantProblem(t, giveRole(t, srv, admin, id, userID), http.StatusNotFound)

	// Limiting an admin makes them a member, but never the last one.
	id = makeRole(t, srv, admin, "Viewer")
	if r := giveRole(t, srv, admin, id, userID); r.Status != http.StatusOK || r.Body["role"] != "member" {
		t.Errorf("limiting an admin = %d %s", r.Status, r.Raw)
	}
	me := call(t, srv.URL, "GET", "/api/v1/me", nil, admin)
	wantProblem(t, giveRole(t, srv, admin, id, me.Body["id"].(string)), http.StatusConflict)

	for action, want := range map[string]int{"role.created": 2, "role.deleted": 1} {
		if items, _ := auditPage(t, srv, admin, "?action="+action); len(items) != want {
			t.Errorf("%d %s events, want %d", len(items), action, want)
		}
	}
	items2, _ := auditPage(t, srv, admin, "?action=user.updated")
	if after, _ := items2[0]["after"].(map[string]any); after["custom_role"] != "Viewer" {
		t.Errorf("user.updated after = %v, want the role's name", items2[0]["after"])
	}
}

func TestALapsedLicenseNeverLiftsLimitsButAdminsCan(t *testing.T) {
	srv, admin := withRoles(t)
	role := makeRole(t, srv, admin, "Developer", allowing("", "dev", "edit"))
	id, dana := limitedUser(t, srv, admin, "dana@example.com", role)

	check := func(read int) {
		t.Helper()
		wantProblem(t, putValue(t, srv, dana, "shop", "prod", "x", 1), http.StatusForbidden)
		wantStatus(t, call(t, srv.URL, "GET", rolesPath, nil, admin), read)
		wantProblem(t, call(t, srv.URL, "POST", rolesPath, map[string]any{"name": "New", "grants": []any{}}, admin), http.StatusPaymentRequired)
		wantProblem(t, call(t, srv.URL, "PUT", rolesPath+"/"+role, map[string]any{"name": "New", "grants": []any{}}, admin), http.StatusPaymentRequired)
		wantProblem(t, call(t, srv.URL, "DELETE", rolesPath+"/"+role, nil, admin), http.StatusPaymentRequired)
		wantProblem(t, giveRole(t, srv, admin, role, id), http.StatusPaymentRequired)
	}
	mustInstall(t, srv, admin, aLicense(time.Now().Add(-31*day), license.Roles)) // read-only
	check(http.StatusOK)
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO)) // without roles
	check(http.StatusPaymentRequired)

	// An admin can always make them a full member again.
	r := editUser(t, srv, admin, id, map[string]any{"role": "member"})
	wantStatus(t, r, http.StatusOK)
	if r.Body["custom_role"] != nil {
		t.Errorf("user = %s, want no custom role", r.Raw)
	}
	wantStatus(t, putValue(t, srv, dana, "shop", "prod", "x", 1), http.StatusOK)
}

func setDefaultRole(t *testing.T, srv *servertest.Server, admin *http.Cookie, role any) response {
	t.Helper()
	return call(t, srv.URL, "PUT", rolesPath+"/default", map[string]any{"role_id": role}, admin)
}

func TestTheDefaultRoleLimitsUsersWhoArriveByThemselves(t *testing.T) {
	srv, admin, scim := withSCIM(t)
	all := aLicense(time.Now().Add(365*day), license.Features...)
	mustInstall(t, srv, admin, all)
	p := newIdentityProvider(t)
	wantStatus(t, putOIDC(t, srv, admin, oidcEdit(p)), http.StatusOK)
	shopProdSDKKey(t, srv, admin)
	createFlag(t, srv, admin, "banner", "hi")
	roleOf := func(id string) any {
		t.Helper()
		role, _ := adminView(t, srv, admin, id)["custom_role"].(map[string]any)
		return role["name"]
	}

	before := scim.create(t, map[string]any{"userName": "before@example.com"})
	viewer, developer := makeRole(t, srv, admin, "Viewer"), makeRole(t, srv, admin, "Developer")
	r := setDefaultRole(t, srv, admin, developer)
	wantStatus(t, r, http.StatusOK)
	wantStatus(t, setDefaultRole(t, srv, admin, viewer), http.StatusOK)
	if r = setDefaultRole(t, srv, admin, viewer); r.Body["default_role_id"] != viewer { // again: nothing to do
		t.Errorf("roles = %s, want Viewer as the default", r.Raw)
	}

	first := ssoLogin(t, srv, p, verified("sub-1", "sso@example.com"))
	if me := wantIn(t, srv, first); roleOf(me.Body["id"].(string)) != "Viewer" {
		t.Errorf("signed on as %s, want a Viewer", me.Raw)
	}
	wantProblem(t, setValue(t, srv, first.cookie("toggler_session"), "banner", "prod", "x", 1), http.StatusForbidden)
	provisioned := scim.create(t, map[string]any{"userName": "scim@example.com"})
	if got := roleOf(provisioned); got != "Viewer" {
		t.Errorf("provisioned role = %v, want Viewer", got)
	}
	items, _ := auditPage(t, srv, admin, "?action=user.created")
	if after, _ := items[0]["after"].(map[string]any); after["custom_role"] != "Viewer" {
		t.Errorf("user.created after = %v, want the role", after)
	}

	// Not those already here, nor those an admin adds.
	added, _ := newUser(t, srv, admin, "added@example.com", "member")
	if roleOf(before) != nil || roleOf(added) != nil {
		t.Errorf("roles = %v, %v, want none", roleOf(before), roleOf(added))
	}

	// Deleting at the provider and adding again never lifts a limit, and
	// someone without one comes back as new.
	wantStatus(t, giveRole(t, srv, admin, developer, provisioned), http.StatusOK)
	for _, id := range []string{provisioned, before} {
		wantStatus(t, scim.do(t, "DELETE", scimUsers+"/"+id, nil), http.StatusNoContent)
	}
	scim.create(t, map[string]any{"userName": "scim@example.com"})
	scim.create(t, map[string]any{"userName": "before@example.com"})
	if roleOf(provisioned) != "Developer" || roleOf(before) != "Viewer" {
		t.Errorf("came back as %v, %v, want Developer, Viewer", roleOf(provisioned), roleOf(before))
	}

	// It outlives a license for roles.
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SCIM))
	wantProblem(t, setDefaultRole(t, srv, admin, nil), http.StatusPaymentRequired)
	if got := roleOf(scim.create(t, map[string]any{"userName": "later@example.com"})); got != "Viewer" {
		t.Errorf("without a license, provisioned role = %v, want Viewer", got)
	}

	mustInstall(t, srv, admin, all)
	if r := setDefaultRole(t, srv, admin, nil); r.Status != http.StatusOK || r.Body["default_role_id"] != nil {
		t.Errorf("clearing the default = %d %s", r.Status, r.Raw)
	}
	if got := roleOf(scim.create(t, map[string]any{"userName": "last@example.com"})); got != nil {
		t.Errorf("without a default, role = %v, want none", got)
	}
	if items, _ := auditPage(t, srv, admin, "?action=role.default_changed"); len(items) != 3 {
		t.Errorf("%d role.default_changed events, want 3", len(items))
	}
}

func TestTheDefaultRoleCantBeDeleted(t *testing.T) {
	srv, admin := withRoles(t)
	id := makeRole(t, srv, admin, "Viewer")
	wantStatus(t, setDefaultRole(t, srv, admin, id), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "DELETE", rolesPath+"/"+id, nil, admin), http.StatusConflict)
	wantProblem(t, setDefaultRole(t, srv, admin, "00000000-0000-0000-0000-000000000000"), http.StatusNotFound)
	if r := call(t, srv.URL, "GET", rolesPath, nil, admin); r.Body["default_role_id"] != id {
		t.Errorf("a failed change moved the default: %s", r.Raw)
	}
	wantStatus(t, setDefaultRole(t, srv, admin, nil), http.StatusOK)
	wantStatus(t, call(t, srv.URL, "DELETE", rolesPath+"/"+id, nil, admin), http.StatusNoContent)
}
