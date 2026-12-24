package webhook

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

// fast returns a Sender to url with millisecond timeouts and backoff, and
// the log it writes.
func fast(url string) (*Sender, *bytes.Buffer) {
	var log bytes.Buffer
	s := New(url, "secret", slog.New(slog.NewTextHandler(&log, nil)), nil)
	s.timeout = 50 * time.Millisecond
	s.backoff = []time.Duration{time.Millisecond, 2 * time.Millisecond}
	return s, &log
}

func TestSendNeverBlocksAndAHangingReceiverIsTriedThreeTimesThenLogged(t *testing.T) {
	var tries atomic.Int32
	release := make(chan struct{})
	rcv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		tries.Add(1)
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer rcv.Close()
	defer close(release)
	s, log := fast(rcv.URL)

	start := time.Now()
	s.Send(map[string]any{"event": "test"})
	if took := time.Since(start); took > 20*time.Millisecond {
		t.Errorf("Send took %v; it must not wait for delivery", took)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	s.Wait(ctx)

	if n := tries.Load(); n != 3 {
		t.Errorf("receiver tried %d times, want 3", n)
	}
	if !strings.Contains(log.String(), "webhook delivery failed") {
		t.Errorf("log %q, want the failure logged", log.String())
	}
}

func TestDeliveryStopsAtTheFirstSuccess(t *testing.T) {
	var tries atomic.Int32
	rcv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if tries.Add(1) == 1 {
			w.WriteHeader(http.StatusBadGateway)
		}
	}))
	defer rcv.Close()
	s, log := fast(rcv.URL)

	s.Send(map[string]any{"event": "test"})
	s.Wait(context.Background())

	if n := tries.Load(); n != 2 {
		t.Errorf("receiver tried %d times, want 2: one failure, one success", n)
	}
	if strings.Contains(log.String(), "webhook delivery failed") {
		t.Errorf("log %q: a delivered webhook is no failure", log.String())
	}
}

func TestWithoutAURLNothingIsSent(t *testing.T) {
	s, _ := fast("")
	s.Send(map[string]any{"event": "test"}) // must not panic or try
	s.Wait(context.Background())
}

func TestARedirectIsAFailedTry(t *testing.T) {
	var tries, followed atomic.Int32
	rcv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/moved" {
			followed.Add(1)
			return
		}
		tries.Add(1)
		http.Redirect(w, r, "/moved", http.StatusFound)
	}))
	defer rcv.Close()
	s, log := fast(rcv.URL)

	s.Send(map[string]any{"event": "test"})
	s.Wait(context.Background())

	if n, f := tries.Load(), followed.Load(); n != 3 || f != 0 {
		t.Errorf("tried %d times and followed %d redirects, want 3 and 0", n, f)
	}
	if !strings.Contains(log.String(), "webhook delivery failed") {
		t.Errorf("log %q, want the failure logged", log.String())
	}
}

func TestWaitLogsDeliveriesItAbandons(t *testing.T) {
	release := make(chan struct{})
	rcv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { <-release }))
	defer rcv.Close()
	defer close(release)
	s, log := fast(rcv.URL)
	s.timeout = time.Minute

	s.Send(map[string]any{"event": "test"})
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Millisecond)
	defer cancel()
	s.Wait(ctx)

	if !strings.Contains(log.String(), "webhook deliveries abandoned at shutdown") {
		t.Errorf("log %q, want the abandoned delivery logged", log.String())
	}
}
