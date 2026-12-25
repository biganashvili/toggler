package auditexport

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/webhook"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	pollInterval  = 2 * time.Second
	sendTimeout   = 10 * time.Second
	batchEvents   = 100
	batchBytes    = 512 << 10 // receivers often refuse bodies over 1 MB
	maxRetryDelay = 5 * time.Minute

	// streamLockKey is the advisory lock of the copy that is delivering. One
	// for the whole server does while there is one tenant (ADR-0002).
	streamLockKey int64 = 0x746f67676c6504
)

// streamer delivers queued events, each at least once and in order. Every
// copy of the server runs one; a lock lets one deliver at a time.
type streamer struct {
	store    *store
	writable func(context.Context) (bool, error)
	logger   *slog.Logger
	hostname string // names this server in syslog
	wake     chan struct{}
}

func (s *streamer) run(ctx context.Context) {
	tick := time.NewTicker(pollInterval)
	defer tick.Stop()
	for {
		for {
			more, err := s.deliverBatch(ctx)
			if err != nil && ctx.Err() == nil {
				s.logger.Error("streaming audit events failed", "err", err)
			}
			if !more {
				break
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		case <-s.wake:
		}
	}
}

// deliverBatch sends the oldest queued events and reports whether to go
// straight on with the next. A destination that fails is tried again after a
// growing delay, for as long as it takes. While the license isn't in force
// events only queue up.
func (s *streamer) deliverBatch(ctx context.Context) (more bool, err error) {
	tenant := s.store.tenant.ID
	// The cheap look that is all an idle poll does.
	var due bool
	if err := s.store.pool.QueryRow(ctx, `
		SELECT EXISTS (SELECT 1 FROM audit_streams WHERE tenant_id = $1 AND (retry_at IS NULL OR retry_at <= now()))
		   AND EXISTS (SELECT 1 FROM audit_outbox WHERE tenant_id = $1)`, tenant).Scan(&due); err != nil || !due {
		return false, err
	}
	if ok, err := s.writable(ctx); err != nil || !ok {
		return false, err
	}
	err = pgx.BeginFunc(ctx, s.store.pool, func(tx pgx.Tx) error {
		var locked bool
		if err := tx.QueryRow(ctx, `SELECT pg_try_advisory_xact_lock($1)`, streamLockKey).Scan(&locked); err != nil || !locked {
			return err
		}
		// Read again under the lock: another copy may just have failed.
		var rawURL, secret string
		var failures int
		err := tx.QueryRow(ctx, `SELECT url, secret, failures FROM audit_streams
			WHERE tenant_id = $1 AND (retry_at IS NULL OR retry_at <= now())`, tenant).Scan(&rawURL, &secret, &failures)
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		events, err := audit.Queued(ctx, tx, tenant, batchEvents)
		if err != nil || len(events) == 0 {
			return err
		}
		messages, ids, err := encode(events)
		if err != nil {
			return err
		}
		sendErr := s.send(ctx, rawURL, secret, events[:len(messages)], messages)
		if ctx.Err() != nil {
			return ctx.Err() // stopping: the events stay queued
		}
		// Matching the URL leaves a destination set in the meantime alone.
		if sendErr != nil {
			failures++
			delay := retryDelay(failures)
			s.logger.Warn("audit stream delivery failed, will retry", "failures", failures, "retry_in", delay.String(), "err", sendErr)
			_, err := tx.Exec(ctx, `UPDATE audit_streams SET failures = $3, last_error = $4, retry_at = now() + $5::interval
				WHERE tenant_id = $1 AND url = $2`, tenant, rawURL, failures, sendErr.Error(), delay)
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM audit_outbox WHERE event_id = ANY($1)`, ids); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `UPDATE audit_streams SET failures = 0, last_error = NULL, retry_at = NULL, last_delivered_at = clock_timestamp()
			WHERE tenant_id = $1 AND url = $2`, tenant, rawURL)
		more = true
		return err
	})
	return more && err == nil, err
}

// retryDelay doubles from 2 seconds up to maxRetryDelay.
func retryDelay(failures int) time.Duration {
	if failures > 8 {
		return maxRetryDelay
	}
	return min(time.Second<<failures, maxRetryDelay)
}

// encode turns events into JSON, as many as fit in batchBytes and at least one.
func encode(events []audit.Entry) (messages []json.RawMessage, ids []uuid.UUID, err error) {
	size := 0
	for _, e := range events {
		m, err := json.Marshal(e)
		if err != nil {
			return nil, nil, err
		}
		if size += len(m); size > batchBytes && len(messages) > 0 {
			break
		}
		messages = append(messages, m)
		ids = append(ids, e.ID)
	}
	return messages, ids, nil
}

func (s *streamer) send(ctx context.Context, rawURL, secret string, events []audit.Entry, messages []json.RawMessage) error {
	u, err := url.Parse(rawURL)
	if err != nil {
		return errors.New("the stream's URL is not valid")
	}
	ctx, cancel := context.WithTimeout(ctx, sendTimeout)
	defer cancel()
	if isSyslog(u) {
		return sendSyslog(ctx, u, syslogFrames(s.hostname, events, messages))
	}
	return sendWebhook(ctx, rawURL, secret, messages)
}

// webhookClient doesn't follow redirects: that would drop the body.
var webhookClient = &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func sendWebhook(ctx context.Context, to, secret string, messages []json.RawMessage) error {
	body, err := json.Marshal(map[string]any{"events": messages})
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, to, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Signature", webhook.Sign(secret, body))
	resp, err := webhookClient.Do(req)
	if err != nil {
		// Without the URL, which may hold a token: this gets logged.
		var ue *url.Error
		if errors.As(err, &ue) {
			err = ue.Err
		}
		return err
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64<<10)) // so the connection is reused
	_ = resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		return fmt.Errorf("the receiver answered %d", resp.StatusCode)
	}
	return nil
}

// syslogFrames is each event as an RFC 5424 message whose text is its JSON,
// framed by length (RFC 6587, RFC 5425).
func syslogFrames(hostname string, events []audit.Entry, messages []json.RawMessage) []byte {
	const logAudit, notice, warning = 13 * 8, 5, 4
	var out bytes.Buffer
	for i, e := range events {
		priority := logAudit + notice
		if e.Emergency {
			priority = logAudit + warning
		}
		msgID := e.Action
		if len(msgID) > 32 { // RFC 5424's limit
			msgID = msgID[:32]
		}
		m := fmt.Sprintf("<%d>1 %s %s toggler - %s - %s", priority,
			e.CreatedAt.UTC().Format("2006-01-02T15:04:05.000000Z"), hostname, msgID, messages[i])
		fmt.Fprintf(&out, "%d %s", len(m), m)
	}
	return out.Bytes()
}

// sendSyslog writes frames on a connection of its own. Syslog has no
// acknowledgement, so it closes its side and waits for the receiver to close
// too. Closing outright could discard what the receiver has yet to read.
func sendSyslog(ctx context.Context, u *url.URL, frames []byte) error {
	var d net.Dialer
	conn, err := d.DialContext(ctx, "tcp", u.Host)
	if err != nil {
		return err
	}
	defer func() { _ = conn.Close() }()
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if u.Scheme == "tls" {
		t := tls.Client(conn, &tls.Config{ServerName: u.Hostname(), MinVersion: tls.VersionTLS12})
		if err := t.HandshakeContext(ctx); err != nil {
			return err
		}
		conn = t
	}
	if _, err := conn.Write(frames); err != nil {
		return err
	}
	if half, ok := conn.(interface{ CloseWrite() error }); ok {
		if err := half.CloseWrite(); err != nil {
			return err
		}
	}
	_ = conn.SetReadDeadline(time.Now().Add(2 * time.Second))
	_, err = io.Copy(io.Discard, conn)
	// Some receivers never close, or skip TLS's goodbye: neither is a failure.
	var timeout net.Error
	if errors.As(err, &timeout) && timeout.Timeout() || errors.Is(err, io.ErrUnexpectedEOF) {
		return nil
	}
	return err
}
