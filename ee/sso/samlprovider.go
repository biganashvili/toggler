package sso

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/crewjam/saml"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// SAMLProvider is the SAML identity provider users may log in through.
type SAMLProvider struct {
	ID               uuid.UUID
	Name             string
	Metadata         string // the provider's own XML
	SubjectAttribute string // names the account; "" for the NameID
	TrustEmails      bool   // the provider sends only emails it has verified
	UpdatedAt        time.Time
}

// SAMLProviderEdit is a SAML provider as an admin sets it. A nil metadata
// keeps the current one.
type SAMLProviderEdit struct {
	Name             string  `json:"name"`
	Metadata         *string `json:"metadata"`
	SubjectAttribute string  `json:"subject_attribute"`
	TrustEmails      bool    `json:"trust_emails"`
}

// usedGrace is how long past its expiry a used assertion is remembered, as
// server copies' clocks differ.
const usedGrace = time.Hour

// samlStore keeps one tenant's SAML provider.
type samlStore struct {
	pool   *pgxpool.Pool
	tenant tenants.Tenant
}

// get returns the provider, or nil if none is set.
func (s *samlStore) get(ctx context.Context) (*SAMLProvider, error) {
	return s.read(ctx, s.pool, "")
}

func (s *samlStore) read(ctx context.Context, q querier, lock string) (*SAMLProvider, error) {
	var p SAMLProvider
	err := q.QueryRow(ctx,
		`SELECT id, name, metadata, subject_attribute, trust_emails, updated_at FROM saml_providers WHERE tenant_id = $1`+lock,
		s.tenant.ID).Scan(&p.ID, &p.Name, &p.Metadata, &p.SubjectAttribute, &p.TrustEmails, &p.UpdatedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap("reading the SAML provider", err)
	}
	return &p, nil
}

// put sets the provider.
func (s *samlStore) put(ctx context.Context, by audit.Actor, e SAMLProviderEdit) (*SAMLProvider, error) {
	e.Name, e.SubjectAttribute = strings.TrimSpace(e.Name), strings.TrimSpace(e.SubjectAttribute)
	if e.Name == "" || utf8.RuneCountInString(e.Name) > maxName {
		return nil, apperr.Invalid("name", fmt.Sprintf("must be 1 to %d characters long", maxName))
	}
	if e.Metadata != nil {
		m, err := parseMetadata(*e.Metadata)
		if err != nil {
			return nil, apperr.Invalid("metadata", err.Error())
		}
		if time.Now().After(m.validUntil()) {
			return nil, apperr.Invalid("metadata", "has only signing certificates that have expired")
		}
	}

	var p *SAMLProvider
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := s.read(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}
		p = &SAMLProvider{ID: uuid.Must(uuid.NewV7()), Name: e.Name, SubjectAttribute: e.SubjectAttribute, TrustEmails: e.TrustEmails}
		switch {
		case e.Metadata != nil:
			p.Metadata = *e.Metadata
		case before != nil:
			p.Metadata = before.Metadata
		default:
			return apperr.Invalid("metadata", "is required")
		}
		if err := tx.QueryRow(ctx,
			`INSERT INTO saml_providers (id, tenant_id, name, metadata, subject_attribute, trust_emails)
			 VALUES ($1, $2, $3, $4, $5, $6)
			 ON CONFLICT (tenant_id) DO UPDATE SET name = EXCLUDED.name, metadata = EXCLUDED.metadata,
			     subject_attribute = EXCLUDED.subject_attribute, trust_emails = EXCLUDED.trust_emails, updated_at = now()
			 RETURNING id, updated_at`,
			p.ID, s.tenant.ID, p.Name, p.Metadata, p.SubjectAttribute, p.TrustEmails).Scan(&p.ID, &p.UpdatedAt); err != nil {
			return err
		}
		ev := audit.Event{Action: "sso.saml.updated", TargetType: "sso_provider", TargetID: p.ID}
		if ev.After, err = p.audited(); err != nil {
			return err
		}
		if before != nil {
			if ev.Before, err = before.audited(); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, ev)
	})
	if err != nil {
		return nil, apperr.Wrap("setting the SAML provider", err)
	}
	return p, nil
}

// remove deletes the provider. Links to its accounts stay, and count again
// if it is set again.
func (s *samlStore) remove(ctx context.Context, by audit.Actor) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		p, err := s.read(ctx, tx, " FOR UPDATE")
		if err != nil {
			return err
		}
		if p == nil {
			return apperr.NotFound("SAML provider")
		}
		before, err := p.audited()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM saml_providers WHERE id = $1`, p.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "sso.saml.removed", TargetType: "sso_provider", TargetID: p.ID, Before: before,
		})
	})
	return apperr.Wrap("removing the SAML provider", err)
}

// use records that an assertion has logged someone in, or returns
// saml.ErrAssertionReplayed if it had already.
func (s *samlStore) use(ctx context.Context, id string, expiresAt time.Time) error {
	if _, err := s.pool.Exec(ctx, `DELETE FROM saml_used_assertions WHERE tenant_id = $1 AND expires_at < $2`,
		s.tenant.ID, time.Now().Add(-usedGrace)); err != nil {
		return fmt.Errorf("clearing used assertions: %w", err)
	}
	added, err := s.pool.Exec(ctx,
		`INSERT INTO saml_used_assertions (tenant_id, assertion_id, expires_at) VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`,
		s.tenant.ID, id, expiresAt)
	if err != nil {
		return fmt.Errorf("recording a used assertion: %w", err)
	}
	if added.RowsAffected() == 0 {
		return saml.ErrAssertionReplayed
	}
	return nil
}

// audited is the provider for the audit log, with its certificates'
// fingerprints in place of the whole metadata.
func (p *SAMLProvider) audited() (map[string]any, error) {
	m, err := parseMetadata(p.Metadata)
	if err != nil {
		return nil, fmt.Errorf("the stored metadata %w", err)
	}
	return map[string]any{
		"name": p.Name, "entity_id": m.entity.EntityID, "sso_url": m.ssoURL, "certificates_sha256": m.fingerprints(),
		"subject_attribute": p.SubjectAttribute, "trust_emails": p.TrustEmails,
	}, nil
}
