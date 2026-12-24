package api

import (
	"fmt"
	"net/http"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/sdkkeys"
)

func (h *Handler) createSDKKey(w http.ResponseWriter, r *http.Request) {
	k, err := h.sdkKeys.Create(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"))
	h.respondSecret(w, r, http.StatusCreated, k, err) // the plain key is in the body
}

func (h *Handler) listSDKKeys(w http.ResponseWriter, r *http.Request) {
	keys, err := h.sdkKeys.List(r.Context(), r.PathValue("project"), r.PathValue("env"))
	h.respond(w, r, http.StatusOK, map[string]any{"items": keys}, err)
}

func (h *Handler) rotateSDKKey(w http.ResponseWriter, r *http.Request) {
	id, ok := h.pathID(w, r, "SDK key")
	if !ok {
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
	h.respondSecret(w, r, http.StatusCreated, rot, err) // the plain key is in the body
}

func (h *Handler) revokeSDKKey(w http.ResponseWriter, r *http.Request) {
	id, ok := h.pathID(w, r, "SDK key")
	if !ok {
		return
	}
	h.done(w, r, h.sdkKeys.Revoke(r.Context(), actor(r), r.PathValue("project"), r.PathValue("env"), id))
}
