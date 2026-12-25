package auth

import (
	"context"
	"errors"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ExternalIdentity is who an identity provider says is signing in. The
// caller has checked that the provider really said so.
type ExternalIdentity struct {
	Issuer        string // names the provider
	Subject       string // the account there; never reused, unlike an email
	Email         string
	EmailVerified bool
}

// Why ExternalLogin refuses a sign-in.
var (
	ErrEmailNotVerified = errors.New("the identity provider did not confirm the email address")
	ErrDisabled         = errors.New("the user is disabled")
	ErrOtherIdentity    = errors.New("the user is linked to another account at this identity provider")
	ErrLinkingOff       = errors.New("new sign-ins can't be linked")
)

// ExternalLogin starts a session for the user id belongs to.
//
// An identity seen before signs in as the user it is linked to. A new one is
// linked by email, and only if the provider verified it: otherwise anyone
// able to type an address in there could take over its user here. With no
// such user, one is created, always as a member with the default role. mayLink false refuses new
// identities.
func (s *Service) ExternalLogin(ctx context.Context, id ExternalIdentity, mayLink bool) (User, Session, error) {
	var (
		u    User
		sess Session
	)
	if id.Issuer == "" || id.Subject == "" {
		return User{}, Session{}, errors.New("external login: no issuer or subject")
	}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		u, err = s.linkedUser(ctx, tx, id)
		if errors.Is(err, pgx.ErrNoRows) {
			u, err = s.link(ctx, tx, id, mayLink)
		}
		if err != nil {
			return err
		}
		if u.disabled() {
			return ErrDisabled
		}
		sess, err = s.startSession(ctx, tx, u.ID)
		return err
	})
	if err != nil {
		return User{}, Session{}, apperr.Wrap("signing in through an identity provider", err)
	}
	return u, sess, nil
}

// linkedUser reads and locks the user id is linked to, or returns
// pgx.ErrNoRows. The lock waits for a disable in progress.
func (s *Service) linkedUser(ctx context.Context, tx pgx.Tx, id ExternalIdentity) (User, error) {
	rows, err := tx.Query(ctx,
		`SELECT `+userColumns("u")+`
		   FROM user_identities i JOIN users u ON u.id = i.user_id
		  WHERE i.tenant_id = $1 AND i.issuer = $2 AND i.subject = $3
		    FOR UPDATE OF u`, s.tenant.ID, id.Issuer, id.Subject)
	if err != nil {
		return User{}, err
	}
	return pgx.CollectExactlyOneRow(rows, s.scanUser)
}

// link links a new identity to the user with its email, creating the user
// if there is none.
func (s *Service) link(ctx context.Context, tx pgx.Tx, id ExternalIdentity, mayLink bool) (User, error) {
	if !mayLink {
		return User{}, ErrLinkingOff
	}
	email, err := validEmail(id.Email)
	if err != nil || !id.EmailVerified {
		return User{}, ErrEmailNotVerified
	}
	// Taking turns, two first sign-ins at once link and create only once.
	if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock($1)", userEditLockKey); err != nil {
		return User{}, err
	}
	if u, err := s.linkedUser(ctx, tx, id); !errors.Is(err, pgx.ErrNoRows) {
		return u, err
	}

	role, err := s.defaultRole(ctx, tx)
	if err != nil {
		return User{}, err
	}
	newID := uuid.Must(uuid.NewV7())
	created, err := tx.Exec(ctx,
		`INSERT INTO users (id, tenant_id, email, role, custom_role_id) VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (tenant_id, email) DO NOTHING`, newID, s.tenant.ID, email, RoleMember, roleID(role))
	if err != nil {
		return User{}, err
	}
	if created.RowsAffected() == 1 {
		if err := audit.Record(ctx, tx, s.tenant.ID, audit.Actor{Type: audit.ActorSystem, Display: "single sign-on"}, audit.Event{
			Action: "user.created", TargetType: "user", TargetID: newID,
			After: createdAs(email, role),
		}); err != nil {
			return User{}, err
		}
	}
	rows, err := tx.Query(ctx,
		`SELECT `+userColumns("users")+` FROM users WHERE tenant_id = $1 AND email = $2 FOR UPDATE`, s.tenant.ID, email)
	if err != nil {
		return User{}, err
	}
	u, err := pgx.CollectExactlyOneRow(rows, s.scanUser)
	if err != nil {
		return User{}, err
	}
	if u.disabled() {
		return User{}, ErrDisabled
	}
	// The user may be linked to another account at this provider: the email
	// has then passed to someone else there, who must not get this user.
	linked, err := tx.Exec(ctx,
		`INSERT INTO user_identities (id, tenant_id, user_id, issuer, subject) VALUES ($1, $2, $3, $4, $5)
		 ON CONFLICT (user_id, issuer) DO NOTHING`, uuid.Must(uuid.NewV7()), s.tenant.ID, u.ID, id.Issuer, id.Subject)
	if err != nil {
		return User{}, err
	}
	if linked.RowsAffected() == 0 {
		return User{}, ErrOtherIdentity
	}
	return u, audit.Record(ctx, tx, s.tenant.ID, audit.Actor{
		Type: audit.ActorUser, ID: u.ID, UserID: u.ID, Display: u.Email,
	}, audit.Event{
		Action: "user.identity_linked", TargetType: "user", TargetID: u.ID,
		After: map[string]any{"issuer": id.Issuer, "subject": id.Subject},
	})
}
