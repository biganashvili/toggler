// Package notify names the Postgres channels that tell every server copy
// about changes, and the payloads they carry (ADR-0006). Senders notify in
// the same transaction as the change.
package notify

import (
	"context"
	"errors"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Channels.
const (
	// EnvChanged carries "<env_id>:<version>" for every change to what an
	// environment serves.
	EnvChanged = "env_changed"
	// KeysChanged is sent, with no payload, whenever the set of valid SDK
	// keys changes. Keys carry no version, so listeners reread them all.
	KeysChanged = "sdk_keys_changed"
)

// EnvironmentsChanged notifies EnvChanged for each environment at its
// current version.
func EnvironmentsChanged(ctx context.Context, tx pgx.Tx, envIDs []uuid.UUID) error {
	_, err := tx.Exec(ctx,
		`SELECT pg_notify($1, id::text || ':' || version) FROM environments WHERE id = ANY($2)`, EnvChanged, envIDs)
	return err
}

// KeysChangedNow notifies KeysChanged.
func KeysChangedNow(ctx context.Context, tx pgx.Tx) error {
	_, err := tx.Exec(ctx, `SELECT pg_notify($1, '')`, KeysChanged)
	return err
}

// ParseEnvChanged reads an EnvChanged payload.
func ParseEnvChanged(payload string) (uuid.UUID, int64, error) {
	idText, versionText, ok := strings.Cut(payload, ":")
	if !ok {
		return uuid.Nil, 0, errors.New(`want "<env_id>:<version>"`)
	}
	id, err := uuid.Parse(idText)
	if err != nil {
		return uuid.Nil, 0, err
	}
	version, err := strconv.ParseInt(versionText, 10, 64)
	return id, version, err
}
