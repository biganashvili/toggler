package e2e

import (
	"bufio"
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/biganashvili/toggler/internal/servertest"
)

const (
	auditExportPath = "/api/v1/audit/export"
	auditStreamPath = "/api/v1/audit/export/stream"
	retentionPath   = "/api/v1/audit/retention"
)

func withAuditExport(t *testing.T, env servertest.Env) (*servertest.Server, *http.Cookie) {
	t.Helper()
	srv, admin := adminSession(t, env)
	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.AuditExport))
	return srv, admin
}

// streamedActions takes webhook deliveries until one ends with the action
// last, and returns every action in order.
func streamedActions(t *testing.T, got <-chan delivery, last string) []string {
	t.Helper()
	var out []string
	for {
		body := nextDelivery(t, got, 15*time.Second)
		events, _ := body["events"].([]any)
		if len(events) == 0 {
			t.Fatalf("delivery %v has no events", body)
		}
		for _, e := range events {
			out = append(out, e.(map[string]any)["action"].(string))
		}
		if out[len(out)-1] == last {
			return out
		}
	}
}

// awaitStream polls the stream's state until ok accepts it.
func awaitStream(t *testing.T, srv *servertest.Server, c *http.Cookie, what string, ok func(map[string]any) bool) map[string]any {
	t.Helper()
	var s map[string]any
	waitUntil(t, 15*time.Second, what, func() bool {
		time.Sleep(250 * time.Millisecond) // stay under the API's rate limit
		r := call(t, srv.URL, "GET", auditStreamPath, nil, c)
		wantStatus(t, r, http.StatusOK)
		s, _ = r.Body["stream"].(map[string]any)
		return ok(s)
	})
	return s
}

func makeProject(t *testing.T, srv *servertest.Server, c *http.Cookie, key string) {
	t.Helper()
	mustCreate(t, srv, c, "/api/v1/projects", map[string]any{"key": key})
}

func TestAuditEventsAreStreamedToASignedWebhookInOrder(t *testing.T) {
	env := servertest.Env{}
	got := webhookReceiver(t, env, 0)
	srv, admin := withAuditExport(t, servertest.DefaultEnv(t))
	if r := call(t, srv.URL, "GET", auditStreamPath, nil, admin); r.Body["stream"] != nil {
		t.Errorf("before setup, stream = %v, want null", r.Body["stream"])
	}
	to := env["EMERGENCY_WEBHOOK_URL"] + "/in?token=hush"
	r := call(t, srv.URL, "PUT", auditStreamPath, map[string]any{"url": to, "secret": webhookSecret}, admin)
	wantStatus(t, r, http.StatusOK)
	if strings.Contains(r.Raw, webhookSecret) {
		t.Errorf("the answer shows the secret: %s", r.Raw)
	}
	// Setting it is the first event, so a new receiver hears at once.
	if a := streamedActions(t, got, "audit_stream.updated"); len(a) != 1 {
		t.Errorf("first streamed = %v, want only events from now on", a)
	}

	for _, k := range []string{"p1", "p2", "p3"} {
		makeProject(t, srv, admin, k)
	}
	mustCreate(t, srv, admin, "/api/v1/projects/p3/environments", map[string]any{"key": "prod"})
	if a, want := streamedActions(t, got, "environment.created"), []string{"project.created", "project.created", "project.created", "environment.created"}; !reflect.DeepEqual(a, want) {
		t.Errorf("streamed = %v, want %v", a, want)
	}
	s := awaitStream(t, srv, admin, "an empty queue", func(s map[string]any) bool { return s["pending"] == 0.0 })
	if s["last_delivered_at"] == nil || s["last_error"] != nil || s["url"] != to {
		t.Errorf("stream = %v, want it delivered without error", s)
	}
	// Every user reads the audit log, so it must not show the URL's token.
	log := call(t, srv.URL, "GET", "/api/v1/audit?action=audit_stream.updated", nil, admin)
	if strings.Contains(log.Raw, "hush") || strings.Contains(log.Raw, webhookSecret) || !strings.Contains(log.Raw, "http://127.0.0.1") {
		t.Errorf("audited as %s, want the host and no secrets", log.Raw)
	}

	wantStatus(t, call(t, srv.URL, "DELETE", auditStreamPath, nil, admin), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "DELETE", auditStreamPath, nil, admin), http.StatusNotFound)
	makeProject(t, srv, admin, "p4")
	noMoreDeliveries(t, got, 3*time.Second, "streaming is off")
}

func TestAFailingReceiverLosesNoEventsAndShowsWhy(t *testing.T) {
	env := servertest.Env{}
	got := webhookReceiver(t, env, 2)
	srv, admin := withAuditExport(t, servertest.DefaultEnv(t))
	wantStatus(t, call(t, srv.URL, "PUT", auditStreamPath, map[string]any{"url": env["EMERGENCY_WEBHOOK_URL"], "secret": webhookSecret}, admin), http.StatusOK)

	s := awaitStream(t, srv, admin, "the failure", func(s map[string]any) bool { return s["last_error"] != nil })
	if s["last_error"] != "the receiver answered 500" || s["pending"] != 1.0 {
		t.Errorf("stream = %v, want the receiver's status and 1 pending", s)
	}
	makeProject(t, srv, admin, "shop")
	awaitStream(t, srv, admin, "the queue to empty", func(s map[string]any) bool { return s["pending"] == 0.0 && s["last_error"] == nil })

	// Two tries fail. Each try starts with the first event, so nothing
	// overtakes it; the project's comes with it or right after.
	var delivered []string
	for try := range 3 {
		events, _ := nextDelivery(t, got, 15*time.Second)["events"].([]any)
		delivered = nil
		for _, e := range events {
			delivered = append(delivered, e.(map[string]any)["action"].(string))
		}
		if len(delivered) == 0 || delivered[0] != "audit_stream.updated" {
			t.Fatalf("try %d sent %v, want the first event first", try+1, delivered)
		}
	}
	if len(delivered) == 1 {
		delivered = append(delivered, streamedActions(t, got, "project.created")...)
	}
	if want := []string{"audit_stream.updated", "project.created"}; !reflect.DeepEqual(delivered, want) {
		t.Errorf("delivered = %v, want %v", delivered, want)
	}
}

func TestTwoCopiesStreamEachEventOnce(t *testing.T) {
	hook := servertest.Env{}
	got := webhookReceiver(t, hook, 0)
	a, b, admin := twoCopies(t, servertest.DefaultEnv(t))
	mustInstall(t, a, admin, aLicense(time.Now().Add(365*day), license.AuditExport))
	wantStatus(t, call(t, a.URL, "PUT", auditStreamPath, map[string]any{"url": hook["EMERGENCY_WEBHOOK_URL"], "secret": webhookSecret}, admin), http.StatusOK)
	for i := range 10 {
		srv := []*servertest.Server{a, b}[i%2]
		makeProject(t, srv, admin, fmt.Sprintf("p%d", i))
	}
	mustCreate(t, a, admin, "/api/v1/projects/p1/environments", map[string]any{"key": "prod"})
	if events := streamedActions(t, got, "environment.created"); len(events) != 12 {
		t.Errorf("streamed %d events, want each of the 12 once: %v", len(events), events)
	}
	noMoreDeliveries(t, got, 3*time.Second, "everything was delivered")
}

func TestAuditEventsAreStreamedToSyslog(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = ln.Close() })
	got := make(chan string, 16)
	go func() {
		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			r := bufio.NewReader(conn)
			for {
				n, err := r.ReadString(' ')
				if err != nil {
					break
				}
				size, _ := strconv.Atoi(strings.TrimSpace(n))
				m := make([]byte, size)
				if _, err := io.ReadFull(r, m); err != nil {
					break
				}
				got <- string(m)
			}
			_ = conn.Close()
		}
	}()
	next := func() (header string, event map[string]any) {
		t.Helper()
		select {
		case m := <-got:
			i := strings.Index(m, "{")
			if i < 0 || json.Unmarshal([]byte(m[i:]), &event) != nil {
				t.Fatalf("syslog message %q does not end with a JSON event", m)
			}
			return m[:i], event
		case <-time.After(15 * time.Second):
			t.Fatal("no syslog message within 15s")
			return "", nil
		}
	}

	srv, admin := withAuditExport(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, admin)
	protect(t, srv, admin, "prod", 1)
	wantStatus(t, call(t, srv.URL, "PUT", auditStreamPath, map[string]any{"url": "tcp://" + ln.Addr().String()}, admin), http.StatusOK)
	header, event := next()
	if f := strings.Fields(header); len(f) != 7 || f[0] != "<109>1" || f[2] != "localhost" || f[3] != "toggler" || f[5] != "audit_stream.updated" || f[6] != "-" {
		t.Errorf("header = %q, want RFC 5424, facility 13, severity 5", header)
	} else if _, err := time.Parse(time.RFC3339Nano, f[1]); err != nil {
		t.Errorf("timestamp: %v", err)
	}
	if event["action"] != "audit_stream.updated" {
		t.Errorf("event = %v", event)
	}

	// An emergency is a warning.
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/prod", map[string]any{"protected": false, "reason": "an outage"}, admin), http.StatusOK)
	if header, event = next(); !strings.HasPrefix(header, "<108>1 ") || event["emergency"] != true {
		t.Errorf("emergency = %q %v, want severity 4", header, event)
	}
}

func TestSyslogOverTLSChecksTheCertificate(t *testing.T) {
	rcv := httptest.NewTLSServer(http.NotFoundHandler())
	t.Cleanup(rcv.Close)
	srv, admin := withAuditExport(t, servertest.DefaultEnv(t))
	wantStatus(t, call(t, srv.URL, "PUT", auditStreamPath, map[string]any{"url": "tls://" + rcv.Listener.Addr().String()}, admin), http.StatusOK)
	s := awaitStream(t, srv, admin, "the refusal", func(s map[string]any) bool { return s["last_error"] != nil })
	if msg := s["last_error"].(string); !strings.Contains(msg, "certificate") || s["pending"] != 1.0 {
		t.Errorf("stream = %v, want a certificate error and nothing sent", s)
	}
}

func TestStreamAndRetentionSettingsAreChecked(t *testing.T) {
	srv, admin := withAuditExport(t, servertest.DefaultEnv(t))
	_, member := newUser(t, srv, admin, "dana@example.com", "member")
	for _, body := range []map[string]any{
		{"url": "", "secret": webhookSecret},
		{"url": "siem.example.com:6514"},
		{"url": "ftp://siem.example.com"},
		{"url": "https://user:pw@siem.example.com", "secret": webhookSecret},
		{"url": "https://siem.example.com"},
		{"url": "https://siem.example.com", "secret": "short"},
		{"url": "tls://siem.example.com"},
		{"url": "udp://siem.example.com:514"},
	} {
		if r := call(t, srv.URL, "PUT", auditStreamPath, body, admin); r.Status != http.StatusUnprocessableEntity {
			t.Errorf("PUT stream %v = %d, want 422", body, r.Status)
		}
	}
	for _, days := range []int{-1, 0, 29, 3651} {
		wantProblem(t, call(t, srv.URL, "PUT", retentionPath, map[string]any{"days": days}, admin), http.StatusUnprocessableEntity)
	}
	for _, path := range []string{auditStreamPath, retentionPath, auditExportPath + "?format=csv"} {
		wantProblem(t, call(t, srv.URL, "GET", path, nil, member), http.StatusForbidden)
		wantProblem(t, call(t, srv.URL, "GET", path, nil, nil), http.StatusUnauthorized)
	}
	wantProblem(t, call(t, srv.URL, "PUT", retentionPath, map[string]any{"days": 90}, member), http.StatusForbidden)
}

func TestTheAuditLogDownloadsAsJSONAndCSV(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := withAuditExport(t, env)
	shopProdSDKKey(t, srv, admin)
	createFlag(t, srv, admin, "banner", "hi, \"you\"\nthere")
	protect(t, srv, admin, "prod", 1)
	wantStatus(t, call(t, srv.URL, "PATCH", "/api/v1/projects/shop/environments/prod", map[string]any{"protected": false, "reason": "=1+1"}, admin), http.StatusOK)
	// More than one page's worth.
	db := servertest.Connect(t, env["DATABASE_URL"])
	if _, err := db.Exec(context.Background(), `
		INSERT INTO audit_events (id, tenant_id, created_at, actor_type, actor_display, action, target_type, target_id)
		SELECT gen_random_uuid(), t.id, '2020-01-01', 'system', 'Toggler', 'test.old', 'test', t.id
		FROM tenants t, generate_series(1, 1200)`); err != nil {
		t.Fatal(err)
	}
	items, _ := auditPage(t, srv, admin, "?project=shop")

	r := call(t, srv.URL, "GET", auditExportPath+"?format=json&project=shop", nil, admin)
	wantStatus(t, r, http.StatusOK)
	var events []map[string]any
	if err := json.Unmarshal([]byte(r.Raw), &events); err != nil || !reflect.DeepEqual(events, items) {
		t.Errorf("JSON download (%v) = %s, want what the log shows", err, r.Raw)
	}
	if d := r.Header.Get("Content-Disposition"); !strings.HasPrefix(d, "attachment;") || !strings.HasSuffix(d, `.json"`) {
		t.Errorf("Content-Disposition = %q", d)
	}
	r = call(t, srv.URL, "GET", auditExportPath+"?format=json&action=none.such", nil, admin)
	if strings.TrimSpace(r.Raw) != "[]" {
		t.Errorf("no events = %q, want []", r.Raw)
	}

	r = call(t, srv.URL, "GET", auditExportPath+"?format=csv&project=shop", nil, admin)
	wantStatus(t, r, http.StatusOK)
	rows, err := csv.NewReader(strings.NewReader(r.Raw)).ReadAll()
	if err != nil || len(rows) != len(items)+1 {
		t.Fatalf("CSV has %d rows (%v), want a header and %d events", len(rows), err, len(items))
	}
	col := map[string]int{}
	for i, name := range rows[0] {
		col[name] = i
	}
	// The newest event is the emergency; its reason must not run as a formula.
	if first := rows[1]; first[col["emergency"]] != "true" || first[col["reason"]] != "'=1+1" || first[col["actor"]] != adminEmail || first[col["environment"]] != "prod" {
		t.Errorf("first row = %q", first)
	}
	for i, it := range items {
		if rows[i+1][col["id"]] != it["id"] || rows[i+1][col["action"]] != it["action"] {
			t.Errorf("row %d = %q, want %v", i+1, rows[i+1], it)
		}
		if it["action"] == "flag.created" && !strings.Contains(rows[i+1][col["after"]], `hi, \"you\"\nthere`) {
			t.Errorf("after = %q, want the value as JSON", rows[i+1][col["after"]])
		}
	}

	r = call(t, srv.URL, "GET", auditExportPath+"?format=csv&action=test.old", nil, admin)
	if rows, err := csv.NewReader(strings.NewReader(r.Raw)).ReadAll(); err != nil || len(rows) != 1201 {
		t.Errorf("a long download has %d rows (%v), want 1201", len(rows), err)
	}
	wantProblem(t, call(t, srv.URL, "GET", auditExportPath, nil, admin), http.StatusBadRequest)
	wantProblem(t, call(t, srv.URL, "GET", auditExportPath+"?format=csv&from=yesterday", nil, admin), http.StatusBadRequest)
	wantProblem(t, call(t, srv.URL, "GET", auditExportPath+"?format=csv&flag=banner", nil, admin), http.StatusBadRequest)
}

// age makes every event with action days older.
func age(t *testing.T, env servertest.Env, action string, days int) {
	t.Helper()
	db := servertest.Connect(t, env["DATABASE_URL"])
	n, err := db.Exec(context.Background(), `UPDATE audit_events SET created_at = created_at - make_interval(days => $2) WHERE action = $1`, action, days)
	if err != nil || n.RowsAffected() == 0 {
		t.Fatalf("aging %s: %d rows, %v", action, n.RowsAffected(), err)
	}
}

func TestRetentionDeletesOnlyEventsOlderThanThePolicy(t *testing.T) {
	env := servertest.DefaultEnv(t)
	srv, admin := withAuditExport(t, env)
	shopProdSDKKey(t, srv, admin)
	createFlag(t, srv, admin, "banner", "hi")
	wantStatus(t, setValue(t, srv, admin, "banner", "prod", "hello", 1), http.StatusOK)
	age(t, env, "flag.created", 91)
	age(t, env, "project.created", 89)

	if r := call(t, srv.URL, "GET", retentionPath, nil, admin); r.Status != http.StatusOK || r.Body["days"] != nil {
		t.Errorf("by default, retention = %s, want no limit", r.Raw)
	}
	r := call(t, srv.URL, "PUT", retentionPath, map[string]any{"days": 90}, admin)
	wantStatus(t, r, http.StatusOK)
	if r.Body["days"] != 90.0 {
		t.Errorf("retention = %s, want 90 days", r.Raw)
	}
	count := func(action string) int {
		items, _ := auditPage(t, srv, admin, "?action="+action)
		return len(items)
	}
	waitUntil(t, 10*time.Second, "the old event to go", func() bool { return count("flag.created") == 0 })
	if count("project.created") != 1 || count("environment.created") != 1 || count("audit_retention.updated") != 1 {
		t.Error("an event newer than the policy was deleted")
	}
	// The flag's history no longer has its creation, but keeps the rest.
	if items, _ := auditPage(t, srv, admin, "?project=shop&flag=banner"); !reflect.DeepEqual(actions(items), []string{"flag.value.updated"}) {
		t.Errorf("flag history = %v, want what is left of it", actions(items))
	}

	wantStatus(t, call(t, srv.URL, "DELETE", retentionPath, nil, admin), http.StatusNoContent)
	wantProblem(t, call(t, srv.URL, "DELETE", retentionPath, nil, admin), http.StatusNotFound)
	if count("audit_retention.removed") != 1 {
		t.Error("removing the policy isn't audited")
	}
}

func TestOnceTheLicenseIsReadOnlyNothingIsDeletedAndEventsWaitForANewLicense(t *testing.T) {
	env, hook := servertest.DefaultEnv(t), servertest.Env{}
	got := webhookReceiver(t, hook, 0)
	srv, admin := withAuditExport(t, env)
	stream := map[string]any{"url": hook["EMERGENCY_WEBHOOK_URL"], "secret": webhookSecret}
	wantStatus(t, call(t, srv.URL, "PUT", auditStreamPath, stream, admin), http.StatusOK)
	streamedActions(t, got, "audit_stream.updated")
	wantStatus(t, call(t, srv.URL, "PUT", retentionPath, map[string]any{"days": 30}, admin), http.StatusOK)
	streamedActions(t, got, "audit_retention.updated")

	mustInstall(t, srv, admin, aLicense(time.Now().Add(-31*day), license.AuditExport))
	makeProject(t, srv, admin, "shop")
	age(t, env, "project.created", 31)
	noMoreDeliveries(t, got, 3*time.Second, "the license is read-only")

	// Restarting applies the policy at once, if it applies at all.
	srv.Stop(t)
	srv = servertest.Start(t, env)
	noMoreDeliveries(t, got, 3*time.Second, "the license is still read-only")
	if items, _ := auditPage(t, srv, admin, "?action=project.created"); len(items) != 1 {
		t.Errorf("%d old events left, want 1: nothing may be deleted without a license", len(items))
	}
	wantProblem(t, call(t, srv.URL, "PUT", auditStreamPath, stream, admin), http.StatusPaymentRequired)
	wantProblem(t, call(t, srv.URL, "PUT", retentionPath, map[string]any{"days": 60}, admin), http.StatusPaymentRequired)
	wantStatus(t, call(t, srv.URL, "GET", auditExportPath+"?format=json", nil, admin), http.StatusOK)

	mustInstall(t, srv, admin, aLicense(time.Now().Add(365*day), license.AuditExport))
	a := streamedActions(t, got, "license.installed")
	for len(a) < 3 {
		a = append(a, streamedActions(t, got, "license.installed")...)
	}
	if want := []string{"license.installed", "project.created", "license.installed"}; !reflect.DeepEqual(a, want) {
		t.Errorf("caught up with %v, want %v", a, want)
	}
}

func TestAuditExportAnswers402WithoutALicense(t *testing.T) {
	srv, admin := adminSession(t, servertest.DefaultEnv(t))
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{"GET", auditExportPath + "?format=csv", nil},
		{"GET", auditStreamPath, nil},
		{"PUT", auditStreamPath, map[string]any{"url": "tls://siem.example.com:6514"}},
		{"DELETE", auditStreamPath, nil},
		{"GET", retentionPath, nil},
		{"PUT", retentionPath, map[string]any{"days": 90}},
		{"DELETE", retentionPath, nil},
	} {
		wantProblem(t, call(t, srv.URL, c.method, c.path, c.body, admin), http.StatusPaymentRequired)
	}
}
