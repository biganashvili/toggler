package e2e

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// page fetches a UI page. UI pages are not part of the API contract, so this
// uses a plain client rather than the checking one call uses.
func page(t *testing.T, srv *servertest.Server, path string) (*http.Response, string) {
	t.Helper()
	resp, err := http.Get(srv.URL + path)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(resp.Body)
	if err != nil {
		t.Fatal(err)
	}
	return resp, string(b)
}

func TestTheAdminUIIsServedFromTheServerProgram(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	root, rootBody := page(t, srv, "/")
	if root.StatusCode != http.StatusOK || !strings.HasPrefix(root.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %q, want 200 text/html", root.StatusCode, root.Header.Get("Content-Type"))
	}
	if !strings.Contains(strings.ToLower(rootBody), "<title>toggler</title>") {
		t.Fatalf("GET / body = %q, want the admin UI page", rootBody)
	}

	// A deep link into the UI loads the same page; the UI routes it.
	deep, deepBody := page(t, srv, "/projects/web/flags/new-checkout")
	if deep.StatusCode != http.StatusOK || deepBody != rootBody {
		t.Fatalf("GET deep link = %d, want 200 with the same page as /", deep.StatusCode)
	}
}

func TestTheUIDoesNotHideAPIOrHealthRoutes(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/nope", nil, nil), http.StatusNotFound)
	if r, body := page(t, srv, "/healthz"); r.StatusCode != http.StatusOK || body != "ok\n" {
		t.Fatalf("GET /healthz = %d %q, want 200 ok", r.StatusCode, body)
	}
	if r, _ := page(t, srv, "/api/v2/flags"); r.StatusCode != http.StatusNotFound {
		t.Fatalf("GET /api/v2/flags = %d, want 404, not the UI page", r.StatusCode)
	}
}
