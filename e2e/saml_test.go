package e2e

import (
	"encoding/base64"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/servertest"
	"github.com/crewjam/saml"
)

const samlSettings = "/api/v1/sso/saml"

func samlEdit(p *samlIDP) map[string]any {
	return map[string]any{"name": "Acme SAML", "metadata": p.metadata(), "trust_emails": true}
}

// withSAML is a licensed server with p set as its SAML provider.
func withSAML(t *testing.T, env servertest.Env, change map[string]any) (*servertest.Server, *http.Cookie, *samlIDP) {
	t.Helper()
	srv, admin := adminSession(t, env)
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO))
	p := newSAMLIDP(t, time.Now().Add(365*day))
	body := samlEdit(p)
	maps.Copy(body, change)
	wantStatus(t, call(t, srv.URL, "PUT", samlSettings, body, admin), http.StatusOK)
	return srv, admin, p
}

// startSAML clicks the login button: it returns the request the provider
// gets and the cookie the browser keeps.
func startSAML(t *testing.T, srv *servertest.Server, p *samlIDP) (*saml.AuthnRequest, *http.Cookie) {
	t.Helper()
	r := visit(t, srv, samlSettings+"/login")
	c := r.cookie("toggler_saml")
	if r.Status != http.StatusFound || c == nil {
		t.Fatalf("login = %d to %q, want a redirect with a cookie; logs: %v", r.Status, r.Location, lastWarning(srv))
	}
	// The provider's page posts back here: anything stricter isn't sent along.
	if !c.HttpOnly || !c.Secure || c.SameSite != http.SameSiteNoneMode {
		t.Errorf("cookie %v, want HttpOnly, Secure, SameSite=None", c)
	}
	return p.readRequest(t, r.Location), c
}

// postSAML is the browser posting the provider's response.
func postSAML(t *testing.T, srv *servertest.Server, xml string, cookies ...*http.Cookie) visited {
	t.Helper()
	form := url.Values{"SAMLResponse": {base64.StdEncoding.EncodeToString([]byte(xml))}, "RelayState": {""}}
	req, err := http.NewRequest("POST", srv.URL+samlSettings+"/acs", strings.NewReader(form.Encode()))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Origin", "https://idp.example.com")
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

// samlLogin logs who in through p, start to finish.
func samlLogin(t *testing.T, srv *servertest.Server, p *samlIDP, who samlUser) visited {
	t.Helper()
	req, c := startSAML(t, srv, p)
	return postSAML(t, srv, p.signAssertion(t, p.answer(req.ID, who)), c)
}

func TestSAMLAnswers402WithoutALicense(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	for _, c := range []struct{ method, path string }{
		{"GET", samlSettings}, {"PUT", samlSettings}, {"DELETE", samlSettings},
		{"GET", samlSettings + "/login"}, {"POST", samlSettings + "/acs"},
	} {
		wantProblem(t, call(t, srv.URL, c.method, c.path, nil, admin), http.StatusPaymentRequired)
	}
}

func TestAnAdminSetsASAMLProvider(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO))
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	p := newSAMLIDP(t, time.Now().Add(365*day))

	// Before: nothing to offer, but what to register is known.
	r := call(t, srv.URL, "GET", samlSettings, nil, admin)
	if r.Body["provider"] != nil || r.Body["acs_url"] != samlACS || r.Body["sp_entity_id"] != samlEntityID {
		t.Errorf("unset provider = %s", r.Raw)
	}
	wantOut(t, srv, visit(t, srv, samlSettings+"/login"), "not_configured")
	for _, m := range []string{"GET", "PUT", "DELETE"} {
		wantProblem(t, call(t, srv.URL, m, samlSettings, nil, member), http.StatusForbidden)
		wantProblem(t, call(t, srv.URL, m, samlSettings, nil, nil), http.StatusUnauthorized)
	}

	expired := newSAMLIDP(t, time.Now().Add(-day))
	for name, change := range map[string]map[string]any{
		"no name":            {"name": " "},
		"no metadata":        {"metadata": nil},
		"not XML":            {"metadata": "https://idp.example.com/metadata"},
		"not a provider's":   {"metadata": `<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="x"/>`},
		"no certificate":     {"metadata": strings.ReplaceAll(p.metadata(), `use="signing"`, `use="encryption"`)},
		"broken certificate": {"metadata": strings.ReplaceAll(p.metadata(), "MII", "!!!")},
		"expired":            {"metadata": expired.metadata()},
		"plain http":         {"metadata": strings.ReplaceAll(p.metadata(), samlSSOURL, "http://idp.example.com/sso")},
		"no redirect":        {"metadata": strings.ReplaceAll(p.metadata(), "HTTP-Redirect", "HTTP-POST")},
	} {
		body := samlEdit(p)
		maps.Copy(body, change)
		if r := call(t, srv.URL, "PUT", samlSettings, body, admin); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s: %d %s, want 422", name, r.Status, r.Raw)
		}
	}

	r = call(t, srv.URL, "PUT", samlSettings, samlEdit(p), admin)
	wantStatus(t, r, http.StatusOK)
	got, _ := r.Body["provider"].(map[string]any)
	if got["name"] != "Acme SAML" || got["entity_id"] != p.entityID || got["sso_url"] != samlSSOURL || got["trust_emails"] != true {
		t.Errorf("set provider = %s", r.Raw)
	}
	opts := call(t, srv.URL, "GET", "/api/v1/sso", nil, nil)
	if o, _ := opts.Body["saml"].(map[string]any); o["name"] != "Acme SAML" || opts.Body["oidc"] != nil {
		t.Errorf("options = %s, want only Acme SAML", opts.Raw)
	}

	// Renaming keeps the metadata.
	wantStatus(t, call(t, srv.URL, "PUT", samlSettings, map[string]any{"name": "Acme", "trust_emails": true}, admin), http.StatusOK)
	wantIn(t, srv, samlLogin(t, srv, p, samlPerson("s1", "eve@example.com")))

	wantStatus(t, call(t, srv.URL, "DELETE", samlSettings, nil, admin), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "DELETE", samlSettings, nil, admin), http.StatusNotFound)
	items, _ := auditPage(t, srv, admin, "")
	for _, a := range []string{"sso.saml.updated", "sso.saml.removed"} {
		if !slices.Contains(actions(items), a) {
			t.Errorf("audit log lacks %s", a)
		}
	}
}

func TestSAMLIsRefusedWhereBrowsersWouldDropItsCookie(t *testing.T) {
	env := servertest.DefaultEnv(t)
	env["PUBLIC_URL"] = "http://toggler.internal"
	srv, admin := adminSession(t, env)
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO))
	wantProblem(t, call(t, srv.URL, "PUT", samlSettings, samlEdit(newSAMLIDP(t, time.Now().Add(day))), admin), http.StatusConflict)
}

func TestSAMLFollowsTheSameAccountRules(t *testing.T) {
	srv, admin, p := withSAML(t, servertest.DefaultEnv(t), nil)

	// A new email creates a member; later the account counts, not the email.
	first := wantIn(t, srv, samlLogin(t, srv, p, samlPerson("dana-1", "Dana@Example.com")))
	if first.Body["email"] != "dana@example.com" || first.Body["role"] != "member" {
		t.Errorf("logged in as %s, want dana@example.com, a member", first.Raw)
	}
	again := wantIn(t, srv, samlLogin(t, srv, p, samlPerson("dana-1", "dana.new@example.com")))
	if again.Body["id"] != first.Body["id"] {
		t.Errorf("second login is %s, want %s", again.Raw, first.Raw)
	}
	// The email passes to someone else.
	wantOut(t, srv, samlLogin(t, srv, p, samlPerson("dana-2", "dana@example.com")), "other_identity")
	// An existing user keeps their role.
	if me := wantIn(t, srv, samlLogin(t, srv, p, samlPerson("boss", adminEmail))); me.Body["role"] != "admin" {
		t.Errorf("logged in as %s, want the existing admin", me.Raw)
	}
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/users/"+first.Body["id"].(string), map[string]any{"disabled": true}, admin), http.StatusOK)
	wantOut(t, srv, samlLogin(t, srv, p, samlPerson("dana-1", "dana@example.com")), "disabled")
}

func TestAnEmailFromSAMLCountsOnlyIfVouchedFor(t *testing.T) {
	srv, admin, p := withSAML(t, servertest.DefaultEnv(t), map[string]any{"trust_emails": false})
	says := func(id, email, verified string) samlUser {
		u := samlPerson(id, email)
		u.attributes["email_verified"] = verified
		return u
	}

	wantOut(t, srv, samlLogin(t, srv, p, samlPerson("x", adminEmail)), "email_not_verified")
	wantIn(t, srv, samlLogin(t, srv, p, says("y", "yann@example.com", "true")))

	wantStatus(t, call(t, srv.URL, "PUT", samlSettings, samlEdit(p), admin), http.StatusOK)
	wantOut(t, srv, samlLogin(t, srv, p, says("x", adminEmail, "false")), "email_not_verified")
	wantOut(t, srv, samlLogin(t, srv, p, samlUser{"x", persistent, nil}), "email_not_verified")
	wantIn(t, srv, samlLogin(t, srv, p, samlUser{"z", persistent, map[string]string{"urn:oid:0.9.2342.19200300.100.1.3": "zoe@example.com"}}))
}

func TestSAMLNeedsAnAccountIDThatIsNotTheEmail(t *testing.T) {
	srv, admin, p := withSAML(t, servertest.DefaultEnv(t), nil)
	const mail = "dana@example.com"
	email := map[string]string{"email": mail}

	req, _ := startSAML(t, srv, p)
	if f := req.NameIDPolicy.Format; f == nil || *f != persistent {
		t.Errorf("asked for the NameID format %v, want persistent", f)
	}
	for _, who := range []samlUser{
		{mail, emailAddress, email}, {"dana", unspecified, email}, {"", persistent, email},
		{mail, persistent, email}, // mislabelled
	} {
		wantOut(t, srv, samlLogin(t, srv, p, who), "no_account_id")
	}

	// A provider that only has emails for NameIDs can send the ID in an attribute.
	body := samlEdit(p)
	body["subject_attribute"] = "employee_id"
	wantStatus(t, call(t, srv.URL, "PUT", samlSettings, body, admin), http.StatusOK)
	first := wantIn(t, srv, samlLogin(t, srv, p, samlUser{mail, emailAddress, map[string]string{"employee_id": "7"}}))
	if first.Body["email"] != mail {
		t.Errorf("logged in as %s, want %s", first.Raw, mail)
	}
	again := wantIn(t, srv, samlLogin(t, srv, p, samlUser{"new@example.com", emailAddress, map[string]string{"employee_id": "7"}}))
	if again.Body["id"] != first.Body["id"] {
		t.Errorf("second login is %s, want %s", again.Raw, first.Raw)
	}
	wantOut(t, srv, samlLogin(t, srv, p, samlUser{mail, emailAddress, nil}), "no_account_id")
}

func TestASAMLResponseLogsInOnlyTheBrowserThatAskedAndOnce(t *testing.T) {
	srv, _, p := withSAML(t, servertest.DefaultEnv(t), nil)
	alice := samlPerson("a", "alice@example.com")

	// Posted by a browser that never started a login, or started another.
	req, c := startSAML(t, srv, p)
	good := p.signAssertion(t, p.answer(req.ID, alice))
	wantOut(t, srv, postSAML(t, srv, good), "expired")
	_, others := startSAML(t, srv, p)
	wantOut(t, srv, postSAML(t, srv, good, others), "expired")
	// Started at the provider, for no request of ours.
	wantOut(t, srv, postSAML(t, srv, p.signAssertion(t, p.answer("", alice)), c), "expired")

	// The real browser gets in, once.
	r := postSAML(t, srv, good, c)
	wantIn(t, srv, r)
	if !slices.ContainsFunc(r.Cookies, func(c *http.Cookie) bool { return c.Name == "toggler_saml" && c.MaxAge < 0 }) {
		t.Error("the cookie outlives the login")
	}
	wantOut(t, srv, postSAML(t, srv, good, c), "failed")

	// Signing the whole response will do too.
	req, c = startSAML(t, srv, p)
	wantIn(t, srv, postSAML(t, srv, p.signResponse(t, p.answer(req.ID, alice)), c))
}

func TestForgedSAMLResponsesAreRefused(t *testing.T) {
	srv, admin, p := withSAML(t, servertest.DefaultEnv(t), nil)
	alice := samlPerson("a", "alice@example.com")
	evil := samlPerson("m", adminEmail)

	past := time.Now().Add(-time.Hour)
	for name, bend := range map[string]func(*saml.Response){
		"for another service": func(r *saml.Response) {
			r.Assertion.Conditions.AudienceRestrictions[0].Audience.Value = "https://other.example.com"
		},
		"for any service": func(r *saml.Response) { r.Assertion.Conditions.AudienceRestrictions = nil },
		"sent elsewhere": func(r *saml.Response) {
			r.Assertion.Subject.SubjectConfirmations[0].SubjectConfirmationData.Recipient = "https://other.example.com/acs"
		},
		"from another provider": func(r *saml.Response) { r.Assertion.Issuer.Value = "https://evil.example.com" },
		"expired": func(r *saml.Response) {
			r.Assertion.Conditions.NotOnOrAfter = past
			r.Assertion.Subject.SubjectConfirmations[0].SubjectConfirmationData.NotOnOrAfter = past
		},
	} {
		t.Run(name, func(t *testing.T) {
			req, c := startSAML(t, srv, p)
			resp := p.answer(req.ID, evil)
			bend(resp)
			wantOut(t, srv, postSAML(t, srv, p.signAssertion(t, resp), c), "failed")
		})
	}
	stranger := newSAMLIDP(t, time.Now().Add(day))
	for name, forge := range map[string]func(id string) string{
		"unsigned":             func(id string) string { return responseXML(t, p.answer(id, evil)) },
		"signed by a stranger": func(id string) string { return stranger.signAssertion(t, stranger.answer(id, evil)) },
		"changed after signing": func(id string) string {
			return strings.ReplaceAll(p.signAssertion(t, p.answer(id, alice)), "alice@example.com", adminEmail)
		},
		// Signature wrapping: a genuine assertion carried along, and a
		// forged one in the place it is read from.
		"wrapped": func(id string) string {
			signed := p.signAssertion(t, p.answer(id, alice))
			from, to := strings.Index(signed, "<saml:Assertion"), strings.Index(signed, "</samlp:Response>")
			forged := responseXML(t, p.answer(id, evil))
			return strings.Replace(forged, "<saml:Assertion", signed[from:to]+"<saml:Assertion", 1)
		},
		"encrypted": func(id string) string {
			resp := p.answer(id, evil)
			resp.Assertion = nil
			return strings.Replace(responseXML(t, resp), "</samlp:Response>",
				`<saml:EncryptedAssertion><xenc:EncryptedData xmlns:xenc="http://www.w3.org/2001/04/xmlenc#"><xenc:EncryptionMethod Algorithm="http://www.w3.org/2001/04/xmlenc#aes128-cbc"/><xenc:CipherData><xenc:CipherValue>AAAA</xenc:CipherValue></xenc:CipherData></xenc:EncryptedData></saml:EncryptedAssertion></samlp:Response>`, 1)
		},
		"not XML": func(string) string { return "hello" },
		"empty":   func(string) string { return "" },
	} {
		t.Run(name, func(t *testing.T) {
			req, c := startSAML(t, srv, p)
			wantOut(t, srv, postSAML(t, srv, forge(req.ID), c), "failed")
		})
	}

	req, c := startSAML(t, srv, p)
	denied := p.answer(req.ID, alice)
	denied.Assertion, denied.Status.StatusCode.Value = nil, saml.StatusResponder
	wantOut(t, srv, postSAML(t, srv, responseXML(t, denied), c), "denied")

	if got := userEmails(t, srv, admin); len(got) != 1 {
		t.Errorf("users = %v, want only the admin", got)
	}
}

func TestAProvidersOIDCAndSAMLAccountsDoNotMix(t *testing.T) {
	srv, admin, oidc := withSSO(t, servertest.DefaultEnv(t))
	p := newSAMLIDP(t, time.Now().Add(day))
	p.entityID = oidc.URL // as Keycloak names both
	wantStatus(t, call(t, srv.URL, "PUT", samlSettings, samlEdit(p), admin), http.StatusOK)

	dana := wantIn(t, srv, ssoLogin(t, srv, oidc, verified("1", "dana@example.com")))
	eve := wantIn(t, srv, samlLogin(t, srv, p, samlPerson("1", "eve@example.com")))
	if eve.Body["id"] == dana.Body["id"] {
		t.Error("the same ID in the other protocol opened someone else's account")
	}
	// The same person may use both.
	if me := wantIn(t, srv, samlLogin(t, srv, p, samlPerson("2", "dana@example.com"))); me.Body["id"] != dana.Body["id"] {
		t.Errorf("logged in as %s, want dana", me.Raw)
	}
}

func TestOnceTheLicenseIsReadOnlyOnlyLinkedUsersLogInThroughSAML(t *testing.T) {
	srv, admin, p := withSAML(t, servertest.DefaultEnv(t), nil)
	dana := samlPerson("d", "dana@example.com")
	wantIn(t, srv, samlLogin(t, srv, p, dana))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(-40*day), license.SSO))

	wantIn(t, srv, samlLogin(t, srv, p, dana))
	wantOut(t, srv, samlLogin(t, srv, p, samlPerson("n", "new@example.com")), "read_only")
	wantProblem(t, call(t, srv.URL, "PUT", samlSettings, samlEdit(p), admin), http.StatusPaymentRequired)
	wantProblem(t, call(t, srv.URL, "DELETE", samlSettings, nil, admin), http.StatusPaymentRequired)
}

func TestASAMLResponseUsedOnOneCopyIsRefusedOnAnother(t *testing.T) {
	a, b, admin := twoCopies(t, servertest.DefaultEnv(t))
	mustInstall(t, a, admin, aLicense(time.Now().Add(365*day), license.SSO))
	p := newSAMLIDP(t, time.Now().Add(day))
	wantStatus(t, call(t, a.URL, "PUT", samlSettings, samlEdit(p), admin), http.StatusOK)

	req, c := startSAML(t, a, p)
	resp := p.signAssertion(t, p.answer(req.ID, samlPerson("d", "dana@example.com")))
	wantIn(t, b, postSAML(t, b, resp, c))
	wantOut(t, a, postSAML(t, a, resp, c), "failed")
}
