package e2e

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/servertest"
)

// visited is what a browser got for a visit.
type visited struct {
	Status   int
	Location string // where it is redirected to
	Cookies  []*http.Cookie
}

// visit opens path as a browser would, without following a redirect.
func visit(t *testing.T, srv *servertest.Server, path string, cookies ...*http.Cookie) visited {
	t.Helper()
	req, err := http.NewRequest("GET", srv.URL+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range cookies {
		req.AddCookie(c)
	}
	c := servertest.Client()
	c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	r, err := c.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer r.Body.Close()
	return visited{r.StatusCode, r.Header.Get("Location"), r.Cookies()}
}

func (p visited) cookie(name string) *http.Cookie {
	for _, c := range p.Cookies {
		if c.Name == name && c.Value != "" {
			return c
		}
	}
	return nil
}

func oidcEdit(p *identityProvider) map[string]any {
	return map[string]any{"name": "Acme ID", "issuer": p.URL, "client_id": oidcClientID, "client_secret": oidcClientSecret}
}

func putOIDC(t *testing.T, srv *servertest.Server, c *http.Cookie, body any) response {
	t.Helper()
	return call(t, srv.URL, "PUT", "/api/v1/sso/oidc", body, c)
}

// withSSO is a licensed server with p set as its provider.
func withSSO(t *testing.T, env servertest.Env) (*servertest.Server, *http.Cookie, *identityProvider) {
	t.Helper()
	srv, admin := adminSession(t, env)
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO))
	p := newIdentityProvider(t)
	wantStatus(t, putOIDC(t, srv, admin, oidcEdit(p)), http.StatusOK)
	return srv, admin, p
}

// startLogin clicks the login button: it returns where the browser is sent
// and the cookie it keeps.
func startLogin(t *testing.T, srv *servertest.Server) (location string, attempt *http.Cookie) {
	t.Helper()
	r := visit(t, srv, "/api/v1/sso/oidc/login")
	attempt = r.cookie("toggler_sso")
	if r.Status != http.StatusFound || attempt == nil {
		t.Fatalf("login = %d to %q, want a redirect with an attempt cookie", r.Status, r.Location)
	}
	if !attempt.HttpOnly || !attempt.Secure || attempt.SameSite != http.SameSiteLaxMode {
		t.Errorf("attempt cookie %v, want HttpOnly, Secure, SameSite=Lax", attempt)
	}
	return r.Location, attempt
}

func finishLogin(t *testing.T, srv *servertest.Server, q url.Values, cookies ...*http.Cookie) visited {
	t.Helper()
	return visit(t, srv, "/api/v1/sso/oidc/callback?"+q.Encode(), cookies...)
}

// ssoLogin logs in through p with the claims, start to finish.
func ssoLogin(t *testing.T, srv *servertest.Server, p *identityProvider, c claims) visited {
	t.Helper()
	location, attempt := startLogin(t, srv)
	return finishLogin(t, srv, p.authorize(t, location, c), attempt)
}

// wantIn checks the login succeeded and returns who is logged in.
func wantIn(t *testing.T, srv *servertest.Server, r visited) response {
	t.Helper()
	c := r.cookie(sessionCookie)
	if c == nil || r.Location != "http://localhost:8080/" {
		t.Fatalf("login went to %q with session %v, want the UI with a session; logs: %v", r.Location, c, lastWarning(srv))
	}
	if !c.HttpOnly || !c.Secure {
		t.Errorf("session cookie %v, want HttpOnly and Secure", c)
	}
	me := call(t, srv.URL, "GET", "/api/v1/me", nil, c)
	wantStatus(t, me, http.StatusOK)
	return me
}

// wantOut checks the login was refused, for this reason.
func wantOut(t *testing.T, srv *servertest.Server, r visited, reason string) {
	t.Helper()
	if got, want := r.Location, "http://localhost:8080/?sso_error="+reason; got != want {
		t.Errorf("login went to %q, want %q; logs: %v", got, want, lastWarning(srv))
	}
	if c := r.cookie(sessionCookie); c != nil {
		t.Error("a refused login set a session cookie")
	}
}

func lastWarning(srv *servertest.Server) servertest.LogLine {
	logs := srv.Logs()
	for _, l := range slices.Backward(logs) {
		if l.Level() == "WARN" {
			return l
		}
	}
	return nil
}

func verified(sub, email string) claims {
	return claims{"sub": sub, "email": email, "email_verified": true}
}

func userEmails(t *testing.T, srv *servertest.Server, admin *http.Cookie) []string {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/users", nil, admin)
	wantStatus(t, r, http.StatusOK)
	var out []string
	for _, it := range r.Body["items"].([]any) {
		out = append(out, it.(map[string]any)["email"].(string))
	}
	return out
}

func TestSingleSignOnAnswers402WithoutALicense(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	for _, c := range []struct{ method, path string }{
		{"GET", "/api/v1/sso"}, {"GET", "/api/v1/sso/oidc"}, {"PUT", "/api/v1/sso/oidc"}, {"DELETE", "/api/v1/sso/oidc"},
		{"GET", "/api/v1/sso/oidc/login"}, {"GET", "/api/v1/sso/oidc/callback"},
	} {
		wantProblem(t, call(t, srv.URL, c.method, c.path, nil, admin), http.StatusPaymentRequired)
	}
}

func TestAnAdminSetsAnOIDCProviderAndItsSecretIsNeverShown(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO))
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	p := newIdentityProvider(t)

	// Before: nothing to offer, but the redirect URL to register is known.
	r := call(t, srv.URL, "GET", "/api/v1/sso/oidc", nil, admin)
	if r.Body["provider"] != nil || r.Body["redirect_url"] != "http://localhost:8080/api/v1/sso/oidc/callback" {
		t.Errorf("unset provider = %s", r.Raw)
	}
	if r := call(t, srv.URL, "GET", "/api/v1/sso", nil, nil); r.Status != http.StatusOK || r.Body["oidc"] != nil {
		t.Errorf("options = %d %s, want none", r.Status, r.Raw)
	}
	wantOut(t, srv, visit(t, srv, "/api/v1/sso/oidc/login"), "not_configured")

	for _, m := range []string{"GET", "PUT", "DELETE"} {
		wantProblem(t, call(t, srv.URL, m, "/api/v1/sso/oidc", nil, member), http.StatusForbidden)
		wantProblem(t, call(t, srv.URL, m, "/api/v1/sso/oidc", nil, nil), http.StatusUnauthorized)
	}
	for name, change := range map[string]map[string]any{
		"no name":            {"name": " "},
		"no client id":       {"client_id": ""},
		"empty secret":       {"client_secret": ""},
		"no secret":          {"client_secret": nil},
		"plain http":         {"issuer": "http://login.example.com"},
		"not a URL":          {"issuer": "login.example.com"},
		"nothing there":      {"issuer": p.URL + "/elsewhere"},
		"not the exact name": {"issuer": p.URL + "/"},
	} {
		body := oidcEdit(p)
		for k, v := range change {
			body[k] = v
		}
		if r := putOIDC(t, srv, admin, body); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", name, r.Status, r.Raw)
		}
	}

	r = putOIDC(t, srv, admin, oidcEdit(p))
	wantStatus(t, r, http.StatusOK)
	got, _ := r.Body["provider"].(map[string]any)
	if got["issuer"] != p.URL || got["client_id"] != oidcClientID || got["name"] != "Acme ID" {
		t.Errorf("set provider = %s", r.Raw)
	}
	opts := call(t, srv.URL, "GET", "/api/v1/sso", nil, nil)
	if o, _ := opts.Body["oidc"].(map[string]any); o["name"] != "Acme ID" {
		t.Errorf("options = %s, want Acme ID", opts.Raw)
	}

	// Renaming keeps the secret; pointing it at another issuer must not.
	wantStatus(t, putOIDC(t, srv, admin, map[string]any{"name": "Acme", "issuer": p.URL, "client_id": oidcClientID}), http.StatusOK)
	wantIn(t, srv, ssoLogin(t, srv, p, verified("s1", "eve@example.com")))
	other := newIdentityProvider(t)
	wantProblem(t, putOIDC(t, srv, admin, map[string]any{"name": "Acme", "issuer": other.URL, "client_id": oidcClientID}), http.StatusUnprocessableEntity)

	wantStatus(t, call(t, srv.URL, "DELETE", "/api/v1/sso/oidc", nil, admin), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "DELETE", "/api/v1/sso/oidc", nil, admin), http.StatusNotFound)
	wantOut(t, srv, visit(t, srv, "/api/v1/sso/oidc/login"), "not_configured")

	audit := call(t, srv.URL, "GET", "/api/v1/audit", nil, admin)
	items, _ := auditPage(t, srv, admin, "")
	for _, a := range []string{"sso.oidc.updated", "sso.oidc.removed"} {
		if !slices.Contains(actions(items), a) {
			t.Errorf("audit log lacks %s", a)
		}
	}
	for _, raw := range []string{string(r.Raw), string(audit.Raw), string(call(t, srv.URL, "GET", "/api/v1/sso/oidc", nil, admin).Raw)} {
		if strings.Contains(raw, oidcClientSecret) {
			t.Errorf("the client secret is shown in %s", raw)
		}
	}
}

func TestTheFirstLoginCreatesAMemberAndLaterOnesGoByTheProvidersAccount(t *testing.T) {
	srv, admin, p := withSSO(t, servertest.DefaultEnv(t))

	first := wantIn(t, srv, ssoLogin(t, srv, p, verified("sub-1", "Dana@Example.com")))
	if first.Body["email"] != "dana@example.com" || first.Body["role"] != "member" {
		t.Errorf("logged in as %s, want dana@example.com, a member", first.Raw)
	}
	items, _ := auditPage(t, srv, admin, "")
	if got := actions(items); len(got) < 2 || got[0] != "user.identity_linked" || got[1] != "user.created" {
		t.Errorf("audit = %v, want the user created, then linked", got)
	}

	// Their email changes at the provider, and isn't even verified yet.
	again := wantIn(t, srv, ssoLogin(t, srv, p, claims{"sub": "sub-1", "email": "dana.new@example.com", "email_verified": false}))
	if again.Body["id"] != first.Body["id"] {
		t.Errorf("second login is %s, want the same user as %s", again.Raw, first.Raw)
	}
	if got := userEmails(t, srv, admin); len(got) != 2 {
		t.Errorf("users = %v, want the admin and dana", got)
	}
}

func TestAnExistingUserIsMatchedByVerifiedEmailAndKeepsTheirRole(t *testing.T) {
	srv, _, p := withSSO(t, servertest.DefaultEnv(t))

	me := wantIn(t, srv, ssoLogin(t, srv, p, verified("boss", strings.ToUpper(adminEmail))))
	if me.Body["email"] != adminEmail || me.Body["role"] != "admin" {
		t.Errorf("logged in as %s, want the existing admin", me.Raw)
	}
	// Their password still works.
	login(t, srv, adminEmail, adminPassword)
}

func TestAnEmailTheProviderDidNotVerifyMatchesAndCreatesNobody(t *testing.T) {
	srv, admin, p := withSSO(t, servertest.DefaultEnv(t))

	for name, c := range map[string]claims{
		"unverified, an admin's": {"sub": "x", "email": adminEmail, "email_verified": false},
		"unverified, new":        {"sub": "x", "email": "new@example.com", "email_verified": false},
		"a string false":         {"sub": "x", "email": adminEmail, "email_verified": "false"},
		"not an email":           {"sub": "x", "email": "nobody", "email_verified": true},
	} {
		t.Run(name, func(t *testing.T) { wantOut(t, srv, ssoLogin(t, srv, p, c), "email_not_verified") })
	}
	// Silent about it in the ID token: the user info decides, email and all.
	p.userinfo = claims{"sub": "x", "email": adminEmail}
	wantOut(t, srv, ssoLogin(t, srv, p, claims{"sub": "x", "email": adminEmail}), "email_not_verified")
	p.userinfo = claims{"sub": "x", "email": "mallory@example.com", "email_verified": true}
	if me := wantIn(t, srv, ssoLogin(t, srv, p, claims{"sub": "x", "email": adminEmail})); me.Body["email"] != "mallory@example.com" {
		t.Errorf("logged in as %s, want the email the provider vouched for", me.Raw)
	}
	p.userinfo = claims{"sub": "someone else", "email": adminEmail, "email_verified": true}
	wantOut(t, srv, ssoLogin(t, srv, p, claims{"sub": "y"}), "failed")
	// Some providers send the boolean as a string.
	wantIn(t, srv, ssoLogin(t, srv, p, claims{"sub": "z", "email": "zoe@example.com", "email_verified": "true"}))

	want := []string{adminEmail, "mallory@example.com", "zoe@example.com"}
	if got := userEmails(t, srv, admin); !slices.Equal(got, want) {
		t.Errorf("users = %v, want %v", got, want)
	}
}

func TestADisabledUserCannotLogInThroughTheProvider(t *testing.T) {
	srv, admin, p := withSSO(t, servertest.DefaultEnv(t))
	linked := wantIn(t, srv, ssoLogin(t, srv, p, verified("d", "dana@example.com"))).Body["id"].(string)
	unlinked, _ := createUser(t, srv, admin, "eve@example.com", "member")
	for _, id := range []string{linked, unlinked} {
		wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/users/"+id, map[string]any{"disabled": true}, admin), http.StatusOK)
	}

	wantOut(t, srv, ssoLogin(t, srv, p, verified("d", "dana@example.com")), "disabled")
	wantOut(t, srv, ssoLogin(t, srv, p, verified("e", "eve@example.com")), "disabled")
}

func TestAReusedEmailDoesNotOpenItsFormerOwnersAccount(t *testing.T) {
	srv, admin, p := withSSO(t, servertest.DefaultEnv(t))
	id := wantIn(t, srv, ssoLogin(t, srv, p, verified("old", "dana@example.com"))).Body["id"].(string)

	wantOut(t, srv, ssoLogin(t, srv, p, verified("new", "dana@example.com")), "other_identity")

	// It is the same person after all: an admin lets the new account in.
	wantStatus(t, call(t, srv.URL, "POST", "/api/v1/users/"+id+"/reset-password", nil, admin), http.StatusOK)
	if me := wantIn(t, srv, ssoLogin(t, srv, p, verified("new", "dana@example.com"))); me.Body["id"] != id {
		t.Errorf("logged in as %s, want user %s", me.Raw, id)
	}
	wantOut(t, srv, ssoLogin(t, srv, p, verified("old", "dana@example.com")), "other_identity")
}

func TestForgedAndReplayedLoginsAreRefused(t *testing.T) {
	srv, admin, p := withSSO(t, servertest.DefaultEnv(t))
	alice := verified("a", "alice@example.com")

	// A callback in a browser that never started a login, as from a link
	// meant to log the victim in as the attacker.
	location, attempt := startLogin(t, srv)
	q := p.authorize(t, location, alice)
	wantOut(t, srv, finishLogin(t, srv, q), "expired")
	_, others := startLogin(t, srv)
	wantOut(t, srv, finishLogin(t, srv, q, others), "expired")
	wantOut(t, srv, finishLogin(t, srv, url.Values{"code": q["code"]}, attempt), "expired")
	garbage := *attempt
	garbage.Value = "garbage"
	wantOut(t, srv, finishLogin(t, srv, q, &garbage), "expired")

	// The real browser still gets in, once.
	r := finishLogin(t, srv, q, attempt)
	wantIn(t, srv, r)
	if !slices.ContainsFunc(r.Cookies, func(c *http.Cookie) bool { return c.Name == "toggler_sso" && c.MaxAge < 0 }) {
		t.Error("the attempt cookie outlives the login")
	}
	wantOut(t, srv, finishLogin(t, srv, q, attempt), "failed")

	for name, bad := range map[string]claims{
		"another login's nonce": {"nonce": "stolen"},
		"no nonce":              {"nonce": nil},
		"for another client":    {"aud": "someone-else"},
		"from another issuer":   {"iss": "https://evil.example.com"},
		"expired":               {"exp": time.Now().Add(-time.Hour).Unix()},
	} {
		t.Run(name, func(t *testing.T) {
			c := verified("m", adminEmail)
			for k, v := range bad {
				c[k] = v
			}
			wantOut(t, srv, ssoLogin(t, srv, p, c), "failed")
		})
	}
	// Signed by a key the provider doesn't have.
	itsKey := p.key
	p.key, _ = rsa.GenerateKey(rand.Reader, 2048)
	wantOut(t, srv, ssoLogin(t, srv, p, verified("m", adminEmail)), "failed")
	p.key = itsKey

	location, attempt = startLogin(t, srv)
	u, _ := url.Parse(location)
	denied := url.Values{"error": {"access_denied"}, "state": {u.Query().Get("state")}}
	wantOut(t, srv, finishLogin(t, srv, denied, attempt), "denied")

	if got := userEmails(t, srv, admin); len(got) != 2 {
		t.Errorf("users = %v, want only the admin and alice", got)
	}
	for _, l := range srv.Logs() {
		for k, v := range l {
			if s, _ := v.(string); strings.Contains(s, oidcClientSecret) {
				t.Errorf("the client secret is logged in %s: %s", k, s)
			}
		}
	}
}

func TestOnceTheLicenseIsReadOnlyOnlyLinkedUsersLogIn(t *testing.T) {
	srv, admin, p := withSSO(t, servertest.DefaultEnv(t))
	dana := verified("d", "dana@example.com")
	wantIn(t, srv, ssoLogin(t, srv, p, dana))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(-40*day), license.SSO))

	wantIn(t, srv, ssoLogin(t, srv, p, dana))
	wantOut(t, srv, ssoLogin(t, srv, p, verified("n", "new@example.com")), "read_only")
	wantOut(t, srv, ssoLogin(t, srv, p, verified("boss", adminEmail)), "read_only")
	wantProblem(t, putOIDC(t, srv, admin, oidcEdit(p)), http.StatusPaymentRequired)
	wantProblem(t, call(t, srv.URL, "DELETE", "/api/v1/sso/oidc", nil, admin), http.StatusPaymentRequired)
}

func TestALoginStartedOnOneCopyFinishesOnAnother(t *testing.T) {
	a, b, admin := twoCopies(t, servertest.DefaultEnv(t))
	mustInstall(t, a, admin, aLicense(time.Now().Add(365*day), license.SSO))
	p := newIdentityProvider(t)
	p.authMethods = []string{"client_secret_post"}
	wantStatus(t, putOIDC(t, a, admin, oidcEdit(p)), http.StatusOK)

	location, attempt := startLogin(t, a)
	wantIn(t, b, finishLogin(t, b, p.authorize(t, location, verified("d", "dana@example.com")), attempt))
}

func TestFirstLoginsAtTheSameTimeCreateOneUser(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, _, p := withSSO(t, env)
	type ready struct {
		q       url.Values
		attempt *http.Cookie
	}
	var logins []ready
	for range 8 {
		location, attempt := startLogin(t, srv)
		logins = append(logins, ready{p.authorize(t, location, verified("d", "dana@example.com")), attempt})
	}
	// Hold the lock they take turns with until all have found no such user:
	// then they all race to create it.
	ctx := context.Background()
	db := servertest.Connect(t, env["DATABASE_URL"])
	const lockKey = 0x746f67676c6503 // auth.userEditLockKey
	if _, err := db.Exec(ctx, "SELECT pg_advisory_lock($1)", int64(lockKey)); err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for _, l := range logins {
		wg.Go(func() {
			req, _ := http.NewRequest("GET", srv.URL+"/api/v1/sso/oidc/callback?"+l.q.Encode(), nil)
			req.AddCookie(l.attempt)
			c := servertest.Client()
			c.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
			r, err := c.Do(req)
			if err != nil {
				t.Error(err)
				return
			}
			r.Body.Close()
			if !slices.ContainsFunc(r.Cookies(), func(c *http.Cookie) bool { return c.Name == sessionCookie }) {
				t.Errorf("went to %q without a session", r.Header.Get("Location"))
			}
		})
	}
	waiting := 0
	for deadline := time.Now().Add(10 * time.Second); waiting < 2 && time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if err := db.QueryRow(ctx, `SELECT count(*) FROM pg_locks l JOIN pg_database d ON d.oid = l.database
			WHERE d.datname = current_database() AND l.locktype = 'advisory' AND NOT l.granted`).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := db.Exec(ctx, "SELECT pg_advisory_unlock($1)", int64(lockKey)); err != nil {
		t.Fatal(err)
	}
	wg.Wait()
	if waiting < 2 {
		t.Fatalf("%d logins waited for the lock, want at least 2 to race", waiting)
	}
	var users, links int
	if err := db.QueryRow(ctx,
		`SELECT (SELECT count(*) FROM users WHERE email = 'dana@example.com'), (SELECT count(*) FROM user_identities)`).Scan(&users, &links); err != nil {
		t.Fatal(err)
	}
	if users != 1 || links != 1 {
		t.Errorf("%d users and %d links, want one of each", users, links)
	}
}
