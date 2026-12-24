package e2e

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// reportUsage POSTs a usage report body with an SDK key and returns the status.
func reportUsage(t *testing.T, srv *servertest.Server, sdkKey, body string) int {
	t.Helper()
	req, err := http.NewRequest("POST", srv.URL+"/sdk/v1/usage", strings.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	if sdkKey != "" {
		req.Header.Set("Authorization", "Bearer "+sdkKey)
	}
	resp, err := servertest.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	_, _ = io.Copy(io.Discard, resp.Body)
	return resp.StatusCode
}

func usageBody(flags map[string]int64) string {
	b, _ := json.Marshal(map[string]any{
		"window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z", "flags": flags,
	})
	return string(b)
}

// flagUsage reads GET .../flags/{flag}/usage with a query string.
func flagUsage(t *testing.T, srv *servertest.Server, c *http.Cookie, flag, query string) response {
	t.Helper()
	return call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/"+flag+"/usage"+query, nil, c)
}

func today() string { return time.Now().UTC().Format(time.DateOnly) }

func TestReportedUsageIsWrittenWithinTenSeconds(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)

	before := time.Now()
	for _, flags := range []map[string]int64{
		{"new-checkout": 1834, "max-upload-mb": 12, "not-a-flag": 5},
		{"new-checkout": 6, "theme": 0},
	} {
		if s := reportUsage(t, srv, key, usageBody(flags)); s != http.StatusAccepted {
			t.Fatalf("status %d, want 202", s)
		}
	}

	var got response
	deadline := time.Now().Add(15 * time.Second)
	for {
		got = flagUsage(t, srv, c, "new-checkout", "")
		wantStatus(t, got, http.StatusOK)
		if daily, _ := got.Body["daily"].([]any); len(daily) > 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(250 * time.Millisecond)
	}
	if took := time.Since(before); took > 12*time.Second {
		t.Errorf("usage appeared after %s, want within 10s", took)
	}
	want := []any{map[string]any{"day": today(), "environment": "prod", "evaluations": float64(1840)}}
	if !reflect.DeepEqual(got.Body["daily"], want) || got.Body["to"] != today() {
		t.Fatalf("usage %s, want daily %v to %s", got.Raw, want, today())
	}
	if got.Body["last_evaluated_at"] == nil {
		t.Fatalf("last_evaluated_at is null: %s", got.Raw)
	}

	upload := flagUsage(t, srv, c, "max-upload-mb", "")
	if daily, _ := upload.Body["daily"].([]any); len(daily) != 1 {
		t.Errorf("max-upload-mb usage %s, want one day", upload.Raw)
	}
	theme := flagUsage(t, srv, c, "theme", "")
	if daily, _ := theme.Body["daily"].([]any); len(daily) != 0 || theme.Body["last_evaluated_at"] != nil {
		t.Errorf("theme, counted 0 times, has usage %s", theme.Raw)
	}
	flag := call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/new-checkout", nil, c)
	if flag.Body["last_evaluated_at"] == nil {
		t.Errorf("the flag's last_evaluated_at is null: %s", flag.Raw)
	}
}

func TestUsageReportsAreChecked(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopFlags(t, srv, c)

	for name, body := range map[string]string{
		"not JSON":           "nope",
		"no flags":           `{"window_start":"2026-12-21T10:00:00Z","window_end":"2026-12-21T10:01:00Z"}`,
		"no window":          `{"flags":{"new-checkout":1}}`,
		"window backwards":   `{"window_start":"2026-12-21T10:01:00Z","window_end":"2026-12-21T10:00:00Z","flags":{}}`,
		"negative count":     usageBody(map[string]int64{"new-checkout": -1}),
		"unknown field":      `{"window_start":"2026-12-21T10:00:00Z","window_end":"2026-12-21T10:01:00Z","flags":{},"user":"x"}`,
		"two values":         usageBody(nil) + usageBody(nil),
		"fractional count":   `{"window_start":"2026-12-21T10:00:00Z","window_end":"2026-12-21T10:01:00Z","flags":{"new-checkout":1.5}}`,
		"count is not a num": `{"window_start":"2026-12-21T10:00:00Z","window_end":"2026-12-21T10:01:00Z","flags":{"new-checkout":"3"}}`,
	} {
		if s := reportUsage(t, srv, key, body); s != http.StatusBadRequest {
			t.Errorf("%s: status %d, want 400", name, s)
		}
	}

	var big bytes.Buffer
	big.WriteString(`{"window_start":"2026-12-21T10:00:00Z","window_end":"2026-12-21T10:01:00Z","flags":{`)
	for i := 0; big.Len() < 1<<20; i++ {
		fmt.Fprintf(&big, `"flag-%07d":1,`, i)
	}
	big.WriteString(`"last":1}}`)
	if s := reportUsage(t, srv, key, big.String()); s != http.StatusRequestEntityTooLarge {
		t.Errorf("over 1 MB: status %d, want 413", s)
	}

	for name, k := range map[string]string{"no key": "", "unknown key": "ffs_not-a-real-key"} {
		if s := reportUsage(t, srv, k, usageBody(map[string]int64{"new-checkout": 1})); s != http.StatusUnauthorized {
			t.Errorf("%s: status %d, want 401", name, s)
		}
	}
}

func TestShutdownWritesBufferedUsage(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	key := shopFlags(t, srv, c)

	if s := reportUsage(t, srv, key, usageBody(map[string]int64{"new-checkout": 7})); s != http.StatusAccepted {
		t.Fatalf("status %d, want 202", s)
	}
	if r := srv.Stop(t); r.ExitCode != 0 {
		t.Fatalf("exit code %d, want 0", r.ExitCode)
	}

	var n int64
	if err := servertest.Connect(t, env["DATABASE_URL"]).QueryRow(context.Background(),
		`SELECT coalesce(sum(evaluations), 0) FROM flag_usage_daily`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 7 {
		t.Fatalf("%d evaluations written, want 7", n)
	}
}

// addUsage inserts a usage row for a shop flag in prod, daysAgo days back.
func addUsage(t *testing.T, db, flag string, daysAgo int, evaluations int64) {
	t.Helper()
	at := time.Now().UTC().AddDate(0, 0, -daysAgo)
	_, err := servertest.Connect(t, db).Exec(context.Background(), `
		INSERT INTO flag_usage_daily (flag_id, environment_id, day, evaluations, last_evaluated_at)
		SELECT f.id, e.id, $2::date, $3, $4
		  FROM flags f JOIN environments e ON e.project_id = f.project_id
		 WHERE f.key = $1 AND e.key = 'prod'`, flag, at.Format(time.DateOnly), evaluations, at)
	if err != nil {
		t.Fatal(err)
	}
}

func TestUsageOlderThanTheRetentionPeriodIsDeleted(t *testing.T) {
	env := servertest.DefaultEnv(t).With("USAGE_RETENTION_DAYS", "7")
	db := env["DATABASE_URL"]
	srv, c := adminSession(t, env)
	shopFlags(t, srv, c)
	addUsage(t, db, "new-checkout", 6, 1) // the oldest day kept
	addUsage(t, db, "new-checkout", 7, 1)
	addUsage(t, db, "new-checkout", 30, 1)
	srv.Stop(t)

	servertest.Start(t, env) // deletes old usage at startup
	var days []string
	rows, err := servertest.Connect(t, db).Query(context.Background(),
		`SELECT to_char(day, 'YYYY-MM-DD') FROM flag_usage_daily ORDER BY day`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var d string
		if err := rows.Scan(&d); err != nil {
			t.Fatal(err)
		}
		days = append(days, d)
	}
	if want := []string{time.Now().UTC().AddDate(0, 0, -6).Format(time.DateOnly)}; !reflect.DeepEqual(days, want) {
		t.Fatalf("days kept %v, want %v", days, want)
	}
}

func TestFlagUsageCoversTheDaysAsked(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, c := adminSession(t, env)
	shopFlags(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging", "name": "Staging"})
	addUsage(t, env["DATABASE_URL"], "new-checkout", 0, 5)
	addUsage(t, env["DATABASE_URL"], "new-checkout", 2, 3)
	addUsage(t, env["DATABASE_URL"], "new-checkout", 40, 9)

	r := flagUsage(t, srv, c, "new-checkout", "?days=3")
	wantStatus(t, r, http.StatusOK)
	want := []any{
		map[string]any{"day": time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly), "environment": "prod", "evaluations": float64(3)},
		map[string]any{"day": today(), "environment": "prod", "evaluations": float64(5)},
	}
	if !reflect.DeepEqual(r.Body["daily"], want) || r.Body["from"] != time.Now().UTC().AddDate(0, 0, -2).Format(time.DateOnly) {
		t.Fatalf("usage %s, want from 2 days ago with daily %v", r.Raw, want)
	}
	if daily, _ := flagUsage(t, srv, c, "new-checkout", "").Body["daily"].([]any); len(daily) != 2 {
		t.Errorf("default 30 days: %d days, want 2 (40 days ago is out)", len(daily))
	}
	if daily, _ := flagUsage(t, srv, c, "new-checkout", "?days=90").Body["daily"].([]any); len(daily) != 3 {
		t.Errorf("90 days: %d days, want 3", len(daily))
	}

	for _, q := range []string{"?days=0", "?days=91", "?days=x"} {
		wantStatus(t, flagUsage(t, srv, c, "new-checkout", q), http.StatusBadRequest)
	}
	wantStatus(t, flagUsage(t, srv, c, "missing", ""), http.StatusNotFound)
	wantStatus(t, call(t, srv.URL, "GET", "/api/v1/projects/shop/flags/new-checkout/usage", nil, nil), http.StatusUnauthorized)
}

// flagKeys lists the shop flags a list query returns.
func flagKeys(t *testing.T, srv *servertest.Server, c *http.Cookie, query string) []string {
	t.Helper()
	r := call(t, srv.URL, "GET", "/api/v1/projects/shop/flags"+query, nil, c)
	wantStatus(t, r, http.StatusOK)
	keys := []string{}
	items, _ := r.Body["items"].([]any)
	for _, it := range items {
		m, _ := it.(map[string]any)
		keys = append(keys, m["key"].(string))
	}
	slices.Sort(keys)
	return keys
}

func TestTheStaleFilterFindsFlagsWithoutRecentEvaluations(t *testing.T) {
	env := servertest.DefaultEnv(t)
	db := env["DATABASE_URL"]
	srv, c := adminSession(t, env)
	shopProdSDKKey(t, srv, c)
	for _, k := range []string{"used", "unused-lately", "new", "never-used"} {
		mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": k, "type": "boolean", "value": true})
	}
	if _, err := servertest.Connect(t, db).Exec(context.Background(),
		`UPDATE flags SET created_at = now() - interval '60 days' WHERE key <> 'new'`); err != nil {
		t.Fatal(err)
	}
	addUsage(t, db, "used", 2, 1)
	addUsage(t, db, "unused-lately", 40, 1)

	for query, want := range map[string][]string{
		"":                          {"never-used", "new", "unused-lately", "used"},
		"?stale=true":               {"never-used", "unused-lately"},
		"?stale=false":              {"new", "used"},
		"?stale=true&stale_days=1":  {"never-used", "unused-lately", "used"},
		"?stale=true&stale_days=45": {"never-used"},
	} {
		if got := flagKeys(t, srv, c, query); !reflect.DeepEqual(got, want) {
			t.Errorf("%q: flags %v, want %v", query, got, want)
		}
	}
	for _, q := range []string{"?stale=maybe", "?stale=true&stale_days=0", "?stale=true&stale_days=91"} {
		wantStatus(t, call(t, srv.URL, "GET", "/api/v1/projects/shop/flags"+q, nil, c), http.StatusBadRequest)
	}
}
