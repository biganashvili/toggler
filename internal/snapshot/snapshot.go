// Package snapshot keeps every environment's served flags in memory, so SDK
// requests never touch Postgres (PLAN T4; SPEC §3).
//
// The whole state sits behind one atomic pointer. Readers load it without
// locking; writers build a new state and swap it in.
package snapshot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Flag is one served flag.
type Flag struct {
	Type  string          `json:"type"`
	Value json.RawMessage `json:"value"`
}

// Snapshot is what one environment serves at one version.
type Snapshot struct {
	EnvironmentID uuid.UUID
	Version       int64
	ETag          string          // `"<env_id>-<version>"`
	Body          []byte          // pre-serialized GET /sdk/v1/flags body (SPEC §4.1)
	Flags         map[string]Flag // by flag key
}

type key struct {
	environmentID uuid.UUID
	expiresAt     *time.Time
}

type state struct {
	snapshots map[uuid.UUID]*Snapshot
	keys      map[[32]byte]key // by SHA-256 of the SDK key
}

// Store holds the snapshots and the SDK key map.
type Store struct {
	pool    *pgxpool.Pool
	current atomic.Pointer[state]
	write   sync.Mutex // serializes writers; readers never lock
}

// NewStore returns an empty Store; call Load before serving.
func NewStore(pool *pgxpool.Pool) *Store {
	s := &Store{pool: pool}
	s.current.Store(&state{snapshots: map[uuid.UUID]*Snapshot{}, keys: map[[32]byte]key{}})
	return s
}

// Lookup returns the snapshot for the environment an SDK key belongs to. It
// reports false for unknown, revoked or expired keys.
func (s *Store) Lookup(keyHash [32]byte, now time.Time) (*Snapshot, bool) {
	st := s.current.Load()
	k, ok := st.keys[keyHash]
	if !ok || (k.expiresAt != nil && !now.Before(*k.expiresAt)) {
		return nil, false
	}
	snap, ok := st.snapshots[k.environmentID]
	return snap, ok
}

// Load reads every environment's snapshot and every valid key.
func (s *Store) Load(ctx context.Context) error {
	rows, err := s.pool.Query(ctx,
		`SELECT e.id FROM environments e JOIN projects p ON p.id = e.project_id WHERE p.archived_at IS NULL`)
	if err != nil {
		return fmt.Errorf("listing environments: %w", err)
	}
	ids, err := pgx.CollectRows(rows, pgx.RowTo[uuid.UUID])
	if err != nil {
		return fmt.Errorf("listing environments: %w", err)
	}
	if err := s.ReloadEnvironments(ctx, ids); err != nil {
		return err
	}
	return s.ReloadKeys(ctx)
}

// ReloadEnvironments rebuilds the given environments' snapshots. A snapshot
// is never replaced by an older version.
func (s *Store) ReloadEnvironments(ctx context.Context, ids []uuid.UUID) error {
	built := make([]*Snapshot, 0, len(ids))
	for _, id := range ids {
		snap, err := s.build(ctx, id)
		if err != nil {
			return err
		}
		built = append(built, snap)
	}
	s.write.Lock()
	defer s.write.Unlock()
	old := s.current.Load()
	next := &state{snapshots: make(map[uuid.UUID]*Snapshot, len(old.snapshots)+len(built)), keys: old.keys}
	for id, snap := range old.snapshots {
		next.snapshots[id] = snap
	}
	for i, snap := range built {
		if snap == nil { // gone, e.g. its project was archived
			delete(next.snapshots, ids[i])
			continue
		}
		if cur, ok := next.snapshots[snap.EnvironmentID]; ok && cur.Version > snap.Version {
			continue
		}
		next.snapshots[snap.EnvironmentID] = snap
	}
	s.current.Store(next)
	return nil
}

// ReloadKeys rereads the valid SDK keys.
func (s *Store) ReloadKeys(ctx context.Context) error {
	rows, err := s.pool.Query(ctx,
		`SELECT key_hash, environment_id, expires_at FROM sdk_keys
		  WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`)
	if err != nil {
		return fmt.Errorf("loading SDK keys: %w", err)
	}
	keys := map[[32]byte]key{}
	for rows.Next() {
		var hash []byte
		var k key
		if err := rows.Scan(&hash, &k.environmentID, &k.expiresAt); err != nil {
			return fmt.Errorf("loading SDK keys: %w", err)
		}
		keys[[32]byte(hash)] = k
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("loading SDK keys: %w", err)
	}
	s.write.Lock()
	defer s.write.Unlock()
	old := s.current.Load()
	s.current.Store(&state{snapshots: old.snapshots, keys: keys})
	return nil
}

// build reads one environment's snapshot, or nil if it no longer serves.
func (s *Store) build(ctx context.Context, id uuid.UUID) (*Snapshot, error) {
	var envKey string
	snap := &Snapshot{EnvironmentID: id, Flags: map[string]Flag{}}
	err := s.pool.QueryRow(ctx,
		`SELECT e.key, e.version FROM environments e JOIN projects p ON p.id = e.project_id
		  WHERE e.id = $1 AND p.archived_at IS NULL`, id).Scan(&envKey, &snap.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, fmt.Errorf("loading environment %s: %w", id, err)
	}
	rows, err := s.pool.Query(ctx,
		`SELECT f.key, f.type, v.value FROM flags f JOIN flag_values v ON v.flag_id = f.id
		  WHERE v.environment_id = $1 AND f.archived_at IS NULL`, id)
	if err != nil {
		return nil, fmt.Errorf("loading flags of environment %s: %w", id, err)
	}
	for rows.Next() {
		var k string
		var f Flag
		if err := rows.Scan(&k, &f.Type, &f.Value); err != nil {
			return nil, err
		}
		snap.Flags[k] = f
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("loading flags of environment %s: %w", id, err)
	}
	snap.ETag = strconv.Quote(fmt.Sprintf("%s-%d", id, snap.Version))
	snap.Body, err = json.Marshal(struct {
		Environment string          `json:"environment"`
		Version     int64           `json:"version"`
		Flags       map[string]Flag `json:"flags"`
	}{envKey, snap.Version, snap.Flags})
	if err != nil {
		return nil, err
	}
	return snap, nil
}
