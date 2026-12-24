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

	"github.com/biganashvili/toggler/internal/metrics"
	"github.com/biganashvili/toggler/internal/sdkkeys"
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
	Environment   string // the environment's key
	Project       string // the project's key; empty in snapshots made with New
	Version       int64
	ETag          string          // `"<env_id>-<version>"`
	Body          []byte          // pre-serialized GET /sdk/v1/flags body (SPEC §4.1)
	Flags         map[string]Flag // by flag key
}

// keyEntry is what the store knows about one valid SDK key.
type keyEntry struct {
	environmentID uuid.UUID
	expiresAt     *time.Time
}

type state struct {
	snapshots map[uuid.UUID]*Snapshot
	keys      map[sdkkeys.KeyHash]keyEntry
}

// Store holds the snapshots and the SDK key map.
type Store struct {
	pool    *pgxpool.Pool
	current atomic.Pointer[state]
	write   sync.Mutex // serializes writers; readers never lock
	subs    subscribers
	expiry  *time.Timer // wakes streams when the next key expires; held with write
	metrics *metrics.Metrics
}

// NewStore returns an empty Store; call Load before serving. Reload times
// and versions go to m, which may be nil.
func NewStore(pool *pgxpool.Pool, m *metrics.Metrics) *Store {
	s := &Store{pool: pool, metrics: m}
	s.current.Store(&state{snapshots: map[uuid.UUID]*Snapshot{}, keys: map[sdkkeys.KeyHash]keyEntry{}})
	m.WatchSnapshotVersions(s.labelledVersions)
	return s
}

// labelledVersions returns the version of every environment in memory, by
// "<project>/<environment>": environment keys are only unique within a
// project.
func (s *Store) labelledVersions() map[string]int64 {
	st := s.current.Load()
	out := make(map[string]int64, len(st.snapshots))
	for _, snap := range st.snapshots {
		out[snap.Project+"/"+snap.Environment] = snap.Version
	}
	return out
}

// Lookup returns the snapshot for the environment an SDK key belongs to. It
// reports false for unknown, revoked or expired keys.
func (s *Store) Lookup(hash sdkkeys.KeyHash, now time.Time) (*Snapshot, bool) {
	st := s.current.Load()
	k, ok := st.keys[hash]
	if !ok || (k.expiresAt != nil && !now.Before(*k.expiresAt)) {
		return nil, false
	}
	snap, ok := st.snapshots[k.environmentID]
	return snap, ok
}

// Version returns the version of one environment in memory.
func (s *Store) Version(id uuid.UUID) (int64, bool) {
	snap, ok := s.current.Load().snapshots[id]
	if !ok {
		return 0, false
	}
	return snap.Version, true
}

// Versions returns the version of every environment in memory.
func (s *Store) Versions() map[uuid.UUID]int64 {
	st := s.current.Load()
	out := make(map[uuid.UUID]int64, len(st.snapshots))
	for id, snap := range st.snapshots {
		out[id] = snap.Version
	}
	return out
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
// is never replaced by an older version, so concurrent reloads are safe.
func (s *Store) ReloadEnvironments(ctx context.Context, ids []uuid.UUID) error {
	start := time.Now()
	built := make([]*Snapshot, 0, len(ids))
	for _, id := range ids {
		snap, err := s.build(ctx, id)
		if err != nil {
			return err
		}
		built = append(built, snap)
	}
	s.swap(func(old, next *state) {
		next.snapshots = make(map[uuid.UUID]*Snapshot, len(old.snapshots)+len(built))
		for id, snap := range old.snapshots {
			next.snapshots[id] = snap
		}
		for i, snap := range built {
			if snap == nil { // no longer served, e.g. its project was archived
				delete(next.snapshots, ids[i])
				continue
			}
			if cur, ok := next.snapshots[snap.EnvironmentID]; ok && cur.Version > snap.Version {
				continue
			}
			next.snapshots[snap.EnvironmentID] = snap
		}
	})
	s.metrics.SnapshotReloaded(time.Since(start))
	s.wake(ids) // after the swap, so woken streams see the new state
	return nil
}

// ReloadKeys rereads the valid SDK keys. The read and the swap happen under
// the writer lock: key changes carry no version, so a reload that read the
// table earlier must not land after one that read it later (it could bring a
// revoked key back).
func (s *Store) ReloadKeys(ctx context.Context) error {
	s.write.Lock()
	defer s.write.Unlock()

	rows, err := s.pool.Query(ctx,
		`SELECT key_hash, environment_id, expires_at FROM sdk_keys
		  WHERE revoked_at IS NULL AND (expires_at IS NULL OR expires_at > now())`)
	if err != nil {
		return fmt.Errorf("loading SDK keys: %w", err)
	}
	defer rows.Close()
	keys := map[sdkkeys.KeyHash]keyEntry{}
	for rows.Next() {
		var hash []byte
		var k keyEntry
		if err := rows.Scan(&hash, &k.environmentID, &k.expiresAt); err != nil {
			return fmt.Errorf("loading SDK keys: %w", err)
		}
		if len(hash) != len(sdkkeys.KeyHash{}) {
			return fmt.Errorf("loading SDK keys: hash of length %d", len(hash))
		}
		keys[sdkkeys.KeyHash(hash)] = k
	}
	if err := rows.Err(); err != nil {
		return fmt.Errorf("loading SDK keys: %w", err)
	}
	old := s.current.Load()
	s.current.Store(&state{snapshots: old.snapshots, keys: keys})
	s.wake(nil) // a stream whose key is gone must end
	s.wakeAtNextExpiry(keys)
	return nil
}

// wakeAtNextExpiry wakes every stream when the next of keys to expire
// does, so a stream on a rotated key ends at its expires_at rather than at
// its next heartbeat, then waits for the one after. Holds s.write.
func (s *Store) wakeAtNextExpiry(keys map[sdkkeys.KeyHash]keyEntry) {
	if s.expiry != nil {
		s.expiry.Stop()
		s.expiry = nil
	}
	now := time.Now()
	var next *time.Time
	for _, k := range keys {
		if k.expiresAt != nil && k.expiresAt.After(now) && (next == nil || k.expiresAt.Before(*next)) {
			next = k.expiresAt
		}
	}
	if next == nil {
		return
	}
	// An expired key stays in memory until the next reload; Lookup refuses
	// it by time, which is all a woken stream checks.
	s.expiry = time.AfterFunc(time.Until(*next), func() {
		s.wake(nil)
		s.write.Lock()
		defer s.write.Unlock()
		s.wakeAtNextExpiry(s.current.Load().keys)
	})
}

// swap builds the next state from the current one and stores it.
func (s *Store) swap(change func(old, next *state)) {
	s.write.Lock()
	defer s.write.Unlock()
	old := s.current.Load()
	next := &state{snapshots: old.snapshots, keys: old.keys}
	change(old, next)
	s.current.Store(next)
}

// build reads one environment's snapshot, or nil if it no longer serves. The
// version and the flags are read in one REPEATABLE READ transaction, so the
// body always matches the version (and so the ETag) it is labelled with.
func (s *Store) build(ctx context.Context, id uuid.UUID) (*Snapshot, error) {
	var snap *Snapshot
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.RepeatableRead, AccessMode: pgx.ReadOnly},
		func(tx pgx.Tx) error {
			var err error
			snap, err = buildIn(ctx, tx, id)
			return err
		})
	if err != nil {
		return nil, fmt.Errorf("loading environment %s: %w", id, err)
	}
	return snap, nil
}

func buildIn(ctx context.Context, tx pgx.Tx, id uuid.UUID) (*Snapshot, error) {
	var envKey, projectKey string
	snap := &Snapshot{EnvironmentID: id, Flags: map[string]Flag{}}
	err := tx.QueryRow(ctx,
		`SELECT e.key, p.key, e.version FROM environments e JOIN projects p ON p.id = e.project_id
		  WHERE e.id = $1 AND p.archived_at IS NULL`, id).Scan(&envKey, &projectKey, &snap.Version)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rows, err := tx.Query(ctx,
		`SELECT f.key, f.type, v.value FROM flags f JOIN flag_values v ON v.flag_id = f.id
		  WHERE v.environment_id = $1 AND f.archived_at IS NULL`, id)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var k string
		var f Flag
		if err := rows.Scan(&k, &f.Type, &f.Value); err != nil {
			return nil, err
		}
		snap.Flags[k] = f
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	built, err := New(id, envKey, snap.Version, snap.Flags)
	if err != nil {
		return nil, err
	}
	built.Project = projectKey
	return built, nil
}

// New builds the snapshot an environment serves at a version, with its
// ETag and its GET /sdk/v1/flags body (SPEC §4.1).
func New(envID uuid.UUID, envKey string, version int64, flags map[string]Flag) (*Snapshot, error) {
	if flags == nil {
		flags = map[string]Flag{}
	}
	body, err := json.Marshal(struct {
		Environment string          `json:"environment"`
		Version     int64           `json:"version"`
		Flags       map[string]Flag `json:"flags"`
	}{envKey, version, flags})
	if err != nil {
		return nil, err
	}
	return &Snapshot{
		EnvironmentID: envID,
		Environment:   envKey,
		Version:       version,
		ETag:          strconv.Quote(fmt.Sprintf("%s-%d", envID, version)),
		Body:          body,
		Flags:         flags,
	}, nil
}
