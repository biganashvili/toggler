// Package webhook POSTs signed JSON events to the emergency webhook
// (SPEC §6), in the background, so a slow or failing receiver never holds up
// the change that fired it.
package webhook

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"sync"
	"time"

	"github.com/biganashvili/toggler/internal/metrics"
)

// Sender delivers events to one URL. The zero URL sends nothing.
type Sender struct {
	url, secret string
	logger      *slog.Logger
	client      *http.Client
	timeout     time.Duration   // per try
	backoff     []time.Duration // before each retry; len+1 tries in all
	inFlight    sync.WaitGroup
	metrics     *metrics.Metrics
}

// New returns a Sender to url, signing with secret. url may be empty.
// Deliveries that fail for good are counted in m, which may be nil.
func New(url, secret string, logger *slog.Logger, m *metrics.Metrics) *Sender {
	return &Sender{
		url: url, secret: secret, logger: logger, metrics: m,
		// A redirect would be followed as a GET without the body: the
		// receiver must answer the POST itself.
		client:  &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
		timeout: 5 * time.Second,
		backoff: []time.Duration{1 * time.Second, 2 * time.Second},
	}
}

// Send delivers event in the background and returns at once. Delivery
// tries three times; a final failure is logged.
func (s *Sender) Send(event any) {
	if s.url == "" {
		return
	}
	body, err := json.Marshal(event)
	if err != nil {
		s.metrics.WebhookFailed()
		s.logger.Error("webhook delivery failed", "url", s.url, "err", err)
		return
	}
	s.inFlight.Add(1)
	go func() {
		defer s.inFlight.Done()
		if err := s.deliver(body); err != nil {
			s.metrics.WebhookFailed()
			s.logger.Error("webhook delivery failed", "url", s.url, "tries", len(s.backoff)+1, "err", err)
		}
	}()
}

// Wait waits until every delivery in flight has finished, or ctx ends;
// then deliveries still going are abandoned, which it logs.
func (s *Sender) Wait(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.inFlight.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.logger.Error("webhook deliveries abandoned at shutdown", "url", s.url)
	}
}

// Sign is the X-Signature header of body: its HMAC-SHA256 with secret.
func Sign(secret string, body []byte) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write(body)
	return "sha256=" + hex.EncodeToString(mac.Sum(nil))
}

func (s *Sender) deliver(body []byte) error {
	signature := Sign(s.secret, body)
	var err error
	for try := 0; ; try++ {
		if err = s.try(body, signature); err == nil {
			return nil
		}
		if try == len(s.backoff) {
			return err
		}
		s.logger.Warn("webhook try failed, retrying", "url", s.url, "retry_in", s.backoff[try].String(), "err", err)
		time.Sleep(s.backoff[try])
	}
}

func (s *Sender) try(body []byte, signature string) error {
	ctx, cancel := context.WithTimeout(context.Background(), s.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature", signature)
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("receiver answered %d", resp.StatusCode)
	}
	return nil
}
