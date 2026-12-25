package audit

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

// Event is one change to record.
type Event struct {
	Action        string // e.g. flag.value.updated
	TargetType    string // e.g. flag
	TargetID      uuid.UUID
	ProjectID     *uuid.UUID
	EnvironmentID *uuid.UUID
	Before, After any // marshalled to JSON; nil for none
	// Reason is why an Admin bypassed approval (PLAN A5, A8). An event with
	// one is an emergency.
	Reason string
}

// Record writes e in tx, so the event exists exactly when the change does. If
// events are streamed somewhere (ADR-0018), it is queued for that as well.
func Record(ctx context.Context, tx pgx.Tx, tenantID uuid.UUID, by Actor, e Event) error {
	before, err := toJSON(e.Before)
	if err != nil {
		return err
	}
	after, err := toJSON(e.After)
	if err != nil {
		return err
	}
	var actorID *uuid.UUID
	if by.ID != uuid.Nil {
		actorID = &by.ID
	}
	_, err = tx.Exec(ctx,
		`WITH e AS (
		 INSERT INTO audit_events (id, tenant_id, actor_type, actor_id, actor_display, action,
		                           target_type, target_id, project_id, environment_id, before, after,
		                           emergency, reason)
		 VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13 <> '', nullif($13, ''))
		 RETURNING id, tenant_id)
		 INSERT INTO audit_outbox (tenant_id, event_id)
		 SELECT e.tenant_id, e.id FROM e JOIN audit_streams s ON s.tenant_id = e.tenant_id`,
		uuid.Must(uuid.NewV7()), tenantID, by.Type, actorID, by.Display, e.Action,
		e.TargetType, e.TargetID, e.ProjectID, e.EnvironmentID, before, after, e.Reason)
	if err != nil {
		return fmt.Errorf("recording %s: %w", e.Action, err)
	}
	return nil
}

func toJSON(v any) ([]byte, error) {
	switch v := v.(type) {
	case nil:
		return nil, nil
	case json.RawMessage:
		return v, nil
	default:
		return json.Marshal(v)
	}
}
