package e2e

import (
	"context"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

func TestCreatingProjectsEnvironmentsAndFlagsRejectsBadRequests(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})

	cases := []struct {
		name   string
		path   string
		body   map[string]any
		status int
	}{
		{"duplicate project", "/api/v1/projects", map[string]any{"key": "shop"}, http.StatusConflict},
		{"project key with capitals", "/api/v1/projects", map[string]any{"key": "Shop"}, http.StatusUnprocessableEntity},
		{"duplicate environment", "/api/v1/projects/shop/environments", map[string]any{"key": "prod"}, http.StatusConflict},
		{"environment in unknown project", "/api/v1/projects/nope/environments", map[string]any{"key": "prod"}, http.StatusNotFound},
		{"duplicate flag", "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true}, http.StatusConflict},
		{"flag in unknown project", "/api/v1/projects/nope/flags", map[string]any{"key": "x", "type": "boolean", "value": true}, http.StatusNotFound},
		{"flag key with spaces", "/api/v1/projects/shop/flags", map[string]any{"key": "new checkout", "type": "boolean", "value": true}, http.StatusUnprocessableEntity},
		{"boolean flag with a string value", "/api/v1/projects/shop/flags", map[string]any{"key": "y", "type": "boolean", "value": "yes"}, http.StatusUnprocessableEntity},
		{"flag without a value", "/api/v1/projects/shop/flags", map[string]any{"key": "z", "type": "boolean"}, http.StatusUnprocessableEntity},
		{"SDK key for unknown environment", "/api/v1/projects/shop/environments/nope/sdk-keys", nil, http.StatusNotFound},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var body any
			if tc.body != nil {
				body = tc.body
			}
			wantProblem(t, call(t, srv.URL, "POST", tc.path, body, c), tc.status)
		})
	}
}

func TestCreatingRequiresASession(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects", map[string]any{"key": "shop"}, nil), http.StatusUnauthorized)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects/shop/environments/prod/sdk-keys", nil, nil), http.StatusUnauthorized)
}

func TestANewEnvironmentStartsWithTheFirstEnvironmentsValues(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})

	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	k := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/staging/sdk-keys", nil)

	r := fetchFlags(t, srv, k.Body["key"].(string), "")
	if r.Status != http.StatusOK || !strings.Contains(string(r.Raw), `"environment":"staging"`) || !strings.Contains(string(r.Raw), `"new-checkout":{"type":"boolean","value":true}`) {
		t.Fatalf("staging serves %d %s, want new-checkout true", r.Status, r.Raw)
	}
}

// keysOf returns the key of every object in a JSON array.
func keysOf(t *testing.T, items any) []string {
	t.Helper()
	list, ok := items.([]any)
	if !ok {
		t.Fatalf("want a JSON array, got %v", items)
	}
	var keys []string
	for _, it := range list {
		k, _ := it.(map[string]any)["key"].(string)
		keys = append(keys, k)
	}
	return keys
}

// listPage GETs one page of a list and returns the keys of its items.
func listPage(t *testing.T, srv *servertest.Server, c *http.Cookie, path string) (keys []string, next string) {
	t.Helper()
	r := call(t, srv.URL, "GET", path, nil, c)
	wantStatus(t, r, http.StatusOK)
	next, _ = r.Body["next_cursor"].(string)
	return keysOf(t, r.Body["items"]), next
}

func TestProjectsAreListedByKeyAndPaged(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	for _, k := range []string{"shop", "blog", "api"} {
		mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": k})
	}

	keys, next := listPage(t, srv, c, "/api/v1/projects?limit=2")
	if !reflect.DeepEqual(keys, []string{"api", "blog"}) || next == "" {
		t.Fatalf("first page %v (next %q), want api, blog and a next page", keys, next)
	}
	keys, next = listPage(t, srv, c, "/api/v1/projects?limit=2&cursor="+next)
	if !reflect.DeepEqual(keys, []string{"shop"}) || next != "" {
		t.Fatalf("second page %v (next %q), want shop and no next page", keys, next)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects?limit=0", nil, c), http.StatusBadRequest)
}

func TestAProjectIsReadWithItsEnvironmentsInOrderAndCanBeRenamed(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop", "name": "Shop"})
	for _, k := range []string{"prod", "staging", "dev"} {
		mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": k})
	}

	r := call(t, srv.URL, "PATCH", "/api/v1/projects/shop", map[string]any{"name": "Web shop"}, c)
	wantStatus(t, r, http.StatusOK)
	r = call(t, srv.URL, "GET", "/api/v1/projects/shop", nil, c)
	wantStatus(t, r, http.StatusOK)
	if r.Body["name"] != "Web shop" || r.Body["key"] != "shop" {
		t.Errorf("project = %s, want key shop named Web shop", r.Raw)
	}
	envs := keysOf(t, r.Body["environments"])
	if !reflect.DeepEqual(envs, []string{"prod", "staging", "dev"}) {
		t.Errorf("environments %v, want prod, staging, dev in creation order", envs)
	}
	if keys, _ := listPage(t, srv, c, "/api/v1/projects/shop/environments"); !reflect.DeepEqual(keys, envs) {
		t.Errorf("environment list %v, want %v", keys, envs)
	}

	wantProblem(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop", map[string]any{"name": " "}, c), http.StatusUnprocessableEntity)
	wantProblem(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop", map[string]any{"key": "store"}, c), http.StatusBadRequest)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/nope", nil, c), http.StatusNotFound)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/nope/environments", nil, c), http.StatusNotFound)
}

// envOrder lists a project's environment keys in order.
func envOrder(t *testing.T, srv *servertest.Server, c *http.Cookie, project string) []string {
	t.Helper()
	keys, _ := listPage(t, srv, c, "/api/v1/projects/"+project+"/environments")
	return keys
}

func TestEnvironmentsCanBeRenamedAndReordered(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	for _, k := range []string{"prod", "staging", "dev"} {
		mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": k})
	}
	patch := func(env string, body map[string]any) response {
		return call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/"+env, body, c)
	}

	r := patch("dev", map[string]any{"position": 1, "name": "Development"})
	wantStatus(t, r, http.StatusOK)
	if r.Body["name"] != "Development" || r.Body["sort_order"] != 1.0 {
		t.Errorf("edited dev = %s, want name Development at sort_order 1", r.Raw)
	}
	if got := envOrder(t, srv, c, "shop"); !reflect.DeepEqual(got, []string{"dev", "prod", "staging"}) {
		t.Fatalf("order %v after moving dev first, want dev, prod, staging", got)
	}
	wantStatus(t, patch("dev", map[string]any{"position": 3}), http.StatusOK)
	if got := envOrder(t, srv, c, "shop"); !reflect.DeepEqual(got, []string{"prod", "staging", "dev"}) {
		t.Fatalf("order %v after moving dev last, want prod, staging, dev", got)
	}
	d := call(t, srv.URL, "GET", "/api/v1/projects/shop", nil, c)
	for i, e := range d.Body["environments"].([]any) {
		if got := e.(map[string]any)["sort_order"]; got != float64(i+1) {
			t.Errorf("environment %d has sort_order %v, want %d", i, got, i+1)
		}
	}

	wantStatus(t, patch("dev", map[string]any{"position": 3, "name": "Development"}), http.StatusOK) // changes nothing
	if rows := auditRows(t, env["DATABASE_URL"], "environment.updated"); len(rows) != 2 {
		t.Errorf("environment.updated rows = %d, want 2: one per edit that changed something", len(rows))
	}

	wantProblem(t, patch("dev", map[string]any{"position": 0}), http.StatusUnprocessableEntity)
	wantProblem(t, patch("dev", map[string]any{"position": 4}), http.StatusUnprocessableEntity)
	wantProblem(t, patch("dev", map[string]any{"name": ""}), http.StatusUnprocessableEntity)
	wantProblem(t, patch("dev", map[string]any{"key": "development"}), http.StatusBadRequest)
	wantProblem(t, patch("nope", map[string]any{"name": "x"}), http.StatusNotFound)
}

func TestANewEnvironmentCopiesValuesFromTheChosenSource(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	wantStatus(t, setValue(t, srv, c, "new-checkout", "staging", true, 1), http.StatusOK)

	r := mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "qa", "source": "staging"})
	if r.Body["sort_order"] != 3.0 {
		t.Errorf("qa sort_order = %v, want 3, after the others", r.Body["sort_order"])
	}
	k := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/qa/sdk-keys", nil).Body["key"].(string)
	if got := servedFlags(t, srv, k)["new-checkout"].Value; got != true {
		t.Errorf("qa serves %v, want staging's value true", got)
	}

	// The default source is the first environment by order, not by age.
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/staging", map[string]any{"position": 1}, c), http.StatusOK)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "dev"})
	k = mustCreate(t, srv, c, "/api/v1/projects/shop/environments/dev/sdk-keys", nil).Body["key"].(string)
	if got := servedFlags(t, srv, k)["new-checkout"].Value; got != true {
		t.Errorf("dev serves %v, want the first environment's (staging's) value true", got)
	}

	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects/shop/environments", map[string]any{"key": "x", "source": "nope"}, c), http.StatusUnprocessableEntity)
}

func TestKeysAreUniquePerTenantAndPerProject(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "blog"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "prod"})
	mustCreate(t, srv, c, "/api/v1/projects/blog/environments", map[string]any{"key": "prod"}) // another project: fine

	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects", map[string]any{"key": "shop"}, c), http.StatusConflict)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects/blog/environments", map[string]any{"key": "prod"}, c), http.StatusConflict)
}

func TestArchivingAProjectStopsServingItAndKeepsItsKeyTaken(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "blog"})
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})
	prodID := call(t, srv.URL, "GET", "/api/v1/projects/shop", nil, c).Body["environments"].([]any)[0].(map[string]any)["id"]
	conn := listen(t, env["DATABASE_URL"])

	wantStatus(t, call(t, srv.URL, "POST", "/api/v1/projects/shop/archive", nil, c), http.StatusNoContent)

	if got := nextNotification(t, conn, 2*time.Second); !strings.HasPrefix(got, fmt.Sprint(prodID)+":") {
		t.Errorf("archiving notified %q, want prod's environment", got)
	}
	if r := fetchFlags(t, srv, key, ""); r.Status != http.StatusUnauthorized {
		t.Errorf("SDK key of an archived project = %d, want 401", r.Status)
	}
	if keys, _ := listPage(t, srv, c, "/api/v1/projects"); !reflect.DeepEqual(keys, []string{"blog"}) {
		t.Errorf("projects listed %v, want only blog", keys)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/shop", nil, c), http.StatusNotFound)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/shop/flags", nil, c), http.StatusNotFound)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects/shop/archive", nil, c), http.StatusNotFound)
	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects", map[string]any{"key": "shop"}, c), http.StatusConflict)
	if rows := auditRows(t, env["DATABASE_URL"], "project.archived"); len(rows) != 1 || rows[0].ActorDisplay != adminEmail {
		t.Errorf("audit project.archived = %+v, want one row by %s", rows, adminEmail)
	}
}

func TestAFlagNeedsAnEnvironmentToKeepItsValue(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": "shop"})

	wantProblem(t, call(t, srv.URL, "POST", "/api/v1/projects/shop/flags",
		map[string]any{"key": "new-checkout", "type": "boolean", "value": true}, c), http.StatusConflict)
}

func TestChangesRacingAProjectArchiveWaitAndFindNothing(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})

	// Play an archive that has changed the project but not yet committed.
	ctx := context.Background()
	tx, err := servertest.Connect(t, env["DATABASE_URL"]).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE projects SET archived_at = now() WHERE key = 'shop'`); err != nil {
		t.Fatal(err)
	}
	value := make(chan response)
	key := make(chan response)
	go func() { value <- setValue(t, srv, c, "new-checkout", "prod", true, 1) }()
	go func() { key <- call(t, srv.URL, "POST", "/api/v1/projects/shop/environments/prod/sdk-keys", nil, c) }()
	select {
	case r := <-value:
		t.Fatalf("the value change finished (%d) while an archive held the project", r.Status)
	case r := <-key:
		t.Fatalf("the SDK key creation finished (%d) while an archive held the project", r.Status)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	wantProblem(t, <-value, http.StatusNotFound)
	wantProblem(t, <-key, http.StatusNotFound)
	// Only the setup's own key creation is on record.
	for action, want := range map[string]int{"flag.value.updated": 0, "sdk_key.created": 1} {
		if n := len(auditRows(t, env["DATABASE_URL"], action)); n != want {
			t.Errorf("%s rows = %d, want %d: a change to an archived project was recorded", action, n, want)
		}
	}
}
