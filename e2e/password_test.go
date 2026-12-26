package e2e

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

const newPassword = "a-brand-new-password"

func changePassword(t *testing.T, srv *servertest.Server, c *http.Cookie, current, password string) response {
	t.Helper()
	return call(t, srv.URL, "POST", "/api/v1/me/password",
		map[string]string{"current_password": current, "new_password": password}, c)
}

func TestAUserChangesTheirOwnPassword(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	_, here := newUser(t, srv, admin, "dana@example.com", "member")
	elsewhere := login(t, srv, "dana@example.com", memberPassword)

	r := changePassword(t, srv, here, memberPassword, newPassword)
	wantStatus(t, r, http.StatusNoContent)

	// The browser gets a new session. The user's old ones all end, this one
	// included, as its cookie may have been copied. Nobody else's do.
	i := slices.IndexFunc(r.Cookies, func(c *http.Cookie) bool { return c.Name == sessionCookie })
	if i < 0 {
		t.Fatalf("changing the password set no %s cookie", sessionCookie)
	}
	if c := r.Cookies[i]; !c.HttpOnly || c.SameSite != http.SameSiteLaxMode || c.MaxAge <= 0 {
		t.Errorf("cookie = %v, want it hardened and lasting, like login's", c)
	}
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, r.Cookies[i]), http.StatusOK)
	for _, c := range []*http.Cookie{here, elsewhere} {
		wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c), http.StatusUnauthorized)
	}
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, admin), http.StatusOK)
	wantProblem(t, attemptLogin(t, srv, "dana@example.com", memberPassword), http.StatusUnauthorized)
	login(t, srv, "dana@example.com", newPassword)

	rows := auditRows(t, env["DATABASE_URL"], "user.password_changed")
	if len(rows) != 1 || rows[0].ActorDisplay != "dana@example.com" {
		t.Fatalf("audit = %+v, want one row by dana@example.com", rows)
	}
	if string(rows[0].Before) != "null" || string(rows[0].After) != "null" {
		t.Errorf("audit records before %s after %s, want nothing about the password", rows[0].Before, rows[0].After)
	}
}

func TestARefusedPasswordChangeChangesNothing(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	elsewhere := login(t, srv, adminEmail, adminPassword)

	wantProblem(t, changePassword(t, srv, admin, "not my password", newPassword), http.StatusUnprocessableEntity)
	wantProblem(t, changePassword(t, srv, admin, adminPassword, "short"), http.StatusUnprocessableEntity)
	wantProblem(t, changePassword(t, srv, admin, adminPassword, adminPassword), http.StatusUnprocessableEntity)
	wantProblem(t, changePassword(t, srv, nil, adminPassword, newPassword), http.StatusUnauthorized)

	for _, c := range []*http.Cookie{admin, elsewhere} {
		wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, c), http.StatusOK)
	}
}

// Users who came through single sign-on or provisioning have no password.
func TestAUserWithoutAPasswordNeedsALinkFromAnAdmin(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := adminSession(t, env)
	id, member := newUser(t, srv, admin, "dana@example.com", "member")
	if _, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`UPDATE users SET password_hash = NULL WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}

	wantProblem(t, changePassword(t, srv, member, "", newPassword), http.StatusConflict)
	wantProblem(t, attemptLogin(t, srv, "dana@example.com", newPassword), http.StatusUnauthorized)
}

func TestAnAPITokenCannotChangeThePassword(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	token := createToken(t, srv, admin, map[string]any{"name": "ci"}).Body["token"].(string)

	r := callWithToken(t, srv.URL, "POST", "/api/v1/me/password",
		map[string]string{"current_password": adminPassword, "new_password": newPassword}, token)
	wantProblem(t, r, http.StatusForbidden)
	login(t, srv, adminEmail, adminPassword)
}

func TestPasswordChangesAreLimitedPerUserApartFromLogins(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))

	for i := range 5 {
		wantProblem(t, changePassword(t, srv, admin, "guess "+fmt.Sprint(i), newPassword), http.StatusUnprocessableEntity)
	}
	wantRateLimited(t, changePassword(t, srv, admin, adminPassword, newPassword))
	login(t, srv, adminEmail, adminPassword)
}

func TestFailedLoginsDoNotBlockChangingThePassword(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t)) // logging in took one of the 5

	for i := range 4 {
		wantProblem(t, attemptLogin(t, srv, adminEmail, "wrong password "+fmt.Sprint(i)), http.StatusUnauthorized)
	}
	wantRateLimited(t, attemptLogin(t, srv, adminEmail, adminPassword))
	wantStatus(t, changePassword(t, srv, admin, adminPassword, newPassword), http.StatusNoContent)
}

// A login checks the password before it starts the session. What happens to
// the user in between decides whether it gets one.
func TestALoginOverlappingAChangeToTheUser(t *testing.T) {
	for _, tc := range []struct {
		name, change string
		want         int
	}{
		{"password changed", `UPDATE users SET password_hash = 'another' WHERE email = $1`, http.StatusUnauthorized},
		{"password reset", `UPDATE users SET password_hash = NULL WHERE email = $1`, http.StatusUnauthorized},
		{"disabled", `UPDATE users SET disabled_at = now() WHERE email = $1`, http.StatusUnauthorized},
		{"role changed", `UPDATE users SET role = 'admin' WHERE email = $1`, http.StatusOK},
	} {
		t.Run(tc.name, func(t *testing.T) {
			env := servertest.DefaultEnv(t)
			srv, admin := adminSession(t, env)
			newUser(t, srv, admin, "dana@example.com", "member")

			// The change is in progress until the login has checked the old
			// password and waits to start its session.
			ctx := context.Background()
			tx, err := servertest.Connect(t, env["DATABASE_URL"]).Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			if _, err := tx.Exec(ctx, tc.change, "dana@example.com"); err != nil {
				t.Fatal(err)
			}
			done := goCall(t, srv.URL, "POST", "/api/v1/auth/login",
				map[string]string{"email": "dana@example.com", "password": memberPassword}, nil)
			watch := servertest.Connect(t, env["DATABASE_URL"])
			waitUntil(t, 10*time.Second, "waiting for the change", func() bool {
				if len(done) > 0 {
					t.Fatalf("the login answered %d without waiting for the change", (<-done).Status)
				}
				var waiting bool
				if err := watch.QueryRow(ctx, `SELECT EXISTS (SELECT FROM pg_stat_activity
					WHERE datname = current_database() AND wait_event_type = 'Lock')`).Scan(&waiting); err != nil {
					t.Fatal(err)
				}
				return waiting
			})
			if err := tx.Commit(ctx); err != nil {
				t.Fatal(err)
			}
			wantStatus(t, <-done, tc.want)
		})
	}
}
