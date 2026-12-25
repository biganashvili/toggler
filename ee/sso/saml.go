package sso

import (
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/auth"
	"github.com/crewjam/saml"
	"github.com/crewjam/saml/samlsp"
)

// samlIssuerPrefix sets SAML accounts apart from OpenID Connect ones: a
// provider that speaks both may use one name for both, yet number its
// accounts differently in each.
const samlIssuerPrefix = "saml:"

// errNoAccountID means a login didn't say which account it is for in a way
// that stays the same and is never given to someone else.
var errNoAccountID = errors.New("the provider sent no permanent account ID")

// emailAttributes are the names providers send the email address under, in
// the order they are looked for.
var emailAttributes = []string{
	"email", "mail", "emailAddress",
	"urn:oid:0.9.2342.19200300.100.1.3",
	"http://schemas.xmlsoap.org/ws/2005/05/identity/claims/emailaddress",
}

// metadata is what the server needs of a SAML provider's metadata.
type metadata struct {
	entity       *saml.EntityDescriptor
	ssoURL       string
	certificates []*x509.Certificate // that it signs with
}

// parseMetadata reads a provider's metadata. Its error is for the admin.
func parseMetadata(raw string) (*metadata, error) {
	entity, err := samlsp.ParseMetadata([]byte(raw))
	if err != nil {
		return nil, errors.New("is not the metadata XML of one SAML identity provider")
	}
	m := &metadata{entity: entity}
	if entity.EntityID == "" {
		return nil, errors.New("names no entity ID")
	}
	sp := saml.ServiceProvider{IDPMetadata: entity}
	m.ssoURL = sp.GetSSOBindingLocation(saml.HTTPRedirectBinding)
	if m.ssoURL == "" {
		return nil, errors.New("has no single sign-on address for the HTTP-Redirect binding")
	}
	if u, err := url.Parse(m.ssoURL); err != nil || !secureURL(u) {
		return nil, errors.New("has a single sign-on address that is not https")
	}
	for _, d := range entity.IDPSSODescriptors {
		for _, k := range d.KeyDescriptors {
			if k.Use != "" && k.Use != "signing" {
				continue
			}
			for _, c := range k.KeyInfo.X509Data.X509Certificates {
				der, err := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(c.Data), ""))
				if err != nil {
					return nil, errors.New("has a signing certificate that can't be read")
				}
				cert, err := x509.ParseCertificate(der)
				if err != nil {
					return nil, errors.New("has a signing certificate that can't be read")
				}
				m.certificates = append(m.certificates, cert)
			}
		}
	}
	if len(m.certificates) == 0 {
		return nil, errors.New("has no signing certificate")
	}
	return m, nil
}

// validUntil is when the last signing certificate expires, and with it
// every login.
func (m *metadata) validUntil() time.Time {
	var last time.Time
	for _, c := range m.certificates {
		if c.NotAfter.After(last) {
			last = c.NotAfter
		}
	}
	return last.UTC()
}

func (m *metadata) fingerprints() []string {
	var out []string
	for _, c := range m.certificates {
		sum := sha256.Sum256(c.Raw)
		out = append(out, hex.EncodeToString(sum[:]))
	}
	return out
}

// serviceProvider is this server as p sees it. Requests are not signed, and
// a response must be one to a request made here (no logins started at the
// provider), signed as a whole or in its assertion, and not used before.
func serviceProvider(p *SAMLProvider, m *metadata, entityID string, acs *url.URL, used saml.AssertionReplayCache) *saml.ServiceProvider {
	sp := &saml.ServiceProvider{
		EntityID: entityID, AcsURL: *acs, IDPMetadata: m.entity,
		AuthnNameIDFormat:    saml.PersistentNameIDFormat,
		RejectSHA1Signatures: true,
		ReplayCache:          used,
	}
	if p.SubjectAttribute != "" {
		// Any NameID will do, but some providers want that spelled out.
		sp.AuthnNameIDFormat, sp.SendUnspecifiedNameIDFormat = saml.UnspecifiedNameIDFormat, true
	}
	return sp
}

// samlRequest starts a login: the request's ID and where to send the browser.
func samlRequest(sp *saml.ServiceProvider, ssoURL string) (id, location string, err error) {
	req, err := sp.MakeAuthenticationRequest(ssoURL, saml.HTTPRedirectBinding, saml.HTTPPostBinding)
	if err != nil {
		return "", "", err
	}
	u, err := req.Redirect("", sp)
	if err != nil {
		return "", "", err
	}
	return req.ID, u.String(), nil
}

// samlResponse checks the response to the request requestID, as posted by
// the browser, and returns its assertion.
func samlResponse(sp *saml.ServiceProvider, posted, requestID string) (*saml.Assertion, error) {
	raw, err := base64.StdEncoding.DecodeString(posted)
	if err != nil || len(raw) == 0 {
		return nil, errors.New("no SAML response was posted")
	}
	a, err := sp.ParseXMLResponse(raw, []string{requestID}, sp.AcsURL)
	var invalid *saml.InvalidResponseError
	if errors.As(err, &invalid) {
		err = invalid.PrivateErr // the reason, which Error() leaves out
	}
	if err != nil {
		return nil, fmt.Errorf("checking the SAML response: %w", err)
	}
	return a, nil
}

// samlIdentity is who a checked assertion says is logging in.
func samlIdentity(p *SAMLProvider, a *saml.Assertion) (auth.ExternalIdentity, error) {
	id := auth.ExternalIdentity{Issuer: samlIssuerPrefix + a.Issuer.Value, EmailVerified: p.TrustEmails}
	var name saml.NameID
	if a.Subject != nil && a.Subject.NameID != nil {
		name = *a.Subject.NameID
	}
	name.Value = strings.TrimSpace(name.Value)

	for _, n := range emailAttributes {
		if id.Email, _ = attribute(a, n); id.Email != "" {
			break
		}
	}
	if id.Email == "" && name.Format == string(saml.EmailAddressNameIDFormat) {
		id.Email = name.Value
	}
	// SAML has no standard for this, but a provider that does say decides.
	if v, sent := attribute(a, "email_verified"); sent {
		id.EmailVerified = strings.EqualFold(v, "true")
	}

	if p.SubjectAttribute != "" {
		id.Subject, _ = attribute(a, p.SubjectAttribute)
	} else if name.Format == string(saml.PersistentNameIDFormat) {
		id.Subject = name.Value
	}
	switch {
	case id.Subject == "" && p.SubjectAttribute != "":
		return id, fmt.Errorf("%w: it must send the attribute %q with one value", errNoAccountID, p.SubjectAttribute)
	case id.Subject == "":
		return id, fmt.Errorf("%w: its NameID has the format %q, not persistent, and no account ID attribute is set", errNoAccountID, name.Format)
	case strings.EqualFold(id.Subject, id.Email):
		// Whatever it is labelled, it can pass to someone else.
		return id, fmt.Errorf("%w: it sent the email address as the ID", errNoAccountID)
	}
	return id, nil
}

// attribute is the value of the attribute called name, or "" unless it has
// exactly one, and whether it was sent at all.
func attribute(a *saml.Assertion, name string) (value string, sent bool) {
	var values []string
	for _, s := range a.AttributeStatements {
		for _, at := range s.Attributes {
			if at.Name != name {
				continue
			}
			sent = true
			for _, v := range at.Values {
				values = append(values, strings.TrimSpace(v.Value))
			}
		}
	}
	if len(values) != 1 {
		return "", sent
	}
	return values[0], sent
}

// usedAssertions is the assertions already used, shared by every server
// copy, for the length of one request.
type usedAssertions struct {
	ctx   context.Context
	store *samlStore
}

func (u usedAssertions) Consume(id string, expiresAt time.Time) error {
	return u.store.use(u.ctx, id, expiresAt)
}
