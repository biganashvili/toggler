package auth

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// ErrBadCredentials means the email or password is wrong, or the account is
// disabled. Callers must not reveal which.
var ErrBadCredentials = errors.New("wrong email or password")

// ErrNoSession means the session token is missing, unknown or expired.
var ErrNoSession = errors.New("not logged in")

// dummyHash is checked against when the email is unknown, so a login for an
// unknown email takes as long as one with a wrong password.
var dummyHash = func() string {
	h, err := hashPassword(context.Background(), "dummy password for timing")
	if err != nil {
		panic(err)
	}
	return h
}()

// Session is a signed-in browser session.
type Session struct {
	Token     string // the cookie value; only its hash is stored
	ExpiresAt time.Time
}

// Login checks the credentials and starts a session.
func (s *Service) Login(ctx context.Context, email, password string) (User, Session, error) {
	email = CanonicalEmail(email)
	var (
		u    = User{Tenant: s.tenant}
		hash *string // nil until the user sets a password
	)
	err := s.pool.QueryRow(ctx,
		`SELECT `+userColumns("users")+`, password_hash
		   FROM users WHERE tenant_id = $1 AND email = $2`, s.tenant.ID, email).
		Scan(append(userFields(&u), &hash)...)
	if errors.Is(err, pgx.ErrNoRows) {
		_, _ = checkPassword(ctx, dummyHash, password)
		return User{}, Session{}, ErrBadCredentials
	}
	if err != nil {
		return User{}, Session{}, fmt.Errorf("looking up user: %w", err)
	}
	if hash == nil {
		_, _ = checkPassword(ctx, dummyHash, password)
		return User{}, Session{}, ErrBadCredentials
	}
	ok, err := checkPassword(ctx, *hash, password)
	if err != nil {
		return User{}, Session{}, fmt.Errorf("checking password: %w", err)
	}
	if !ok || u.disabled() {
		return User{}, Session{}, ErrBadCredentials
	}

	var sess Session
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// The check took a while: a password change, reset or disable made
		// meanwhile wins. Locking the user waits for one in progress, and one
		// that comes later finds this session and ends it.
		var id uuid.UUID
		err := tx.QueryRow(ctx,
			`SELECT id FROM users WHERE id = $1 AND password_hash = $2 AND disabled_at IS NULL FOR UPDATE`,
			u.ID, *hash).Scan(&id)
		if errors.Is(err, pgx.ErrNoRows) {
			return ErrBadCredentials
		}
		if err != nil {
			return err
		}
		sess, err = s.startSession(ctx, tx, u.ID)
		return err
	})
	if errors.Is(err, ErrBadCredentials) {
		return User{}, Session{}, ErrBadCredentials
	}
	if err != nil {
		return User{}, Session{}, fmt.Errorf("creating session: %w", err)
	}
	return u, sess, nil
}

// startSession starts a session for a user the caller has authenticated,
// and clears their expired ones.
func (s *Service) startSession(ctx context.Context, tx pgx.Tx, userID uuid.UUID) (Session, error) {
	raw := make([]byte, 32)
	if _, err := rand.Read(raw); err != nil {
		return Session{}, err
	}
	sess := Session{
		Token:     base64.RawURLEncoding.EncodeToString(raw),
		ExpiresAt: time.Now().Add(s.sessionTTL).UTC().Truncate(time.Microsecond),
	}
	if _, err := tx.Exec(ctx, "DELETE FROM sessions WHERE user_id = $1 AND expires_at <= now()", userID); err != nil {
		return Session{}, err
	}
	_, err := tx.Exec(ctx, "INSERT INTO sessions (id_hash, user_id, expires_at) VALUES ($1, $2, $3)",
		tokenHash(sess.Token), userID, sess.ExpiresAt)
	return sess, err
}

// Authenticate returns the user a session token belongs to.
func (s *Service) Authenticate(ctx context.Context, token string) (User, error) {
	if token == "" {
		return User{}, ErrNoSession
	}
	u := User{Tenant: s.tenant}
	err := s.pool.QueryRow(ctx,
		`UPDATE sessions SET last_seen_at = now()
		   FROM users
		  WHERE sessions.id_hash = $1 AND sessions.expires_at > now()
		    AND users.id = sessions.user_id AND users.disabled_at IS NULL AND users.tenant_id = $2
		 RETURNING `+userColumns("users"),
		tokenHash(token), s.tenant.ID).Scan(userFields(&u)...)
	if errors.Is(err, pgx.ErrNoRows) {
		return User{}, ErrNoSession
	}
	if err != nil {
		return User{}, fmt.Errorf("looking up session: %w", err)
	}
	return u, nil
}

func tokenHash(token string) []byte {
	h := sha256.Sum256([]byte(token))
	return h[:]
}

// Logout ends the session with this token, if there is one.
func (s *Service) Logout(ctx context.Context, token string) error {
	if token == "" {
		return nil
	}
	if _, err := s.pool.Exec(ctx, "DELETE FROM sessions WHERE id_hash = $1", tokenHash(token)); err != nil {
		return fmt.Errorf("ending session: %w", err)
	}
	return nil
}
