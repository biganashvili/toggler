package sso

import (
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"github.com/biganashvili/toggler/internal/api"
	"github.com/biganashvili/toggler/internal/app"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/license"
)

const (
	callbackPath  = "/api/v1/sso/oidc/callback"
	attemptCookie = "toggler_sso"
	attemptTTL    = 10 * time.Minute // to finish logging in at the provider
)

// Extension adds single sign-on to the API.
func Extension(d app.Deps, host *api.Host) {
	c := newClient()
	h := &handler{
		host: host, client: c, auth: d.Auth, publicURL: d.PublicURL, logger: d.Logger,
		store: &store{pool: d.Pool, tenant: d.Tenant, logger: d.Logger, discover: c.discover},
		saml:  &samlStore{pool: d.Pool, tenant: d.Tenant},
	}
	host.HandlePublic("GET /api/v1/sso", h.options)
	host.HandleAdmin("GET /api/v1/sso/oidc", h.get)
	host.HandleAdmin("PUT /api/v1/sso/oidc", h.put)
	host.HandleAdmin("DELETE /api/v1/sso/oidc", h.remove)
	host.HandlePublic("GET /api/v1/sso/oidc/login", h.login)
	host.HandlePublic("GET "+callbackPath, h.callback)
	host.HandleAdmin("GET "+samlPath, h.getSAML)
	host.HandleAdmin("PUT "+samlPath, h.putSAML)
	host.HandleAdmin("DELETE "+samlPath, h.removeSAML)
	host.HandlePublic("GET "+samlPath+"/login", h.loginSAML)
	host.HandleUngatedWrite("POST "+acsPath, h.acs)
}

type handler struct {
	host      *api.Host
	client    *client
	store     *store
	saml      *samlStore
	auth      *auth.Service
	publicURL *url.URL
	logger    *slog.Logger
}

// options tells the login page which ways to log in to offer.
func (h *handler) options(w http.ResponseWriter, r *http.Request) {
	type button struct {
		Name string `json:"name"`
	}
	var oidc, saml *button
	p, err := h.store.get(r.Context())
	if p != nil {
		oidc = &button{p.Name}
	}
	if err == nil {
		var sp *SAMLProvider
		if sp, err = h.saml.get(r.Context()); sp != nil {
			saml = &button{sp.Name}
		}
	}
	h.host.Respond(w, r, http.StatusOK, map[string]any{"oidc": oidc, "saml": saml}, err)
}

// view is the provider as admins see it, with the address to register there.
type view struct {
	Provider    *Provider `json:"provider"`
	RedirectURL string    `json:"redirect_url"`
}

func (h *handler) redirectURL() string { return h.publicURL.JoinPath(callbackPath).String() }

func (h *handler) get(w http.ResponseWriter, r *http.Request) {
	p, err := h.store.get(r.Context())
	h.host.Respond(w, r, http.StatusOK, view{p, h.redirectURL()}, err)
}

func (h *handler) put(w http.ResponseWriter, r *http.Request) {
	var in ProviderEdit
	if !h.host.Decode(w, r, &in) {
		return
	}
	p, err := h.store.put(r.Context(), h.host.Actor(r), in)
	h.host.Respond(w, r, http.StatusOK, view{p, h.redirectURL()}, err)
}

func (h *handler) remove(w http.ResponseWriter, r *http.Request) {
	h.host.Done(w, r, h.store.remove(r.Context(), h.host.Actor(r)))
}

// login sends the browser to the provider.
func (h *handler) login(w http.ResponseWriter, r *http.Request) {
	p, err := h.store.get(r.Context())
	if err != nil {
		h.failed(w, r, "failed", err)
		return
	}
	if p == nil {
		h.failed(w, r, "not_configured", nil)
		return
	}
	e, err := h.client.endpoint(r.Context(), p.Issuer)
	if err != nil {
		h.failed(w, r, "unreachable", err)
		return
	}
	a := newAttempt()
	h.setAttempt(w, a.encode(), int(attemptTTL.Seconds()))
	redirect(w, r, e.authURL(p, h.redirectURL(), a))
}

// callback finishes a login: the provider sends the browser back here.
// Every outcome is a redirect to the UI, as a person is looking.
func (h *handler) callback(w http.ResponseWriter, r *http.Request) {
	if !h.host.AllowSignIn(w, r) {
		return
	}
	cookie, err := r.Cookie(attemptCookie)
	h.setAttempt(w, "", -1) // one try each
	q := r.URL.Query()
	var a attempt
	ok := err == nil
	if ok {
		a, ok = decodeAttempt(cookie.Value)
	}
	// Without this check, a link could log someone in as somebody else.
	if !ok || !same(a.State, q.Get("state")) {
		h.failed(w, r, "expired", nil)
		return
	}
	if code := q.Get("error"); code != "" {
		h.failed(w, r, "denied", errors.New("the provider answered: "+code+" "+q.Get("error_description")))
		return
	}
	p, err := h.store.get(r.Context())
	if err != nil {
		h.failed(w, r, "failed", err)
		return
	}
	if p == nil {
		h.failed(w, r, "not_configured", nil)
		return
	}
	e, err := h.client.endpoint(r.Context(), p.Issuer)
	if err != nil {
		h.failed(w, r, "unreachable", err)
		return
	}
	id, err := h.client.redeem(r.Context(), e, p, h.redirectURL(), q.Get("code"), a)
	if err != nil {
		h.failed(w, r, "failed", err)
		return
	}
	h.enter(w, r, id)
}

// enter logs in whoever a provider says id is, by the account rules every
// protocol shares (ADR-0015).
func (h *handler) enter(w http.ResponseWriter, r *http.Request, id auth.ExternalIdentity) {
	// Once the license is read-only, users already linked still get in, and
	// nothing new is written (ADR-0009).
	writable, err := h.host.Writable(r.Context(), license.SSO)
	if err != nil {
		h.failed(w, r, "failed", err)
		return
	}
	_, sess, err := h.auth.ExternalLogin(r.Context(), id, writable)
	if err != nil {
		h.failed(w, r, reason(err), err)
		return
	}
	h.host.StartSession(w, sess)
	redirect(w, r, h.publicURL.JoinPath("/").String())
}

// reason is the code the login page explains err by.
func reason(err error) string {
	switch {
	case errors.Is(err, auth.ErrEmailNotVerified):
		return "email_not_verified"
	case errors.Is(err, auth.ErrDisabled):
		return "disabled"
	case errors.Is(err, auth.ErrOtherIdentity):
		return "other_identity"
	case errors.Is(err, auth.ErrLinkingOff):
		return "read_only"
	default:
		return "failed"
	}
}

// failed sends the browser back to the login page with a reason code; what
// went wrong goes in the log.
func (h *handler) failed(w http.ResponseWriter, r *http.Request, reason string, err error) {
	h.logger.Warn("single sign-on failed", "reason", reason, "err", err)
	u := h.publicURL.JoinPath("/")
	u.RawQuery = url.Values{"sso_error": {reason}}.Encode()
	redirect(w, r, u.String())
}

func redirect(w http.ResponseWriter, r *http.Request, to string) {
	w.Header().Set("Cache-Control", "no-store")
	http.Redirect(w, r, to, http.StatusFound)
}

// setAttempt sets the login attempt's cookie, or clears it with maxAge -1.
// It is Lax, not Strict, to come along when the provider sends the browser back.
func (h *handler) setAttempt(w http.ResponseWriter, value string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: attemptCookie, Value: value, Path: "/api/v1/sso", MaxAge: maxAge,
		HttpOnly: true, Secure: h.host.SecureCookies(), SameSite: http.SameSiteLaxMode,
	})
}
