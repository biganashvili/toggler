// Package access decides what a member with a custom role may change
// (ADR-0019). It never looks at the license: limits stay when one lapses.
package access

import (
	"slices"

	"github.com/google/uuid"
)

// Permission is something a grant allows.
type Permission string

// The permissions. Reading is open to every signed-in user, and what only
// admins may do can't be granted.
const (
	// Manage is changing a project itself: its name, its environments, and
	// creating, describing and deleting flags. It is for whole projects.
	Manage Permission = "manage"
	// Edit is changing flags' values in an environment, or requesting it
	// where the environment is protected.
	Edit Permission = "edit"
	// Review is approving and rejecting change requests.
	Review Permission = "review"
)

// Permissions lists them all.
var Permissions = []Permission{Manage, Edit, Review}

// Grant allows Permissions in the places it names; nil names every one.
// Both are keys, which never change.
type Grant struct {
	Project     *string      `json:"project"`
	Environment *string      `json:"environment"`
	Permissions []Permission `json:"permissions"`
}

// Role is a custom role: what its members may change.
type Role struct {
	ID     uuid.UUID `json:"id"`
	Name   string    `json:"name"`
	Grants []Grant   `json:"grants"`
}

// Allows reports whether r grants p in an environment of a project. An empty
// environment means all of the project's, and an empty project all projects:
// then only a grant for every one will do. A nil role has no limits.
func (r *Role) Allows(p Permission, project, environment string) bool {
	if r == nil {
		return true
	}
	return slices.ContainsFunc(r.Grants, func(g Grant) bool {
		return slices.Contains(g.Permissions, p) && covers(g.Project, project) && covers(g.Environment, environment)
	})
}

// AllowsAll is Allows for each of a project's environments, by one grant or
// several between them.
func (r *Role) AllowsAll(p Permission, project string, environments []string) bool {
	if r.Allows(p, project, "") {
		return true
	}
	for _, e := range environments {
		if !r.Allows(p, project, e) {
			return false
		}
	}
	return len(environments) > 0
}

func covers(granted *string, key string) bool {
	return granted == nil || key != "" && *granted == key
}
