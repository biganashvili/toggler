package e2e

import (
	"net/http"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

func TestHealthzReturns200WhileRunning(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	resp, err := http.Get(srv.URL + "/healthz")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("GET /healthz = %d, want 200", resp.StatusCode)
	}
}
