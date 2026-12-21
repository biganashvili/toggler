package e2e

import (
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

const sessionCookie = "toggler_session"

// startWithAdmin starts a server and creates the first admin through setup.
func startWithAdmin(t *testing.T, env servertest.Env) *servertest.Server {
	t.Helper()
	srv := servertest.Start(t, env)
	wantStatus(t, attemptSetup(t, srv, adminEmail), http.StatusCreated)
	return srv
}

// attemptSetup posts to /api/v1/setup with email and adminPassword.
func attemptSetup(t *testing.T, srv *servertest.Server, email string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/setup", map[string]string{"email": email, "password": adminPassword}, nil)
}

func attemptLogin(t *testing.T, srv *servertest.Server, email, password string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/auth/login", map[string]string{"email": email, "password": password}, nil)
}

// login signs in and returns the session cookie.
func login(t *testing.T, srv *servertest.Server, email, password string) *http.Cookie {
	t.Helper()
	r := attemptLogin(t, srv, email, password)
	wantStatus(t, r, http.StatusOK)
	for _, c := range r.Cookies {
		if c.Name == sessionCookie {
			return c
		}
	}
	t.Fatalf("login set no %s cookie; Set-Cookie: %v", sessionCookie, r.Header.Values("Set-Cookie"))
	return nil
}

func TestLoginSetsAHardenedSessionCookieAndMeReturnsTheUser(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	c := login(t, srv, adminEmail, adminPassword)
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie HttpOnly=%v Secure=%v SameSite=%v, want HttpOnly, Secure, SameSite=Lax", c.HttpOnly, c.Secure, c.SameSite)
	}

	me := call(t, srv.URL, "GET", "/api/v1/me", nil, c)
	wantStatus(t, me, http.StatusOK)
	tenant, _ := me.Body["tenant"].(map[string]any)
	if me.Body["email"] != adminEmail || me.Body["role"] != "admin" || tenant["name"] != "default" {
		t.Fatalf("GET /me = %s, want %s, admin, tenant default", me.Raw, adminEmail)
	}
}

func TestMeWithoutASessionIs401(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, nil), http.StatusUnauthorized)
	bogus := &http.Cookie{Name: sessionCookie, Value: "not-a-session"}
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, bogus), http.StatusUnauthorized)
}

func TestWrongPasswordAndUnknownEmailGetTheSame401(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))

	wrong := call(t, srv.URL, "POST", "/api/v1/auth/login", map[string]string{"email": adminEmail, "password": "not the password"}, nil)
	unknown := call(t, srv.URL, "POST", "/api/v1/auth/login", map[string]string{"email": "nobody@example.com", "password": adminPassword}, nil)

	wantProblem(t, wrong, http.StatusUnauthorized)
	wantProblem(t, unknown, http.StatusUnauthorized)
	if wrong.Raw != unknown.Raw {
		t.Errorf("responses differ, revealing which emails exist:\n wrong password: %s\n unknown email:  %s", wrong.Raw, unknown.Raw)
	}
	if len(wrong.Cookies)+len(unknown.Cookies) != 0 {
		t.Error("a failed login set a cookie")
	}
}

func TestLogoutEndsTheSession(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t))
	c := login(t, srv, adminEmail, adminPassword)

	out := call(t, srv.URL, "POST", "/api/v1/auth/logout", nil, c)
	wantStatus(t, out, http.StatusNoContent)
	cleared := false
	for _, k := range out.Cookies {
		cleared = cleared || (k.Name == sessionCookie && k.MaxAge < 0)
	}
	if !cleared {
		t.Errorf("logout did not clear the cookie; Set-Cookie: %v", out.Header.Values("Set-Cookie"))
	}

	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c), http.StatusUnauthorized)
}

func TestSessionsExpireAfterSessionTTL(t *testing.T) {
	srv := startWithAdmin(t, servertest.DefaultEnv(t).With("SESSION_TTL", "1s"))
	c := login(t, srv, adminEmail, adminPassword)
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c), http.StatusOK)

	time.Sleep(1500 * time.Millisecond)

	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c), http.StatusUnauthorized)
}

func TestSessionCookieFollowsPublicURL(t *testing.T) {
	cases := []struct {
		publicURL  string
		wantSecure bool
	}{
		{"https://flags.example.com", true},
		{"http://localhost:8080", true}, // browsers treat localhost as secure
		{"http://flags.internal:8080", false},
	}
	for _, tc := range cases {
		t.Run(tc.publicURL, func(t *testing.T) {
			srv := startWithAdmin(t, servertest.DefaultEnv(t).With("PUBLIC_URL", tc.publicURL))
			if c := login(t, srv, adminEmail, adminPassword); c.Secure != tc.wantSecure {
				t.Fatalf("Secure = %v, want %v", c.Secure, tc.wantSecure)
			}
			warned := countMsg(srv.Logs(), "session cookies are not Secure: PUBLIC_URL is plain http") == 1
			if warned == tc.wantSecure {
				t.Fatalf("startup warning logged = %v, want %v", warned, !tc.wantSecure)
			}
		})
	}
}
