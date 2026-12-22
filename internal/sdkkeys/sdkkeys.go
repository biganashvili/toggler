// Package sdkkeys issues and revokes the read-only keys providers use to
// fetch one environment's flags (PLAN A1, S1).
package sdkkeys

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// keyPrefix starts every SDK key, so leaked keys are easy to recognise.
const keyPrefix = "ffs_"

// displayLen is how much of a key is kept in the clear, for the UI.
const displayLen = len(keyPrefix) + 4

// KeyHash is the SHA-256 of an SDK key: how keys are stored and looked up.
type KeyHash [sha256.Size]byte

// Hash returns key's KeyHash.
func Hash(key string) KeyHash { return sha256.Sum256([]byte(key)) }

// IssuedKey is a new SDK key. Key is the only time the plain key is available.
type IssuedKey struct {
	ID        uuid.UUID `json:"id"`
	Prefix    string    `json:"prefix"`
	Key       string    `json:"key"`
	CreatedAt time.Time `json:"created_at"`
}

// ChangeFunc is called after the set of valid keys changed.
type ChangeFunc func(ctx context.Context)

// Service manages one tenant's SDK keys.
type Service struct {
	pool    *pgxpool.Pool
	tenant  tenants.Tenant
	changed ChangeFunc
}

// NewService returns a Service; changed is called after keys are added or revoked.
func NewService(pool *pgxpool.Pool, tenant tenants.Tenant, changed ChangeFunc) *Service {
	return &Service{pool: pool, tenant: tenant, changed: changed}
}

// Create issues a new key for an environment.
func (s *Service) Create(ctx context.Context, by audit.Actor, projectKey, envKey string) (IssuedKey, error) {
	projectID, envID, err := s.environment(ctx, projectKey, envKey)
	if err != nil {
		return IssuedKey{}, err
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return IssuedKey{}, err
	}
	key := keyPrefix + base64.RawURLEncoding.EncodeToString(secret)
	c := IssuedKey{ID: uuid.Must(uuid.NewV7()), Prefix: key[:displayLen], Key: key}
	h := Hash(key)
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO sdk_keys (id, environment_id, prefix, key_hash) VALUES ($1, $2, $3, $4) RETURNING created_at`,
			c.ID, envID, c.Prefix, h[:]).Scan(&c.CreatedAt)
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "sdk_key.created", TargetType: "sdk_key", TargetID: c.ID,
			ProjectID: &projectID, EnvironmentID: &envID,
			After: map[string]any{"prefix": c.Prefix},
		}); err != nil {
			return err
		}
		return notifyKeysChanged(ctx, tx)
	})
	if err != nil {
		return IssuedKey{}, wrap("creating SDK key", err)
	}
	s.changed(ctx)
	return c, nil
}

// Revoke makes a key stop working at once.
func (s *Service) Revoke(ctx context.Context, by audit.Actor, projectKey, envKey string, id uuid.UUID) error {
	projectID, envID, err := s.environment(ctx, projectKey, envKey)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			prefix string
			now    bool // revoked by this transaction, not earlier
		)
		err := tx.QueryRow(ctx,
			`UPDATE sdk_keys SET revoked_at = coalesce(revoked_at, now()) WHERE id = $1 AND environment_id = $2
			 RETURNING prefix, revoked_at = now()`, id, envID).Scan(&prefix, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("SDK key")
		}
		if err != nil || !now {
			return err // revoking again is a no-op, and not audited again
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "sdk_key.revoked", TargetType: "sdk_key", TargetID: id,
			ProjectID: &projectID, EnvironmentID: &envID, Before: map[string]any{"prefix": prefix},
		}); err != nil {
			return err
		}
		return notifyKeysChanged(ctx, tx)
	})
	if err != nil {
		return wrap("revoking SDK key", err)
	}
	s.changed(ctx)
	return nil
}

// KeysChangedChannel is notified, in the same transaction, whenever the set
// of valid SDK keys changes. Keys carry no version, so every server copy
// rereads them all (and again at each version check).
const KeysChangedChannel = "sdk_keys_changed"

func notifyKeysChanged(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, '')`, KeysChangedChannel)
	return err
}

// environment finds an environment of this tenant and its project.
func (s *Service) environment(ctx context.Context, projectKey, envKey string) (projectID, envID uuid.UUID, err error) {
	err = s.pool.QueryRow(ctx,
		`SELECT p.id, e.id FROM environments e JOIN projects p ON p.id = e.project_id
		  WHERE p.tenant_id = $1 AND p.key = $2 AND p.archived_at IS NULL AND e.key = $3`,
		s.tenant.ID, projectKey, envKey).Scan(&projectID, &envID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, apperr.NotFound(fmt.Sprintf("environment %q in project %q", envKey, projectKey))
	}
	return projectID, envID, err
}

// wrap adds context to unexpected errors, leaving apperr kinds as they are
// so the API can map them.
func wrap(doing string, err error) error {
	if apperr.IsKnown(err) {
		return err
	}
	return fmt.Errorf("%s: %w", doing, err)
}
