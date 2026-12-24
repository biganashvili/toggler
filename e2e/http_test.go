package e2e

import (
	"bytes"
	"encoding/json"
	"fmt"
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
// It stops the test on a transport or contract error, so it may only run
// on the test's goroutine (t.Fatal); from other goroutines, use goCall.
func call(t *testing.T, base, method, path string, body any, cookie *http.Cookie) response {
	t.Helper()
	r, err := do(base, method, path, body, cookie)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

// goCall sends the request as call does, on a goroutine of its own, and
// delivers the response. A transport or contract error fails the test
// without stopping it and delivers status 0.
func goCall(t *testing.T, base, method, path string, body any, cookie *http.Cookie) <-chan response {
	t.Helper()
	ch := make(chan response, 1)
	go func() {
		r, err := do(base, method, path, body, cookie)
		if err != nil {
			t.Error(err)
		}
		ch <- r
	}()
	return ch
}

// callWithToken sends a request as call does, authenticated by an API token
// in "Authorization: Bearer" and no cookie.
func callWithToken(t *testing.T, base, method, path string, body any, token string) response {
	t.Helper()
	r, err := send(base, method, path, body, nil, map[string]string{"Authorization": "Bearer " + token})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func do(base, method, path string, body any, cookie *http.Cookie) (response, error) {
	return send(base, method, path, body, cookie, nil)
}

func send(base, method, path string, body any, cookie *http.Cookie, headers map[string]string) (response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return response{}, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequest(method, base+path, rd)
	if err != nil {
		return response{}, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cookie != nil {
		req.AddCookie(cookie)
	}
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := servertest.Client().Do(req)
	if err != nil {
		return response{}, fmt.Errorf("%s %s: %w", method, path, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := response{Status: resp.StatusCode, Header: resp.Header, Cookies: resp.Cookies(), Raw: string(raw)}
	_ = json.Unmarshal(raw, &r.Body)
	return r, nil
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
