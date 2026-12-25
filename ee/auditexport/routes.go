// Package auditexport is a paid feature (PLAN P6): it streams audit events to
// a company's monitoring and security tools, downloads them as files, and
// deletes those older than the retention policy (ADR-0018). See ../LICENSE.
package auditexport

import (
	"context"
	"net/http"

	"github.com/biganashvili/toggler/internal/api"
	"github.com/biganashvili/toggler/internal/app"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/license"
)

const (
	downloadPath  = "/api/v1/audit/export"
	streamPath    = "/api/v1/audit/export/stream"
	retentionPath = "/api/v1/audit/retention"
)

// Extension adds audit export and retention to the server.
func Extension(d app.Deps, host *api.Host) {
	s := &store{pool: d.Pool, tenant: d.Tenant}
	writable := func(ctx context.Context) (bool, error) { return host.Writable(ctx, license.AuditExport) }
	h := &handler{
		host: host, store: s, log: audit.NewLog(d.Pool, d.Tenant),
		streamer: &streamer{store: s, writable: writable, logger: d.Logger, hostname: d.PublicURL.Hostname(), wake: make(chan struct{}, 1)},
		retainer: &retainer{store: s, writable: writable, logger: d.Logger, wake: make(chan struct{}, 1)},
	}
	host.HandleAdmin("GET "+downloadPath, h.download)
	host.HandleAdmin("GET "+streamPath, h.getStream)
	host.HandleAdmin("PUT "+streamPath, h.putStream)
	host.HandleAdmin("DELETE "+streamPath, h.deleteStream)
	host.HandleAdmin("GET "+retentionPath, h.getRetention)
	host.HandleAdmin("PUT "+retentionPath, h.putRetention)
	host.HandleAdmin("DELETE "+retentionPath, h.deleteRetention)
	d.Background(h.streamer.run)
	d.Background(h.retainer.run)
}

type handler struct {
	host     *api.Host
	store    *store
	log      *audit.Log
	streamer *streamer
	retainer *retainer
}

type streamView struct {
	Stream *stream `json:"stream"`
}

type retentionView struct {
	Days *int `json:"days"`
}

func (h *handler) getStream(w http.ResponseWriter, r *http.Request) {
	s, err := h.store.stream(r.Context())
	h.host.Respond(w, r, http.StatusOK, streamView{s}, err)
}

func (h *handler) putStream(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL    string  `json:"url"`
		Secret *string `json:"secret"`
	}
	if !h.host.Decode(w, r, &in) {
		return
	}
	s, err := h.store.setStream(r.Context(), h.host.Actor(r), in.URL, in.Secret)
	if err == nil {
		wake(h.streamer.wake)
	}
	h.host.Respond(w, r, http.StatusOK, streamView{s}, err)
}

func (h *handler) deleteStream(w http.ResponseWriter, r *http.Request) {
	h.host.Done(w, r, h.store.removeStream(r.Context(), h.host.Actor(r)))
}

func (h *handler) getRetention(w http.ResponseWriter, r *http.Request) {
	days, err := h.store.retention(r.Context())
	h.host.Respond(w, r, http.StatusOK, retentionView{days}, err)
}

func (h *handler) putRetention(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Days int `json:"days"`
	}
	if !h.host.Decode(w, r, &in) {
		return
	}
	err := h.store.setRetention(r.Context(), h.host.Actor(r), in.Days)
	if err == nil {
		wake(h.retainer.wake)
	}
	h.host.Respond(w, r, http.StatusOK, retentionView{&in.Days}, err)
}

func (h *handler) deleteRetention(w http.ResponseWriter, r *http.Request) {
	h.host.Done(w, r, h.store.removeRetention(r.Context(), h.host.Actor(r)))
}

// wake makes the worker listening on c run now, if it isn't about to.
func wake(c chan struct{}) {
	select {
	case c <- struct{}{}:
	default:
	}
}
