package scim

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// tokenPrefix starts every SCIM token, telling it from API tokens (fft_) and
// SDK keys (ffs_).
const (
	tokenPrefix     = "ffp_"
	tokenDisplayLen = len(tokenPrefix) + 4
)

// token is the SCIM token as admins see it: never the plain one.
type token struct {
	ID         uuid.UUID  `json:"-"`
	Prefix     string     `json:"prefix"`
	CreatedAt  time.Time  `json:"created_at"`
	LastUsedAt *time.Time `json:"last_used_at"`
}

// tokens keeps one tenant's SCIM token.
type tokens struct {
	pool   *pgxpool.Pool
	tenant tenants.Tenant
}

func hash(plain string) []byte {
	sum := sha256.Sum256([]byte(plain))
	return sum[:]
}

// get returns the token, or nil if there is none.
func (s *tokens) get(ctx context.Context) (*token, error) {
	var t token
	err := s.pool.QueryRow(ctx, `SELECT id, prefix, created_at, last_used_at FROM scim_tokens WHERE tenant_id = $1`, s.tenant.ID).
		Scan(&t.ID, &t.Prefix, &t.CreatedAt, &t.LastUsedAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, apperr.Wrap("reading the SCIM token", err)
	}
	return &t, nil
}

// create issues a new token, which replaces any earlier one at once.
func (s *tokens) create(ctx context.Context, by audit.Actor) (*token, string, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return nil, "", err
	}
	plain := tokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	t := token{ID: uuid.Must(uuid.NewV7()), Prefix: plain[:tokenDisplayLen]}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if err := tx.QueryRow(ctx,
			`INSERT INTO scim_tokens (id, tenant_id, prefix, token_hash) VALUES ($1, $2, $3, $4)
			 ON CONFLICT (tenant_id) DO UPDATE SET id = EXCLUDED.id, prefix = EXCLUDED.prefix,
			     token_hash = EXCLUDED.token_hash, created_at = now(), last_used_at = NULL
			 RETURNING created_at`, t.ID, s.tenant.ID, t.Prefix, hash(plain)).Scan(&t.CreatedAt); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "scim_token.created", TargetType: "scim_token", TargetID: t.ID, After: map[string]any{"prefix": t.Prefix},
		})
	})
	if err != nil {
		return nil, "", apperr.Wrap("creating the SCIM token", err)
	}
	return &t, plain, nil
}

// revoke makes the token stop working at once.
func (s *tokens) revoke(ctx context.Context, by audit.Actor) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var t token
		err := tx.QueryRow(ctx, `DELETE FROM scim_tokens WHERE tenant_id = $1 RETURNING id, prefix`, s.tenant.ID).Scan(&t.ID, &t.Prefix)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("SCIM token")
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "scim_token.revoked", TargetType: "scim_token", TargetID: t.ID, Before: map[string]any{"prefix": t.Prefix},
		})
	})
	return apperr.Wrap("revoking the SCIM token", err)
}

// authenticate reports whether plain is the token, recording its use.
func (s *tokens) authenticate(ctx context.Context, plain string) (bool, error) {
	if !strings.HasPrefix(plain, tokenPrefix) {
		return false, nil
	}
	used, err := s.pool.Exec(ctx, `UPDATE scim_tokens SET last_used_at = now() WHERE tenant_id = $1 AND token_hash = $2`, s.tenant.ID, hash(plain))
	if err != nil {
		return false, apperr.Wrap("checking the SCIM token", err)
	}
	return used.RowsAffected() == 1, nil
}
