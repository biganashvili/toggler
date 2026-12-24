package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/google/uuid"
)

// Everyone manages their own API tokens; no one sees anyone else's.

func (h *Handler) listTokens(w http.ResponseWriter, r *http.Request) {
	tokens, err := h.auth.ListTokens(r.Context(), currentUser(r).ID)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": tokens})
}

func (h *Handler) createToken(w http.ResponseWriter, r *http.Request) {
	// A token can't mint tokens: otherwise a short-lived or leaked token
	// could make itself a successor that outlives its revocation or expiry.
	if _, ok := currentToken(r); ok {
		h.fail(w, r, apperr.Forbidden("an API token can't create API tokens; sign in to create one"))
		return
	}
	var in struct {
		Name      string `json:"name"`
		ExpiresIn *int64 `json:"expires_in"` // seconds; omitted or null: never expires
	}
	if !h.decode(w, r, &in) {
		return
	}
	var lifetime *time.Duration
	if in.ExpiresIn != nil {
		max := int64(auth.MaxTokenLifetime.Seconds())
		if *in.ExpiresIn < 1 || *in.ExpiresIn > max {
			h.fail(w, r, apperr.Invalid("expires_in", fmt.Sprintf("must be between 1 and %d seconds", max)))
			return
		}
		d := time.Duration(*in.ExpiresIn) * time.Second
		lifetime = &d
	}
	t, err := h.auth.CreateToken(r.Context(), actor(r), in.Name, lifetime)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	w.Header().Set("Cache-Control", "no-store") // the plain token is in the body
	writeJSON(w, http.StatusCreated, t)
}

func (h *Handler) revokeToken(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		h.fail(w, r, apperr.NotFound("API token"))
		return
	}
	if err := h.auth.RevokeToken(r.Context(), actor(r), id); err != nil {
		h.fail(w, r, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
