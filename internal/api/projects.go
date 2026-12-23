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
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, p)
}

func (h *Handler) listProjects(w http.ResponseWriter, r *http.Request) {
	q, err := listQuery(r)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	page, err := h.flags.ListProjects(r.Context(), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) getProject(w http.ResponseWriter, r *http.Request) {
	p, err := h.flags.GetProject(r.Context(), r.PathValue("project"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Handler) editProject(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name *string `json:"name"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	p, err := h.flags.EditProject(r.Context(), actor(r), r.PathValue("project"), flags.ProjectEdit{Name: in.Name})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (h *Handler) archiveProject(w http.ResponseWriter, r *http.Request) {
	if err := h.flags.ArchiveProject(r.Context(), actor(r), r.PathValue("project")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) listEnvironments(w http.ResponseWriter, r *http.Request) {
	page, err := h.flags.ListEnvironments(r.Context(), r.PathValue("project"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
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
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, e)
}

func (h *Handler) createEnvironment(w http.ResponseWriter, r *http.Request) {
	var in struct{ Key, Name, Source string }
	if !h.decode(w, r, &in) {
		return
	}
	e, err := h.flags.CreateEnvironment(r.Context(), actor(r), r.PathValue("project"),
		flags.NewEnvironment{Key: in.Key, Name: in.Name, Source: in.Source})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}
