package sso

import (
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"time"

	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/crewjam/saml"
)

const (
	samlPath      = "/api/v1/sso/saml" // also names this server to the provider
	acsPath       = samlPath + "/acs"  // the assertion consumer service: where responses are posted
	samlCookie    = "toggler_saml"
	maxACSRequest = 1 << 20
)

var errNeedsHTTPS = errors.New("SAML needs PUBLIC_URL to start with https://")

// samlProviderView is the provider as admins see it.
type samlProviderView struct {
	Name                  string    `json:"name"`
	EntityID              string    `json:"entity_id"`
	SSOURL                string    `json:"sso_url"`
	CertificateValidUntil time.Time `json:"certificate_valid_until"`
	SubjectAttribute      string    `json:"subject_attribute"`
	TrustEmails           bool      `json:"trust_emails"`
	UpdatedAt             time.Time `json:"updated_at"`
}

// samlView adds what to register at the provider.
type samlView struct {
	Provider   *samlProviderView `json:"provider"`
	ACSURL     string            `json:"acs_url"`
	SPEntityID string            `json:"sp_entity_id"`
}

func (h *handler) acsURL() *url.URL      { return h.publicURL.JoinPath(acsPath) }
func (h *handler) spEntityID() string    { return h.publicURL.JoinPath(samlPath).String() }
func (h *handler) samlCookieWorks() bool { return h.host.SecureCookies() }

func (h *handler) viewSAML(p *SAMLProvider) (samlView, error) {
	v := samlView{ACSURL: h.acsURL().String(), SPEntityID: h.spEntityID()}
	if p == nil {
		return v, nil
	}
	m, err := parseMetadata(p.Metadata)
	if err != nil {
		return v, fmt.Errorf("the stored SAML metadata %w", err)
	}
	v.Provider = &samlProviderView{
		Name: p.Name, EntityID: m.entity.EntityID, SSOURL: m.ssoURL, CertificateValidUntil: m.validUntil(),
		SubjectAttribute: p.SubjectAttribute, TrustEmails: p.TrustEmails, UpdatedAt: p.UpdatedAt,
	}
	return v, nil
}

func (h *handler) getSAML(w http.ResponseWriter, r *http.Request) {
	var v samlView
	p, err := h.saml.get(r.Context())
	if err == nil {
		v, err = h.viewSAML(p)
	}
	h.host.Respond(w, r, http.StatusOK, v, err)
}

func (h *handler) putSAML(w http.ResponseWriter, r *http.Request) {
	var in SAMLProviderEdit
	if !h.host.Decode(w, r, &in) {
		return
	}
	if !h.samlCookieWorks() {
		h.host.Respond(w, r, http.StatusOK, nil, apperr.Conflict("%s", errNeedsHTTPS))
		return
	}
	var v samlView
	p, err := h.saml.put(r.Context(), h.host.Actor(r), in)
	if err == nil {
		v, err = h.viewSAML(p)
	}
	h.host.Respond(w, r, http.StatusOK, v, err)
}

func (h *handler) removeSAML(w http.ResponseWriter, r *http.Request) {
	h.host.Done(w, r, h.saml.remove(r.Context(), h.host.Actor(r)))
}

// samlSetup reads the provider and builds this server's side of it. If it
// can't, it sends the browser away and returns false.
func (h *handler) samlSetup(w http.ResponseWriter, r *http.Request) (*SAMLProvider, *metadata, *saml.ServiceProvider, bool) {
	p, err := h.saml.get(r.Context())
	if err != nil {
		h.failed(w, r, "failed", err)
		return nil, nil, nil, false
	}
	if p == nil {
		h.failed(w, r, "not_configured", nil)
		return nil, nil, nil, false
	}
	m, err := parseMetadata(p.Metadata)
	if err != nil {
		h.failed(w, r, "failed", fmt.Errorf("the stored SAML metadata %w", err))
		return nil, nil, nil, false
	}
	return p, m, serviceProvider(p, m, h.spEntityID(), h.acsURL(), usedAssertions{r.Context(), h.saml}), true
}

// loginSAML sends the browser to the SAML provider.
func (h *handler) loginSAML(w http.ResponseWriter, r *http.Request) {
	_, m, sp, ok := h.samlSetup(w, r)
	if !ok {
		return
	}
	if !h.samlCookieWorks() { // PUBLIC_URL has changed since the provider was set
		h.failed(w, r, "failed", errNeedsHTTPS)
		return
	}
	id, location, err := samlRequest(sp, m.ssoURL)
	if err != nil {
		h.failed(w, r, "failed", err)
		return
	}
	setSAMLCookie(w, id, int(attemptTTL.Seconds()))
	redirect(w, r, location)
}

// acs finishes a SAML login: the provider has the browser post its response
// here. Every outcome is a redirect to the UI, as a person is looking.
func (h *handler) acs(w http.ResponseWriter, r *http.Request) {
	if !h.host.AllowSignIn(w, r) {
		return
	}
	cookie, err := r.Cookie(samlCookie)
	setSAMLCookie(w, "", -1) // one try each
	// Only the browser that started a login may finish it. Otherwise a page
	// could log its visitor in as somebody else.
	if err != nil || cookie.Value == "" {
		h.failed(w, r, "expired", nil)
		return
	}
	p, _, sp, ok := h.samlSetup(w, r)
	if !ok {
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxACSRequest)
	if err := r.ParseForm(); err != nil {
		h.failed(w, r, "failed", fmt.Errorf("reading the posted form: %w", err))
		return
	}
	a, err := samlResponse(sp, r.PostForm.Get("SAMLResponse"), cookie.Value)
	if err != nil {
		h.failed(w, r, samlReason(err), err)
		return
	}
	id, err := samlIdentity(p, a)
	if err != nil {
		h.failed(w, r, samlReason(err), err)
		return
	}
	h.enter(w, r, id)
}

// samlReason is the code the login page explains err by.
func samlReason(err error) string {
	var refused saml.ErrBadStatus
	switch {
	case errors.As(err, &refused):
		return "denied"
	case errors.Is(err, saml.ErrRequestIDMismatch):
		return "expired"
	case errors.Is(err, errNoAccountID):
		return "no_account_id"
	default:
		return "failed"
	}
}

// setSAMLCookie remembers the request a login started with, or forgets it
// with maxAge -1. The provider's page posts the response here, and browsers
// send cookies along with another site's post only if they are
// SameSite=None, which must also be Secure. The response is signed and names
// the request, so the cookie need not be secret or signed.
func setSAMLCookie(w http.ResponseWriter, requestID string, maxAge int) {
	http.SetCookie(w, &http.Cookie{
		Name: samlCookie, Value: requestID, Path: samlPath, MaxAge: maxAge,
		HttpOnly: true, Secure: true, SameSite: http.SameSiteNoneMode,
	})
}
