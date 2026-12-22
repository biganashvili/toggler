package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// PasswordLink is a one-time link with which a user sets their password. An
// admin hands it over; only the token's hash is stored.
type PasswordLink struct {
	URL       string    `json:"url"`
	ExpiresAt time.Time `json:"expires_at"`
}

// NewUser is a created user with the link to set their first password.
type NewUser struct {
	User
	PasswordLink PasswordLink `json:"password_link"`
}

// UserEdit changes a user's role, enables or disables them, or both; nil
// leaves a field as it is.
type UserEdit struct {
	Role     *string
	Disabled *bool
}

// ErrBadLink means a password link is unknown, used, replaced or expired.
// Callers must not reveal which.
var ErrBadLink = apperr.BadRequest("this password link is not valid; ask an admin for a new one")

const userColumns = `id, email, role, created_at, disabled_at`

func (s *Service) scanUser(row pgx.CollectableRow) (User, error) {
	u := User{Tenant: s.tenant}
	err := row.Scan(&u.ID, &u.Email, &u.Role, &u.CreatedAt, &u.DisabledAt)
	return u, err
}

// ListUsers returns one page of the tenant's users, by email.
func (s *Service) ListUsers(ctx context.Context, q paging.Query) (paging.Page[User], error) {
	after, err := q.After()
	if err != nil {
		return paging.Page[User]{}, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+userColumns+` FROM users WHERE tenant_id = $1 AND email > $2 ORDER BY email LIMIT $3`,
		s.tenant.ID, after, q.Limit+1)
	if err != nil {
		return paging.Page[User]{}, fmt.Errorf("listing users: %w", err)
	}
	users, err := pgx.CollectRows(rows, s.scanUser)
	if err != nil {
		return paging.Page[User]{}, fmt.Errorf("listing users: %w", err)
	}
	return paging.Of(users, q, func(u User) string { return u.Email }), nil
}

// CreateUser adds a user with no password and returns the link with which
// they set one.
func (s *Service) CreateUser(ctx context.Context, by audit.Actor, email, role string) (NewUser, error) {
	email, err := validEmail(email)
	if err != nil {
		return NewUser{}, err
	}
	if err := validRole(role); err != nil {
		return NewUser{}, err
	}
	nu := NewUser{User: User{ID: uuid.Must(uuid.NewV7()), Email: email, Role: role, Tenant: s.tenant}}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO users (id, tenant_id, email, role) VALUES ($1, $2, $3, $4) RETURNING created_at`,
			nu.ID, s.tenant.ID, nu.Email, nu.Role).Scan(&nu.CreatedAt)
		if isUniqueViolation(err) {
			return apperr.Conflict("a user with email %q already exists", email)
		}
		if err != nil {
			return err
		}
		if nu.PasswordLink, err = s.newLink(ctx, tx, nu.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "user.created", TargetType: "user", TargetID: nu.ID,
			After: map[string]any{"email": nu.Email, "role": nu.Role},
		})
	})
	if err != nil {
		return NewUser{}, wrap("creating user", err)
	}
	return nu, nil
}

// EditUser changes a user's role or disables or enables them. Disabling ends
// their sessions. The last enabled admin can't be demoted or disabled.
func (s *Service) EditUser(ctx context.Context, by audit.Actor, id uuid.UUID, e UserEdit) (User, error) {
	if e.Role != nil {
		if err := validRole(*e.Role); err != nil {
			return User{}, err
		}
	}
	var u User
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		before, err := s.lockUser(ctx, tx, id)
		if err != nil {
			return err
		}
		u = before
		if e.Role != nil {
			u.Role = *e.Role
		}
		if e.Disabled != nil && *e.Disabled != (before.DisabledAt != nil) {
			if *e.Disabled {
				now := time.Now().UTC().Truncate(time.Microsecond)
				u.DisabledAt = &now
			} else {
				u.DisabledAt = nil
			}
		}
		if u.Role == before.Role && (u.DisabledAt == nil) == (before.DisabledAt == nil) {
			return nil
		}
		if before.isActiveAdmin() && !u.isActiveAdmin() {
			if err := s.keepAnAdmin(ctx, tx, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET role = $2, disabled_at = $3 WHERE id = $1`,
			u.ID, u.Role, u.DisabledAt); err != nil {
			return err
		}
		if u.DisabledAt != nil {
			if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, u.ID); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "user.updated", TargetType: "user", TargetID: u.ID,
			Before: map[string]any{"role": before.Role, "disabled": before.DisabledAt != nil},
			After:  map[string]any{"role": u.Role, "disabled": u.DisabledAt != nil},
		})
	})
	if err != nil {
		return User{}, wrap("editing user", err)
	}
	return u, nil
}

// ResetPassword removes a user's password, ends their sessions and returns
// a new link to set one. Any earlier link stops working.
func (s *Service) ResetPassword(ctx context.Context, by audit.Actor, id uuid.UUID) (PasswordLink, error) {
	var link PasswordLink
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		u, err := s.lockUser(ctx, tx, id)
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = NULL WHERE id = $1`, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		if link, err = s.newLink(ctx, tx, u.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "user.password_reset", TargetType: "user", TargetID: u.ID,
		})
	})
	if err != nil {
		return PasswordLink{}, wrap("resetting password", err)
	}
	return link, nil
}

// SetPassword sets a user's password with the token from their link, which
// then stops working. Any sessions they had end.
func (s *Service) SetPassword(ctx context.Context, token, password string) error {
	if err := validatePassword(password); err != nil {
		return err
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return err
	}
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var u User
		err := tx.QueryRow(ctx,
			`DELETE FROM password_links l USING users u
			  WHERE l.token_hash = $1 AND u.id = l.user_id AND u.tenant_id = $2
			    AND l.expires_at > now() AND u.disabled_at IS NULL
			 RETURNING u.id, u.email`,
			tokenHash(token), s.tenant.ID).Scan(&u.ID, &u.Email)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBadLink
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, hash); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, audit.Actor{
			Type: audit.ActorUser, ID: u.ID, UserID: u.ID, Display: u.Email,
		}, audit.Event{Action: "user.password_set", TargetType: "user", TargetID: u.ID})
	})
	return wrap("setting password", err)
}

// newLink replaces the user's password link with a new one.
func (s *Service) newLink(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (PasswordLink, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return PasswordLink{}, err
	}
	token := base64.RawURLEncoding.EncodeToString(raw)
	link := PasswordLink{ExpiresAt: time.Now().Add(s.linkTTL).UTC().Truncate(time.Microsecond)}
	_, err := tx.Exec(ctx,
		`INSERT INTO password_links (token_hash, user_id, expires_at) VALUES ($1, $2, $3)
		 ON CONFLICT (user_id) DO UPDATE SET token_hash = EXCLUDED.token_hash,
		     created_at = now(), expires_at = EXCLUDED.expires_at`,
		tokenHash(token), userID, link.ExpiresAt)
	if err != nil {
		return PasswordLink{}, err
	}
	// The token goes in the fragment, which browsers don't send, so it stays
	// out of server and proxy logs.
	u := s.publicURL.JoinPath("set-password")
	u.Fragment = "token=" + url.QueryEscape(token)
	link.URL = u.String()
	return link, nil
}

// lockUser reads and locks a user of this tenant.
func (s *Service) lockUser(ctx context.Context, tx pgx.Tx, id uuid.UUID) (User, error) {
	rows, err := tx.Query(ctx,
		`SELECT `+userColumns+` FROM users WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, s.tenant.ID, id)
	if err != nil {
		return User{}, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, s.scanUser)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, apperr.NotFound("user")
	}
	return u, err
}

// keepAnAdmin refuses a change that would leave no enabled admin besides
// the user being changed. Locking every enabled admin serialises such
// changes, so two can't each remove a different last-but-one admin.
func (s *Service) keepAnAdmin(ctx context.Context, tx pgx.Tx, changing uuid.UUID) error {
	rows, err := tx.Query(ctx,
		`SELECT id FROM users WHERE tenant_id = $1 AND role = $2 AND disabled_at IS NULL ORDER BY id FOR UPDATE`,
		s.tenant.ID, RoleAdmin)
	if err != nil {
		return err
	}
	admins, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return err
	}
	for _, id := range admins {
		if id != changing {
			return nil
		}
	}
	return apperr.Conflict("this is the last enabled admin; make another user an admin first")
}

func (u User) isActiveAdmin() bool { return u.Role == RoleAdmin && u.DisabledAt == nil }

func validRole(role string) error {
	if role != RoleAdmin && role != RoleMember {
		return apperr.Invalid("role", fmt.Sprintf("must be %q or %q", RoleAdmin, RoleMember))
	}
	return nil
}
