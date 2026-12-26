package e2e

import (
	"context"
	"fmt"
	"net/http"
	"testing"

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

	wantStatus(t, changePassword(t, srv, here, memberPassword, newPassword), http.StatusNoContent)

	// This session stays; the user's others end, and nobody else's do.
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/me", nil, here), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/me", nil, elsewhere), http.StatusUnauthorized)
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

func TestChangingAPasswordSharesTheLoginLimitPerAccount(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t)) // logging in took one of the 5

	for i := range 4 {
		wantProblem(t, changePassword(t, srv, admin, "guess "+fmt.Sprint(i), newPassword), http.StatusUnprocessableEntity)
	}
	wantRateLimited(t, changePassword(t, srv, admin, adminPassword, newPassword))
}
