package auth

import (
	"context"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/access"
	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/biganashvili/toggler/internal/pgerr"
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

// userEditLockKey makes changes to users' roles and status take turns.
const userEditLockKey int64 = 0x746f67676c6503

// ErrBadLink means a password link is unknown, used, replaced or expired.
// Callers must not reveal which.
var ErrBadLink = apperr.BadRequest("this password link is not valid; ask an admin for a new one")

// userColumns are what scanUser reads, from the users table or its alias.
func userColumns(users string) string {
	return strings.ReplaceAll(`u.id, u.email, u.role, u.created_at, u.disabled_at,
		(SELECT jsonb_build_object('id', cr.id, 'name', cr.name, 'grants', cr.grants)
		   FROM custom_roles cr WHERE cr.id = u.custom_role_id)`, "u.", users+".")
}

// userFields are where userColumns are scanned to.
func userFields(u *User) []any {
	return []any{&u.ID, &u.Email, &u.Role, &u.CreatedAt, &u.DisabledAt, &u.CustomRole}
}

func (s *Service) scanUser(row pgx.CollectableRow) (User, error) {
	u := User{Tenant: s.tenant}
	err := row.Scan(userFields(&u)...)
	return u, err
}

// ListUsers returns one page of the tenant's users, by email.
func (s *Service) ListUsers(ctx context.Context, q paging.Query) (paging.Page[User], error) {
	after, err := q.After()
	if err != nil {
		return paging.Page[User]{}, err
	}
	rows, err := s.pool.Query(ctx,
		`SELECT `+userColumns("users")+` FROM users WHERE tenant_id = $1 AND email > $2 ORDER BY email LIMIT $3`,
		s.tenant.ID, after, q.Limit+1)
	if err != nil {
		return paging.Page[User]{}, apperr.Wrap("listing users", err)
	}
	users, err := pgx.CollectRows(rows, s.scanUser)
	if err != nil {
		return paging.Page[User]{}, apperr.Wrap("listing users", err)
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
		if pgerr.IsUniqueViolation(err) {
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
		return NewUser{}, apperr.Wrap("creating user", err)
	}
	return nu, nil
}

// EditUser changes a user's role or disables or enables them. Setting a role
// removes any custom one, which works without a license. Disabling ends their
// sessions. The last enabled admin can't be demoted or disabled.
func (s *Service) EditUser(ctx context.Context, by audit.Actor, id uuid.UUID, e UserEdit) (User, error) {
	if e.Role != nil {
		if err := validRole(*e.Role); err != nil {
			return User{}, err
		}
	}
	change := userChange{Role: e.Role, NoCustomRole: e.Role != nil}
	if e.Disabled != nil {
		active := !*e.Disabled
		change.Active = &active
	}
	var u User
	err := s.changeUsers(ctx, func(tx pgx.Tx) error {
		var err error
		u, err = s.editUser(ctx, tx, by, id, change)
		return err
	})
	if err != nil {
		return User{}, apperr.Wrap("editing user", err)
	}
	return u, nil
}

// SetCustomRole makes a user a member limited to a custom role.
func (s *Service) SetCustomRole(ctx context.Context, by audit.Actor, id, roleID uuid.UUID) (User, error) {
	var u User
	err := s.changeUsers(ctx, func(tx pgx.Tx) error {
		var role access.Role
		err := tx.QueryRow(ctx, `SELECT id, name, grants FROM custom_roles WHERE tenant_id = $1 AND id = $2 FOR SHARE`,
			s.tenant.ID, roleID).Scan(&role.ID, &role.Name, &role.Grants)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("role")
		}
		if err != nil {
			return err
		}
		member := RoleMember
		u, err = s.editUser(ctx, tx, by, id, userChange{Role: &member, CustomRole: &role})
		return err
	})
	return u, apperr.Wrap("setting a user's role", err)
}

// defaultRole is the custom role for users nobody added by hand, who come
// through single sign-on or provisioning; nil for none. Like every limit, it
// holds whatever the license.
func (s *Service) defaultRole(ctx context.Context, tx pgx.Tx) (*access.Role, error) {
	var role access.Role
	err := tx.QueryRow(ctx, `SELECT id, name, grants FROM custom_roles WHERE tenant_id = $1 AND is_default FOR SHARE`,
		s.tenant.ID).Scan(&role.ID, &role.Name, &role.Grants)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &role, nil
}

// createdAs is user.created's record of a member with role, if any.
func createdAs(email string, role *access.Role) map[string]any {
	after := map[string]any{"email": email, "role": RoleMember}
	if role != nil {
		after["custom_role"] = role.Name
	}
	return after
}

// changeUsers runs f in a transaction that takes turns with every other
// change to users.
func (s *Service) changeUsers(ctx context.Context, f func(pgx.Tx) error) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", userEditLockKey); err != nil {
			return err
		}
		return f(tx)
	})
	if pgerr.IsUniqueViolation(err) {
		// An admin created the same user meanwhile, or the email belongs to
		// one the provider had deleted.
		return ErrProvisionedExists
	}
	return err
}

// userChange is what editUser changes; nil leaves a field as it is.
type userChange struct {
	Email        *string
	Role         *string
	Active       *bool
	CustomRole   *access.Role
	NoCustomRole bool // removes it
}

// editUser changes a user. Disabling ends their sessions. The last enabled
// admin can't be demoted or disabled. Callers hold userEditLockKey, so two
// admins demoting each other at once can't both pass that check, nor
// deadlock locking each other's rows.
func (s *Service) editUser(ctx context.Context, tx pgx.Tx, by audit.Actor, id uuid.UUID, e userChange) (User, error) {
	before, err := s.lockUser(ctx, tx, id)
	if err != nil {
		return User{}, err
	}
	u := before
	if e.Email != nil {
		u.Email = *e.Email
	}
	if e.Role != nil {
		u.Role = *e.Role
	}
	if e.CustomRole != nil {
		u.CustomRole = e.CustomRole
	}
	if e.NoCustomRole || u.Role == RoleAdmin {
		u.CustomRole = nil
	}
	if e.Active != nil && *e.Active == before.disabled() {
		u.DisabledAt = nil
		if !*e.Active {
			now := time.Now().UTC().Truncate(time.Microsecond)
			u.DisabledAt = &now
		}
	}
	if u.Email == before.Email && u.Role == before.Role && sameRole(u.CustomRole, before.CustomRole) && u.disabled() == before.disabled() {
		return u, nil
	}
	if before.isActiveAdmin() && !u.isActiveAdmin() {
		if err := s.ensureAnotherActiveAdmin(ctx, tx, id); err != nil {
			return User{}, err
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE users SET email = $2, role = $3, disabled_at = $4, custom_role_id = $5 WHERE id = $1`,
		u.ID, u.Email, u.Role, u.DisabledAt, roleID(u.CustomRole)); err != nil {
		return User{}, err
	}
	if u.disabled() {
		// Sessions and any password link end for good: enabling the user
		// again doesn't bring them back.
		if err := endSessions(ctx, tx, u.ID); err != nil {
			return User{}, err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM password_links WHERE user_id = $1`, u.ID); err != nil {
			return User{}, err
		}
	}
	ev := audit.Event{
		Action: "user.updated", TargetType: "user", TargetID: u.ID,
	}
	was := map[string]any{"role": before.Role, "disabled": before.disabled()}
	is := map[string]any{"role": u.Role, "disabled": u.disabled()}
	if u.Email != before.Email {
		was["email"], is["email"] = before.Email, u.Email
	}
	if !sameRole(u.CustomRole, before.CustomRole) {
		was["custom_role"], is["custom_role"] = roleName(before.CustomRole), roleName(u.CustomRole)
	}
	ev.Before, ev.After = was, is
	return u, audit.Record(ctx, tx, s.tenant.ID, by, ev)
}

// ResetPassword removes a user's password, ends their sessions and returns
// a new link to set one. Any earlier link stops working. It also unlinks
// their accounts at identity providers: a way back in for a user whose
// account there was replaced, who is then linked by email again.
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
		if _, err := tx.Exec(ctx, `DELETE FROM user_identities WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		if err := endSessions(ctx, tx, u.ID); err != nil {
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
		return PasswordLink{}, apperr.Wrap("resetting password", err)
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
		// Locking the user waits for a disable or reset in progress, which
		// then has removed the link.
		var u User
		err := tx.QueryRow(ctx,
			`SELECT u.id, u.email FROM password_links l JOIN users u ON u.id = l.user_id
			  WHERE l.token_hash = $1 AND u.tenant_id = $2
			    AND l.expires_at > now() AND u.disabled_at IS NULL
			    FOR UPDATE OF u`,
			tokenHash(token), s.tenant.ID).Scan(&u.ID, &u.Email)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBadLink
		}
		if err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `DELETE FROM password_links WHERE user_id = $1`, u.ID); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE users SET password_hash = $2 WHERE id = $1`, u.ID, hash); err != nil {
			return err
		}
		if err := endSessions(ctx, tx, u.ID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, audit.Actor{
			Type: audit.ActorUser, ID: u.ID, UserID: u.ID, Display: u.Email,
		}, audit.Event{Action: "user.password_set", TargetType: "user", TargetID: u.ID})
	})
	return apperr.Wrap("setting password", err)
}

// ChangePassword replaces a user's own password, given the current one. All
// their sessions end, and the one it returns replaces the caller's: someone
// else may hold a copy of that token. There is no password link to remove: a
// user has one only while they have no password.
func (s *Service) ChangePassword(ctx context.Context, by audit.Actor, current, password string) (Session, error) {
	if err := validatePassword(password); err != nil {
		return Session{}, err
	}
	var old *string
	if err := s.pool.QueryRow(ctx, `SELECT password_hash FROM users WHERE tenant_id = $1 AND id = $2`,
		s.tenant.ID, by.UserID).Scan(&old); err != nil {
		return Session{}, apperr.Wrap("reading password", err)
	}
	if old == nil {
		return Session{}, apperr.Conflict("you have no password yet; ask an admin for a link to set one")
	}
	ok, err := checkPassword(ctx, *old, current)
	if err != nil {
		return Session{}, apperr.Wrap("checking password", err)
	}
	if !ok {
		return Session{}, apperr.Invalid("current password", "is wrong")
	}
	if password == current {
		return Session{}, apperr.Invalid("new password", "must differ from the current one")
	}
	hash, err := hashPassword(ctx, password)
	if err != nil {
		return Session{}, err
	}
	var sess Session
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The hashing took a while: a reset or change made meanwhile wins.
		tag, err := tx.Exec(ctx,
			`UPDATE users SET password_hash = $2 WHERE id = $1 AND password_hash = $3 AND disabled_at IS NULL`,
			by.UserID, hash, *old)
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			return apperr.Conflict("your password was changed or reset at the same time; log in again")
		}
		if err := endSessions(ctx, tx, by.UserID); err != nil {
			return err
		}
		if sess, err = s.startSession(ctx, tx, by.UserID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "user.password_changed", TargetType: "user", TargetID: by.UserID,
		})
	})
	if err != nil {
		return Session{}, apperr.Wrap("changing password", err)
	}
	return sess, nil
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
		`SELECT `+userColumns("users")+` FROM users WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, s.tenant.ID, id)
	if err != nil {
		return User{}, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, s.scanUser)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, apperr.NotFound("user")
	}
	return u, err
}

// ensureAnotherActiveAdmin refuses a change that would leave no enabled
// admin besides the user being changed. Callers hold userEditLockKey.
func (s *Service) ensureAnotherActiveAdmin(ctx context.Context, tx pgx.Tx, changing uuid.UUID) error {
	rows, err := tx.Query(ctx,
		`SELECT id FROM users WHERE tenant_id = $1 AND role = $2 AND disabled_at IS NULL`,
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

func roleID(r *access.Role) *uuid.UUID {
	if r == nil {
		return nil
	}
	return &r.ID
}

func roleName(r *access.Role) *string {
	if r == nil {
		return nil
	}
	return &r.Name
}

func sameRole(a, b *access.Role) bool {
	return a == b || a != nil && b != nil && a.ID == b.ID
}

func (u User) disabled() bool      { return u.DisabledAt != nil }
func (u User) isActiveAdmin() bool { return u.Role == RoleAdmin && !u.disabled() }

// endSessions signs a user out everywhere.
func endSessions(ctx context.Context, tx pgx.Tx, userID uuid.UUID) error {
	_, err := tx.Exec(ctx, `DELETE FROM sessions WHERE user_id = $1`, userID)
	return err
}

func validRole(role string) error {
	if role != RoleAdmin && role != RoleMember {
		return apperr.Invalid("role", fmt.Sprintf("must be %q or %q", RoleAdmin, RoleMember))
	}
	return nil
}
