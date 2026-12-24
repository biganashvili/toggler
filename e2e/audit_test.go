package e2e

import (
	"net/http"
	"net/url"
	"reflect"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// auditPage GETs one page of the audit log.
func auditPage(t *testing.T, srv *servertest.Server, c *http.Cookie, query string) (items []map[string]any, next string) {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/audit"+query, nil, c)
	wantStatus(t, r, http.StatusOK)
	list, _ := r.Body["items"].([]any)
	for _, it := range list {
		items = append(items, it.(map[string]any))
	}
	next, _ = r.Body["next_cursor"].(string)
	return items, next
}

// actions lists each event's action, in order.
func actions(items []map[string]any) []string {
	out := []string{}
	for _, it := range items {
		out = append(out, it["action"].(string))
	}
	return out
}

func TestTheAuditLogShowsWhoChangedWhatNewestFirst(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "max-upload-mb", "type": "number", "value": 50})
	wantStatus(t, setValue(t, srv, c, "max-upload-mb", "prod", 100, 1), http.StatusOK)

	items, next := auditPage(t, srv, c, "")

	if want := []string{"flag.value.updated", "flag.created", "sdk_key.created", "environment.created", "project.created"}; !reflect.DeepEqual(actions(items), want) || next != "" {
		t.Fatalf("actions = %v (next %q), want %v on one page", actions(items), next, want)
	}
	ev := items[0]
	actor, _ := ev["actor"].(map[string]any)
	target, _ := ev["target"].(map[string]any)
	if actor["type"] != "user" || actor["display"] != adminEmail || actor["id"] == nil {
		t.Errorf("actor = %v, want the admin as a user", actor)
	}
	if target["type"] != "flag" || target["id"] == nil {
		t.Errorf("target = %v, want the flag", target)
	}
	if ev["project"] != "shop" || ev["environment"] != "prod" {
		t.Errorf("project, environment = %v, %v, want shop, prod", ev["project"], ev["environment"])
	}
	if ev["before"] != 50.0 || ev["after"] != 100.0 {
		t.Errorf("before, after = %v, %v, want 50, 100", ev["before"], ev["after"])
	}
	if ev["emergency"] != false || ev["reason"] != nil || ev["created_at"] == nil {
		t.Errorf("emergency, reason, created_at = %v, %v, %v, want false, null, a time", ev["emergency"], ev["reason"], ev["created_at"])
	}
}

func TestTheAuditLogCanBeFiltered(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, admin)
	mustCreate(t, srv, admin, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	mustCreate(t, srv, admin, "/api/v1/projects", map[string]any{"key": "blog"})
	mustCreate(t, srv, admin, "/api/v1/projects/blog/environments", map[string]any{"key": "prod"})
	mustCreate(t, srv, admin, "/api/v1/projects/shop/flags", map[string]any{"key": "banner", "type": "string", "value": "hi"})
	mustCreate(t, srv, admin, "/api/v1/projects/shop/flags", map[string]any{"key": "checkout", "type": "boolean", "value": false})
	mustCreate(t, srv, admin, "/api/v1/projects/blog/flags", map[string]any{"key": "banner", "type": "string", "value": "hi"})
	_, member := newUser(t, srv, admin, "member@example.com", "member")
	wantStatus(t, setValue(t, srv, member, "banner", "staging", "hello", 1), http.StatusOK)
	wantStatus(t, setValue(t, srv, admin, "checkout", "prod", true, 1), http.StatusOK)

	cases := []struct {
		name, query string
		want        []string // "action project/environment"
	}{
		{"by project", "?project=blog", []string{
			"flag.created blog/", "environment.created blog/prod", "project.created blog/"}},
		{"by project and environment", "?project=shop&env=staging", []string{
			"flag.value.updated shop/staging", "environment.created shop/staging"}},
		{"by flag", "?project=shop&flag=banner", []string{
			"flag.value.updated shop/staging", "flag.created shop/"}},
		{"by actor, any case", "?actor=Member@Example.com", []string{
			"flag.value.updated shop/staging", "user.password_set /"}},
		{"by action", "?action=flag.value.updated", []string{
			"flag.value.updated shop/prod", "flag.value.updated shop/staging"}},
		{"by several", "?project=shop&action=flag.created&flag=checkout", []string{
			"flag.created shop/"}},
		{"to nothing", "?project=nope", []string{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			items, _ := auditPage(t, srv, admin, tc.query)
			got := []string{}
			for _, it := range items {
				p, _ := it["project"].(string)
				e, _ := it["environment"].(string)
				got = append(got, it["action"].(string)+" "+p+"/"+e)
			}
			if !reflect.DeepEqual(got, tc.want) {
				t.Errorf("GET /audit%s = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}

func TestTheAuditLogCanBeFilteredByTime(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	items, _ := auditPage(t, srv, c, "?action=project.created")
	// Times carry an offset such as +00:00, and a raw + in a query is a space.
	at := url.QueryEscape(items[0]["created_at"].(string))
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "blog"})
	created, _ := auditPage(t, srv, c, "?action=project.created")
	later := url.QueryEscape(created[0]["created_at"].(string))

	if got, _ := auditPage(t, srv, c, "?action=project.created&from="+at); len(got) != 2 {
		t.Errorf("from the first event: %d events, want both (from is inclusive)", len(got))
	}
	if got, _ := auditPage(t, srv, c, "?action=project.created&to="+later); len(got) != 1 || got[0]["project"] != "shop" {
		t.Errorf("to the second event: %v, want only shop (to is exclusive)", got)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/audit?from="+later+"&to="+later, nil, c), http.StatusBadRequest)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/audit?from=yesterday", nil, c), http.StatusBadRequest)
}

func TestTheAuditLogIsPagedByCursorNewestFirst(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	for _, k := range []string{"p1", "p2", "p3", "p4", "p5"} {
		mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": k})
	}

	var got []any
	next := ""
	for pages := 0; ; pages++ {
		if pages > 3 {
			t.Fatalf("still paging after %d pages; got %v", pages, got)
		}
		q := "?action=project.created&limit=2"
		if next != "" {
			q += "&cursor=" + url.QueryEscape(next)
		}
		var items []map[string]any
		items, next = auditPage(t, srv, c, q)
		for _, it := range items {
			got = append(got, it["project"])
		}
		if next == "" {
			break
		}
	}
	if want := []any{"p5", "p4", "p3", "p2", "p1"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("paged projects = %v, want %v", got, want)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/audit?cursor=not-a-cursor", nil, c), http.StatusBadRequest)
}

func TestEverySignedInUserCanReadTheAuditLog(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	_, member := newUser(t, srv, admin, "member@example.com", "member")

	if items, _ := auditPage(t, srv, member, "?action=user.created"); len(items) != 1 {
		t.Errorf("a member sees %d user.created events, want 1", len(items))
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/audit", nil, nil), http.StatusUnauthorized)
}

func TestAFlagsHistoryOutlivesItsDeletionAndCoversAReusedKey(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "blog"})
	mustCreate(t, srv, c, "/api/v1/projects/blog/environments", map[string]any{"key": "prod"})
	createFlag(t, srv, c, "banner", "hi")
	wantStatus(t, flagAction(t, srv, c, "banner", "archive"), http.StatusOK)
	wantStatus(t, call(t, srv.URL, "DELETE", "/api/v1/projects/shop/flags/banner", nil, c), http.StatusNoContent)
	createFlag(t, srv, c, "banner", "again")
	mustCreate(t, srv, c, "/api/v1/projects/blog/flags", map[string]any{"key": "banner", "type": "string", "value": "blog"})

	items, _ := auditPage(t, srv, c, "?project=shop&flag=banner")

	if want := []string{"flag.created", "flag.deleted", "flag.archived", "flag.created"}; !reflect.DeepEqual(actions(items), want) {
		t.Fatalf("shop/banner history = %v, want %v", actions(items), want)
	}
	if items[0]["target"].(map[string]any)["id"] == items[3]["target"].(map[string]any)["id"] {
		t.Errorf("the reused key's flag has the deleted flag's id")
	}
	// A flag key means nothing without its project.
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/audit?flag=banner", nil, c), http.StatusBadRequest)
}
