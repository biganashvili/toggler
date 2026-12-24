package api

import (
	"net/http"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/flags"
)

func (h *Handler) createProject(w http.ResponseWriter, r *http.Request) {
	var in struct{ Key, Name string }
	if !h.decode(w, r, &in) {
		return
	}
	p, err := h.flags.CreateProject(r.Context(), actor(r), in.Key, in.Name)
	h.respond(w, r, http.StatusCreated, p, err)
}

func (h *Handler) listProjects(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	paged := q.page()
	if q.err != nil {
		h.fail(w, r, q.err)
		return
	}
	page, err := h.flags.ListProjects(r.Context(), paged)
	h.respond(w, r, http.StatusOK, page, err)
}

func (h *Handler) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := h.flags.GetProject(r.Context(), r.PathValue("project"))
	h.respond(w, r, http.StatusOK, p, err)
}

func (h *Handler) editProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name *string `json:"name"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	p, err := h.flags.EditProject(r.Context(), actor(r), r.PathValue("project"), flags.ProjectEdit{Name: in.Name})
	h.respond(w, r, http.StatusOK, p, err)
}

func (h *Handler) archiveProject(w http.ResponseWriter, r *http.Request) {
	h.done(w, r, h.flags.ArchiveProject(r.Context(), actor(r), r.PathValue("project")))
}

func (h *Handler) listEnvironments(w http.ResponseWriter, r *http.Request) {
	page, err := h.flags.ListEnvironments(r.Context(), r.PathValue("project"))
	h.respond(w, r, http.StatusOK, page, err)
}

func (h *Handler) editEnvironment(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name              *string `json:"name"`
		Position          *int    `json:"position"`
		Protected         *bool   `json:"protected"`
		RequiredApprovals *int    `json:"required_approvals"`
		Reason            string  `json:"reason"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	edit := flags.EnvironmentEdit{
		Name: in.Name, Position: in.Position, Protected: in.Protected, RequiredApprovals: in.RequiredApprovals,
		Reason: in.Reason,
	}
	// Members may rename and reorder; protection settings are admin only
	// (SPEC §5 Permissions).
	if edit.ChangesProtection() && currentUser(r).Role != auth.RoleAdmin {
		h.fail(w, r, apperr.Forbidden("only admins can change protection settings"))
		return
	}
	e, err := h.flags.EditEnvironment(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"), edit)
	h.respond(w, r, http.StatusOK, e, err)
}

func (h *Handler) createEnvironment(w http.ResponseWriter, r *http.Request) {
	var in struct{ Key, Name, Source string }
	if !h.decode(w, r, &in) {
		return
	}
	e, err := h.flags.CreateEnvironment(r.Context(), actor(r), r.PathValue("project"),
		flags.NewEnvironment{Key: in.Key, Name: in.Name, Source: in.Source})
	h.respond(w, r, http.StatusCreated, e, err)
}
