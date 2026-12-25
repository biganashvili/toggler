package e2e

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"maps"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/servertest"
)

const day = 24 * time.Hour

// aLicense covers features and expires at expiresAt.
func aLicense(expiresAt time.Time, features ...license.Feature) license.License {
	return license.License{
		ID: "lic_test", Licensee: "Acme Corp", IssuedAt: expiresAt.Add(-400 * day).UTC().Truncate(time.Second),
		ExpiresAt: expiresAt.UTC().Truncate(time.Second), Features: features,
	}
}

func installLicense(t *testing.T, srv *servertest.Server, c *http.Cookie, raw string) response {
	t.Helper()
	return call(t, srv.URL, "PUT", "/api/v1/license", map[string]string{"license": raw}, c)
}

func mustInstall(t *testing.T, srv *servertest.Server, c *http.Cookie, l license.License) response {
	t.Helper()
	r := installLicense(t, srv, c, servertest.SignLicense(t, l))
	wantStatus(t, r, http.StatusOK)
	return r
}

func getLicense(t *testing.T, srv *servertest.Server, c *http.Cookie) response {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/license", nil, c)
	wantStatus(t, r, http.StatusOK)
	return r
}

// access maps each paid feature to its access in a license state.
func access(t *testing.T, r response) map[string]string {
	t.Helper()
	got := map[string]string{}
	items, _ := r.Body["features"].([]any)
	for _, it := range items {
		m := it.(map[string]any)
		got[m["feature"].(string)] = m["access"].(string)
	}
	return got
}

// paidPaths is a path under each paid feature's prefix (SPEC §5) where
// nothing is built yet, so a request the license lets through gets 404 from
// the router.
var paidPaths = map[license.Feature]string{
	license.SSO:         "/api/v1/sso/unbuilt",
	license.SCIM:        "/api/v1/scim/v2/Groups",
	license.Roles:       "/api/v1/roles/unbuilt/path",
	license.AuditExport: "/api/v1/audit/export/webhook",
}

// wantPaidStatus checks what a read and a write to feature's routes answer.
func wantPaidStatus(t *testing.T, srv *servertest.Server, c *http.Cookie, f license.Feature, read, write int) {
	t.Helper()
	path := paidPaths[f]
	if r := call(t, srv.URL, "GET", path, nil, c); r.Status != read {
		t.Errorf("GET %s = %d, want %d; body: %s", path, r.Status, read, r.Raw)
	} else if read == http.StatusPaymentRequired {
		wantProblem(t, r, read)
	}
	if r := call(t, srv.URL, "POST", path, map[string]any{}, c); r.Status != write {
		t.Errorf("POST %s = %d, want %d; body: %s", path, r.Status, write, r.Raw)
	} else if write == http.StatusPaymentRequired {
		wantProblem(t, r, write)
	}
}

func TestWithoutALicenseEveryPaidFeatureIsLockedAndAnswers402(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))

	r := getLicense(t, srv, admin)
	if r.Body["status"] != "none" || r.Body["license"] != nil {
		t.Errorf("GET /license = %s, want status none and no license", r.Raw)
	}
	for _, f := range license.Features {
		if got := access(t, r)[string(f)]; got != "locked" {
			t.Errorf("%s access = %q, want locked", f, got)
		}
		wantPaidStatus(t, srv, admin, f, http.StatusPaymentRequired, http.StatusPaymentRequired)
	}
	// Only the paid prefixes are gated, not paths that merely start alike.
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/rolesx", nil, admin), http.StatusNotFound)
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/audit", nil, admin), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/license", nil, nil), http.StatusUnauthorized)
}

func TestAnAdminInstallsALicenseThatUnlocksTheFeaturesItCovers(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	l := aLicense(time.Now().Add(365*day), license.SSO, license.Roles)

	r := mustInstall(t, srv, admin, l)
	for _, got := range []response{r, getLicense(t, srv, member)} {
		lic, _ := got.Body["license"].(map[string]any)
		if got.Body["status"] != "active" || lic["licensee"] != "Acme Corp" || lic["id"] != "lic_test" {
			t.Errorf("license state = %s, want Acme Corp's license, active", got.Raw)
		}
		want := map[string]string{"sso": "available", "roles": "available", "scim": "locked", "audit_export": "locked"}
		if a := access(t, got); !maps.Equal(a, want) {
			t.Errorf("access = %v, want %v", a, want)
		}
	}
	wantPaidStatus(t, srv, admin, license.SSO, http.StatusNotFound, http.StatusNotFound)
	wantPaidStatus(t, srv, admin, license.Roles, http.StatusNotFound, http.StatusNotFound)
	wantPaidStatus(t, srv, admin, license.SCIM, http.StatusPaymentRequired, http.StatusPaymentRequired)
	wantPaidStatus(t, srv, admin, license.AuditExport, http.StatusPaymentRequired, http.StatusPaymentRequired)

	// Audited with what it grants, never the file itself.
	items, _ := auditPage(t, srv, admin, "?action=license.installed")
	if len(items) != 1 {
		t.Fatalf("license.installed events = %d, want 1", len(items))
	}
	after, _ := json.Marshal(items[0]["after"])
	if !strings.Contains(string(after), "Acme Corp") || strings.Contains(string(after), "toggler-license-v1") {
		t.Errorf("audit after = %s, want the licensee and not the license file", after)
	}
}

func TestOnlyAdminsInstallLicensesAndOnlyValidOnes(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	l := aLicense(time.Now().Add(365*day), license.SSO)
	good := servertest.SignLicense(t, l)

	wantProblem(t, installLicense(t, srv, member, good), http.StatusForbidden)

	// Tampering with the payload breaks the signature: here, adding a feature.
	payload, _ := json.Marshal(aLicense(l.ExpiresAt, license.SSO, license.SCIM))
	parts := strings.Split(good, ".")
	tampered := parts[0] + "." + base64.RawURLEncoding.EncodeToString(payload) + "." + parts[2]
	for name, raw := range map[string]string{
		"garbage":       "not a license",
		"empty":         "",
		"other key":     servertest.SignLicenseWithOtherKey(t, l),
		"tampered":      tampered,
		"no signature":  parts[0] + "." + parts[1],
		"truncated sig": good[:len(good)-4],
	} {
		if r := installLicense(t, srv, admin, raw); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("%s: status %d, want 422; body: %s", name, r.Status, r.Raw)
		}
	}
	if r := getLicense(t, srv, admin); r.Body["status"] != "none" {
		t.Errorf("after only refused licenses, status = %v, want none", r.Body["status"])
	}
	// Surrounding whitespace, as from a copied file, is fine.
	wantStatus(t, installLicense(t, srv, admin, "\n "+good+"\n"), http.StatusOK)
}

func TestTheMostRecentlyInstalledValidLicenseWins(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.SSO))
	mustInstall(t, srv, admin, aLicense(time.Now().Add(200*day), license.Roles))

	want := map[string]string{"sso": "locked", "roles": "available", "scim": "locked", "audit_export": "locked"}
	if a := access(t, getLicense(t, srv, admin)); !maps.Equal(a, want) {
		t.Errorf("access = %v, want the newer license's %v", a, want)
	}

	// A newer row that no longer checks out (here, corrupted in the
	// database) is passed over, not an error.
	db := servertest.Connect(t, env["DATABASE_URL"])
	if _, err := db.Exec(context.Background(),
		`INSERT INTO licenses (id, tenant_id, raw, installed_at)
		 SELECT gen_random_uuid(), tenant_id, 'toggler-license-v1.corrupt.row', now() + interval '1 minute' FROM licenses LIMIT 1`); err != nil {
		t.Fatal(err)
	}
	if a := access(t, getLicense(t, srv, admin)); !maps.Equal(a, want) {
		t.Errorf("with a corrupt newer row, access = %v, want %v", a, want)
	}
}

func TestTheStatusWarnsBeforeExpiryAndPaidFeaturesBecomeReadOnlyAfterTheGracePeriod(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	now := time.Now()
	for _, tc := range []struct {
		name        string
		expiresAt   time.Time
		status      string
		access      string
		read, write int
	}{
		{"31 days left", now.Add(31 * day), "active", "available", http.StatusNotFound, http.StatusNotFound},
		{"10 days left", now.Add(10 * day), "expiring", "available", http.StatusNotFound, http.StatusNotFound},
		{"expired 5 days ago", now.Add(-5 * day), "grace", "available", http.StatusNotFound, http.StatusNotFound},
		{"expired 40 days ago", now.Add(-40 * day), "expired", "read_only", http.StatusNotFound, http.StatusPaymentRequired},
	} {
		t.Run(tc.name, func(t *testing.T) {
			l := aLicense(tc.expiresAt, license.SSO)
			r := mustInstall(t, srv, admin, l)
			lic, _ := r.Body["license"].(map[string]any)
			wantReadOnlyAt := l.ExpiresAt.Add(license.Grace).Format(time.RFC3339)
			if r.Body["status"] != tc.status || access(t, r)["sso"] != tc.access || lic["read_only_at"] != wantReadOnlyAt {
				t.Errorf("license state = %s, want status %s, sso %s, read_only_at %s", r.Raw, tc.status, tc.access, wantReadOnlyAt)
			}
			wantPaidStatus(t, srv, admin, license.SSO, tc.read, tc.write)
		})
	}
}

func TestALicenseInstalledThroughOneCopyCountsOnAnotherAtOnce(t *testing.T) {
	a, b, admin := twoCopies(t, servertest.DefaultEnv(t))
	wantPaidStatus(t, b, admin, license.SSO, http.StatusPaymentRequired, http.StatusPaymentRequired)

	mustInstall(t, a, admin, aLicense(time.Now().Add(365*day), license.SSO))

	wantPaidStatus(t, b, admin, license.SSO, http.StatusNotFound, http.StatusNotFound)
	if r := getLicense(t, b, admin); r.Body["status"] != "active" {
		t.Errorf("copy B status = %v, want active", r.Body["status"])
	}
}

// served is everything an SDK sees: GET /sdk/v1/flags and the stream's
// first snapshot.
type served struct {
	status      int
	etag, body  string
	streamFirst sseEvent
}

func whatTheSDKSees(t *testing.T, srv *servertest.Server, key string) served {
	t.Helper()
	r := fetchFlags(t, srv, key, "")
	s := openStream(t, srv, key, "")
	return served{status: r.Status, etag: r.ETag, body: string(r.Raw), streamFirst: s.next(t, 2*time.Second)}
}

func TestFlagServingIsTheSameWhateverTheLicense(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	key := shopProdSDKKey(t, srv, admin)
	createFlag(t, srv, admin, "new-checkout", true)
	baseline := whatTheSDKSees(t, srv, key)
	if baseline.status != http.StatusOK || !strings.Contains(baseline.body, "new-checkout") {
		t.Fatalf("baseline: status %d body %s, want the flag served", baseline.status, baseline.body)
	}
	db := servertest.Connect(t, env["DATABASE_URL"])
	insertRaw := func(raw string) {
		t.Helper()
		if _, err := db.Exec(context.Background(),
			`INSERT INTO licenses (id, tenant_id, raw) SELECT gen_random_uuid(), id, $1 FROM tenants`, raw); err != nil {
			t.Fatal(err)
		}
	}

	for _, step := range []struct {
		name  string
		apply func()
	}{
		{"invalid license", func() {
			insertRaw(servertest.SignLicenseWithOtherKey(t, aLicense(time.Now().Add(365*day), license.SSO)))
		}},
		{"expired license", func() { mustInstall(t, srv, admin, aLicense(time.Now().Add(-90*day), license.SSO)) }},
		{"valid license", func() { mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.Features...)) }},
		// Even a license check that can't run at all leaves serving alone.
		{"licenses unreadable", func() {
			if _, err := db.Exec(context.Background(), `DROP TABLE licenses`); err != nil {
				t.Fatal(err)
			}
			wantProblem(t, call(t, srv.URL, "GET", "/api/v1/license", nil, admin), http.StatusInternalServerError)
		}},
	} {
		step.apply()
		if got := whatTheSDKSees(t, srv, key); got != baseline {
			t.Errorf("with %s, the SDK sees %+v, want exactly %+v", step.name, got, baseline)
		}
	}
}
