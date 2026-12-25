// Package roles is fine-grained roles, a paid feature (PLAN P6): admins make
// custom roles and give them to members. Enforcing them is the core's job
// (internal/access), license or not (ADR-0019). See ../LICENSE.
package roles

import (
	"context"
	"errors"
	"net/http"
	"slices"
	"strings"
	"unicode/utf8"

	"github.com/biganashvili/toggler/internal/access"
	"github.com/biganashvili/toggler/internal/api"
	"github.com/biganashvili/toggler/internal/app"
	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/pgerr"
	"github.com/biganashvili/toggler/internal/tenants"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	path       = "/api/v1/roles"
	maxNameLen = 50
	maxGrants  = 100
)

// Extension adds custom roles to the API.
func Extension(d app.Deps, host *api.Host) {
	h := &handler{host: host, auth: d.Auth, store: &store{pool: d.Pool, tenant: d.Tenant}}
	host.HandleAdmin("GET "+path, h.list)
	host.HandleAdmin("POST "+path, h.create)
	host.HandleAdmin("PUT "+path+"/{id}", h.replace)
	host.HandleAdmin("PUT "+path+"/default", h.setDefault)
	host.HandleAdmin("DELETE "+path+"/{id}", h.remove)
	host.HandleAdmin("PUT "+path+"/{id}/users/{user}", h.assign)
}

type handler struct {
	host  *api.Host
	auth  *auth.Service
	store *store
}

// edit is a role as an admin writes it.
type edit struct {
	Name   string         `json:"name"`
	Grants []access.Grant `json:"grants"`
}

// listed is a role and how many users have it.
type listed struct {
	access.Role
	Users int `json:"users"`
}

// roleList is every role, and which one new users get.
type roleList struct {
	Items         []listed   `json:"items"`
	DefaultRoleID *uuid.UUID `json:"default_role_id"`
}

func (h *handler) list(w http.ResponseWriter, r *http.Request) {
	roles, err := h.store.list(r.Context())
	h.host.Respond(w, r, http.StatusOK, roles, err)
}

func (h *handler) setDefault(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RoleID *uuid.UUID `json:"role_id"`
	}
	if !h.host.Decode(w, r, &in) {
		return
	}
	if err := h.store.setDefault(r.Context(), h.host.Actor(r), in.RoleID); err != nil {
		h.host.Respond(w, r, 0, nil, err)
		return
	}
	h.list(w, r)
}

func (h *handler) create(w http.ResponseWriter, r *http.Request) {
	var in edit
	if !h.host.Decode(w, r, &in) {
		return
	}
	role, err := h.store.create(r.Context(), h.host.Actor(r), in)
	h.host.Respond(w, r, http.StatusCreated, role, err)
}

func (h *handler) replace(w http.ResponseWriter, r *http.Request) {
	var in edit
	if !h.host.Decode(w, r, &in) {
		return
	}
	id, err := pathID(r, "id", "role")
	if err != nil {
		h.host.Respond(w, r, 0, nil, err)
		return
	}
	role, err := h.store.replace(r.Context(), h.host.Actor(r), id, in)
	h.host.Respond(w, r, http.StatusOK, role, err)
}

func (h *handler) remove(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id", "role")
	if err == nil {
		err = h.store.remove(r.Context(), h.host.Actor(r), id)
	}
	h.host.Done(w, r, err)
}

// assign gives a user the role. Taking it away is a core route, PATCH
// /users/{id}, so that it works without a license.
func (h *handler) assign(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, "id", "role")
	if err != nil {
		h.host.Respond(w, r, 0, nil, err)
		return
	}
	userID, err := pathID(r, "user", "user")
	if err != nil {
		h.host.Respond(w, r, 0, nil, err)
		return
	}
	u, err := h.auth.SetCustomRole(r.Context(), h.host.Actor(r), userID, id)
	h.host.Respond(w, r, http.StatusOK, u, err)
}

func pathID(r *http.Request, name, what string) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue(name))
	if err != nil {
		return uuid.Nil, apperr.NotFound(what)
	}
	return id, nil
}

// store keeps one tenant's roles.
type store struct {
	pool   *pgxpool.Pool
	tenant tenants.Tenant
}

func (s *store) list(ctx context.Context) (roleList, error) {
	rows, err := s.pool.Query(ctx, `
		SELECT r.id, r.name, r.grants, (SELECT count(*) FROM users u WHERE u.custom_role_id = r.id), r.is_default
		FROM custom_roles r WHERE r.tenant_id = $1 ORDER BY lower(r.name)`, s.tenant.ID)
	if err != nil {
		return roleList{}, apperr.Wrap("listing roles", err)
	}
	var out roleList
	out.Items, err = pgx.CollectRows(rows, func(row pgx.CollectableRow) (listed, error) {
		var l listed
		var isDefault bool
		err := row.Scan(&l.ID, &l.Name, &l.Grants, &l.Users, &isDefault)
		if isDefault {
			out.DefaultRoleID = &l.ID
		}
		return l, err
	})
	return out, apperr.Wrap("listing roles", err)
}

// setDefault sets the role that users created by single sign-on or
// provisioning get from now on; nil for none.
func (s *store) setDefault(ctx context.Context, by audit.Actor, id *uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		// Locked in one order, so two admins at once take turns.
		rows, err := tx.Query(ctx, `SELECT id, name, is_default FROM custom_roles
			WHERE tenant_id = $1 AND (is_default OR id = $2) ORDER BY id FOR UPDATE`, s.tenant.ID, id)
		if err != nil {
			return err
		}
		type role struct {
			ID        uuid.UUID
			Name      string
			IsDefault bool
		}
		found, err := pgx.CollectRows(rows, pgx.RowToStructByPos[role])
		if err != nil {
			return err
		}
		var was, is *role
		for i := range found {
			if found[i].IsDefault {
				was = &found[i]
			}
			if id != nil && found[i].ID == *id {
				is = &found[i]
			}
		}
		if id != nil && is == nil {
			return apperr.NotFound("role")
		}
		if was == is {
			return nil
		}
		ev := audit.Event{Action: "role.default_changed", TargetType: "role"}
		if was != nil {
			ev.TargetID, ev.Before = was.ID, map[string]any{"name": was.Name}
			if _, err := tx.Exec(ctx, `UPDATE custom_roles SET is_default = false WHERE id = $1`, was.ID); err != nil {
				return err
			}
		}
		if is != nil {
			ev.TargetID, ev.After = is.ID, map[string]any{"name": is.Name}
			if _, err := tx.Exec(ctx, `UPDATE custom_roles SET is_default = true WHERE id = $1`, is.ID); err != nil {
				return err
			}
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, ev)
	})
	if pgerr.IsUniqueViolation(err) {
		return apperr.Conflict("somebody else just changed the default role; try again")
	}
	return apperr.Wrap("setting the default role", err)
}

func (s *store) create(ctx context.Context, by audit.Actor, in edit) (listed, error) {
	role := listed{Role: access.Role{ID: uuid.Must(uuid.NewV7())}}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var err error
		if role.Name, role.Grants, err = s.valid(ctx, tx, in); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `INSERT INTO custom_roles (id, tenant_id, name, grants) VALUES ($1, $2, $3, $4)`,
			role.ID, s.tenant.ID, role.Name, role.Grants); err != nil {
			return nameTaken(err, role.Name)
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "role.created", TargetType: "role", TargetID: role.ID, After: edit{role.Name, role.Grants},
		})
	})
	return role, apperr.Wrap("creating a role", err)
}

// replace changes a role, at once for everyone who has it.
func (s *store) replace(ctx context.Context, by audit.Actor, id uuid.UUID, in edit) (listed, error) {
	role := listed{Role: access.Role{ID: id}}
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before edit
		err := tx.QueryRow(ctx, `SELECT name, grants, (SELECT count(*) FROM users u WHERE u.custom_role_id = r.id)
			FROM custom_roles r WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, s.tenant.ID, id).Scan(&before.Name, &before.Grants, &role.Users)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("role")
		}
		if err != nil {
			return err
		}
		if role.Name, role.Grants, err = s.valid(ctx, tx, in); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx, `UPDATE custom_roles SET name = $2, grants = $3 WHERE id = $1`, id, role.Name, role.Grants); err != nil {
			return nameTaken(err, role.Name)
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "role.updated", TargetType: "role", TargetID: id, Before: before, After: edit{role.Name, role.Grants},
		})
	})
	return role, apperr.Wrap("changing a role", err)
}

// remove deletes a role nobody has: its users would otherwise lose their
// limits.
func (s *store) remove(ctx context.Context, by audit.Actor, id uuid.UUID) error {
	err := pgx.BeginFunc(ctx, s.pool, func(tx pgx.Tx) error {
		var before edit
		var used, isDefault bool
		err := tx.QueryRow(ctx, `SELECT name, grants, EXISTS (SELECT 1 FROM users u WHERE u.custom_role_id = r.id), is_default
			FROM custom_roles r WHERE tenant_id = $1 AND id = $2 FOR UPDATE`, s.tenant.ID, id).Scan(&before.Name, &before.Grants, &used, &isDefault)
		if errors.Is(err, pgx.ErrNoRows) {
			return apperr.NotFound("role")
		}
		if err != nil {
			return err
		}
		if used {
			return errInUse
		}
		if isDefault {
			return apperr.Conflict("this is the default role for new users; choose another default first")
		}
		if _, err := tx.Exec(ctx, `DELETE FROM custom_roles WHERE id = $1`, id); err != nil {
			return err
		}
		return audit.Record(ctx, tx, s.tenant.ID, by, audit.Event{
			Action: "role.deleted", TargetType: "role", TargetID: id, Before: before,
		})
	})
	if pgerr.IsForeignKeyViolation(err) {
		return errInUse // given to a user meanwhile
	}
	return apperr.Wrap("deleting a role", err)
}

var errInUse = apperr.Conflict("users still have this role; give them another one first")

func nameTaken(err error, name string) error {
	if pgerr.IsUniqueViolation(err) {
		return apperr.Conflict("a role named %q already exists", name)
	}
	return err
}

// valid checks a role. The places it names must exist, so that a typo is an
// error and not a grant for nothing.
func (s *store) valid(ctx context.Context, tx pgx.Tx, in edit) (string, []access.Grant, error) {
	name := strings.TrimSpace(in.Name)
	if name == "" || utf8.RuneCountInString(name) > maxNameLen {
		return "", nil, apperr.Invalid("name", "must be 1-50 characters")
	}
	if len(in.Grants) > maxGrants {
		return "", nil, apperr.Invalid("grants", "must be at most 100")
	}
	grants := []access.Grant{}
	for _, g := range in.Grants {
		if len(g.Permissions) == 0 {
			return "", nil, apperr.Invalid("grants", "must each have at least one permission")
		}
		var perms []access.Permission
		for _, p := range access.Permissions { // in one order, without repeats
			if slices.Contains(g.Permissions, p) {
				perms = append(perms, p)
			}
		}
		for _, p := range g.Permissions {
			if !slices.Contains(access.Permissions, p) {
				return "", nil, apperr.Invalid("grants", "can have the permissions manage, edit and review")
			}
		}
		if g.Environment != nil && slices.Contains(perms, access.Manage) {
			return "", nil, apperr.Invalid("grants", "with manage must be for every environment: it covers whole projects")
		}
		var project, environment bool
		if err := tx.QueryRow(ctx, `
			SELECT $2::text IS NULL OR EXISTS (SELECT 1 FROM projects WHERE tenant_id = $1 AND key = $2),
			       $3::text IS NULL OR EXISTS (SELECT 1 FROM environments e JOIN projects p ON p.id = e.project_id
			           WHERE p.tenant_id = $1 AND e.key = $3 AND ($2::text IS NULL OR p.key = $2))`,
			s.tenant.ID, g.Project, g.Environment).Scan(&project, &environment); err != nil {
			return "", nil, err
		}
		if !project {
			return "", nil, apperr.Invalid("grants", "names a project that doesn't exist: "+*g.Project)
		}
		if !environment {
			return "", nil, apperr.Invalid("grants", "names an environment that doesn't exist: "+*g.Environment)
		}
		grants = append(grants, access.Grant{Project: g.Project, Environment: g.Environment, Permissions: perms})
	}
	return name, grants, nil
}
