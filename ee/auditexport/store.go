package auditexport

import (
	"context"
	"errors"
	"net/url"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	minSecretLen = 16
	minDays      = 30 // so a change to the policy stays on record a while
	maxDays      = 3650
)

// store keeps one tenant's stream and retention policy.
type store struct {
	pool   *pgxpool.Pool
	tenant tenants.Tenant
}

// stream is where events go, as admins see it: the secret is never returned.
type stream struct {
	URL             string     `json:"url"`
	CreatedAt       time.Time  `json:"created_at"`
	Pending         int        `json:"pending"`
	LastDeliveredAt *time.Time `json:"last_delivered_at"`
	LastError       *string    `json:"last_error"`
}

// parseDestination checks a stream's URL.
func parseDestination(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	switch {
	case err != nil || u.Hostname() == "":
		return nil, apperr.Invalid("url", "must be an https, http, tls or tcp URL")
	case u.User != nil:
		return nil, apperr.Invalid("url", "must not contain a user name or password")
	}
	switch u.Scheme {
	case "http", "https":
		return u, nil
	case "tls", "tcp":
		if u.Port() == "" || (u.Path != "" && u.Path != "/") || u.RawQuery != "" {
			return nil, apperr.Invalid("url", "must be just a host and port for syslog, such as tls://siem.example.com:6514")
		}
		return u, nil
	}
	return nil, apperr.Invalid("url", "must start with https:// or http:// for a webhook, or tls:// or tcp:// for syslog")
}

func isSyslog(u *url.URL) bool { return u.Scheme == "tls" || u.Scheme == "tcp" }

// shown is u for the audit log, which every user can read: a webhook's path
// or query may hold a token.
func shown(raw string) map[string]any {
	u, err := url.Parse(raw)
	if err != nil {
		return nil
	}
	return map[string]any{"destination": u.Scheme + "://" + u.Host}
}

// stream returns the stream, or nil if there is none.
func (s *store) stream(ctx context.Context) (*stream, error) {
	var v stream
	err := s.pool.QueryRow(ctx, `
		SELECT url, created_at, last_delivered_at, last_error,
		       (SELECT count(*) FROM audit_outbox o WHERE o.tenant_id = s.tenant_id)
		FROM audit_streams s WHERE tenant_id = $1`, s.tenant.ID).
		Scan(&v.URL, &v.CreatedAt, &v.LastDeliveredAt, &v.LastError, &v.Pending)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap("reading the audit stream", err)
	}
	return &v, nil
}

// setStream sets where events go from now on. A nil secret keeps the one
// there is. Events still queued go to the new destination.
func (s *store) setStream(ctx context.Context, by audit.Actor, rawURL string, secret *string) (*stream, error) {
	u, err := parseDestination(rawURL)
	if err != nil {
		return nil, err
	}
	if secret != nil && len(*secret) < minSecretLen {
		return nil, apperr.Invalid("secret", "must be at least 16 characters")
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id := uuid.Must(uuid.NewV7())
		var oldURL, kept string
		var before any
		err := tx.QueryRow(ctx, `SELECT id, url, secret FROM audit_streams WHERE tenant_id = $1 FOR UPDATE`, s.tenant.ID).Scan(&id, &oldURL, &kept)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			before = shown(oldURL)
		}
		if secret != nil {
			kept = *secret
		}
		if kept == "" && !isSyslog(u) {
			return apperr.Invalid("secret", "is required for a webhook")
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO audit_streams (tenant_id, id, url, secret) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (tenant_id) DO UPDATE SET url = EXCLUDED.url, secret = EXCLUDED.secret,
			     failures = 0, last_error = NULL, retry_at = NULL`, s.tenant.ID, id, u.String(), kept); err != nil {
			return err
		}
		// This event is itself streamed, so a new destination gets one at once.
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "audit_stream.updated", TargetType: "audit_stream", TargetID: id, Before: before, After: shown(rawURL),
		})
	})
	if err != nil {
		return nil, apperr.Wrap("setting the audit stream", err)
	}
	return s.stream(ctx)
}

// removeStream stops streaming and drops what is queued.
func (s *store) removeStream(ctx context.Context, by audit.Actor) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		var oldURL string
		err := tx.QueryRow(ctx, `DELETE FROM audit_streams WHERE tenant_id = $1 RETURNING id, url`, s.tenant.ID).Scan(&id, &oldURL)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("audit stream")
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM audit_outbox WHERE tenant_id = $1`, s.tenant.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "audit_stream.removed", TargetType: "audit_stream", TargetID: id, Before: shown(oldURL),
		})
	})
	return apperr.Wrap("removing the audit stream", err)
}

// retention is how many days events are kept, or nil for no limit.
func (s *store) retention(ctx context.Context) (*int, error) {
	var days int
	err := s.pool.QueryRow(ctx, `SELECT days FROM audit_retention WHERE tenant_id = $1`, s.tenant.ID).Scan(&days)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap("reading the audit retention policy", err)
	}
	return &days, nil
}

func (s *store) setRetention(ctx context.Context, by audit.Actor, days int) error {
	if days < minDays || days > maxDays {
		return apperr.Invalid("days", "must be between 30 and 3650")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		id := uuid.Must(uuid.NewV7())
		var old int
		var before any
		err := tx.QueryRow(ctx, `SELECT id, days FROM audit_retention WHERE tenant_id = $1 FOR UPDATE`, s.tenant.ID).Scan(&id, &old)
		switch {
		case errors.Is(err, pgx.ErrNoRows):
		case err != nil:
			return err
		default:
			before = map[string]any{"days": old}
		}
		if _, err := tx.Exec(ctx, `INSERT INTO audit_retention (tenant_id, id, days) VALUES ($1, $2, $3)
			ON CONFLICT (tenant_id) DO UPDATE SET days = EXCLUDED.days`, s.tenant.ID, id, days); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "audit_retention.updated", TargetType: "audit_retention", TargetID: id,
			Before: before, After: map[string]any{"days": days},
		})
	})
	return apperr.Wrap("setting the audit retention policy", err)
}

func (s *store) removeRetention(ctx context.Context, by audit.Actor) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var id uuid.UUID
		var days int
		err := tx.QueryRow(ctx, `DELETE FROM audit_retention WHERE tenant_id = $1 RETURNING id, days`, s.tenant.ID).Scan(&id, &days)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("audit retention policy")
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "audit_retention.removed", TargetType: "audit_retention", TargetID: id, Before: map[string]any{"days": days},
		})
	})
	return apperr.Wrap("removing the audit retention policy", err)
}
