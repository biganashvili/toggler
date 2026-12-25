package audit

import (
	"context"
	"encoding/json"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/biganashvili/toggler/internal/tenants"
)

// Log reads one tenant's audit log (SPEC §5 GET /audit).
type Log struct {
	pool   *pgxpool.Pool
	tenant tenants.Tenant
}

// NewLog reads tenant's audit log from pool.
func NewLog(pool *pgxpool.Pool, tenant tenants.Tenant) *Log {
	return &Log{pool: pool, tenant: tenant}
}

// Entry is a recorded Event as the log shows it.
type Entry struct {
	ID        uuid.UUID `json:"id"`
	CreatedAt time.Time `json:"created_at"`
	Actor     struct {
		Type    ActorType  `json:"type"`
		ID      *uuid.UUID `json:"id"` // nil for the system
		Display string     `json:"display"`
	} `json:"actor"`
	Action string `json:"action"`
	Target struct {
		Type string    `json:"type"`
		ID   uuid.UUID `json:"id"`
	} `json:"target"`
	Project     *string         `json:"project"`     // key, if the event belongs to one
	Environment *string         `json:"environment"` // key, if the event belongs to one
	Before      json.RawMessage `json:"before"`      // null for none
	After       json.RawMessage `json:"after"`       // null for none
	Emergency   bool            `json:"emergency"`
	Reason      *string         `json:"reason"`
}

// Query filters the log. Empty fields match everything.
type Query struct {
	paging.Query
	Project     string // project key
	Environment string // environment key
	Flag        string // flag key, with Project: events of every flag that had it
	Actor       string // who acted, as shown in the log, e.g. an email; any case
	Action      string // e.g. flag.value.updated
	From, To    *time.Time
}

const selectEntries = `
		SELECT a.id, a.created_at, a.actor_type, a.actor_id, a.actor_display, a.action,
		       a.target_type, a.target_id, p.key, e.key, a.before, a.after, a.emergency, a.reason
		FROM audit_events a
		LEFT JOIN projects p ON p.id = a.project_id
		LEFT JOIN environments e ON e.id = a.environment_id`

func scanEntry(row pgx.CollectableRow) (Entry, error) {
	var e Entry
	err := row.Scan(&e.ID, &e.CreatedAt, &e.Actor.Type, &e.Actor.ID, &e.Actor.Display, &e.Action,
		&e.Target.Type, &e.Target.ID, &e.Project, &e.Environment, &e.Before, &e.After, &e.Emergency, &e.Reason)
	return e, err
}

// Queued returns up to limit of tenantID's events that are still to be
// streamed, in the order they were queued.
func Queued(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, limit int) ([]Entry, error) {
	rows, err := tx.Query(ctx, selectEntries+`
		JOIN audit_outbox o ON o.event_id = a.id
		WHERE o.tenant_id = $1 ORDER BY o.seq LIMIT $2`, tenantID, limit)
	if err != nil {
		return nil, err
	}
	return pgx.CollectRows(rows, scanEntry)
}

// List returns one page of the events q selects, newest first.
func (l *Log) List(ctx context.Context, q Query) (paging.Page[Entry], error) {
	before, err := q.BeforeID()
	if err != nil {
		return paging.Page[Entry]{}, err
	}
	if q.Flag != "" && q.Project == "" {
		return paging.Page[Entry]{}, apperr.BadRequest("flag needs project: flag keys are per project")
	}
	if q.From != nil && q.To != nil && !q.From.Before(*q.To) {
		return paging.Page[Entry]{}, apperr.BadRequest("from must be before to")
	}
	// Event IDs are UUIDv7, so ordering by ID is ordering by time, by the
	// clock of the server copy that recorded the event; from and to compare
	// created_at, Postgres's clock. Skew between copies can disagree slightly.
	//
	// A flag's history is every flag that had the key in the project: the one
	// there now, and those since deleted, found through their flag.deleted
	// event. That is a flag's last event, so retention deletes it last.
	rows, err := l.pool.Query(ctx, selectEntries+`
		WHERE a.tenant_id = $1
		  AND ($2::uuid IS NULL OR a.id < $2)
		  AND ($3 = '' OR p.key = $3)
		  AND ($4 = '' OR e.key = $4)
		  AND ($5 = '' OR (a.target_type = 'flag' AND a.target_id IN (
		        SELECT f.id FROM flags f WHERE f.project_id = a.project_id AND f.key = $5
		        UNION ALL
		        SELECT c.target_id FROM audit_events c
		        WHERE c.tenant_id = $1 AND c.project_id = a.project_id
		          AND c.action = 'flag.deleted' AND c.before->>'key' = $5)))
		  AND ($6 = '' OR lower(a.actor_display) = lower($6))
		  AND ($7 = '' OR a.action = $7)
		  AND ($8::timestamptz IS NULL OR a.created_at >= $8)
		  AND ($9::timestamptz IS NULL OR a.created_at < $9)
		ORDER BY a.id DESC LIMIT $10`,
		l.tenant.ID, before, q.Project, q.Environment, q.Flag, q.Actor, q.Action, q.From, q.To, q.Limit+1)
	if err != nil {
		return paging.Page[Entry]{}, apperr.Wrap("listing audit events", err)
	}
	items, err := pgx.CollectRows(rows, scanEntry)
	if err != nil {
		return paging.Page[Entry]{}, apperr.Wrap("listing audit events", err)
	}
	return paging.Of(items, q.Query, func(e Entry) string { return e.ID.String() }), nil
}
