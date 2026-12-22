package api

import (
	"encoding/json"
	"net/http"
	"strconv"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/google/uuid"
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
	p, err := h.flags.EditProject(r.Context(), actor(r), r.PathValue("project"), in.Name)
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
		Name     *string `json:"name"`
		Position *int    `json:"position"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	e, err := h.flags.EditEnvironment(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"),
		flags.EnvironmentEdit{Name: in.Name, Position: in.Position})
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
	e, err := h.flags.CreateEnvironment(r.Context(), actor(r), r.PathValue("project"), in.Key, in.Name, in.Source)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, e)
}

func (h *Handler) createFlag(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Key, Name, Description string
		Type                   flags.Type
		Value                  json.RawMessage
	}
	if !h.decode(w, r, &in) {
		return
	}
	f, err := h.flags.CreateFlag(r.Context(), actor(r), r.PathValue("project"), flags.NewFlag{
		Key: in.Key, Name: in.Name, Description: in.Description, Type: in.Type, Value: in.Value,
	})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusCreated, f)
}

func (h *Handler) listFlags(w http.ResponseWriter, r *http.Request) {
	var q flags.FlagQuery
	var err error
	if q.Archived, err = boolParam(r, "archived", false); err != nil {
		h.fail(w, r, err)
		return
	}
	if q.ListQuery, err = listQuery(r); err != nil {
		h.fail(w, r, err)
		return
	}
	page, err := h.flags.ListFlags(r.Context(), r.PathValue("project"), q)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (h *Handler) getFlag(w http.ResponseWriter, r *http.Request) {
	f, err := h.flags.GetFlag(r.Context(), r.PathValue("project"), r.PathValue("flag"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (h *Handler) editFlag(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name        *string `json:"name"`
		Description *string `json:"description"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	f, err := h.flags.EditFlag(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"),
		flags.FlagEdit{Name: in.Name, Description: in.Description})
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (h *Handler) deleteFlag(w http.ResponseWriter, r *http.Request) {
	if err := h.flags.DeleteFlag(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag")); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) archiveFlag(w http.ResponseWriter, r *http.Request) {
	f, err := h.flags.Archive(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (h *Handler) restoreFlag(w http.ResponseWriter, r *http.Request) {
	f, err := h.flags.Restore(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (h *Handler) createSDKKey(w http.ResponseWriter, r *http.Request) {
	k, err := h.sdkKeys.Create(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the plain key is in the body
	writeJSON(w, http.StatusCreated, k)
}

func (h *Handler) revokeSDKKey(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, apperr.NotFound("SDK key"))
		return
	}
	if err := h.sdkKeys.Revoke(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"), id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (h *Handler) setValue(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Value            json.RawMessage `json:"value"`
		ExpectedRevision *int64          `json:"expected_revision"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	if in.ExpectedRevision == nil {
		h.fail(w, r, apperr.Invalid("expected_revision", "is required: send the revision you last saw"))
		return
	}
	v, err := h.flags.SetValue(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"), r.PathValue("env"),
		in.Value, *in.ExpectedRevision)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// boolParam reads an optional true/false query parameter.
func boolParam(r *http.Request, name string, def bool) (bool, error) {
	switch r.URL.Query().Get(name) {
	case "":
		return def, nil
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, apperr.BadRequest("%s must be true or false", name)
}

// intParam reads an optional integer query parameter.
func intParam(r *http.Request, name string, def int) (int, error) {
	v := r.URL.Query().Get(name)
	if v == "" {
		return def, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, apperr.BadRequest("%s must be a whole number", name)
	}
	return n, nil
}

// listQuery reads the limit and cursor of a paged list.
func listQuery(r *http.Request) (flags.ListQuery, error) {
	limit, err := intParam(r, "limit", flags.DefaultLimit)
	return flags.ListQuery{Limit: limit, Cursor: r.URL.Query().Get("cursor")}, err
}
