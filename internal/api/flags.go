package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/flags"
	"github.com/biganashvili/toggler/internal/paging"
	"github.com/biganashvili/toggler/internal/sdkkeys"
	"github.com/google/uuid"
)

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
	if q.Query, err = listQuery(r); err != nil {
		h.fail(w, r, err)
		return
	}
	q.Search = r.URL.Query().Get("search")
	if r.URL.Query().Has("stale") {
		stale, err := boolParam(r, "stale", false)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		q.Stale = &stale
	}
	if q.StaleDays, err = intParam(r, "stale_days", flags.DefaultStaleDays); err != nil {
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

func (h *Handler) flagUsage(w http.ResponseWriter, r *http.Request) {
	days, err := intParam(r, "days", flags.DefaultUsageDays)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	u, err := h.flags.FlagUsage(r.Context(), r.PathValue("project"), r.PathValue("flag"), days)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, u)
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
	h.setArchived(w, r, h.flags.Archive)
}

func (h *Handler) restoreFlag(w http.ResponseWriter, r *http.Request) {
	h.setArchived(w, r, h.flags.Restore)
}

// setArchived archives or restores, with an optional {comment} body for the
// change request a protected project makes of it.
func (h *Handler) setArchived(w http.ResponseWriter, r *http.Request,
	change func(ctx context.Context, by audit.Actor, projectKey, flagKey, comment string) (flags.FlagChange, error)) {
	comment, ok := h.optionalComment(w, r)
	if !ok {
		return
	}
	c, err := change(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"), comment)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if c.Requested != nil {
		writeJSON(w, http.StatusAccepted, c.Requested)
		return
	}
	writeJSON(w, http.StatusOK, c.Applied)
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

func (h *Handler) listSDKKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.sdkKeys.List(r.Context(), r.PathValue("project"), r.PathValue("env"))
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": keys})
}

func (h *Handler) rotateSDKKey(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, apperr.NotFound("SDK key"))
		return
	}
	// The body is optional: {"expires_in": seconds the old key keeps working}.
	in := struct {
		ExpiresIn *int64 `json:"expires_in"`
	}{}
	if r.ContentLength != 0 && !h.decode(w, r, &in) {
		return
	}
	changeover := sdkkeys.DefaultChangeover
	if in.ExpiresIn != nil {
		if *in.ExpiresIn < 0 || *in.ExpiresIn > int64(sdkkeys.MaxChangeover.Seconds()) {
			h.fail(w, r, apperr.Invalid("expires_in", fmt.Sprintf("must be between 0 and %d seconds", int64(sdkkeys.MaxChangeover.Seconds()))))
			return
		}
		changeover = time.Duration(*in.ExpiresIn) * time.Second
	}
	rot, err := h.sdkKeys.Rotate(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"), id, changeover)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the plain key is in the body
	writeJSON(w, http.StatusCreated, rot)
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
	emergency, err := boolParam(r, "emergency", false)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if emergency && currentUser(r).Role != auth.RoleAdmin {
		h.fail(w, r, apperr.Forbidden("only admins can override in an emergency (SPEC §5)"))
		return
	}
	var in struct {
		Value            json.RawMessage `json:"value"`
		ExpectedRevision *int64          `json:"expected_revision"`
		Comment          string          `json:"comment"`
		Reason           string          `json:"reason"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	if in.ExpectedRevision == nil {
		h.fail(w, r, apperr.Invalid("expected_revision", "is required: send the revision you last saw"))
		return
	}
	// Each mode has its own why; one sent to the other mode would be lost.
	switch {
	case emergency && in.Comment != "":
		h.fail(w, r, apperr.Invalid("comment", "is for change requests; an emergency override takes reason"))
		return
	case !emergency && in.Reason != "":
		h.fail(w, r, apperr.Invalid("reason", "is only for an emergency override (emergency=true)"))
		return
	case emergency:
		h.overrideValue(w, r, in.Value, *in.ExpectedRevision, in.Reason)
		return
	}
	change, err := h.flags.SetValue(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"), r.PathValue("env"),
		in.Value, *in.ExpectedRevision, in.Comment)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	if change.Requested != nil {
		writeJSON(w, http.StatusAccepted, change.Requested)
		return
	}
	writeJSON(w, http.StatusOK, change.Applied)
}

// overrideValue is the emergency override; setValue has checked the caller
// is an admin.
func (h *Handler) overrideValue(w http.ResponseWriter, r *http.Request, value json.RawMessage, expectedRevision int64, reason string) {
	v, err := h.flags.OverrideValue(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"), r.PathValue("env"),
		value, expectedRevision, reason)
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
func listQuery(r *http.Request) (paging.Query, error) {
	limit, err := intParam(r, "limit", paging.DefaultLimit)
	return paging.Query{Limit: limit, Cursor: r.URL.Query().Get("cursor")}, err
}
