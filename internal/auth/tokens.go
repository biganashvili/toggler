package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// tokenPrefix starts every API token, so leaked tokens are easy to recognise
// and can't be mistaken for SDK keys (ffs_).
const tokenPrefix = "fft_"

// tokenDisplayLen is how much of a token is kept in the clear, for the UI.
const tokenDisplayLen = len(tokenPrefix) + 4

// MaxTokenLifetime is the longest expiry a token can be given; a token may
// also never expire.
const MaxTokenLifetime = 5 * 365 * 24 * time.Hour

// maxTokenName is the longest token name, in characters.
const maxTokenName = 100

// ErrBadToken means an API token is malformed, unknown, revoked or expired,
// or its owner is disabled. Callers must not reveal which.
var ErrBadToken = errors.New("invalid API token")

// Token is an API token as listed: never the plain token.
type Token struct {
	ID         uuid.UUID   `json:"id"`
	Name       string      `json:"name"`
	Prefix     string      `json:"prefix"`
	CreatedAt  time.Time   `json:"created_at"`
	LastUsedAt *time.Time  `json:"last_used_at"`
	ExpiresAt  *time.Time  `json:"expires_at"` // nil: never expires
	RevokedAt  *time.Time  `json:"revoked_at"`
	Status     TokenStatus `json:"status"`
}

// TokenStatus is whether a token works, as of when it was read.
type TokenStatus string

// Token statuses.
const (
	TokenActive  TokenStatus = "active"
	TokenExpired TokenStatus = "expired"
	TokenRevoked TokenStatus = "revoked"
)

func tokenStatus(t Token, now time.Time) TokenStatus {
	switch {
	case t.RevokedAt != nil:
		return TokenRevoked
	case t.ExpiresAt != nil && !now.Before(*t.ExpiresAt):
		return TokenExpired
	}
	return TokenActive
}

// IssuedToken is a new API token. Token is the only time the plain token is
// available.
type IssuedToken struct {
	Token
	Plain string `json:"token"`
}

// ListTokens returns the user's tokens, newest first, revoked and expired
// ones included.
func (s *Service) ListTokens(ctx context.Context, userID uuid.UUID) ([]Token, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT id, name, prefix, created_at, last_used_at, expires_at, revoked_at, now() FROM api_tokens
		  WHERE tenant_id = $1 AND user_id = $2 ORDER BY created_at DESC, id DESC`, s.tenant.ID, userID)
	if err != nil {
		return nil, apperr.Wrap("listing API tokens", err)
	}
	tokens, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (Token, error) {
		var t Token
		var now time.Time
		err := row.Scan(&t.ID, &t.Name, &t.Prefix, &t.CreatedAt, &t.LastUsedAt, &t.ExpiresAt, &t.RevokedAt, &now)
		t.Status = tokenStatus(t, now)
		return t, err
	})
	if err != nil {
		return nil, apperr.Wrap("listing API tokens", err)
	}
	return tokens, nil
}

// CreateToken issues a token that acts as the user by. A nil lifetime means
// the token never expires.
func (s *Service) CreateToken(ctx context.Context, by audit.Actor, name string, lifetime *time.Duration) (IssuedToken, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > maxTokenName {
		return IssuedToken{}, apperr.Invalid("name", fmt.Sprintf("must be 1 to %d characters", maxTokenName))
	}
	if lifetime != nil && (*lifetime <= 0 || *lifetime > MaxTokenLifetime) {
		return IssuedToken{}, apperr.Invalid("expires_in", fmt.Sprintf("must be between 1 and %d seconds", int(MaxTokenLifetime.Seconds())))
	}
	secret := make([]byte, 32)
	if _, err := rand.Read(secret); err != nil {
		return IssuedToken{}, apperr.Wrap("creating API token", err)
	}
	plain := tokenPrefix + base64.RawURLEncoding.EncodeToString(secret)
	t := IssuedToken{Token: Token{ID: uuid.Must(uuid.NewV7()), Name: name, Prefix: plain[:tokenDisplayLen], Status: TokenActive}, Plain: plain}
	var seconds *float64
	if lifetime != nil {
		v := lifetime.Seconds()
		seconds = &v
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The owner must still be enabled: a session could outlive a disable
		// by a moment, and a token must not.
		err := tx.QueryRow(ctx,
			`INSERT INTO api_tokens (id, tenant_id, user_id, name, prefix, token_hash, expires_at)
			 SELECT $1, $2, u.id, $4, $5, $6, now() + make_interval(secs => $7)
			   FROM users u WHERE u.id = $3 AND u.tenant_id = $2 AND u.disabled_at IS NULL
			 RETURNING created_at, expires_at`,
			t.ID, s.tenant.ID, by.UserID, name, t.Prefix, tokenHash(plain), seconds).Scan(&t.CreatedAt, &t.ExpiresAt)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrNoSession
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "api_token.created", TargetType: "api_token", TargetID: t.ID,
			After: map[string]any{"name": name, "prefix": t.Prefix, "expires_at": t.ExpiresAt},
		})
	})
	if err != nil {
		return IssuedToken{}, apperr.Wrap("creating API token", err)
	}
	return t, nil
}

// RevokeToken makes one of the user's tokens stop working at once. Revoking
// a revoked token does nothing; another user's token is not found.
func (s *Service) RevokeToken(ctx context.Context, by audit.Actor, id uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var (
			name, prefix string
			now          bool // revoked by this transaction, not earlier
		)
		err := tx.QueryRow(ctx,
			`UPDATE api_tokens SET revoked_at = coalesce(revoked_at, now())
			  WHERE id = $1 AND tenant_id = $2 AND user_id = $3
			 RETURNING name, prefix, revoked_at = now()`, id, s.tenant.ID, by.UserID).Scan(&name, &prefix, &now)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("API token")
		}
		if err != nil || !now {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "api_token.revoked", TargetType: "api_token", TargetID: id,
			Before: map[string]any{"name": name, "prefix": prefix},
		})
	})
	if err != nil {
		return apperr.Wrap("revoking API token", err)
	}
	return nil
}

// AuthenticateToken returns the user a token acts as, and the token, and
// records that it was used. It fails with ErrBadToken unless the token is
// live and its owner enabled.
func (s *Service) AuthenticateToken(ctx context.Context, plain string) (User, Token, error) {
	if !strings.HasPrefix(plain, tokenPrefix) {
		return User{}, Token{}, ErrBadToken
	}
	u := User{Tenant: s.tenant}
	var t Token
	err := s.pool.QueryRow(ctx,
		`UPDATE api_tokens SET last_used_at = now()
		   FROM users
		  WHERE api_tokens.token_hash = $1 AND api_tokens.tenant_id = $2
		    AND api_tokens.revoked_at IS NULL
		    AND (api_tokens.expires_at IS NULL OR api_tokens.expires_at > now())
		    AND users.id = api_tokens.user_id AND users.disabled_at IS NULL
		 RETURNING users.id, users.email, users.role, users.created_at, users.disabled_at,
		           api_tokens.id, api_tokens.name, api_tokens.prefix`,
		tokenHash(plain), s.tenant.ID).Scan(&u.ID, &u.Email, &u.Role, &u.CreatedAt, &u.DisabledAt, &t.ID, &t.Name, &t.Prefix)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, Token{}, ErrBadToken
	}
	if err != nil {
		return User{}, Token{}, fmt.Errorf("looking up API token: %w", err)
	}
	return u, t, nil
}
