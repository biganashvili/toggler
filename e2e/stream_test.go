package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/servertest"
)

// sseEvent is one server-sent event, or a comment line such as ": ping".
type sseEvent struct {
	Event, ID, Data string
	Comment         string
}

// stream is an open GET /sdk/v1/stream.
type stream struct {
	resp   *http.Response
	events chan sseEvent
	done   <-chan struct{} // closed when the test ends
}

// openStream connects to srv's stream with key, sending Last-Event-ID if
// lastEventID isn't empty. The connection closes when the test ends.
func openStream(t *testing.T, srv *servertest.Server, key, lastEventID string) *stream {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "GET", srv.URL+"/sdk/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Accept", "text/event-stream")
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := servertest.Client().Do(req)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = resp.Body.Close() })
	s := &stream{resp: resp, events: make(chan sseEvent, 100), done: ctx.Done()}
	go s.read()
	return s
}

func (s *stream) read() {
	defer close(s.events)
	sc := bufio.NewScanner(s.resp.Body)
	var ev sseEvent
	for sc.Scan() {
		line := sc.Text()
		field, value, _ := strings.Cut(line, ":")
		value = strings.TrimPrefix(value, " ")
		switch {
		case line == "":
			if ev != (sseEvent{}) && !s.deliver(ev) {
				return
			}
			ev = sseEvent{}
		case field == "":
			if !s.deliver(sseEvent{Comment: value}) {
				return
			}
		case field == "event":
			ev.Event = value
		case field == "id":
			ev.ID = value
		case field == "data":
			if ev.Data != "" {
				ev.Data += "\n"
			}
			ev.Data += value
		}
	}
}

// deliver hands ev to the test, or gives up once the test has ended.
func (s *stream) deliver(ev sseEvent) bool {
	select {
	case s.events <- ev:
		return true
	case <-s.done:
		return false
	}
}

// closes fails the test unless the stream ends within limit.
func (s *stream) closes(t *testing.T, limit time.Duration, why string) {
	t.Helper()
	timeout := time.After(limit)
	for {
		select {
		case _, ok := <-s.events:
			if !ok {
				return
			}
		case <-timeout:
			t.Fatalf("the stream stayed open for %v after %s", limit, why)
		}
	}
}

// next returns the next event other than a comment, failing the test if
// none arrives within limit.
func (s *stream) next(t *testing.T, limit time.Duration) sseEvent {
	t.Helper()
	timeout := time.After(limit)
	for {
		select {
		case ev, ok := <-s.events:
			if !ok {
				t.Fatalf("stream closed while waiting for an event")
			}
			if ev.Comment == "" {
				return ev
			}
		case <-timeout:
			t.Fatalf("no event within %v", limit)
		}
	}
}

// quiet fails the test if an event other than a comment arrives within d.
func (s *stream) quiet(t *testing.T, d time.Duration) {
	t.Helper()
	timeout := time.After(d)
	for {
		select {
		case ev, ok := <-s.events:
			if ok && ev.Comment == "" {
				t.Fatalf("unexpected event %+v", ev)
			}
			if !ok {
				return
			}
		case <-timeout:
			return
		}
	}
}

// snapshotValue decodes a snapshot event and returns its version and the
// value of flag.
func snapshotValue(t *testing.T, ev sseEvent, flag string) (int, any) {
	t.Helper()
	if ev.Event != "snapshot" {
		t.Fatalf("event %q, want snapshot", ev.Event)
	}
	var body struct {
		Version int
		Flags   map[string]struct{ Value any }
	}
	if err := json.Unmarshal([]byte(ev.Data), &body); err != nil {
		t.Fatalf("snapshot data %q: %v", ev.Data, err)
	}
	if ev.ID != strconv.Itoa(body.Version) {
		t.Errorf("event id %q, want the snapshot version %d", ev.ID, body.Version)
	}
	return body.Version, body.Flags[flag].Value
}

func TestAStreamStartsWithTheFullSnapshot(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": true})
	polled := fetchFlags(t, srv, key, "")

	start := time.Now()
	s := openStream(t, srv, key, "")

	for header, want := range map[string]string{
		"Content-Type": "text/event-stream", "Cache-Control": "no-cache", "X-Accel-Buffering": "no",
	} {
		if got := s.resp.Header.Get(header); !strings.HasPrefix(got, want) {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	ev := s.next(t, time.Second)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("connecting and receiving the first snapshot took %v; it must be flushed at once", elapsed)
	}
	if ev.Data != strings.TrimSpace(string(polled.Raw)) {
		t.Errorf("snapshot event data differs from GET /sdk/v1/flags:\n%s\n%s", ev.Data, polled.Raw)
	}
	snapshotValue(t, ev, "new-checkout")
}

func TestEveryChangePushesAnotherSnapshotToThatEnvironmentOnly(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	prodKey := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments", map[string]any{"key": "staging"})
	stagingKey := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/staging/sdk-keys", nil).Body["key"].(string)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	prod, staging := openStream(t, srv, prodKey, ""), openStream(t, srv, stagingKey, "")
	v1, _ := snapshotValue(t, prod.next(t, time.Second), "new-checkout")
	staging.next(t, time.Second)

	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", true, 1), http.StatusOK)

	v2, value := snapshotValue(t, prod.next(t, time.Second), "new-checkout")
	if v2 <= v1 || value != true {
		t.Errorf("after the change: version %d → %d, value %v; want a newer version with true", v1, v2, value)
	}
	staging.quiet(t, 300*time.Millisecond)

	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", false, 2), http.StatusOK)
	if _, value := snapshotValue(t, prod.next(t, time.Second), "new-checkout"); value != false {
		t.Errorf("after a second change the stream carries %v, want false", value)
	}
}

func TestAStreamSendsAHeartbeat(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t).With("SSE_HEARTBEAT_INTERVAL", "200ms"))
	s := openStream(t, srv, shopProdSDKKey(t, srv, c), "")
	s.next(t, time.Second)

	pings := 0
	deadline := time.After(time.Second)
	for pings < 2 {
		select {
		case ev, ok := <-s.events:
			if !ok {
				t.Fatalf("stream closed after %d pings", pings)
			}
			if ev.Comment == "ping" {
				pings++
			}
		case <-deadline:
			t.Fatalf("%d pings in 1s at a 200ms heartbeat, want at least 2", pings)
		}
	}
}

func TestReconnectingAtTheCurrentVersionSkipsTheInitialSnapshot(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	key := shopProdSDKKey(t, srv, c)
	mustCreate(t, srv, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	first := openStream(t, srv, key, "").next(t, time.Second)

	start := time.Now()
	current := openStream(t, srv, key, first.ID)
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Errorf("opening a resumed stream took %v; its headers must be flushed at once", elapsed)
	}
	current.quiet(t, 300*time.Millisecond)
	wantStatus(t, setValue(t, srv, c, "new-checkout", "prod", true, 1), http.StatusOK)
	if _, value := snapshotValue(t, current.next(t, time.Second), "new-checkout"); value != true {
		t.Errorf("resumed stream carries %v after the change, want true", value)
	}

	behind := openStream(t, srv, key, first.ID)
	if _, value := snapshotValue(t, behind.next(t, time.Second), "new-checkout"); value != true {
		t.Errorf("a stream resumed at an older version starts with %v, want the current true", value)
	}
}

func TestAStreamRejectsBadKeysAndEndsWhenItsKeyIsRevoked(t *testing.T) {
	srv, c := adminSession(t, servertest.DefaultEnv(t))
	shopProdSDKKey(t, srv, c)
	issued := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil)
	key, id := issued.Body["key"].(string), issued.Body["id"].(string)

	if s := openStream(t, srv, "ffs_nope", ""); s.resp.StatusCode != http.StatusUnauthorized {
		t.Errorf("unknown key: status %d, want 401", s.resp.StatusCode)
	}

	s := openStream(t, srv, key, "")
	s.next(t, time.Second)
	wantStatus(t, call(t, srv.URL, "DELETE", "/api/v1/projects/shop/environments/prod/sdk-keys/"+id, nil, c), http.StatusNoContent)

	s.closes(t, time.Second, "its key was revoked")
}

func TestAStreamEndsWhenItsKeyExpiresEvenWithNoChanges(t *testing.T) {
	env := servertest.DefaultEnv(t).With("SSE_HEARTBEAT_INTERVAL", "200ms")
	srv, c := adminSession(t, env)
	shopProdSDKKey(t, srv, c)
	issued := mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil)
	key, id := issued.Body["key"].(string), issued.Body["id"].(string)
	// Setting an expiry arrives with key rotation (#11); until then, set it
	// directly and let another key's creation reload the keys.
	if _, err := servertest.Connect(t, env["DATABASE_URL"]).Exec(context.Background(),
		`UPDATE sdk_keys SET expires_at = now() + interval '700 milliseconds' WHERE id = $1`, id); err != nil {
		t.Fatal(err)
	}
	mustCreate(t, srv, c, "/api/v1/projects/shop/environments/prod/sdk-keys", nil)
	s := openStream(t, srv, key, "")
	s.next(t, time.Second)

	s.closes(t, 1500*time.Millisecond, "its key expired")
}

func TestAChangeThroughOneCopyReachesAStreamOnAnother(t *testing.T) {
	a, b, c := twoCopies(t, servertest.DefaultEnv(t).With("RECONCILE_INTERVAL", "1h"))
	key := shopProdSDKKey(t, a, c)
	mustCreate(t, a, c, "/api/v1/projects/shop/flags", map[string]any{"key": "new-checkout", "type": "boolean", "value": false})
	waitForStatus(t, b, key, http.StatusOK)
	s := openStream(t, b, key, "")
	s.next(t, time.Second)

	wantStatus(t, setValue(t, a, c, "new-checkout", "prod", true, 1), http.StatusOK)

	if _, value := snapshotValue(t, s.next(t, time.Second), "new-checkout"); value != true {
		t.Errorf("copy B's stream carries %v, want true", value)
	}
}
