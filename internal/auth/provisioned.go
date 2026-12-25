package auth

import (
	"context"
	"errors"
	"strings"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ProvisionedUser is a user as an identity provider's user provisioning
// sees them (SCIM, ADR-0017). It sees every user, so it can match those who
// were here first, except those it has deleted.
type ProvisionedUser struct {
	User
	UserName   string // the email, unless the provider says otherwise
	ExternalID string // the provider's own ID, "" for none
}

// Provisioning is what a provider can set about a user: never the role.
type Provisioning struct {
	UserName   string
	ExternalID string
	Email      string
	Active     bool
}

// ProvisionedField is what FindProvisioned can search by.
type ProvisionedField string

// The fields to search by.
const (
	ByUserName   ProvisionedField = "lower(coalesce(p.user_name, u.email)) = lower($2)"
	ByEmail      ProvisionedField = "u.email = lower($2)"
	ByExternalID ProvisionedField = "p.external_id = $2 AND $2 <> ''"
	ByAnything   ProvisionedField = "$2 = ''" // every user, given ""
)

// ErrProvisionedExists means another user has the user name or email.
var ErrProvisionedExists = apperr.Conflict("a user with this userName or email already exists")

var provisionedColumns = userColumns("u") + `, coalesce(p.user_name, u.email), coalesce(p.external_id, '')`

const provisionedFrom = ` FROM users u LEFT JOIN provisioned_users p ON p.user_id = u.id WHERE u.tenant_id = $1 AND p.deleted_at IS NULL AND `

func (s *Service) scanProvisioned(row pgx.CollectableRow) (ProvisionedUser, error) {
	u := ProvisionedUser{User: User{Tenant: s.tenant}}
	err := row.Scan(append(userFields(&u.User), &u.UserName, &u.ExternalID)...)
	return u, err
}

// FindProvisioned returns the users whose field is value, oldest first,
// skipping offset and returning at most limit, and how many there are.
func (s *Service) FindProvisioned(ctx context.Context, field ProvisionedField, value string, offset, limit int) ([]ProvisionedUser, int, error) {
	var total int
	if err := s.pool.QueryRow(ctx, `SELECT count(*)`+provisionedFrom+string(field), s.tenant.ID, value).Scan(&total); err != nil {
		return nil, 0, apperr.Wrap("counting provisioned users", err)
	}
	rows, err := s.pool.Query(ctx, `SELECT `+provisionedColumns+provisionedFrom+string(field)+` ORDER BY u.id OFFSET $3 LIMIT $4`,
		s.tenant.ID, value, offset, limit)
	if err != nil {
		return nil, 0, apperr.Wrap("listing provisioned users", err)
	}
	users, err := pgx.CollectRows(rows, s.scanProvisioned)
	return users, total, apperr.Wrap("listing provisioned users", err)
}

// GetProvisioned returns one user.
func (s *Service) GetProvisioned(ctx context.Context, id uuid.UUID) (ProvisionedUser, error) {
	rows, err := s.pool.Query(ctx, `SELECT `+provisionedColumns+provisionedFrom+`u.id = $2`, s.tenant.ID, id)
	if err != nil {
		return ProvisionedUser{}, apperr.Wrap("reading a provisioned user", err)
	}
	u, err := pgx.CollectExactlyOneRow(rows, s.scanProvisioned)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProvisionedUser{}, apperr.NotFound("user")
	}
	return u, apperr.Wrap("reading a provisioned user", err)
}

// Provision creates a user, always as a member with the default role, and no password: they log
// in through single sign-on, or an admin gives them a password link. One
// the provider had deleted comes back, as bare as a new user.
func (s *Service) Provision(ctx context.Context, by audit.Actor, p Provisioning) (ProvisionedUser, error) {
	p, err := p.valid()
	if err != nil {
		return ProvisionedUser{}, err
	}
	var id uuid.UUID
	err = s.changeUsers(ctx, func(tx pgx.Tx) error {
		if err := s.ensureProvisionedFree(ctx, tx, uuid.Nil, p); err != nil {
			return err
		}
		role, err := s.defaultRole(ctx, tx)
		if err != nil {
			return err
		}
		var limited bool
		err = tx.QueryRow(ctx,
			`SELECT u.id, u.custom_role_id IS NOT NULL FROM users u JOIN provisioned_users p ON p.user_id = u.id
			  WHERE u.tenant_id = $1 AND u.email = $2 AND p.deleted_at IS NOT NULL`, s.tenant.ID, p.Email).Scan(&id, &limited)
		if err == nil {
			if err := saveProvisioned(ctx, tx, s.tenant.ID, id, p); err != nil {
				return err
			}
			if limited {
				role = nil // they keep the one they had
			}
			_, err := s.editUser(ctx, tx, by, id, userChange{Active: &p.Active, CustomRole: role})
			return err
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		id = uuid.Must(uuid.NewV7())
		if _, err := tx.Exec(ctx,
			`INSERT INTO users (id, tenant_id, email, role, disabled_at, custom_role_id) VALUES ($1, $2, $3, $4, CASE WHEN $5 THEN NULL ELSE now() END, $6)`,
			id, s.tenant.ID, p.Email, RoleMember, p.Active, roleID(role)); err != nil {
			return err
		}
		if err := saveProvisioned(ctx, tx, s.tenant.ID, id, p); err != nil {
			return err
		}
		after := createdAs(p.Email, role)
		after["disabled"] = !p.Active
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "user.created", TargetType: "user", TargetID: id, After: after,
		})
	})
	if err != nil {
		return ProvisionedUser{}, apperr.Wrap("provisioning a user", err)
	}
	return s.GetProvisioned(ctx, id)
}

// EditProvisioned changes a user: change gets what is set now, to modify.
// Making them inactive disables them and ends their sessions.
func (s *Service) EditProvisioned(ctx context.Context, by audit.Actor, id uuid.UUID, change func(*Provisioning) error) (ProvisionedUser, error) {
	err := s.changeUsers(ctx, func(tx pgx.Tx) error {
		u, err := s.lockProvisioned(ctx, tx, id)
		if err != nil {
			return err
		}
		p := Provisioning{UserName: u.UserName, ExternalID: u.ExternalID, Email: u.Email, Active: !u.disabled()}
		if err := change(&p); err != nil {
			return err
		}
		if p, err = p.valid(); err != nil {
			return err
		}
		if err := s.ensureProvisionedFree(ctx, tx, id, p); err != nil {
			return err
		}
		if err := saveProvisioned(ctx, tx, s.tenant.ID, id, p); err != nil {
			return err
		}
		_, err = s.editUser(ctx, tx, by, id, userChange{Email: &p.Email, Active: &p.Active})
		return err
	})
	if err != nil {
		return ProvisionedUser{}, apperr.Wrap("editing a provisioned user", err)
	}
	return s.GetProvisioned(ctx, id)
}

// Deprovision is the provider deleting a user. They stay, disabled, for the
// audit log and the changes they made, but lose every way in and any admin
// role: their email may come back as somebody else's.
// A custom role stays: it only limits them, and removing and adding someone
// at the provider must not lift that.
func (s *Service) Deprovision(ctx context.Context, by audit.Actor, id uuid.UUID) error {
	err := s.changeUsers(ctx, func(tx pgx.Tx) error {
		u, err := s.lockProvisioned(ctx, tx, id)
		if err != nil {
			return err
		}
		member, inactive := RoleMember, false
		if _, err := s.editUser(ctx, tx, by, id, userChange{Role: &member, Active: &inactive}); err != nil {
			return err
		}
		for _, sql := range []string{
			`UPDATE users SET password_hash = NULL WHERE id = $1`,
			`DELETE FROM user_identities WHERE user_id = $1`,
			`UPDATE api_tokens SET revoked_at = coalesce(revoked_at, now()) WHERE user_id = $1`,
		} {
			if _, err := tx.Exec(ctx, sql, id); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO provisioned_users (user_id, tenant_id, user_name, external_id, deleted_at) VALUES ($1, $2, $3, $4, now())
			 ON CONFLICT (user_id) DO UPDATE SET deleted_at = now()`, id, s.tenant.ID, u.UserName, u.ExternalID); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "user.deprovisioned", TargetType: "user", TargetID: id, Before: map[string]any{"email": u.Email},
		})
	})
	return apperr.Wrap("deprovisioning a user", err)
}

func (p Provisioning) valid() (Provisioning, error) {
	p.UserName = strings.TrimSpace(p.UserName)
	if p.UserName == "" {
		return p, apperr.Invalid("userName", "is required")
	}
	var err error
	p.Email, err = validEmail(p.Email)
	return p, err
}

func (s *Service) lockProvisioned(ctx context.Context, tx pgx.Tx, id uuid.UUID) (ProvisionedUser, error) {
	rows, err := tx.Query(ctx, `SELECT `+provisionedColumns+provisionedFrom+`u.id = $2 FOR UPDATE OF u`, s.tenant.ID, id)
	if err != nil {
		return ProvisionedUser{}, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, s.scanProvisioned)
	if errors.Is(err, pgx.ErrNoRows) {
		return ProvisionedUser{}, apperr.NotFound("user")
	}
	return u, err
}

// ensureProvisionedFree refuses a user name or email that a user besides
// except already has.
func (s *Service) ensureProvisionedFree(ctx context.Context, tx pgx.Tx, except uuid.UUID, p Provisioning) error {
	var taken bool
	err := tx.QueryRow(ctx,
		`SELECT EXISTS (SELECT 1`+provisionedFrom+`u.id <> $2 AND (u.email = $3 OR lower(coalesce(p.user_name, u.email)) = lower($4)))`,
		s.tenant.ID, except, p.Email, p.UserName).Scan(&taken)
	if err == nil && taken {
		return ErrProvisionedExists
	}
	return err
}

func saveProvisioned(ctx context.Context, tx pgx.Tx, tenantID, userID uuid.UUID, p Provisioning) error {
	_, err := tx.Exec(ctx,
		`INSERT INTO provisioned_users (user_id, tenant_id, user_name, external_id) VALUES ($1, $2, $3, $4)
		 ON CONFLICT (user_id) DO UPDATE SET user_name = EXCLUDED.user_name, external_id = EXCLUDED.external_id, deleted_at = NULL`,
		userID, tenantID, p.UserName, p.ExternalID)
	return err
}
