package e2e

import (
	"context"
	"net/http"
	"reflect"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// listFlags GETs one page of the shop project's flags.
func listFlags(t *testing.T, srv *servertest.Server, c *http.Cookie, query string) (keys []string, items []map[string]any, next string) {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/projects/shop/flags"+query, nil, c)
	wantStatus(t, r, http.StatusOK)
	list, _ := r.Body["items"].([]any)
	for _, it := range list {
		m, _ := it.(map[string]any)
		items = append(items, m)
		k, _ := m["key"].(string)
		keys = append(keys, k)
	}
	next, _ = r.Body["next_cursor"].(string)
	return keys, items, next
}

func createFlag(t *testing.T, srv *servertest.Server, c *http.Cookie, key string, value any) {
	t.Helper()
	typ := "string"
	if _, ok := value.(bool); ok {
		typ = "boolean"
	}
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": key, "type": typ, "value": value})
}

func TestFlagsAreListedByKeyWithTheirValues(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	createFlag(t, srv, c, "new-checkout", false)
	createFlag(t, srv, c, "banner-text", "Hello")
	wantStatus(t, setValue(t, srv, c, "new-checkout", "staging", true, 1), http.StatusOK)

	keys, items, next := listFlags(t, srv, c, "")
	if !reflect.DeepEqual(keys, []string{"banner-text", "new-checkout"}) || next != "" {
		t.Fatalf("listed %v (next %q), want banner-text, new-checkout and no next page", keys, next)
	}
	want := map[string]any{"prod": false, "staging": true}
	if got := items[1]["values"]; !reflect.DeepEqual(got, want) {
		t.Errorf("new-checkout values %v, want %v", got, want)
	}
	if got, ok := items[1]["archived_at"]; !ok || got != nil {
		t.Errorf("archived_at = %v (present %v), want null", got, ok)
	}
}

func TestTheFlagListIsPagedByCursor(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	for _, k := range []string{"e", "a", "d", "b", "c"} {
		createFlag(t, srv, c, k, true)
	}

	var all []string
	query := "?limit=2"
	for page := 0; page < 5; page++ {
		keys, _, next := listFlags(t, srv, c, query)
		if len(keys) > 2 {
			t.Fatalf("page %d has %d flags, want at most 2", page, len(keys))
		}
		all = append(all, keys...)
		if next == "" {
			break
		}
		query = "?limit=2&cursor=" + next
	}
	if !reflect.DeepEqual(all, []string{"a", "b", "c", "d", "e"}) {
		t.Fatalf("paged through %v, want a to e once each", all)
	}
}

func TestBadListParametersAreRejected(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	for _, q := range []string{"?limit=0", "?limit=501", "?limit=x", "?cursor=%25%25", "?archived=maybe"} {
		wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/shop/flags"+q, nil, c), http.StatusBadRequest)
	}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/nope/flags", nil, c), http.StatusNotFound)
}

func flagAction(t *testing.T, srv *servertest.Server, c *http.Cookie, flag, action string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/projects/shop/flags/"+flag+"/"+action, nil, c)
}

func TestArchivingStopsServingAFlagAndRestoringBringsBackItsValues(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	createFlag(t, srv, c, "new-checkout", false)
	createFlag(t, srv, c, "banner-text", "Hello")
	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", true, 1), http.StatusOK)
	before := fetchFlags(t, srv, key, "")

	r := flagAction(t, srv, c, "new-checkout", "archive")
	wantStatus(t, r, http.StatusOK)
	if r.Body["archived_at"] == nil {
		t.Fatalf("archive answered archived_at null: %s", r.Raw)
	}
	if _, served := servedFlags(t, srv, key)["new-checkout"]; served {
		t.Fatal("an archived flag is still in the SDK snapshot")
	}
	if after := fetchFlags(t, srv, key, before.Header.Get("ETag")); after.Status != http.StatusOK {
		t.Fatalf("snapshot after archiving answered %d to the old ETag, want a new version", after.Status)
	}
	if keys, _, _ := listFlags(t, srv, c, ""); !reflect.DeepEqual(keys, []string{"banner-text"}) {
		t.Errorf("listed %v, want only banner-text in use", keys)
	}
	if keys, _, _ := listFlags(t, srv, c, "?archived=true"); !reflect.DeepEqual(keys, []string{"new-checkout"}) {
		t.Errorf("listed archived %v, want new-checkout", keys)
	}
	wantProblem(t, setValue(t, srv, c, "new-checkout", "prod", false, 2), http.StatusConflict)

	r = flagAction(t, srv, c, "new-checkout", "restore")
	wantStatus(t, r, http.StatusOK)
	if r.Body["archived_at"] != nil {
		t.Fatalf("restore answered archived_at %v, want null", r.Body["archived_at"])
	}
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != true {
		t.Fatalf("restored flag serves %v, want its value before archiving, true", got)
	}
}

func TestArchivingTwiceOrRestoringAFlagInUseIsAConflict(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	createFlag(t, srv, c, "new-checkout", false)

	wantProblem(t, flagAction(t, srv, c, "new-checkout", "restore"), http.StatusConflict)
	wantStatus(t, flagAction(t, srv, c, "new-checkout", "archive"), http.StatusOK)
	wantProblem(t, flagAction(t, srv, c, "new-checkout", "archive"), http.StatusConflict)
	wantProblem(t, flagAction(t, srv, c, "nope", "archive"), http.StatusNotFound)
}

func TestNameAndDescriptionCanBeEdited(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	createFlag(t, srv, c, "new-checkout", false)
	path := "/api/v1/projects/shop/flags/new-checkout"

	r := call(t, srv.URL, "PATCH", path, map[string]any{"description": "The redesigned checkout"}, c)
	wantStatus(t, r, http.StatusOK)
	r = call(t, srv.URL, "PATCH", path, map[string]any{"name": "New checkout"}, c)
	wantStatus(t, r, http.StatusOK)

	r = call(t, srv.URL, "GET", path, nil, c)
	wantStatus(t, r, http.StatusOK)
	if r.Body["name"] != "New checkout" || r.Body["description"] != "The redesigned checkout" {
		t.Errorf("after editing, name %q description %q", r.Body["name"], r.Body["description"])
	}
	if r.Body["key"] != "new-checkout" || !reflect.DeepEqual(r.Body["values"], map[string]any{"prod": false}) {
		t.Errorf("editing changed key or values: %s", r.Raw)
	}

	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"name": "  "}, c), http.StatusUnprocessableEntity)
	wantProblem(t, call(t, srv.URL, "PATCH", path, map[string]any{"key": "other"}, c), http.StatusBadRequest)
	wantProblem(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop/flags/nope", map[string]any{"name": "x"}, c), http.StatusNotFound)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/nope", nil, c), http.StatusNotFound)
}

func TestAFlagCanBeDeletedOnlyOnceArchived(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	createFlag(t, srv, c, "new-checkout", false)
	path := "/api/v1/projects/shop/flags/new-checkout"

	wantProblem(t, call(t, srv.URL, "DELETE", path, nil, c), http.StatusConflict)
	wantStatus(t, flagAction(t, srv, c, "new-checkout", "archive"), http.StatusOK)
	wantStatus(t, call(t, srv.URL, "DELETE", path, nil, c), http.StatusNoContent)

	wantProblem(t, call(t, srv.URL, "GET", path, nil, c), http.StatusNotFound)
	if keys, _, _ := listFlags(t, srv, c, "?archived=true"); len(keys) != 0 {
		t.Errorf("listed archived %v after deleting, want none", keys)
	}
	// The key is free again.
	createFlag(t, srv, c, "new-checkout", true)
}

func TestAValueChangeRacingAnArchiveWaitsAndIsRefused(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	shopProdSDKKey(t, srv, c)
	createFlag(t, srv, c, "new-checkout", false)

	// Play an archive that has changed the flag but not yet committed.
	ctx := context.Background()
	tx, err := servertest.Connect(t, env["DATABASE_URL"]).Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, `UPDATE flags SET archived_at = now() WHERE key = 'new-checkout'`); err != nil {
		t.Fatal(err)
	}
	done := goCall(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod", map[string]any{"value": true, "expected_revision": 1}, c)
	select {
	case r := <-done:
		t.Fatalf("the value change finished (%d) while an archive held the flag", r.Status)
	case <-time.After(300 * time.Millisecond):
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}

	wantProblem(t, <-done, http.StatusConflict)
	r := call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/new-checkout", nil, c)
	if got := r.Body["values"]; !reflect.DeepEqual(got, map[string]any{"prod": false}) {
		t.Errorf("values after the race = %v, want prod still false", got)
	}
}

func TestFlagsShowEachValuesRevisionForTheNextEdit(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})

	created := mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "banner", "type": "string", "value": "hi"})
	if want := map[string]any{"prod": 1.0, "staging": 1.0}; !reflect.DeepEqual(created.Body["revisions"], want) {
		t.Errorf("created flag revisions = %v, want %v", created.Body["revisions"], want)
	}

	wantStatus(t, setValue(t, srv, c, "banner", "prod", "hello", 1), http.StatusOK)
	want := map[string]any{"prod": 2.0, "staging": 1.0}
	got := call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/banner", nil, c)
	wantStatus(t, got, http.StatusOK)
	if !reflect.DeepEqual(got.Body["revisions"], want) {
		t.Errorf("GET flag revisions = %v, want %v", got.Body["revisions"], want)
	}
	_, items, _ := listFlags(t, srv, c, "")
	if !reflect.DeepEqual(items[0]["revisions"], want) {
		t.Errorf("listed flag revisions = %v, want %v", items[0]["revisions"], want)
	}
	// The revision shown is the one an edit must send.
	wantStatus(t, setValue(t, srv, c, "banner", "prod", "hey", int(got.Body["revisions"].(map[string]any)["prod"].(float64))), http.StatusOK)
}

func TestFlagsCanBeSearchedByKeyOrNameInAnyCase(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	for _, f := range []map[string]any{
		{"key": "new-checkout", "name": "New checkout"},
		{"key": "checkout-banner", "name": "Banner"},
		{"key": "dark-mode", "name": "Dark mode for Checkout"},
		{"key": "search-v2", "name": "Search"},
	} {
		f["type"], f["value"] = "boolean", false
		mustCreate(t, srv, c, "/api/v1/projects/shop/flags", f)
	}

	keys, _, _ := listFlags(t, srv, c, "?search=CHECKOUT")
	if want := []string{"checkout-banner", "dark-mode", "new-checkout"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("search=CHECKOUT = %v, want %v (key or name, any case)", keys, want)
	}

	// Search pages like any list.
	first, _, next := listFlags(t, srv, c, "?search=checkout&limit=2")
	rest, _, last := listFlags(t, srv, c, "?search=checkout&limit=2&cursor="+next)
	if !reflect.DeepEqual(append(first, rest...), []string{"checkout-banner", "dark-mode", "new-checkout"}) || last != "" {
		t.Errorf("paged search = %v then %v (next %q)", first, rest, last)
	}

	// % and _ are matched literally, not as patterns.
	if keys, _, _ := listFlags(t, srv, c, "?search=%25"); len(keys) != 0 {
		t.Errorf("search=%% = %v, want none", keys)
	}
	wantStatus(t, flagAction(t, srv, c, "dark-mode", "archive"), http.StatusOK)
	if keys, _, _ := listFlags(t, srv, c, "?archived=true&search=checkout"); !reflect.DeepEqual(keys, []string{"dark-mode"}) {
		t.Errorf("archived search = %v, want [dark-mode]", keys)
	}
}
