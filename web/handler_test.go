package web_test

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"

	"github.com/biganashvili/toggler/web"
)

const indexHTML = `<!doctype html><title>Toggler</title><div id="root"></div>`

func fakeBuild() fstest.MapFS {
	return fstest.MapFS{
		"index.html":           {Data: []byte(indexHTML)},
		"favicon.svg":          {Data: []byte("<svg/>")},
		"assets/index-abc1.js": {Data: []byte("console.log(1)")},
	}
}

func request(t *testing.T, h http.Handler, method, path string) *http.Response {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(method, path, nil))
	return rec.Result()
}

func body(t *testing.T, r *http.Response) string {
	t.Helper()
	b, err := io.ReadAll(r.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestClientRoutesGetIndexHTMLThatIsNeverCached(t *testing.T) {
	h := web.Handler(fakeBuild())
	// Flag keys may contain dots, so a dot doesn't make a path a file.
	for _, path := range []string{"/", "/login", "/projects/web/flags/new-checkout", "/projects/web/flags/checkout.v2"} {
		r := request(t, h, "GET", path)
		if r.StatusCode != http.StatusOK || body(t, r) != indexHTML {
			t.Errorf("GET %s = %d, want 200 with index.html", path, r.StatusCode)
		}
		if got := r.Header.Get("Content-Type"); got != "text/html; charset=utf-8" {
			t.Errorf("GET %s Content-Type = %q, want text/html", path, got)
		}
		if got := r.Header.Get("Cache-Control"); got != "no-cache" {
			t.Errorf("GET %s Cache-Control = %q, want no-cache so a new release is picked up", path, got)
		}
	}
}

func TestHashedAssetsAreCachedForever(t *testing.T) {
	r := request(t, web.Handler(fakeBuild()), "GET", "/assets/index-abc1.js")
	if r.StatusCode != http.StatusOK || body(t, r) != "console.log(1)" {
		t.Fatalf("GET asset = %d, want 200 with the file", r.StatusCode)
	}
	if got := r.Header.Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Errorf("asset Cache-Control = %q, want immutable", got)
	}
}

func TestOtherFilesAreServedButNotCachedForever(t *testing.T) {
	r := request(t, web.Handler(fakeBuild()), "GET", "/favicon.svg")
	if r.StatusCode != http.StatusOK || body(t, r) != "<svg/>" {
		t.Fatalf("GET /favicon.svg = %d, want 200 with the file", r.StatusCode)
	}
	if got := r.Header.Get("Cache-Control"); got != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", got)
	}
}

func TestMissingFilesAre404NotIndexHTML(t *testing.T) {
	h := web.Handler(fakeBuild())
	// A missing asset answered with index.html would be parsed as a script,
	// and a mistyped server route answered with a page would hide the error.
	for _, path := range []string{"/assets/index-old9.js", "/api/v2/flags", "/sdk/v2/flags", "/ofrep/v1/evaluate/flags", "/metrics"} {
		if r := request(t, h, "GET", path); r.StatusCode != http.StatusNotFound {
			t.Errorf("GET %s = %d, want 404", path, r.StatusCode)
		}
	}
}

func TestOnlyGetAndHeadAreAllowed(t *testing.T) {
	h := web.Handler(fakeBuild())
	if r := request(t, h, "HEAD", "/"); r.StatusCode != http.StatusOK {
		t.Errorf("HEAD / = %d, want 200", r.StatusCode)
	}
	r := request(t, h, "POST", "/login")
	if r.StatusCode != http.StatusMethodNotAllowed || r.Header.Get("Allow") != "GET, HEAD" {
		t.Errorf("POST /login = %d Allow=%q, want 405 with Allow: GET, HEAD", r.StatusCode, r.Header.Get("Allow"))
	}
}

func TestPagesCarrySecurityHeaders(t *testing.T) {
	r := request(t, web.Handler(fakeBuild()), "GET", "/")
	want := map[string]string{
		"Content-Security-Policy": "default-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'; object-src 'none'",
		"X-Content-Type-Options":  "nosniff",
		"Referrer-Policy":         "same-origin",
	}
	for k, v := range want {
		if got := r.Header.Get(k); got != v {
			t.Errorf("%s = %q, want %q", k, got, v)
		}
	}
}

func TestAProgramBuiltWithoutTheUISaysHowToBuildIt(t *testing.T) {
	r := request(t, web.Handler(fstest.MapFS{".gitkeep": {}}), "GET", "/")
	b := body(t, r)
	if r.StatusCode != http.StatusOK || r.Header.Get("Content-Type") != "text/html; charset=utf-8" {
		t.Fatalf("GET / = %d %q, want a 200 HTML page", r.StatusCode, r.Header.Get("Content-Type"))
	}
	if want := "npm --prefix web run build"; !strings.Contains(b, want) {
		t.Errorf("page = %q, want it to mention %q", b, want)
	}
}
