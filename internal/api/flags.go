package api

import (
	"encoding/json"
	"net/http"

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

func (h *Handler) createEnvironment(w http.ResponseWriter, r *http.Request) {
	var in struct{ Key, Name string }
	if !h.decode(w, r, &in) {
		return
	}
	e, err := h.flags.CreateEnvironment(r.Context(), actor(r), r.PathValue("project"), in.Key, in.Name)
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
