// Package sso is single sign-on, a paid feature (PLAN P6): users log in
// through their company's identity provider. See ../LICENSE.
package sso

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Provider is the OpenID Connect provider users may log in through.
type Provider struct {
	ID        uuid.UUID `json:"-"`
	Name      string    `json:"name"`
	Issuer    string    `json:"issuer"`
	ClientID  string    `json:"client_id"`
	Secret    string    `json:"-"` // never shown again
	UpdatedAt time.Time `json:"updated_at"`
}

// ProviderEdit is a provider as an admin sets it. A nil secret keeps the
// current one.
type ProviderEdit struct {
	Name         string  `json:"name"`
	Issuer       string  `json:"issuer"`
	ClientID     string  `json:"client_id"`
	ClientSecret *string `json:"client_secret"`
}

const maxName = 50

// store keeps one tenant's provider.
type store struct {
	pool     *pgxpool.Pool
	tenant   tenants.Tenant
	logger   *slog.Logger
	discover func(ctx context.Context, issuer string) (*endpoint, error)
}

// get returns the provider, or nil if none is set.
func (s *store) get(ctx context.Context) (*Provider, error) {
	return s.read(ctx, s.pool, "")
}

type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

func (s *store) read(ctx context.Context, q querier, lock string) (*Provider, error) {
	var p Provider
	err := q.QueryRow(ctx,
		`SELECT id, name, issuer, client_id, client_secret, updated_at FROM oidc_providers WHERE tenant_id = $1`+lock,
		s.tenant.ID).Scan(&p.ID, &p.Name, &p.Issuer, &p.ClientID, &p.Secret, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap("reading the OIDC provider", err)
	}
	return &p, nil
}

// put sets the provider, after checking that its issuer answers.
func (s *store) put(ctx context.Context, by audit.Actor, e ProviderEdit) (*Provider, error) {
	e.Name, e.Issuer, e.ClientID = strings.TrimSpace(e.Name), strings.TrimSpace(e.Issuer), strings.TrimSpace(e.ClientID)
	if e.Name == "" || utf8.RuneCountInString(e.Name) > maxName {
		return nil, apperr.Invalid("name", fmt.Sprintf("must be 1 to %d characters long", maxName))
	}
	if err := validIssuer(e.Issuer); err != nil {
		return nil, err
	}
	if e.ClientID == "" {
		return nil, apperr.Invalid("client_id", "is required")
	}
	if e.ClientSecret != nil && *e.ClientSecret == "" {
		return nil, apperr.Invalid("client_secret", "must not be empty; leave it out to keep the current one")
	}
	if _, err := s.discover(ctx, e.Issuer); err != nil {
		s.logger.Warn("reading an OIDC provider's configuration failed", "issuer", e.Issuer, "err", err)
		return nil, apperr.Invalid("issuer",
			"could not be used: its /.well-known/openid-configuration must be reachable from this server and name exactly this issuer (the server log has details)")
	}

	var p *Provider
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := s.read(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}
		id := uuid.Must(uuid.NewV7())
		if before != nil {
			id = before.ID
		}
		secret := e.ClientSecret
		if secret == nil {
			if before == nil {
				return apperr.Invalid("client_secret", "is required")
			}
			// The secret is sent to whatever the issuer names: only someone
			// who knows it may point it somewhere else.
			if before.Issuer != e.Issuer {
				return apperr.Invalid("client_secret", "is required when the issuer changes")
			}
			secret = &before.Secret
		}
		p = &Provider{ID: id, Name: e.Name, Issuer: e.Issuer, ClientID: e.ClientID, Secret: *secret}
		if err := tx.QueryRow(ctx,
			`INSERT INTO oidc_providers (id, tenant_id, name, issuer, client_id, client_secret)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 ON CONFLICT (tenant_id) DO UPDATE SET name = EXCLUDED.name, issuer = EXCLUDED.issuer,
			     client_id = EXCLUDED.client_id, client_secret = EXCLUDED.client_secret, updated_at = now()
			 RETURNING id, updated_at`,
			p.ID, s.tenant.ID, p.Name, p.Issuer, p.ClientID, p.Secret).Scan(&p.ID, &p.UpdatedAt); err != nil {
			return err
		}
		after := p.audited()
		after["client_secret_changed"] = before == nil || before.Secret != p.Secret
		ev := audit.Event{Action: "sso.oidc.updated", TargetType: "sso_provider", TargetID: p.ID, After: after}
		if before != nil {
			ev.Before = before.audited()
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, ev)
	})
	if err != nil {
		return nil, apperr.Wrap("setting the OIDC provider", err)
	}
	return p, nil
}

// remove deletes the provider. Links to its accounts stay, and count again
// if it is set again.
func (s *store) remove(ctx context.Context, by audit.Actor) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.read(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}
		if p == nil {
			return apperr.NotFound("OIDC provider")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM oidc_providers WHERE id = $1`, p.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "sso.oidc.removed", TargetType: "sso_provider", TargetID: p.ID, Before: p.audited(),
		})
	})
	return apperr.Wrap("removing the OIDC provider", err)
}

// audited is the provider for the audit log: everything but the secret.
func (p *Provider) audited() map[string]any {
	return map[string]any{"name": p.Name, "issuer": p.Issuer, "client_id": p.ClientID}
}

// validIssuer checks an OpenID Connect provider's address.
func validIssuer(issuer string) error {
	u, err := url.Parse(issuer)
	if err != nil || u.RawQuery != "" || !secureURL(u) {
		return apperr.Invalid("issuer", "must be an https URL, such as https://login.example.com")
	}
	return nil
}

// secureURL reports whether u may be a provider's address: https, or http
// only on this machine, as for a provider under test. Over plain http,
// anyone on the way could sign in as anyone.
func secureURL(u *url.URL) bool {
	return u.Host != "" && u.User == nil && u.Fragment == "" &&
		(u.Scheme == "https" || u.Scheme == "http" && loopback(u.Hostname()))
}

func loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}
