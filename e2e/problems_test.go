package e2e

import (
	"net/http"
	"strings"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

func TestAPIErrorsAreProblemJSON(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	t.Run("unknown endpoint", func(t *testing.T) {
		wantProblem(t, call(t, srv.URL, "GET", "/api/v1/nope", nil, nil), http.StatusNotFound)
	})
	t.Run("wrong method", func(t *testing.T) {
		wantProblem(t, call(t, srv.URL, "DELETE", "/api/v1/setup", nil, nil), http.StatusMethodNotAllowed)
	})
	t.Run("not JSON", func(t *testing.T) {
		resp, err := http.Post(srv.URL+"/api/v1/setup", "application/x-www-form-urlencoded", strings.NewReader("email=a"))
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if resp.StatusCode != http.StatusUnsupportedMediaType || resp.Header.Get("Content-Type") != "application/problem+json" {
			t.Fatalf("got %d %s, want 415 problem+json", resp.StatusCode, resp.Header.Get("Content-Type"))
		}
	})
	t.Run("malformed JSON", func(t *testing.T) {
		wantProblem(t, call(t, srv.URL, "POST", "/api/v1/setup", "{", nil), http.StatusBadRequest)
	})
}

func TestAPIBeforeStartupIsA503Problem(t *testing.T) {
	srv := servertest.Launch(t, servertest.DefaultEnv(t).With("AUTO_MIGRATE", "false"))

	r := call(t, srv.URL, "GET", "/api/v1/me", nil, nil)
	wantProblem(t, r, http.StatusServiceUnavailable)
	if r.Header.Get("Retry-After") == "" {
		t.Error("503 without Retry-After")
	}
}
