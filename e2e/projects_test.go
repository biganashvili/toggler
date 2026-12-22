package e2e

import (
	"net/http"
	"strings"
	"testing"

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
