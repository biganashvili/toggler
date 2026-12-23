package e2e

import (
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// fetchedPage is a UI page's status, headers and body.
type fetchedPage struct {
	Status int
	Header http.Header
	Body   string
}

// page fetches a UI page. UI pages are not part of the API contract, so this
// uses a plain client rather than the checking one call uses.
func page(t *testing.T, srv *servertest.Server, path string) fetchedPage {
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
	return fetchedPage{Status: resp.StatusCode, Header: resp.Header, Body: string(b)}
}

func TestTheAdminUIIsServedFromTheServerProgram(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	root := page(t, srv, "/")
	if root.Status != http.StatusOK || !strings.HasPrefix(root.Header.Get("Content-Type"), "text/html") {
		t.Fatalf("GET / = %d %q, want 200 text/html", root.Status, root.Header.Get("Content-Type"))
	}
	if !strings.Contains(strings.ToLower(root.Body), "<title>toggler</title>") {
		t.Fatalf("GET / body = %q, want the admin UI page", root.Body)
	}

	// A deep link into the UI loads the same page; the UI routes it.
	deep := page(t, srv, "/projects/web/flags/new-checkout")
	if deep.Status != http.StatusOK || deep.Body != root.Body {
		t.Fatalf("GET deep link = %d, want 200 with the same page as /", deep.Status)
	}
}

func TestTheUIDoesNotHideAPIOrHealthRoutes(t *testing.T) {
	srv := servertest.Start(t, servertest.DefaultEnv(t))

	wantProblem(t, call(t, srv.URL, "GET", "/api/v1/nope", nil, nil), http.StatusNotFound)
	if p := page(t, srv, "/healthz"); p.Status != http.StatusOK || p.Body != "ok\n" {
		t.Fatalf("GET /healthz = %d %q, want 200 ok", p.Status, p.Body)
	}
	if p := page(t, srv, "/api/v2/flags"); p.Status != http.StatusNotFound {
		t.Fatalf("GET /api/v2/flags = %d, want 404, not the UI page", p.Status)
	}
}
