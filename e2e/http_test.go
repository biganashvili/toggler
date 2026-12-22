package e2e

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// response is a finished HTTP exchange with its JSON body decoded.
type response struct {
	Status  int
	Header  http.Header
	Cookies []*http.Cookie
	Body    map[string]any
	Raw     string
}

// call sends method path with an optional JSON body and session cookie.
func call(t *testing.T, base, method, path string, body any, cookie *http.Cookie) response {
	t.Helper()
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			t.Fatal(err)
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		t.Fatal(err)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	resp, err := servertest.Client().Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := response{Status: resp.StatusCode, Header: resp.Header, Cookies: resp.Cookies(), Raw: string(raw)}
	_ = json.Unmarshal(raw, &r.Body)
	return r
}

// wantStatus fails the test unless r has the given status.
func wantStatus(t *testing.T, r response, status int) {
	t.Helper()
	if r.Status != status {
		t.Fatalf("status = %d, want %d; body: %s", r.Status, status, r.Raw)
	}
}

// wantProblem checks r is an RFC 9457 problem+json response with status.
func wantProblem(t *testing.T, r response, status int) {
	t.Helper()
	wantStatus(t, r, status)
	if ct := r.Header.Get("Content-Type"); ct != "application/problem+json" {
		t.Fatalf("Content-Type = %q, want application/problem+json", ct)
	}
	if got, _ := r.Body["status"].(float64); int(got) != status {
		t.Fatalf("problem status = %v, want %d; body: %s", r.Body["status"], status, r.Raw)
	}
	if title, _ := r.Body["title"].(string); title == "" {
		t.Fatalf("problem has no title; body: %s", r.Raw)
	}
}
