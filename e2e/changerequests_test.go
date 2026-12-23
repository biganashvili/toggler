package e2e

import (
	"context"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// protect marks environment env of project shop protected, needing
// approvals approvals, as the admin.
func protect(t *testing.T, srv *servertest.Server, admin *http.Cookie, env string, approvals int) {
	t.Helper()
	r := call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/"+env,
		map[string]any{"protected": true, "required_approvals": approvals}, admin)
	wantStatus(t, r, http.StatusOK)
}

func TestAdminsCanProtectAnEnvironmentButNotYetUnprotectIt(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, admin)
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	path := "/api/v1/projects/shop/environments/prod"

	r := call(t, srv.URL, "GET", "/api/v1/projects/shop", nil, admin)
	prod := r.Body["environments"].([]any)[0].(map[string]any)
	if prod["protected"] != false || prod["required_approvals"] != 1.0 {
		t.Fatalf("new environment = %v, want unprotected needing 1 approval", prod)
	}

	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"protected": true}, member), http.StatusForbidden)
	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"required_approvals": 2}, member), http.StatusForbidden)
	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"required_approvals": 0}, admin), http.StatusUnprocessableEntity)

	r = call(t, srv.URL, "PATCH", path, map[string]any{"protected": true, "required_approvals": 2}, admin)
	wantStatus(t, r, http.StatusOK)
	if r.Body["protected"] != true || r.Body["required_approvals"] != 2.0 {
		t.Errorf("protected prod = %s, want protected needing 2 approvals", r.Raw)
	}
	// Members may still rename and reorder.
	wantStatus(t, call(t, srv.URL, "PATCH", path, map[string]any{"name": "Production"}, member), http.StatusOK)
	// Turning protection off fires the emergency webhook (A8), which comes
	// with #25; until then it is refused.
	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"protected": false}, admin), http.StatusConflict)
}

// protectedShop sets up project shop with a protected prod (needing
// approvals approvals) serving new-checkout = false, plus a member. It
// returns the server, the admin and member sessions, and prod's SDK key.
func protectedShop(t *testing.T, env servertest.Env, approvals int) (srv *servertest.Server, admin, member *http.Cookie, sdkKey string) {
	t.Helper()
	srv, admin = adminSession(t, env)
	sdkKey = shopProdSDKKey(t, srv, admin)
	mustCreate(t, srv, admin, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	protect(t, srv, admin, "prod", approvals)
	_, member = newUser(t, srv, admin, "dana@example.com", "member")
	return srv, admin, member, sdkKey
}

// requestChange PUTs value on prod as c with a comment and returns the 202
// change request.
func requestChange(t *testing.T, srv *servertest.Server, c *http.Cookie, value any, expectedRevision int) response {
	t.Helper()
	r := call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod",
		map[string]any{"value": value, "expected_revision": expectedRevision, "comment": "launch"}, c)
	wantStatus(t, r, http.StatusAccepted)
	return r
}

func TestAValueChangeOnAProtectedEnvironmentBecomesAPendingRequest(t *testing.T) {
	srv, _, member, key := protectedShop(t, servertest.DefaultEnv(t), 1)

	r := requestChange(t, srv, member, true, 1)
	want := map[string]any{
		"kind": "set_value", "status": "pending", "project": "shop", "flag": "new-checkout", "environment": "prod",
		"base_revision": 1.0, "base_value": false, "proposed_value": true, "comment": "launch", "required_approvals": 1.0,
	}
	for k, v := range want {
		if r.Body[k] != v {
			t.Errorf("change request %s = %v, want %v", k, r.Body[k], v)
		}
	}
	if by, _ := r.Body["requested_by"].(map[string]any); by["email"] != "dana@example.com" {
		t.Errorf("requested_by = %v, want dana@example.com", r.Body["requested_by"])
	}
	created, _ := time.Parse(time.RFC3339, r.Body["created_at"].(string))
	expires, _ := time.Parse(time.RFC3339, r.Body["expires_at"].(string))
	if d := expires.Sub(created); d != 14*24*time.Hour {
		t.Errorf("expires %v after creation, want 14 days", d)
	}
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != false {
		t.Errorf("prod serves %v before approval, want false", got)
	}

	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+r.Body["id"].(string), nil, member)
	wantStatus(t, got, http.StatusOK)
	if got.Body["id"] != r.Body["id"] || got.Body["status"] != "pending" {
		t.Errorf("GET change request = %s", got.Raw)
	}

	// A stale expected_revision is refused at once, as for a direct change.
	wantProblem(t, call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod",
		map[string]any{"value": true, "expected_revision": 7}, member), http.StatusConflict)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/change-requests/00000000-0000-0000-0000-000000000000", nil, member), http.StatusNotFound)
}

// crAction POSTs action (approve, reject or cancel) on change request cr
// as c.
func crAction(t *testing.T, srv *servertest.Server, c *http.Cookie, cr response, action string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/change-requests/"+cr.Body["id"].(string)+"/"+action, nil, c)
}

// goApprove approves cr as c on a goroutine of its own (see goCall).
func goApprove(t *testing.T, srv *servertest.Server, c *http.Cookie, cr response) <-chan response {
	t.Helper()
	return goCall(t, srv.URL, "POST", "/api/v1/change-requests/"+cr.Body["id"].(string)+"/approve", nil, c)
}

func TestTheRequesterCannotApproveOrRejectTheirOwnRequest(t *testing.T) {
	srv, _, member, _ := protectedShop(t, servertest.DefaultEnv(t), 1)
	cr := requestChange(t, srv, member, true, 1)

	wantProblem(t, crAction(t, srv, member, cr, "approve"), http.StatusForbidden)
	wantProblem(t, crAction(t, srv, member, cr, "reject"), http.StatusForbidden)
}

func TestTheApprovalThatReachesTheRequiredCountAppliesTheChange(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, key := protectedShop(t, env, 2)
	_, third := newUser(t, srv, admin, "eve@example.com", "member")
	cr := requestChange(t, srv, member, true, 1)
	version := snapshotVersion(t, srv, key)
	conn := listen(t, env["DATABASE_URL"])

	r := call(t, srv.URL, "POST", "/api/v1/change-requests/"+cr.Body["id"].(string)+"/approve",
		map[string]any{"comment": "looks right"}, admin)
	wantStatus(t, r, http.StatusOK)
	if r.Body["status"] != "pending" || len(r.Body["reviews"].([]any)) != 1 {
		t.Fatalf("after 1 of 2 approvals = %s, want pending with one review", r.Raw)
	}
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != false {
		t.Fatalf("served %v after 1 of 2 approvals, want false", got)
	}
	wantProblem(t, crAction(t, srv, admin, cr, "approve"), http.StatusConflict) // once per person

	r = crAction(t, srv, third, cr, "approve")
	wantStatus(t, r, http.StatusOK)
	if r.Body["status"] != "applied" || r.Body["applied_at"] == nil {
		t.Fatalf("after 2 of 2 approvals = %s, want applied", r.Raw)
	}
	if by, _ := r.Body["applied_by"].(map[string]any); by["email"] != "eve@example.com" {
		t.Errorf("applied_by = %v, want eve@example.com", r.Body["applied_by"])
	}
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != true {
		t.Errorf("served %v after approval, want true", got)
	}
	if v := snapshotVersion(t, srv, key); v != version+1 {
		t.Errorf("snapshot version %d → %d, want +1", version, v)
	}
	if got := nextNotification(t, conn, 2*time.Second); got == "" {
		t.Error("applying notified nothing")
	}
	rows := auditRows(t, env["DATABASE_URL"], "change_request.applied")
	if len(rows) != 1 || rows[0].ActorDisplay != "eve@example.com" ||
		string(rows[0].After) != `{"approved_by": ["admin@example.com", "eve@example.com"], "requested_by": "dana@example.com"}` {
		t.Errorf("audit change_request.applied = %+v, want requester and both approvers", rows)
	}
	if rows := auditRows(t, env["DATABASE_URL"], "flag.value.updated"); len(rows) != 1 || string(rows[0].After) != "true" {
		t.Errorf("audit flag.value.updated = %+v, want one change to true", rows)
	}
	wantProblem(t, crAction(t, srv, admin, cr, "reject"), http.StatusConflict) // no longer pending
}

func TestOneRejectionEndsARequestAndTheRequesterCanCancel(t *testing.T) {
	srv, admin, member, key := protectedShop(t, servertest.DefaultEnv(t), 2)

	rejected := requestChange(t, srv, member, true, 1)
	r := crAction(t, srv, admin, rejected, "reject")
	wantStatus(t, r, http.StatusOK)
	if r.Body["status"] != "rejected" {
		t.Errorf("after one rejection = %s, want rejected", r.Raw)
	}

	cancelled := requestChange(t, srv, member, true, 1)
	wantProblem(t, crAction(t, srv, admin, cancelled, "cancel"), http.StatusForbidden)
	r = crAction(t, srv, member, cancelled, "cancel")
	wantStatus(t, r, http.StatusOK)
	if r.Body["status"] != "cancelled" {
		t.Errorf("after cancelling = %s, want cancelled", r.Raw)
	}
	wantProblem(t, crAction(t, srv, admin, cancelled, "approve"), http.StatusConflict)
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != false {
		t.Errorf("served %v, want false: nothing was approved", got)
	}
}

func TestApplyingAChangeMakesTheOtherPendingRequestsStale(t *testing.T) {
	srv, admin, member, key := protectedShop(t, servertest.DefaultEnv(t), 1)
	first := requestChange(t, srv, member, true, 1)
	second := requestChange(t, srv, admin, true, 1)

	wantStatus(t, crAction(t, srv, admin, first, "approve"), http.StatusOK)
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+second.Body["id"].(string), nil, admin)
	if got.Body["status"] != "stale" {
		t.Errorf("the other request = %s, want stale", got.Raw)
	}
	wantProblem(t, crAction(t, srv, member, second, "approve"), http.StatusConflict)
	if v := servedFlags(t, srv, key)["new-checkout"].Value; v != true {
		t.Errorf("served %v, want true", v)
	}
}

func TestTheFinalApprovalRechecksTheBaseRevision(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, key := protectedShop(t, env, 1)
	cr := requestChange(t, srv, member, true, 1)
	// A fault: the value moves on without the request being marked stale,
	// which the final approval must catch. Nothing in the API can do this
	// (an emergency override, #25, marks requests stale too), so it is
	// injected in the database.
	if _, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`UPDATE flag_values SET revision = revision + 1
		  WHERE flag_id = (SELECT id FROM flags WHERE key = 'new-checkout')
		    AND environment_id = (SELECT id FROM environments WHERE key = 'prod')`); err != nil {
		t.Fatal(err)
	}

	wantProblem(t, crAction(t, srv, admin, cr, "approve"), http.StatusConflict)
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+cr.Body["id"].(string), nil, admin)
	if got.Body["status"] != "stale" {
		t.Errorf("after a failed re-check = %s, want stale", got.Raw)
	}
	if v := servedFlags(t, srv, key)["new-checkout"].Value; v != false {
		t.Errorf("served %v, want false: a stale request must not apply", v)
	}
}

func TestChangeRequestsAreListedNewestFirstAndFiltered(t *testing.T) {
	srv, admin, member, _ := protectedShop(t, servertest.DefaultEnv(t), 1)
	mustCreate(t, srv, admin, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	protect(t, srv, admin, "staging", 1)
	first := requestChange(t, srv, member, true, 1)
	wantStatus(t, crAction(t, srv, member, first, "cancel"), http.StatusOK)
	second := requestChange(t, srv, member, true, 1)
	third := call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/staging",
		map[string]any{"value": true, "expected_revision": 1}, member)
	wantStatus(t, third, http.StatusAccepted)

	ids := func(query string) []string {
		t.Helper()
		r := call(t, srv.URL, "GET", "/api/v1/change-requests"+query, nil, admin)
		wantStatus(t, r, http.StatusOK)
		var out []string
		for _, it := range r.Body["items"].([]any) {
			out = append(out, it.(map[string]any)["id"].(string))
		}
		return out
	}
	id := func(r response) string { return r.Body["id"].(string) }

	for query, want := range map[string][]string{
		"":                            {id(third), id(second), id(first)},
		"?status=pending":             {id(third), id(second)},
		"?status=cancelled":           {id(first)},
		"?project=shop&env=prod":      {id(second), id(first)},
		"?env=staging&status=pending": {id(third)},
		"?project=blog":               nil,
	} {
		if got := ids(query); strings.Join(got, ",") != strings.Join(want, ",") {
			t.Errorf("GET /change-requests%s = %v, want %v", query, got, want)
		}
	}

	page1 := call(t, srv.URL, "GET", "/api/v1/change-requests?limit=2", nil, admin)
	next, _ := page1.Body["next_cursor"].(string)
	if got := ids("?limit=2&cursor=" + next); strings.Join(got, ",") != id(first) {
		t.Errorf("second page %v, want only the oldest", got)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/change-requests?status=approved", nil, admin), http.StatusBadRequest)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/change-requests?cursor=bm90LWEtdXVpZA", nil, admin), http.StatusBadRequest)
}

func TestConcurrentApprovalsOfRequestsForOneValueApplyExactlyOne(t *testing.T) {
	srv, admin, member, _ := protectedShop(t, servertest.DefaultEnv(t), 1)
	var crs []response
	for range 8 {
		crs = append(crs, requestChange(t, srv, member, true, 1))
	}

	var approvals []<-chan response
	for _, cr := range crs {
		approvals = append(approvals, goApprove(t, srv, admin, cr))
	}
	statuses := map[int]int{}
	for _, a := range approvals {
		statuses[(<-a).Status]++
	}
	if statuses[http.StatusOK] != 1 || statuses[http.StatusConflict] != len(crs)-1 {
		t.Fatalf("statuses %v, want one 200 and the rest 409 (stale), never a failure", statuses)
	}
}

func TestAnExpiredRequestCannotBeApproved(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, key := protectedShop(t, env, 1)
	cr := requestChange(t, srv, member, true, 1)
	// The job that marks requests expired comes with #26; time passing is
	// played by moving expires_at into the past.
	if _, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`UPDATE change_requests SET expires_at = now() - interval '1 second'`); err != nil {
		t.Fatal(err)
	}

	wantProblem(t, crAction(t, srv, admin, cr, "approve"), http.StatusConflict)
	if v := servedFlags(t, srv, key)["new-checkout"].Value; v != false {
		t.Errorf("served %v, want false: an expired request must not apply", v)
	}
}

func TestArchivingAProjectMakesItsPendingRequestsStale(t *testing.T) {
	srv, admin, member, _ := protectedShop(t, servertest.DefaultEnv(t), 1)
	value := requestChange(t, srv, member, true, 1)
	archive := requestArchiveOrRestore(t, srv, member, "archive")

	wantStatus(t, call(t, srv.URL, "POST", "/api/v1/projects/shop/archive", nil, admin), http.StatusNoContent)

	for _, cr := range []response{value, archive} {
		got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+cr.Body["id"].(string), nil, admin)
		if got.Body["status"] != "stale" {
			t.Errorf("%s request in an archived project = %s, want stale", cr.Body["kind"], got.Raw)
		}
		wantProblem(t, crAction(t, srv, admin, cr, "approve"), http.StatusConflict)
		wantProblem(t, crAction(t, srv, member, cr, "cancel"), http.StatusConflict)
	}
}

func TestEveryReviewAndStatusChangeIsAudited(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, _ := protectedShop(t, env, 2)
	_, third := newUser(t, srv, admin, "eve@example.com", "member")
	applied := requestChange(t, srv, member, true, 1)
	requestChange(t, srv, admin, true, 1) // overtaken when the first applies
	rejected := requestChange(t, srv, admin, true, 1)
	wantStatus(t, call(t, srv.URL, "POST", "/api/v1/change-requests/"+rejected.Body["id"].(string)+"/reject",
		map[string]any{"comment": "not now"}, member), http.StatusOK)

	wantStatus(t, crAction(t, srv, admin, applied, "approve"), http.StatusOK)
	wantStatus(t, crAction(t, srv, third, applied, "approve"), http.StatusOK)

	db := env["DATABASE_URL"]
	if rows := auditRows(t, db, "change_request.approved"); len(rows) != 2 {
		t.Errorf("change_request.approved rows = %d, want one per approval", len(rows))
	}
	if rows := auditRows(t, db, "change_request.rejected"); len(rows) != 1 || string(rows[0].After) != `{"comment": "not now"}` {
		t.Errorf("change_request.rejected = %+v, want one with the comment", rows)
	}
	if rows := auditRows(t, db, "change_request.stale"); len(rows) != 1 || rows[0].ActorDisplay != "eve@example.com" {
		t.Errorf("change_request.stale = %+v, want one, for the overtaken request, by the final approver", rows)
	}
	var unscoped int
	if err := servertest.Connect(t, db).QueryRow(context.Background(),
		`SELECT count(*) FROM audit_events WHERE target_type = 'change_request' AND project_id IS NULL`).Scan(&unscoped); err != nil {
		t.Fatal(err)
	}
	if unscoped != 0 {
		t.Errorf("%d change request audit events have no project, so a project's log would miss them", unscoped)
	}
}

// requestArchiveOrRestore POSTs action (archive or restore) on
// new-checkout as c with a comment and returns the 202 change request, of
// kind archive either way.
func requestArchiveOrRestore(t *testing.T, srv *servertest.Server, c *http.Cookie, action string) response {
	t.Helper()
	r := call(t, srv.URL, "POST", "/api/v1/projects/shop/flags/new-checkout/"+action,
		map[string]any{"comment": "cleanup"}, c)
	wantStatus(t, r, http.StatusAccepted)
	return r
}

func TestArchivingInAProjectWithAProtectedEnvironmentNeedsTheHighestApprovals(t *testing.T) {
	srv, admin, member, key := protectedShop(t, servertest.DefaultEnv(t), 2)
	mustCreate(t, srv, admin, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	protect(t, srv, admin, "staging", 3)
	mustCreate(t, srv, admin, "/api/v1/projects/shop/environments", map[string]any{"key": "dev"})

	r := requestArchiveOrRestore(t, srv, member, "archive")
	want := map[string]any{
		"kind": "archive", "status": "pending", "project": "shop", "flag": "new-checkout", "environment": nil,
		"base_revision": nil, "base_value": map[string]any{"archived": false}, "proposed_value": map[string]any{"archived": true},
		"comment": "cleanup", "required_approvals": 3.0,
	}
	for k, v := range want {
		if !reflect.DeepEqual(r.Body[k], v) {
			t.Errorf("%s = %#v, want %#v", k, r.Body[k], v)
		}
	}
	if _, served := servedFlags(t, srv, key)["new-checkout"]; !served {
		t.Error("a requested archive stopped serving the flag before approval")
	}
	if got := call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/new-checkout", nil, admin); got.Body["archived_at"] != nil {
		t.Errorf("flag archived before approval: %s", got.Raw)
	}
	// It covers the whole flag, not one environment.
	if got := call(t, srv.URL, "GET", "/api/v1/change-requests?env=prod", nil, admin); len(got.Body["items"].([]any)) != 0 {
		t.Errorf("?env=prod lists %s, want no archive request", got.Raw)
	}
}

func TestApprovingAnArchiveRequestArchivesAndARestoreRequestRestores(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, key := protectedShop(t, env, 1)
	pendingValue := requestChange(t, srv, member, true, 1)
	archive := requestArchiveOrRestore(t, srv, member, "archive")
	version := snapshotVersion(t, srv, key)
	conn := listen(t, env["DATABASE_URL"])

	r := crAction(t, srv, admin, archive, "approve")
	wantStatus(t, r, http.StatusOK)
	if r.Body["status"] != "applied" {
		t.Fatalf("approved archive request = %s, want applied", r.Raw)
	}
	if _, served := servedFlags(t, srv, key)["new-checkout"]; served {
		t.Error("an approved archive left the flag served")
	}
	if v := snapshotVersion(t, srv, key); v != version+1 {
		t.Errorf("snapshot version %d → %d, want +1", version, v)
	}
	if got := nextNotification(t, conn, 2*time.Second); got == "" {
		t.Error("applying the archive notified nothing")
	}
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+pendingValue.Body["id"].(string), nil, admin)
	if got.Body["status"] != "stale" {
		t.Errorf("value request for the archived flag = %s, want stale", got.Raw)
	}
	db := env["DATABASE_URL"]
	if rows := auditRows(t, db, "flag.archived"); len(rows) != 1 || rows[0].ActorDisplay != "admin@example.com" {
		t.Errorf("audit flag.archived = %+v, want one by the approver", rows)
	}
	if rows := auditRows(t, db, "change_request.applied"); len(rows) != 1 ||
		string(rows[0].After) != `{"approved_by": ["admin@example.com"], "requested_by": "dana@example.com"}` {
		t.Errorf("audit change_request.applied = %+v, want requester and approver", rows)
	}

	restore := requestArchiveOrRestore(t, srv, member, "restore")
	if restore.Body["proposed_value"].(map[string]any)["archived"] != false {
		t.Errorf("restore request proposes %v, want archived false", restore.Body["proposed_value"])
	}
	wantStatus(t, crAction(t, srv, admin, restore, "approve"), http.StatusOK)
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != false {
		t.Errorf("after an approved restore served %v, want the flag back with false", got)
	}
}

func TestTheFinalApprovalOfAnArchiveRechecksTheArchivedState(t *testing.T) {
	srv, admin, member, key := protectedShop(t, servertest.DefaultEnv(t), 1)
	_, third := newUser(t, srv, admin, "eve@example.com", "member")
	first := requestArchiveOrRestore(t, srv, member, "archive")
	second := requestArchiveOrRestore(t, srv, admin, "archive")

	wantStatus(t, crAction(t, srv, admin, first, "approve"), http.StatusOK)
	// Applying the first made the second stale; it can't be approved.
	wantProblem(t, crAction(t, srv, third, second, "approve"), http.StatusConflict)
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+second.Body["id"].(string), nil, admin)
	if got.Body["status"] != "stale" {
		t.Errorf("the overtaken archive request = %s, want stale", got.Raw)
	}
	if _, served := servedFlags(t, srv, key)["new-checkout"]; served {
		t.Error("the flag is served after the archive applied")
	}
}

func TestTheArchivedStateRecheckCatchesAChangeTheRequestMissed(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, _ := protectedShop(t, env, 1)
	cr := requestArchiveOrRestore(t, srv, member, "archive")
	// A fault: the flag is archived without the request being marked
	// stale, which the final approval must catch. Nothing in the API can
	// do this, so it is injected in the database.
	if _, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`UPDATE flags SET archived_at = now() WHERE key = 'new-checkout'`); err != nil {
		t.Fatal(err)
	}
	wantProblem(t, crAction(t, srv, admin, cr, "approve"), http.StatusConflict)
	got := call(t, srv.URL, "GET", "/api/v1/change-requests/"+cr.Body["id"].(string), nil, admin)
	if got.Body["status"] != "stale" {
		t.Errorf("after a failed re-check = %s, want stale", got.Raw)
	}
}

func TestCreatingAndDeletingFlagsNeedNoApproval(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin, member, key := protectedShop(t, env, 1)

	mustCreate(t, srv, member, "/api/v1/projects/shop/flags", map[string]any{"key": "banner", "type": "string", "value": "Sale"})
	if got := servedFlags(t, srv, key)["banner"].Value; got != "Sale" {
		t.Errorf("a flag created in a protected project serves %v, want Sale at once", got)
	}
	cr := requestArchiveOrRestore(t, srv, member, "archive")
	wantStatus(t, crAction(t, srv, admin, cr, "approve"), http.StatusOK)
	requestArchiveOrRestore(t, srv, member, "restore")
	wantStatus(t, call(t, srv.URL, "DELETE", "/api/v1/projects/shop/flags/new-checkout", nil, member), http.StatusNoContent)
	// The pending restore went with the flag, ended on the record.
	if rows := auditRows(t, env["DATABASE_URL"], "change_request.stale"); len(rows) != 1 || rows[0].ActorDisplay != "dana@example.com" {
		t.Errorf("change_request.stale = %+v, want the pending restore, ended by the deleter", rows)
	}
}

func TestConcurrentArchiveAndValueApprovalsNeverFail(t *testing.T) {
	srv, admin, member, _ := protectedShop(t, servertest.DefaultEnv(t), 1)
	var archives, values []response
	for range 4 {
		archives = append(archives, requestArchiveOrRestore(t, srv, member, "archive"))
		values = append(values, requestChange(t, srv, member, true, 1))
	}

	approvals := map[bool][]<-chan response{} // by whether it is an archive
	for i := range 4 {
		approvals[true] = append(approvals[true], goApprove(t, srv, admin, archives[i]))
		approvals[false] = append(approvals[false], goApprove(t, srv, admin, values[i]))
	}
	applied := map[bool]int{}
	for archive, chs := range approvals {
		for _, ch := range chs {
			switch r := <-ch; r.Status {
			case http.StatusOK:
				applied[archive]++
			case http.StatusConflict:
			default:
				t.Errorf("approve answered %d, want 200 or 409 (stale)", r.Status)
			}
		}
	}
	// One archive applies whatever the order; a value applies only if it
	// came before the archive, which makes the rest stale.
	if applied[true] != 1 || applied[false] > 1 {
		t.Errorf("applied %d archives and %d values, want 1 and at most 1", applied[true], applied[false])
	}
}
