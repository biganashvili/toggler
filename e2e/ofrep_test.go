package e2e

import (
	"encoding/json"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

// ofrepResponse is an OFREP exchange.
type ofrepResponse struct {
	Status int
	ETag   string
	Body   map[string]any
	Raw    []byte
}

// ofrep POSTs body to an /ofrep/v1 path with the given headers.
func ofrep(t *testing.T, srv *servertest.Server, path, body string, headers map[string]string) ofrepResponse {
	t.Helper()
	req, err := http.NewRequest("POST", srv.URL+path, strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	resp, err := servertest.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(resp.Body)
	r := ofrepResponse{Status: resp.StatusCode, ETag: resp.Header.Get("ETag"), Raw: raw}
	if len(raw) > 0 && strings.HasPrefix(resp.Header.Get("Content-Type"), "application/json") {
		if err := json.Unmarshal(raw, &r.Body); err != nil {
			t.Fatalf("body is not JSON: %s", raw)
		}
	}
	return r
}

func bearer(key string) map[string]string { return map[string]string{"Authorization": "Bearer " + key} }

// shopFlags creates prod's SDK key and three flags, and returns the key.
func shopFlags(t *testing.T, srv *servertest.Server, c *http.Cookie) string {
	t.Helper()
	key := shopProdSDKKey(t, srv, c)
	for _, f := range []map[string]any{
		{"key": "new-checkout", "type": "boolean", "value": true},
		{"key": "max-upload-mb", "type": "number", "value": 50},
		{"key": "theme", "type": "object", "value": map[string]any{"color": "blue"}},
	} {
		mustCreate(t, srv, c, "/api/v1/projects/shop/flags", f)
	}
	return key
}

func TestOFREPEvaluatesOneFlag(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)

	for flag, want := range map[string]any{
		"new-checkout":  true,
		"max-upload-mb": float64(50),
		"theme":         map[string]any{"color": "blue"},
	} {
		r := ofrep(t, srv, "/ofrep/v1/evaluate/flags/"+flag, `{"context":{"targetingKey":"user-1"}}`, bearer(key))
		wantBody := map[string]any{"key": flag, "value": want, "reason": "STATIC", "variant": "prod", "metadata": map[string]any{}}
		if r.Status != http.StatusOK || !reflect.DeepEqual(r.Body, wantBody) {
			t.Errorf("%s: status %d, body %s; want 200 %v", flag, r.Status, r.Raw, wantBody)
		}
	}
}

func TestOFREPAnUnknownFlagIs404FlagNotFound(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "old-banner", "type": "boolean", "value": true})
	wantStatus(t, flagAction(t, srv, c, "old-banner", "archive"), http.StatusOK)

	for _, flag := range []string{"missing", "old-banner"} {
		r := ofrep(t, srv, "/ofrep/v1/evaluate/flags/"+flag, `{}`, bearer(key))
		want := map[string]any{"key": flag, "errorCode": "FLAG_NOT_FOUND"}
		if r.Status != http.StatusNotFound || !reflect.DeepEqual(r.Body, want) {
			t.Errorf("%s: status %d, body %s; want 404 %v", flag, r.Status, r.Raw, want)
		}
	}
}

func TestOFREPBulkEvaluatesEveryFlagWithAnETag(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)

	first := ofrep(t, srv, "/ofrep/v1/evaluate/flags", `{"context":{}}`, bearer(key))
	if first.Status != http.StatusOK || first.ETag == "" {
		t.Fatalf("status %d, ETag %q; want 200 with an ETag; body %s", first.Status, first.ETag, first.Raw)
	}
	flags, _ := first.Body["flags"].([]any)
	var keys []string
	for _, f := range flags {
		m, _ := f.(map[string]any)
		keys = append(keys, m["key"].(string))
		if m["reason"] != "STATIC" || m["variant"] != "prod" {
			t.Errorf("flag %v, want reason STATIC and variant prod", m)
		}
	}
	if want := []string{"max-upload-mb", "new-checkout", "theme"}; !reflect.DeepEqual(keys, want) {
		t.Fatalf("flags %v, want %v", keys, want)
	}

	again := ofrep(t, srv, "/ofrep/v1/evaluate/flags", `{}`, map[string]string{"X-API-Key": key, "If-None-Match": first.ETag})
	if again.Status != http.StatusNotModified || len(again.Raw) != 0 || again.ETag != first.ETag {
		t.Fatalf("matching If-None-Match: status %d, ETag %q, %d body bytes; want 304, the same ETag, no body", again.Status, again.ETag, len(again.Raw))
	}

	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", false, 1), http.StatusOK)
	after := ofrep(t, srv, "/ofrep/v1/evaluate/flags", `{}`, map[string]string{"Authorization": "Bearer " + key, "If-None-Match": first.ETag})
	if after.Status != http.StatusOK || after.ETag == first.ETag {
		t.Fatalf("after a change: status %d, ETag %q (was %q); want 200 and a new ETag", after.Status, after.ETag, first.ETag)
	}
}

func TestOFREPIgnoresTheEvaluationContext(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)

	for _, body := range []string{"", `{}`, `{"context":{"targetingKey":"u","country":"GE"}}`, `not json`} {
		r := ofrep(t, srv, "/ofrep/v1/evaluate/flags/new-checkout", body, bearer(key))
		if r.Status != http.StatusOK || r.Body["value"] != true {
			t.Errorf("body %q: status %d, body %s; want 200 true", body, r.Status, r.Raw)
		}
	}
}

func TestOFREPTakesTheSDKKeyAsBearerOrXAPIKey(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)

	for name, headers := range map[string]map[string]string{
		"bearer":    bearer(key),
		"X-API-Key": {"X-API-Key": key},
	} {
		for _, path := range []string{"/ofrep/v1/evaluate/flags/new-checkout", "/ofrep/v1/evaluate/flags"} {
			if r := ofrep(t, srv, path, `{}`, headers); r.Status != http.StatusOK {
				t.Errorf("%s on %s: status %d, want 200; body %s", name, path, r.Status, r.Raw)
			}
		}
	}
	for name, headers := range map[string]map[string]string{
		"no key":            nil,
		"unknown bearer":    bearer("ffs_not-a-real-key"),
		"unknown X-API-Key": {"X-API-Key": "ffs_not-a-real-key"},
	} {
		for _, path := range []string{"/ofrep/v1/evaluate/flags/new-checkout", "/ofrep/v1/evaluate/flags"} {
			if r := ofrep(t, srv, path, `{}`, headers); r.Status != http.StatusUnauthorized {
				t.Errorf("%s on %s: status %d, want 401", name, path, r.Status)
			}
		}
	}
}
