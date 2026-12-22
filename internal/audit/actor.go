// Package audit records who changed what (SPEC §2 audit_events; PLAN S4).
package audit

import "github.com/google/uuid"

// ActorType is what kind of principal made a change.
type ActorType string

// Actor types.
const (
	ActorUser     ActorType = "user"
	ActorAPIToken ActorType = "api_token"
	ActorSystem   ActorType = "system"
)

// Actor is who made a change. For an API token, UserID is the token's owner
// (PLAN A6).
type Actor struct {
	Type    ActorType
	ID      uuid.UUID // the user's or the token's ID
	UserID  uuid.UUID // the user acting, directly or through a token
	Display string    // e.g. the user's email, for reading the log
}
