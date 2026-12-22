package e2e

import (
	"net/http"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

func readyz(t *testing.T, srv *servertest.Server) int {
	t.Helper()
	return call(t, srv.URL, "GET", "/readyz", nil, nil).Status
}

func TestReadyzIsReadyOnceSnapshotsAreLoadedAndFollowed(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	waitUntil(t, 2*time.Second, "ready", func() bool { return readyz(t, srv) == http.StatusOK })
}

func TestReadyzIsNotReadyWhileStartupCannotFinish(t *testing.T) {
	// Nothing migrates an empty database, so startup retries forever.
	srv := servertest.Launch(t, servertest.DefaultEnv(t).With("AUTO_MIGRATE", "false"))

	wantStatus(t, call(t, srv.URL, "GET", "/healthz", nil, nil), http.StatusOK)
	wantProblem(t, call(t, srv.URL, "GET", "/readyz", nil, nil), http.StatusServiceUnavailable)
}

func TestReadyzIsNotReadyWithoutTheDatabase(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv := servertest.Start(t, env)
	waitUntil(t, 2*time.Second, "ready", func() bool { return readyz(t, srv) == http.StatusOK })

	servertest.CutOffDatabase(t, env["DATABASE_URL"])

	waitUntil(t, 2*time.Second, "not ready", func() bool { return readyz(t, srv) == http.StatusServiceUnavailable })
	wantStatus(t, call(t, srv.URL, "GET", "/healthz", nil, nil), http.StatusOK)
}

// waitUntil polls cond until it holds, failing after limit.
func waitUntil(t *testing.T, limit time.Duration, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(limit)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("not %s after %v", what, limit)
		}
		time.Sleep(20 * time.Millisecond)
	}
}
