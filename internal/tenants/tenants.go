// Package tenants owns the tenant records. Version one runs a single default
// tenant (PLAN P4); every top-level table already carries a tenant_id.
package tenants

import (
	"context"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
)

// DefaultName is the name of the tenant created on first boot. A unique index
// allows only one tenant with this name.
const DefaultName = "default"

// Tenant is an organization using the service.
type Tenant struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// EnsureDefault creates the default tenant unless it exists, and returns it.
// It is safe to call from several server copies at once.
func EnsureDefault(ctx context.Context, pool *pgxpool.Pool) (Tenant, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return Tenant{}, err
	}
	if _, err := pool.Exec(ctx,
		`INSERT INTO tenants (id, name) VALUES ($1, $2)
		 ON CONFLICT (name) WHERE name = 'default' DO NOTHING`, id, DefaultName); err != nil {
		return Tenant{}, fmt.Errorf("creating the default tenant: %w", err)
	}
	t := Tenant{Name: DefaultName}
	if err := pool.QueryRow(ctx, "SELECT id FROM tenants WHERE name = $1", DefaultName).Scan(&t.ID); err != nil {
		return Tenant{}, fmt.Errorf("reading the default tenant: %w", err)
	}
	return t, nil
}
