package fakeserver_test

import (
	"bufio"
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/biganashvili/toggler/conformance/fakeserver"
	"github.com/biganashvili/toggler/internal/servertest"
)

// event is one server-sent event's id and event name.
type event struct{ Name, ID, Data string }

// openStream connects and returns the status and a channel of events,
// closed when the stream ends.
func openStream(t *testing.T, s *fakeserver.Server, client *http.Client, lastEventID string) (int, <-chan event) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	req, err := http.NewRequestWithContext(ctx, "GET", s.SDKURL()+"/sdk/v1/stream", nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+fakeserver.SDKKey)
	if lastEventID != "" {
		req.Header.Set("Last-Event-ID", lastEventID)
	}
	resp, err := client.Do(req) //nolint:bodyclose // the reader goroutine below closes it
	if err != nil {
		t.Fatal(err)
	}
	events := make(chan event, 10)
	go func() {
		defer close(events)
		defer resp.Body.Close()
		sc := bufio.NewScanner(resp.Body)
		var ev event
		for sc.Scan() {
			field, value, _ := strings.Cut(sc.Text(), ": ")
			switch field {
			case "event":
				ev.Name = value
			case "id":
				ev.ID = value
			case "data":
				ev.Data = value
			case "":
				if ev.Name != "" {
					select {
					case events <- ev:
					case <-ctx.Done():
						return
					}
				}
				ev = event{}
			}
		}
	}()
	return resp.StatusCode, events
}

func nextEvent(t *testing.T, events <-chan event) event {
	t.Helper()
	select {
	case ev, ok := <-events:
		if !ok {
			t.Fatal("stream closed")
		}
		return ev
	case <-time.After(2 * time.Second):
		t.Fatal("no event within 2s")
	}
	return event{}
}

func TestStreamsTheSnapshotAndEveryChange(t *testing.T) {
	s := start(t)
	control(t, s, "PUT", "/control/snapshot", map[string]any{"flags": pricing})
	_, events := openStream(t, s, servertest.ContractClient(t), "")

	first := nextEvent(t, events)
	if first.Name != "snapshot" || first.ID != "2" || !strings.Contains(first.Data, `"new-checkout"`) {
		t.Errorf("first event %+v", first)
	}
	control(t, s, "PUT", "/control/snapshot", map[string]any{"flags": map[string]any{}})
	if second := nextEvent(t, events); second.ID != "3" || strings.Contains(second.Data, "new-checkout") {
		t.Errorf("after a change: %+v", second)
	}
}

func TestAStreamResumedAtTheCurrentVersionSkipsTheSnapshot(t *testing.T) {
	s := start(t)
	control(t, s, "PUT", "/control/snapshot", map[string]any{"flags": pricing}) // version 2
	_, events := openStream(t, s, http.DefaultClient, "2")

	select {
	case ev := <-events:
		t.Fatalf("got %+v when resuming at the current version", ev)
	case <-time.After(300 * time.Millisecond):
	}
	var requests []fakeserver.Request
	decodeInto(t, control(t, s, "GET", "/control/requests", nil).Body, &requests)
	if len(requests) != 1 || requests[0].LastEventID != "2" {
		t.Errorf("recorded %+v, want the Last-Event-ID", requests)
	}
}

func TestStreamsCanBeDroppedAndRefused(t *testing.T) {
	s := start(t)
	_, events := openStream(t, s, http.DefaultClient, "")
	nextEvent(t, events)

	control(t, s, "POST", "/control/drop-streams", nil)
	select {
	case _, ok := <-events:
		if ok {
			t.Fatal("got an event instead of the stream closing")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stream stayed open after drop-streams")
	}

	control(t, s, "PUT", "/control/mode", map[string]any{"stream": "refuse"})
	if status, _ := openStream(t, s, http.DefaultClient, ""); status != http.StatusServiceUnavailable {
		t.Errorf("refused stream: %d, want 503", status)
	}
	if r := fetch(t, s, fakeserver.SDKKey, ""); r.Status != http.StatusOK {
		t.Errorf("polling while streams are refused: %d, want 200", r.Status)
	}
}
