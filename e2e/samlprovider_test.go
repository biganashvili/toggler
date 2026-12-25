package e2e

import (
	"compress/flate"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"math/big"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/beevik/etree"
	"github.com/crewjam/saml"
	dsig "github.com/russellhaering/goxmldsig"
)

const (
	samlACS      = "http://localhost:8080/api/v1/sso/saml/acs"
	samlEntityID = "http://localhost:8080/api/v1/sso/saml"
	samlSSOURL   = "https://idp.example.com/sso?idpid=C01"

	persistent   = "urn:oasis:names:tc:SAML:2.0:nameid-format:persistent"
	unspecified  = "urn:oasis:names:tc:SAML:1.1:nameid-format:unspecified"
	emailAddress = "urn:oasis:names:tc:SAML:1.1:nameid-format:emailAddress"
)

// samlIDP is a small SAML identity provider. It writes and signs its own
// responses, so tests can bend any part of them.
type samlIDP struct {
	entityID string
	key      *rsa.PrivateKey
	cert     []byte // DER
}

func newSAMLIDP(t *testing.T, expires time.Time) *samlIDP {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "idp"},
		NotBefore: time.Now().Add(-1000 * day), NotAfter: expires,
	}
	cert, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return &samlIDP{entityID: "https://idp.example.com/metadata", key: key, cert: cert}
}

func (p *samlIDP) metadata() string {
	return fmt.Sprintf(`<?xml version="1.0"?>
<md:EntityDescriptor xmlns:md="urn:oasis:names:tc:SAML:2.0:metadata" entityID="%s">
 <md:IDPSSODescriptor WantAuthnRequestsSigned="false" protocolSupportEnumeration="urn:oasis:names:tc:SAML:2.0:protocol">
  <md:KeyDescriptor use="signing"><ds:KeyInfo xmlns:ds="http://www.w3.org/2000/09/xmldsig#"><ds:X509Data><ds:X509Certificate>
   %s
  </ds:X509Certificate></ds:X509Data></ds:KeyInfo></md:KeyDescriptor>
  <md:SingleSignOnService Binding="urn:oasis:names:tc:SAML:2.0:bindings:HTTP-Redirect" Location="%s"/>
 </md:IDPSSODescriptor>
</md:EntityDescriptor>`, p.entityID, base64.StdEncoding.EncodeToString(p.cert), samlSSOURL)
}

// samlUser is who logs in at the provider.
type samlUser struct {
	id, format string
	attributes map[string]string
}

func samlPerson(id, email string) samlUser {
	return samlUser{id, persistent, map[string]string{"email": email}}
}

// readRequest is the login request the browser brings to the provider.
func (p *samlIDP) readRequest(t *testing.T, location string) *saml.AuthnRequest {
	t.Helper()
	if !strings.HasPrefix(location, samlSSOURL+"&") {
		t.Fatalf("sent to %s, want %s", location, samlSSOURL)
	}
	u, err := url.Parse(location)
	if err != nil {
		t.Fatal(err)
	}
	deflated, err := base64.StdEncoding.DecodeString(u.Query().Get("SAMLRequest"))
	if err != nil {
		t.Fatal(err)
	}
	raw, err := io.ReadAll(flate.NewReader(strings.NewReader(string(deflated))))
	if err != nil {
		t.Fatal(err)
	}
	var req saml.AuthnRequest
	if err := xml.Unmarshal(raw, &req); err != nil {
		t.Fatal(err)
	}
	if req.ID == "" || req.Issuer.Value != samlEntityID || req.AssertionConsumerServiceURL != samlACS {
		t.Fatalf("request %s, want one from %s with an ID, to answer at %s", raw, samlEntityID, samlACS)
	}
	return &req
}

// answer is a response to the request requestID, for bend to change before
// it is signed.
func (p *samlIDP) answer(requestID string, who samlUser) *saml.Response {
	now := time.Now().UTC()
	a := &saml.Assertion{
		ID: "a-" + strings.ToLower(rand.Text()), Version: "2.0", IssueInstant: now, Issuer: saml.Issuer{Value: p.entityID},
		Subject: &saml.Subject{
			NameID: &saml.NameID{Format: who.format, Value: who.id},
			SubjectConfirmations: []saml.SubjectConfirmation{{
				Method: "urn:oasis:names:tc:SAML:2.0:cm:bearer",
				SubjectConfirmationData: &saml.SubjectConfirmationData{
					InResponseTo: requestID, Recipient: samlACS, NotOnOrAfter: now.Add(5 * time.Minute),
				},
			}},
		},
		Conditions: &saml.Conditions{
			NotBefore: now.Add(-time.Minute), NotOnOrAfter: now.Add(5 * time.Minute),
			AudienceRestrictions: []saml.AudienceRestriction{{Audience: saml.Audience{Value: samlEntityID}}},
		},
		AuthnStatements: []saml.AuthnStatement{{AuthnInstant: now, AuthnContext: saml.AuthnContext{
			AuthnContextClassRef: &saml.AuthnContextClassRef{Value: "urn:oasis:names:tc:SAML:2.0:ac:classes:Password"},
		}}},
	}
	var attrs []saml.Attribute
	for k, v := range who.attributes {
		attrs = append(attrs, saml.Attribute{Name: k, Values: []saml.AttributeValue{{Type: "xs:string", Value: v}}})
	}
	if attrs != nil {
		a.AttributeStatements = []saml.AttributeStatement{{Attributes: attrs}}
	}
	return &saml.Response{
		ID: "r-" + strings.ToLower(rand.Text()), Version: "2.0", IssueInstant: now, InResponseTo: requestID, Destination: samlACS,
		Issuer:    &saml.Issuer{Value: p.entityID},
		Status:    saml.Status{StatusCode: saml.StatusCode{Value: saml.StatusSuccess}},
		Assertion: a,
	}
}

func (p *samlIDP) signature(t *testing.T, el *etree.Element) *etree.Element {
	t.Helper()
	ctx, err := dsig.NewSigningContext(p.key, [][]byte{p.cert})
	if err != nil {
		t.Fatal(err)
	}
	ctx.Canonicalizer = dsig.MakeC14N10ExclusiveCanonicalizerWithPrefixList("")
	if err := ctx.SetSignatureMethod(dsig.RSASHA256SignatureMethod); err != nil {
		t.Fatal(err)
	}
	signed, err := ctx.SignEnveloped(el)
	if err != nil {
		t.Fatal(err)
	}
	children := signed.ChildElements()
	return children[len(children)-1]
}

// signAssertion signs the assertion alone, as most providers do.
func (p *samlIDP) signAssertion(t *testing.T, r *saml.Response) string {
	t.Helper()
	r.Assertion.Signature = p.signature(t, r.Assertion.Element())
	return responseXML(t, r)
}

// signResponse signs the response as a whole.
func (p *samlIDP) signResponse(t *testing.T, r *saml.Response) string {
	t.Helper()
	r.Signature = p.signature(t, r.Element())
	return responseXML(t, r)
}

func responseXML(t *testing.T, r *saml.Response) string {
	t.Helper()
	doc := etree.NewDocument()
	doc.SetRoot(r.Element())
	s, err := doc.WriteToString()
	if err != nil {
		t.Fatal(err)
	}
	return s
}
