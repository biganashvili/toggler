package e2e

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// wantRateLimited checks r is a 429 problem with a Retry-After header.
func wantRateLimited(t *testing.T, r response) {
	t.Helper()
	wantProblem(t, r, http.StatusTooManyRequests)
	if r.Header.Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
}

func TestLoginIsLimitedPerAccount(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	for i := range 5 {
		r := attemptLogin(t, srv, adminEmail, "wrong password "+fmt.Sprint(i))
		wantProblem(t, r, http.StatusUnauthorized)
	}
	// The account is now locked out, even with the right password...
	wantRateLimited(t, attemptLogin(t, srv, adminEmail, adminPassword))
	// ...but other accounts from the same IP are not.
	wantProblem(t, attemptLogin(t, srv, "someone@example.com", "wrong password"), http.StatusUnauthorized)
}

func TestLoginIsLimitedPerIP(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	n := 0
	allowedBeforeLimit(t, 19, 10, func() response { // setup already took one of the 20
		n++
		r := attemptLogin(t, srv, fmt.Sprintf("user%d@example.com", n), "wrong password")
		if r.Status != http.StatusUnauthorized && r.Status != http.StatusTooManyRequests {
			t.Fatalf("login = %d; body: %s", r.Status, r.Raw)
		}
		return r
	})
}

// allowedBeforeLimit sends requests until the first 429 and returns how many
// were answered before it. Buckets refill while the loop runs, so the count
// can exceed the burst a little; it fails if no 429 comes within burst+slack.
func allowedBeforeLimit(t *testing.T, burst, slack int, send func() response) int {
	t.Helper()
	for i := range burst + slack {
		r := send()
		if r.Status == http.StatusTooManyRequests {
			wantRateLimited(t, r)
			if i < burst {
				t.Fatalf("limited after %d requests, want at least the burst of %d", i, burst)
			}
			return i
		}
	}
	t.Fatalf("no 429 within %d requests (burst %d)", burst+slack, burst)
	return 0
}

func TestAPIIsLimitedPerAccount(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))
	c := login(t, srv, adminEmail, adminPassword)

	allowedBeforeLimit(t, 300, 100, func() response {
		r := call(t, srv.URL, "GET", "/api/v1/me", nil, c)
		if r.Status != http.StatusOK && r.Status != http.StatusTooManyRequests {
			t.Fatalf("GET /me = %d; body: %s", r.Status, r.Raw)
		}
		return r
	})
	// The IP itself still has room: an anonymous request gets 401, not 429.
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, nil), http.StatusUnauthorized)
}

func TestAPIIsLimitedPerIP(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	allowedBeforeLimit(t, 600, 200, func() response {
		r := call(t, srv.URL, "GET", "/api/v1/me", nil, nil)
		if r.Status != http.StatusUnauthorized && r.Status != http.StatusTooManyRequests {
			t.Fatalf("GET /me = %d; body: %s", r.Status, r.Raw)
		}
		return r
	})
}

func TestSetupSharesTheLoginLimitPerIP(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	allowedBeforeLimit(t, 19, 10, func() response { // the first setup already took one
		r := attemptSetup(t, srv, "late@example.com")
		if r.Status != http.StatusConflict && r.Status != http.StatusTooManyRequests {
			t.Fatalf("setup = %d; body: %s", r.Status, r.Raw)
		}
		return r
	})
}
