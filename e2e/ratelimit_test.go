package e2e

import (
	"fmt"
	"net/http"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

func attemptLogin(t *testing.T, srv *servertest.Server, email, password string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/auth/login", map[string]string{"email": email, "password": password}, nil)
}

// wantRateLimited checks r is a 429 problem with a Retry-After header.
func wantRateLimited(t *testing.T, r response) {
	t.Helper()
	wantProblem(t, r, http.StatusTooManyRequests)
	if r.Header.Get("Retry-After") == "" {
		t.Fatal("429 without Retry-After")
	}
}

func TestLoginIsLimitedPerAccount(t *testing.T) {
	srv := setUp(t, servertest.DefaultEnv(t))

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
	srv := setUp(t, servertest.DefaultEnv(t))

	for i := range 20 {
		r := attemptLogin(t, srv, fmt.Sprintf("user%d@example.com", i), "wrong password")
		wantProblem(t, r, http.StatusUnauthorized)
	}
	wantRateLimited(t, attemptLogin(t, srv, "user-new@example.com", "wrong password"))
}

func TestAPIIsLimitedPerAccount(t *testing.T) {
	srv := setUp(t, servertest.DefaultEnv(t))
	c := login(t, srv, adminEmail, adminPassword)

	for range 300 {
		wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c), http.StatusOK)
	}
	wantRateLimited(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c))
	// The IP itself still has room: an anonymous request gets 401, not 429.
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, nil), http.StatusUnauthorized)
}

func TestAPIIsLimitedPerIP(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	for range 600 {
		wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, nil), http.StatusUnauthorized)
	}
	wantRateLimited(t, call(t, srv.URL, "GET", "/api/v1/me", nil, nil))
}
