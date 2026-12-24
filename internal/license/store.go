package license

import (
	"context"
	"errors"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Installed is a license and when it was installed.
type Installed struct {
	License
	InstalledAt time.Time
}

// Store keeps one tenant's installed licenses. It reads them on every call,
// with no cache: paid routes are rare admin calls, and a license installed
// through one server copy then counts on every copy at once.
type Store struct {
	pool   *pgxpool.Pool
	tenant tenants.Tenant
}

// NewStore returns a Store.
func NewStore(pool *pgxpool.Pool, tenant tenants.Tenant) *Store {
	return &Store{pool: pool, tenant: tenant}
}

// Current is the most recently installed license whose signature checks
// out, or nil if there is none.
func (s *Store) Current(ctx context.Context) (*Installed, error) {
	rows, err := s.pool.Query(ctx,
		`SELECT raw, installed_at FROM licenses WHERE tenant_id = $1 ORDER BY installed_at DESC, id DESC`, s.tenant.ID)
	if err != nil {
		return nil, apperr.Wrap("reading licenses", err)
	}
	defer rows.Close()
	for rows.Next() {
		var raw string
		var at time.Time
		if err := rows.Scan(&raw, &at); err != nil {
			return nil, apperr.Wrap("reading licenses", err)
		}
		// A row that no longer checks out (corrupted, or signed for another
		// key) is passed over, never an error: an older good one still counts.
		if l, err := Parse(raw); err == nil {
			return &Installed{License: l, InstalledAt: at}, rows.Err()
		}
	}
	return nil, apperr.Wrap("reading licenses", rows.Err())
}

// Install checks raw and, if it is a valid license, makes it the current one.
// An expired license is accepted: it is still the customer's license, and
// its status says it has expired.
func (s *Store) Install(ctx context.Context, by audit.Actor, raw string) (Installed, error) {
	l, err := Parse(raw)
	if errors.Is(err, ErrInvalid) {
		return Installed{}, apperr.Invalid("license", "is not a valid Toggler license: check it was copied whole")
	}
	if err != nil {
		return Installed{}, err
	}
	id := uuid.Must(uuid.NewV7())
	var in Installed
	err = pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var at time.Time
		if err := tx.QueryRow(ctx,
			`INSERT INTO licenses (id, tenant_id, raw) VALUES ($1, $2, $3) RETURNING installed_at`,
			id, s.tenant.ID, raw).Scan(&at); err != nil {
			return err
		}
		in = Installed{License: l, InstalledAt: at}
		// The audit event keeps what the license grants, not the file.
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "license.installed", TargetType: "license", TargetID: id,
			After: map[string]any{
				"id": l.ID, "licensee": l.Licensee, "issued_at": l.IssuedAt,
				"expires_at": l.ExpiresAt, "features": l.Features,
			},
		})
	})
	return in, apperr.Wrap("installing the license", err)
}
