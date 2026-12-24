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
	"github.com/biganashvili/toggler/internal/notify"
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

// DefaultChangeover is how long a rotated key keeps working by default,
// and MaxChangeover the longest allowed (PLAN A1).
const (
	DefaultChangeover = 24 * time.Hour
	MaxChangeover     = 30 * 24 * time.Hour
)

// Key is an SDK key as listed: never the plain key.
type Key struct {
	ID        uuid.UUID  `json:"id"`
	Prefix    string     `json:"prefix"`
	CreatedAt time.Time  `json:"created_at"`
	ExpiresAt *time.Time `json:"expires_at"` // set when superseded by a rotation
	RevokedAt *time.Time `json:"revoked_at"`
	Status    Status     `json:"status"`
}

// Status is whether a key works, as of when it was read.
type Status string

const (
	Active   Status = "active"   // works, with no end set
	Expiring Status = "expiring" // works until expires_at
	Expired  Status = "expired"  // expires_at has passed
	Revoked  Status = "revoked"
)

func status(k Key, now time.Time) Status {
	switch {
	case k.RevokedAt != nil:
		return Revoked
	case k.ExpiresAt != nil && !now.Before(*k.ExpiresAt):
		return Expired
	case k.ExpiresAt != nil:
		return Expiring
	}
	return Active
}

// Rotation is the outcome of rotating a key: the new key and the old one,
// which keeps working until its expires_at.
type Rotation struct {
	IssuedKey
	Replaced Key `json:"replaced"`
}

// List returns an environment's keys, newest first, revoked and expired
// ones included.
func (s *Service) List(ctx context.Context, projectKey, envKey string) ([]Key, error) {
	_, envID, err := s.environment(ctx, s.pool, projectKey, envKey, false)
	if err != nil {
		return nil, apperr.Wrap("listing SDK keys", err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+keyColumns+` FROM sdk_keys WHERE environment_id = $1 ORDER BY created_at DESC, id DESC`, envID)
	if err != nil {
		return nil, apperr.Wrap("listing SDK keys", err)
	}
	keys, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Key, error) {
		k, _, err := scanKey(row)
		return k, err
	})
	if err != nil {
		return nil, apperr.Wrap("listing SDK keys", err)
	}
	return keys, nil
}

// Create issues a new key for an environment.
func (s *Service) Create(ctx context.Context, by audit.Actor, projectKey, envKey string) (IssuedKey, error) {
	var c IssuedKey
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		projectID, envID, err := s.environment(ctx, tx, projectKey, envKey, true)
		if err != nil {
			return err
		}
		if c, err = s.issue(ctx, tx, by, projectID, envID); err != nil {
			return err
		}
		return notify.KeysChangedNow(ctx, tx)
	})
	if err != nil {
		return IssuedKey{}, apperr.Wrap("creating SDK key", err)
	}
	s.changed(ctx)
	return c, nil
}

// Rotate issues a new key for the environment of the key id, and makes that
// key stop working after changeover, so providers can move to the new key
// with no downtime (PLAN A1). A key already expiring keeps the earlier end.
// A revoked or expired key can't be rotated: create a key instead.
func (s *Service) Rotate(ctx context.Context, by audit.Actor, projectKey, envKey string, id uuid.UUID, changeover time.Duration) (Rotation, error) {
	if changeover < 0 || changeover > MaxChangeover {
		return Rotation{}, apperr.Invalid("expires_in", fmt.Sprintf("must be between 0 and %d seconds", int(MaxChangeover.Seconds())))
	}
	var r Rotation
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		projectID, envID, err := s.environment(ctx, tx, projectKey, envKey, true)
		if err != nil {
			return err
		}
		old := &r.Replaced
		var now time.Time
		*old, now, err = scanKey(tx.QueryRow(ctx,
			`SELECT `+keyColumns+` FROM sdk_keys WHERE id = $1 AND environment_id = $2 FOR UPDATE`, id, envID))
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("SDK key")
		}
		if err != nil {
			return err
		}
		if st := status(*old, now); st == Revoked || st == Expired {
			return apperr.Conflict("SDK key %s is %s; create a new key instead", old.Prefix, st)
		}
		before := old.ExpiresAt
		end := now.Add(changeover)
		if old.ExpiresAt == nil || end.Before(*old.ExpiresAt) {
			old.ExpiresAt = &end
		}
		if _, err := tx.Exec(ctx, `UPDATE sdk_keys SET expires_at = $2 WHERE id = $1`, id, *old.ExpiresAt); err != nil {
			return err
		}
		old.Status = status(*old, now)
		if r.IssuedKey, err = s.issue(ctx, tx, by, projectID, envID); err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "sdk_key.rotated", TargetType: "sdk_key", TargetID: id,
			ProjectID: &projectID, EnvironmentID: &envID,
			Before: map[string]any{"prefix": old.Prefix, "expires_at": before},
			After:  map[string]any{"prefix": old.Prefix, "expires_at": old.ExpiresAt, "replaced_by": r.Prefix},
		}); err != nil {
			return err
		}
		return notify.KeysChangedNow(ctx, tx)
	})
	if err != nil {
		return Rotation{}, apperr.Wrap("rotating SDK key", err)
	}
	s.changed(ctx)
	return r, nil
}

// issue inserts and audits a new key in tx.
func (s *Service) issue(ctx context.Context, tx pgx.Tx, by audit.Actor, projectID, envID uuid.UUID) (IssuedKey, error) {
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return IssuedKey{}, err
	}
	key := keyPrefix + base64.RawURLEncoding.EncodeToString(secret)
	c := IssuedKey{ID: uuid.Must(uuid.NewV7()), Prefix: key[:displayLen], Key: key}
	h := Hash(key)
	err := tx.QueryRow(ctx,
		`INSERT INTO sdk_keys (id, environment_id, prefix, key_hash) VALUES ($1, $2, $3, $4) RETURNING created_at`,
		c.ID, envID, c.Prefix, h[:]).Scan(&c.CreatedAt)
	if err != nil {
		return IssuedKey{}, err
	}
	return c, audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
		Action: "sdk_key.created", TargetType: "sdk_key", TargetID: c.ID,
		ProjectID: &projectID, EnvironmentID: &envID,
		After: map[string]any{"prefix": c.Prefix},
	})
}

// Revoke makes a key stop working at once.
func (s *Service) Revoke(ctx context.Context, by audit.Actor, projectKey, envKey string, id uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		projectID, envID, err := s.environment(ctx, tx, projectKey, envKey, true)
		if err != nil {
			return err
		}
		var (
			prefix string
			now    bool // revoked by this transaction, not earlier
		)
		err = tx.QueryRow(ctx,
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
		return notify.KeysChangedNow(ctx, tx)
	})
	if err != nil {
		return apperr.Wrap("revoking SDK key", err)
	}
	s.changed(ctx)
	return nil
}

// keyColumns are the columns scanKey reads, in order.
const keyColumns = `id, prefix, created_at, expires_at, revoked_at, now()`

// scanKey reads a row of keyColumns into a Key, with its status as of the
// database's now, which it also returns.
func scanKey(row pgx.Row) (k Key, now time.Time, err error) {
	err = row.Scan(&k.ID, &k.Prefix, &k.CreatedAt, &k.ExpiresAt, &k.RevokedAt, &now)
	k.Status = status(k, now)
	return k, now, err
}

// querier is a pool or a transaction.
type querier interface {
	QueryRow(ctx context.Context, sql string, args ...any) pgx.Row
}

// environment finds an environment of this tenant and its project. With
// share, it shares the project's lock so the project can't be archived
// meanwhile.
func (s *Service) environment(ctx context.Context, db querier, projectKey, envKey string, share bool) (projectID, envID uuid.UUID, err error) {
	lock := ""
	if share {
		lock = " FOR SHARE OF p"
	}
	err = db.QueryRow(ctx,
		`SELECT p.id, e.id FROM environments e JOIN projects p ON p.id = e.project_id
		  WHERE p.tenant_id = $1 AND p.key = $2 AND p.archived_at IS NULL AND e.key = $3`+lock,
		s.tenant.ID, projectKey, envKey).Scan(&projectID, &envID)
	if errors.Is(err, pgx.ErrNoRows) {
		return uuid.Nil, uuid.Nil, apperr.NotFound(fmt.Sprintf("environment %q in project %q", envKey, projectKey))
	}
	return projectID, envID, err
}
