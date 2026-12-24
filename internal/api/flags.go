package api

import (
	"context"
	"encoding/json"
	"net/http"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/flags"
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
	h.respond(w, r, http.StatusCreated, f, err)
}

func (h *Handler) listFlags(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	fq := flags.FlagQuery{
		Archived:  q.bool("archived", false),
		Query:     q.page(),
		Search:    q.str("search"),
		StaleDays: q.int("stale_days", flags.DefaultStaleDays),
	}
	if q.has("stale") {
		stale := q.bool("stale", false)
		fq.Stale = &stale
	}
	if q.err != nil {
		h.fail(w, r, q.err)
		return
	}
	page, err := h.flags.ListFlags(r.Context(), r.PathValue("project"), fq)
	h.respond(w, r, http.StatusOK, page, err)
}

func (h *Handler) getFlag(w http.ResponseWriter, r *http.Request) {
	f, err := h.flags.GetFlag(r.Context(), r.PathValue("project"), r.PathValue("flag"))
	h.respond(w, r, http.StatusOK, f, err)
}

func (h *Handler) flagUsage(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	days := q.int("days", flags.DefaultUsageDays)
	if q.err != nil {
		h.fail(w, r, q.err)
		return
	}
	u, err := h.flags.FlagUsage(r.Context(), r.PathValue("project"), r.PathValue("flag"), days)
	h.respond(w, r, http.StatusOK, u, err)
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
	h.respond(w, r, http.StatusOK, f, err)
}

func (h *Handler) deleteFlag(w http.ResponseWriter, r *http.Request) {
	h.done(w, r, h.flags.DeleteFlag(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag")))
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
	respondChange(h, w, r, c, err)
}

func (h *Handler) setValue(w http.ResponseWriter, r *http.Request) {
	q := readQuery(r)
	emergency := q.bool("emergency", false)
	if q.err != nil {
		h.fail(w, r, q.err)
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
	c, err := h.flags.SetValue(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"), r.PathValue("env"),
		in.Value, *in.ExpectedRevision, in.Comment)
	respondChange(h, w, r, c, err)
}

// overrideValue is the emergency override; setValue has checked the caller
// is an admin.
func (h *Handler) overrideValue(w http.ResponseWriter, r *http.Request, value json.RawMessage, expectedRevision int64, reason string) {
	v, err := h.flags.OverrideValue(r.Context(), actor(r), r.PathValue("project"), r.PathValue("flag"), r.PathValue("env"),
		value, expectedRevision, reason)
	h.respond(w, r, http.StatusOK, v, err)
}
