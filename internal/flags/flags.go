// Package flags owns the flag hierarchy: projects, their environments, and
// flags with one value per environment (PLAN F1, F3).
package flags

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/metrics"
	"github.com/biganashvili/toggler/internal/pgerr"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

// Type is a flag's value type. It can't change after creation.
type Type string

// Flag types (PLAN F2): every OpenFeature type.
const (
	Boolean Type = "boolean"
	String  Type = "string"
	Number  Type = "number"
	Object  Type = "object"
)

var (
	// Project and environment keys appear in URLs: short, lower-case.
	slugKey = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,39}$`)
	// Flag keys appear in application code, so camelCase, dots and
	// underscores are allowed too.
	flagKey = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,99}$`)
)

// Project groups environments and flags.
type Project struct {
	ID        uuid.UUID `json:"id"`
	Key       string    `json:"key"`
	Name      string    `json:"name"`
	CreatedAt time.Time `json:"created_at"`
}

// Environment is a place flags are served from, e.g. prod.
type Environment struct {
	ID                uuid.UUID `json:"id"`
	Key               string    `json:"key"`
	Name              string    `json:"name"`
	SortOrder         int       `json:"sort_order"`
	Protected         bool      `json:"protected"`          // value changes need change requests (PLAN A3)
	RequiredApprovals int       `json:"required_approvals"` // approvals a change request needs
	Version           int64     `json:"version"`
	CreatedAt         time.Time `json:"created_at"`
}

// Flag is defined once per project, with a value per environment.
type Flag struct {
	ID          uuid.UUID                  `json:"id"`
	Key         string                     `json:"key"`
	Name        string                     `json:"name"`
	Description string                     `json:"description"`
	Type        Type                       `json:"type"`
	Values      map[string]json.RawMessage `json:"values"`    // by environment key
	Revisions   map[string]int64           `json:"revisions"` // of each value, by environment key; an edit sends it
	CreatedAt   time.Time                  `json:"created_at"`
	ArchivedAt  *time.Time                 `json:"archived_at"` // nil while in use
	// LastEvaluatedAt is the latest evaluation any provider reported, in any
	// environment, within the usage retention period; nil if none.
	LastEvaluatedAt *time.Time `json:"last_evaluated_at"`
}

// NewFlag is what's needed to create a flag.
type NewFlag struct {
	Key, Name, Description string
	Type                   Type
	Value                  json.RawMessage // initial value for every environment
}

// ChangeFunc is told which environments' served flags changed, after the
// change has committed.
type ChangeFunc func(ctx context.Context, environmentIDs []uuid.UUID)

// Service manages one tenant's projects, environments and flags.
type Service struct {
	pool      *pgxpool.Pool
	tenant    tenants.Tenant
	changed   ChangeFunc
	emergency EmergencyFunc
	usageDays int           // USAGE_RETENTION_DAYS: how far back usage goes
	crTTL     time.Duration // CHANGE_REQUEST_TTL: how long a change request waits for review
	metrics   *metrics.Metrics
}

// EmergencyFunc is told, after commit, of every change that bypassed
// approval (PLAN A5, A8); it must not block.
type EmergencyFunc func(Emergency)

// Emergency events (SPEC §6).
const (
	EventEmergencyOverride  = "flag.emergency_override"
	EventProtectionDisabled = "environment.protection_disabled"
)

// Emergency is the emergency webhook's payload (SPEC §6).
type Emergency struct {
	Event       string          `json:"event"` // one of the Event constants
	Project     string          `json:"project"`
	Environment string          `json:"environment"`
	Flag        string          `json:"flag,omitempty"`
	Before      json.RawMessage `json:"before,omitempty"`
	After       json.RawMessage `json:"after,omitempty"`
	Actor       string          `json:"actor"`
	Reason      string          `json:"reason"`
	At          time.Time       `json:"at"`
}

// NewService returns a Service for the given tenant.
func NewService(pool *pgxpool.Pool, tenant tenants.Tenant, o Options) *Service {
	return &Service{pool: pool, tenant: tenant, changed: o.Changed, emergency: o.Emergency,
		usageDays: o.UsageRetentionDays, crTTL: o.ChangeRequestTTL, metrics: o.Metrics}
}

// Options configure a Service.
type Options struct {
	Changed            ChangeFunc       // told after every change to what an environment serves
	Emergency          EmergencyFunc    // told after every change that bypassed approval
	UsageRetentionDays int              // USAGE_RETENTION_DAYS: how far back usage goes
	ChangeRequestTTL   time.Duration    // CHANGE_REQUEST_TTL: how long a change request waits for review
	Metrics            *metrics.Metrics // counts change requests by status; may be nil
}

// CreateProject creates an empty project.
func (s *Service) CreateProject(ctx context.Context, by audit.Actor, key, name string) (Project, error) {
	if err := validSlugKey(key); err != nil {
		return Project{}, err
	}
	p := Project{ID: uuid.Must(uuid.NewV7()), Key: key, Name: nameOr(name, key)}
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		err := tx.QueryRow(ctx,
			`INSERT INTO projects (id, tenant_id, key, name) VALUES ($1, $2, $3, $4) RETURNING created_at`,
			p.ID, s.tenant.ID, p.Key, p.Name).Scan(&p.CreatedAt)
		if pgerr.IsUniqueViolation(err) {
			return apperr.Conflict("a project with key %q already exists", key)
		}
		if err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "project.created", TargetType: "project", TargetID: p.ID, ProjectID: &p.ID, After: p,
		})
	})
	if err != nil {
		return Project{}, apperr.Wrap("creating project", err)
	}
	return p, nil
}

// NewEnvironment is what's needed to add an environment.
type NewEnvironment struct {
	Key, Name string
	Source    string // key of the environment to copy values from; empty for the first by order
}

// CreateEnvironment adds an environment to a project, after the existing
// ones. Every flag gets the value it has in the source environment.
func (s *Service) CreateEnvironment(ctx context.Context, by audit.Actor, projectKey string, ne NewEnvironment) (Environment, error) {
	if err := validSlugKey(ne.Key); err != nil {
		return Environment{}, err
	}
	key, source := ne.Key, ne.Source
	e := Environment{ID: uuid.Must(uuid.NewV7()), Key: key, Name: nameOr(ne.Name, key), RequiredApprovals: 1, Version: 1}
	err := s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		projectID, err := s.lockProject(ctx, tx, projectKey)
		if err != nil {
			return err
		}
		var sourceID *uuid.UUID
		err = tx.QueryRow(ctx,
			`SELECT id FROM environments WHERE project_id = $1 AND ($2 = '' OR key = $2)
			  ORDER BY sort_order, created_at LIMIT 1`,
			projectID, source).Scan(&sourceID)
		if errors.Is(err, pgx.ErrNoRows) && source != "" {
			return apperr.Invalid("source", fmt.Sprintf("must be an environment of project %q", projectKey))
		}
		if err != nil && !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		err = tx.QueryRow(ctx,
			`INSERT INTO environments (id, project_id, key, name, sort_order)
			 VALUES ($1, $2, $3, $4, (SELECT coalesce(max(sort_order), 0) + 1 FROM environments WHERE project_id = $2))
			 RETURNING sort_order, created_at`,
			e.ID, projectID, e.Key, e.Name).Scan(&e.SortOrder, &e.CreatedAt)
		if pgerr.IsUniqueViolation(err) {
			return apperr.Conflict("project %q already has an environment %q", projectKey, key)
		}
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx,
			`INSERT INTO flag_values (flag_id, environment_id, value)
			 SELECT v.flag_id, $1, v.value
			   FROM flag_values v
			  WHERE v.environment_id = $2`,
			e.ID, sourceID)
		if err != nil {
			return err
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "environment.created", TargetType: "environment", TargetID: e.ID,
			ProjectID: &projectID, EnvironmentID: &e.ID, After: e,
		}); err != nil {
			return err
		}
		return notifyNew(ctx, tx, []uuid.UUID{e.ID})
	})
	if err != nil {
		return Environment{}, apperr.Wrap("creating environment", err)
	}
	s.changed(ctx, []uuid.UUID{e.ID})
	return e, nil
}

// CreateFlag creates a flag with the same initial value in every environment
// of the project. It needs no approval, even in protected environments (A7).
func (s *Service) CreateFlag(ctx context.Context, by audit.Actor, projectKey string, nf NewFlag) (Flag, error) {
	if !flagKey.MatchString(nf.Key) {
		return Flag{}, apperr.Invalid("key", "must be 1-100 letters, digits, dots, dashes or underscores, starting with a letter or digit")
	}
	value, err := nf.Type.normalize(nf.Value)
	if err != nil {
		return Flag{}, err
	}

	f := Flag{
		ID: uuid.Must(uuid.NewV7()), Key: nf.Key, Name: nameOr(nf.Name, nf.Key),
		Description: nf.Description, Type: nf.Type, Values: map[string]json.RawMessage{},
		Revisions: map[string]int64{},
	}
	var envIDs []uuid.UUID
	err = s.inTx(ctx, func(ctx context.Context, tx pgx.Tx) error {
		projectID, err := s.lockProject(ctx, tx, projectKey)
		if err != nil {
			return err
		}
		err = tx.QueryRow(ctx,
			`INSERT INTO flags (id, project_id, key, type, name, description)
			 VALUES ($1, $2, $3, $4, $5, $6) RETURNING created_at`,
			f.ID, projectID, f.Key, f.Type, f.Name, f.Description).Scan(&f.CreatedAt)
		if pgerr.IsUniqueViolation(err) {
			return apperr.Conflict("project %q already has a flag %q", projectKey, nf.Key)
		}
		if err != nil {
			return err
		}
		rows, err := tx.Query(ctx,
			`INSERT INTO flag_values (flag_id, environment_id, value)
			 SELECT $1, id, $2 FROM environments WHERE project_id = $3
			 RETURNING environment_id, (SELECT key FROM environments WHERE id = environment_id)`,
			f.ID, value, projectID)
		if err != nil {
			return err
		}
		type envRef struct {
			ID  uuid.UUID
			Key string
		}
		envs, err := pgx.CollectRows(rows, pgx.RowToStructByPos[envRef])
		if err != nil {
			return err
		}
		// A flag's value lives only in its environments, so with none the
		// initial value would be lost and later environments would start
		// without the flag.
		if len(envs) == 0 {
			return apperr.Conflict("project %q has no environments yet; add one before creating flags", projectKey)
		}
		for _, e := range envs {
			envIDs = append(envIDs, e.ID)
			f.Values[e.Key] = value
			f.Revisions[e.Key] = 1
		}
		if err := audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "flag.created", TargetType: "flag", TargetID: f.ID, ProjectID: &projectID,
			After: map[string]any{"key": f.Key, "type": f.Type, "name": f.Name, "value": value},
		}); err != nil {
			return err
		}
		return bumpAndNotify(ctx, tx, envIDs)
	})
	if err != nil {
		return Flag{}, apperr.Wrap("creating flag", err)
	}
	s.changed(ctx, envIDs)
	return f, nil
}

// lockProject finds a project of this tenant in use by key and locks it,
// so changes to its environments and flags don't interleave.
func (s *Service) lockProject(ctx context.Context, tx pgx.Tx, key string) (uuid.UUID, error) {
	p, err := s.readProject(ctx, tx, key, true)
	return p.ID, err
}

// validSlugKey checks a project or environment key.
func validSlugKey(key string) error {
	if !slugKey.MatchString(key) {
		return apperr.Invalid("key", "must be 1-40 lower-case letters, digits or dashes, starting with a letter or digit")
	}
	return nil
}

func nameOr(name, key string) string {
	if n := strings.TrimSpace(name); n != "" {
		return n
	}
	return key
}

// requiredReason trims the reason an admin gives for bypassing approval
// (PLAN A5, A8); purpose says what it is required for.
func requiredReason(reason, purpose string) (string, error) {
	reason = strings.TrimSpace(reason)
	if reason == "" {
		return "", apperr.Invalid("reason", "is required "+purpose)
	}
	return reason, nil
}
