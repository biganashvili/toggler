package e2e

import (
	"context"
	"encoding/json"
	"net/http"
	"reflect"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// servedFlags fetches the SDK snapshot and returns its flags by key.
func servedFlags(t *testing.T, srv *servertest.Server, sdkKey string) map[string]struct {
	Type  string `json:"type"`
	Value any    `json:"value"`
} {
	t.Helper()
	r := fetchFlags(t, srv, sdkKey, "")
	if r.Status != http.StatusOK {
		t.Fatalf("GET /sdk/v1/flags = %d: %s", r.Status, r.Raw)
	}
	var body struct {
		Flags map[string]struct {
			Type  string `json:"type"`
			Value any    `json:"value"`
		} `json:"flags"`
	}
	if err := json.Unmarshal(r.Raw, &body); err != nil {
		t.Fatal(err)
	}
	return body.Flags
}

func TestFlagsOfEveryTypeAreServedWithTheirInitialValue(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})

	want := map[string]struct {
		typ   string
		value any
	}{
		"new-checkout":   {"boolean", true},
		"banner-text":    {"string", "Hello"},
		"max-upload-mb":  {"number", 50.0},
		"pricing-config": {"object", map[string]any{"tier": "pro", "seats": 5.0}},
	}
	for k, f := range want {
		r := mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": k, "type": f.typ, "value": f.value})
		values, _ := r.Body["values"].(map[string]any)
		if len(values) != 2 || !reflect.DeepEqual(values["prod"], f.value) || !reflect.DeepEqual(values["staging"], f.value) {
			t.Errorf("created %s with values %v, want %v in prod and staging", k, values, f.value)
		}
	}

	got := servedFlags(t, srv, key)
	for k, f := range want {
		if got[k].Type != f.typ || !reflect.DeepEqual(got[k].Value, f.value) {
			t.Errorf("served %s = %s %v, want %s %v", k, got[k].Type, got[k].Value, f.typ, f.value)
		}
	}
}

func TestValuesThatDoNotMatchTheTypeAreRejected(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)

	cases := []struct {
		typ   string
		value any
	}{
		{"boolean", "true"},
		{"boolean", 1},
		{"string", 42},
		{"string", nil},
		{"number", "50"},
		{"number", true},
		{"object", []any{1, 2}},
		{"object", nil},
		{"object", "{}"},
		{"date", "2026-01-01"},
	}
	for i, tc := range cases {
		body := map[string]any{"key": "f" + string(rune('a'+i)), "type": tc.typ, "value": tc.value}
		r := call(t, srv.URL, "POST", "/api/v1/projects/shop/flags", body, c)
		if r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s flag with value %#v: status %d, want 422; body: %s", tc.typ, tc.value, r.Status, r.Raw)
		}
	}
}

// setValue PUTs a flag's value in an environment.
func setValue(t *testing.T, srv *servertest.Server, c *http.Cookie, flag, env string, value any, expectedRevision int) response {
	t.Helper()
	return call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/"+flag+"/values/"+env,
		map[string]any{"value": value, "expected_revision": expectedRevision}, c)
}

func TestChangingAValueAppliesAtOnceAndOnlyThere(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	prodKey := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	stagingKey := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/staging/sdk-keys", nil).Body["key"].(string)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "max-upload-mb", "type": "number", "value": 50})

	r := setValue(t, srv, c, "max-upload-mb", "prod", 100, 1)

	wantStatus(t, r, http.StatusOK)
	if r.Body["value"] != 100.0 || r.Body["revision"] != 2.0 {
		t.Fatalf("PUT response = %s, want value 100 at revision 2", r.Raw)
	}
	if got := servedFlags(t, srv, prodKey)["max-upload-mb"].Value; got != 100.0 {
		t.Errorf("prod serves %v right after the change, want 100", got)
	}
	if got := servedFlags(t, srv, stagingKey)["max-upload-mb"].Value; got != 50.0 {
		t.Errorf("staging serves %v, want its own value 50", got)
	}

	wantStatus(t, setValue(t, srv, c, "max-upload-mb", "prod", 150, 2), http.StatusOK)
	if got := servedFlags(t, srv, prodKey)["max-upload-mb"].Value; got != 150.0 {
		t.Errorf("prod serves %v after a second change, want 150", got)
	}
}

func TestAStaleExpectedRevisionIs409AndChangesNothing(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", true, 1), http.StatusOK)
	before := fetchFlags(t, srv, key, "")

	r := setValue(t, srv, c, "new-checkout", "prod", false, 1)

	wantProblem(t, r, http.StatusConflict)
	current, _ := r.Body["current"].(map[string]any)
	if current["value"] != true || current["revision"] != 2.0 {
		t.Errorf("409 should show the current value and revision; got %s", r.Raw)
	}
	after := fetchFlags(t, srv, key, before.ETag)
	if after.Status != http.StatusNotModified {
		t.Errorf("after a rejected change the SDK snapshot changed: %d %s", after.Status, after.Raw)
	}
}

func TestChangingAValueChecksTheTypeAndTheTarget(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})

	wantProblem(t, setValue(t, srv, c, "new-checkout", "prod", "yes", 1), http.StatusUnprocessableEntity)
	wantProblem(t, setValue(t, srv, c, "nope", "prod", true, 1), http.StatusNotFound)
	wantProblem(t, setValue(t, srv, c, "new-checkout", "nope", true, 1), http.StatusNotFound)
	missing := call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod", map[string]any{"value": true}, c)
	wantProblem(t, missing, http.StatusUnprocessableEntity)
	wantProblem(t, call(t, srv.URL, "PUT", "/api/v1/projects/shop/flags/new-checkout/values/prod",
		map[string]any{"value": true, "expected_revision": 1}, nil), http.StatusUnauthorized)
}

func TestAFlagsKeyAndTypeNeverChange(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})

	// No endpoint edits a flag yet (#7), so the guarantee lives in the
	// database, which every future path has to go through.
	db := servertest.Connect(t, env["DATABASE_URL"])
	for _, change := range []string{
		`UPDATE flags SET type = 'string' WHERE key = 'new-checkout'`,
		`UPDATE flags SET key = 'old-checkout' WHERE key = 'new-checkout'`,
	} {
		if _, err := db.Exec(context.Background(), change); err == nil {
			t.Errorf("%s succeeded", change)
		}
	}
	if _, err := db.Exec(context.Background(), `UPDATE flags SET name = 'New checkout' WHERE key = 'new-checkout'`); err != nil {
		t.Errorf("renaming a flag failed: %v", err)
	}
	if got := servedFlags(t, srv, key)["new-checkout"]; got.Type != "boolean" || got.Value != true {
		t.Errorf("served %+v, want boolean true", got)
	}
}

func TestAWrongTypeIs422EvenAtAStaleRevision(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})

	wantProblem(t, setValue(t, srv, c, "new-checkout", "prod", "yes", 7), http.StatusUnprocessableEntity)
}

func TestProtectedEnvironmentsRefuseDirectChanges(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	// Nothing can turn protection on yet (#23); until change requests exist,
	// a protected environment must not be changed without one.
	if _, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`UPDATE environments SET protected = true WHERE key = 'prod'`); err != nil {
		t.Fatal(err)
	}

	wantProblem(t, setValue(t, srv, c, "new-checkout", "prod", true, 1), http.StatusConflict)
	if got := servedFlags(t, srv, key)["new-checkout"].Value; got != false {
		t.Errorf("protected prod serves %v, want false", got)
	}
}
