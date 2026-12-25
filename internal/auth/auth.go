// Package auth owns user accounts and their sign-in: the first-admin setup,
// passwords and sessions.
package auth

import (
	"context"
	"errors"
	"fmt"
	"net/mail"
	"net/url"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/access"
	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Roles in the free edition.
const (
	RoleAdmin  = "admin"
	RoleMember = "member"
)

const (
	minPasswordLen = 12
	maxPasswordLen = 256
)

// setupLockKey serializes concurrent first-admin setups.
const setupLockKey int64 = 0x746f67676c6502

// ErrAlreadySetUp means the install already has users.
var ErrAlreadySetUp = apperr.Conflict("setup has already been completed")

// User is an account in a tenant.
type User struct {
	ID         uuid.UUID      `json:"id"`
	Email      string         `json:"email"`
	Role       string         `json:"role"`
	CustomRole *access.Role   `json:"custom_role"` // limits what a member may change; nil for no limits
	CreatedAt  time.Time      `json:"created_at"`
	DisabledAt *time.Time     `json:"disabled_at"` // nil while the user may sign in
	Tenant     tenants.Tenant `json:"tenant"`
}

// Service runs account and sign-in operations for one tenant.
type Service struct {
	pool       *pgxpool.Pool
	tenant     tenants.Tenant
	sessionTTL time.Duration
	linkTTL    time.Duration
	publicURL  *url.URL
}

// Options configure a Service.
type Options struct {
	SessionTTL      time.Duration // SESSION_TTL: how long a session lasts
	PasswordLinkTTL time.Duration // PASSWORD_LINK_TTL: how long a password link works
	PublicURL       *url.URL      // PUBLIC_URL: what password links point at
}

// NewService returns a Service for the given tenant.
func NewService(pool *pgxpool.Pool, tenant tenants.Tenant, o Options) *Service {
	return &Service{pool: pool, tenant: tenant, sessionTTL: o.SessionTTL, linkTTL: o.PasswordLinkTTL, publicURL: o.PublicURL}
}

// Setup creates the first admin. It fails with ErrAlreadySetUp once any user
// exists, even when several setups race.
func (s *Service) Setup(ctx context.Context, email, password string) (User, error) {
	email, err := validEmail(email)
	if err != nil {
		return User{}, err
	}
	if err := validatePassword(password); err != nil {
		return User{}, err
	}
	// Check cheaply before the costly hash; checked again under the lock.
	if done, err := s.setUpAlready(ctx); err != nil || done {
		if done {
			return User{}, ErrAlreadySetUp
		}
		return User{}, err
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return User{}, err
	}
	id, err := uuid.NewV7()
	if err != nil {
		return User{}, err
	}
	u := User{ID: id, Email: email, Role: RoleAdmin, Tenant: s.tenant}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", setupLockKey); err != nil {
			return err
		}
		var exists bool
		if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users)").Scan(&exists); err != nil {
			return err
		}
		if exists {
			return ErrAlreadySetUp
		}
		return tx.QueryRow(ctx,
			`INSERT INTO users (id, tenant_id, email, password_hash, role)
			 VALUES ($1, $2, $3, $4, $5) RETURNING created_at`,
			u.ID, s.tenant.ID, u.Email, hash, u.Role).Scan(&u.CreatedAt)
	})
	if err != nil {
		if errors.Is(err, ErrAlreadySetUp) {
			return User{}, err
		}
		return User{}, fmt.Errorf("creating the first admin: %w", err)
	}
	return u, nil
}

// NeedsSetup reports whether the install still has no users, so its first
// admin can be created with Setup.
func (s *Service) NeedsSetup(ctx context.Context) (bool, error) {
	done, err := s.setUpAlready(ctx)
	return !done, err
}

func (s *Service) setUpAlready(ctx context.Context) (bool, error) {
	var exists bool
	err := s.pool.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM users)").Scan(&exists)
	return exists, err
}

// CanonicalEmail is the form emails are stored, looked up and rate limited by.
func CanonicalEmail(email string) string { return strings.ToLower(strings.TrimSpace(email)) }

// validEmail returns the canonical email, or an error if it isn't valid.
func validEmail(email string) (string, error) {
	email = CanonicalEmail(email)
	addr, err := mail.ParseAddress(email)
	if err != nil || addr.Address != email {
		return "", apperr.Invalid("email", "must be a valid email address")
	}
	return email, nil
}

func validatePassword(password string) error {
	n := len([]rune(password))
	if n < minPasswordLen || n > maxPasswordLen {
		return apperr.Invalid("password", fmt.Sprintf("must be %d to %d characters long", minPasswordLen, maxPasswordLen))
	}
	return nil
}
