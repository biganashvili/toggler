package sso

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"time"

	"github.com/biganashvili/toggler/internal/auth"
	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const (
	discoveryTTL    = time.Hour        // how long a provider's configuration is reused
	providerTimeout = 10 * time.Second // the limit for one request to a provider
)

// endpoint is what a provider's discovery document says. Its signing keys
// are fetched, and refetched when they rotate, as tokens need them.
type endpoint struct {
	provider  *oidc.Provider
	authStyle oauth2.AuthStyle
}

// client talks to identity providers.
type client struct {
	http *http.Client

	mu     sync.Mutex
	issuer string // the one cached
	cached *endpoint
	until  time.Time
}

func newClient() *client { return &client{http: &http.Client{Timeout: providerTimeout}} }

// discover fetches the issuer's configuration.
func (c *client) discover(ctx context.Context, issuer string) (*endpoint, error) {
	p, err := oidc.NewProvider(oidc.ClientContext(ctx, c.http), issuer)
	if err != nil {
		return nil, err
	}
	var doc struct {
		AuthMethods []string `json:"token_endpoint_auth_methods_supported"`
		JWKS        string   `json:"jwks_uri"`
	}
	if err := p.Claims(&doc); err != nil {
		return nil, err
	}
	if p.Endpoint().AuthURL == "" || p.Endpoint().TokenURL == "" || doc.JWKS == "" {
		return nil, errors.New("the configuration lacks an authorization, token or key endpoint")
	}
	e := &endpoint{provider: p, authStyle: oauth2.AuthStyleInHeader}
	// Basic is the default when the provider doesn't say. Trying both would
	// spend the one-time code on the first.
	if len(doc.AuthMethods) > 0 && !slices.Contains(doc.AuthMethods, "client_secret_basic") {
		e.authStyle = oauth2.AuthStyleInParams
	}
	return e, nil
}

// endpoint is discover, reusing a recent answer.
func (c *client) endpoint(ctx context.Context, issuer string) (*endpoint, error) {
	c.mu.Lock()
	if c.issuer == issuer && time.Now().Before(c.until) {
		defer c.mu.Unlock()
		return c.cached, nil
	}
	c.mu.Unlock()
	e, err := c.discover(ctx, issuer)
	if err != nil {
		return nil, err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.issuer, c.cached, c.until = issuer, e, time.Now().Add(discoveryTTL)
	return e, nil
}

func (e *endpoint) config(p *Provider, redirectURL string) *oauth2.Config {
	ep := e.provider.Endpoint()
	ep.AuthStyle = e.authStyle
	return &oauth2.Config{
		ClientID: p.ClientID, ClientSecret: p.Secret, Endpoint: ep, RedirectURL: redirectURL,
		Scopes: []string{oidc.ScopeOpenID, "email"},
	}
}

// attempt ties the browser that started a login to the one that finishes
// it. It lives in a cookie, so any server copy can finish the login.
type attempt struct {
	State    string `json:"s"` // comes back in the callback's address
	Nonce    string `json:"n"` // comes back inside the ID token
	Verifier string `json:"v"` // proves to the provider that we started it (PKCE)
}

func newAttempt() attempt {
	return attempt{State: rand.Text(), Nonce: rand.Text(), Verifier: oauth2.GenerateVerifier()}
}

func (a attempt) encode() string {
	b, _ := json.Marshal(a) // strings always marshal
	return base64.RawURLEncoding.EncodeToString(b)
}

func decodeAttempt(s string) (attempt, bool) {
	var a attempt
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil || json.Unmarshal(b, &a) != nil {
		return attempt{}, false
	}
	return a, a.State != "" && a.Nonce != "" && a.Verifier != ""
}

func same(a, b string) bool { return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1 }

// authURL is where to send the browser to log in.
func (e *endpoint) authURL(p *Provider, redirectURL string, a attempt) string {
	return e.config(p, redirectURL).AuthCodeURL(a.State, oidc.Nonce(a.Nonce), oauth2.S256ChallengeOption(a.Verifier))
}

// boolish is a boolean some providers send as a string.
type boolish bool

func (b *boolish) UnmarshalJSON(raw []byte) error {
	*b = string(raw) == "true" || string(raw) == `"true"`
	return nil
}

type emailClaims struct {
	Email    string   `json:"email"`
	Verified *boolish `json:"email_verified"`
}

// redeem trades the callback's code for who logged in, checking the ID
// token's signature, issuer, audience, expiry and nonce.
func (c *client) redeem(ctx context.Context, e *endpoint, p *Provider, redirectURL, code string, a attempt) (auth.ExternalIdentity, error) {
	ctx = oidc.ClientContext(ctx, c.http)
	token, err := e.config(p, redirectURL).Exchange(ctx, code, oauth2.VerifierOption(a.Verifier))
	if err != nil {
		return auth.ExternalIdentity{}, fmt.Errorf("redeeming the code: %w", err)
	}
	raw, _ := token.Extra("id_token").(string)
	if raw == "" {
		return auth.ExternalIdentity{}, errors.New("the provider sent no ID token")
	}
	id, err := e.provider.VerifierContext(ctx, &oidc.Config{ClientID: p.ClientID}).Verify(ctx, raw)
	if err != nil {
		return auth.ExternalIdentity{}, fmt.Errorf("checking the ID token: %w", err)
	}
	if !same(id.Nonce, a.Nonce) {
		return auth.ExternalIdentity{}, errors.New("the ID token is for another login")
	}
	var claims emailClaims
	if err := id.Claims(&claims); err != nil {
		return auth.ExternalIdentity{}, fmt.Errorf("reading the ID token: %w", err)
	}
	// Some providers give the email only through the userinfo endpoint.
	if (claims.Email == "" || claims.Verified == nil) && e.provider.UserInfoEndpoint() != "" {
		info, err := e.provider.UserInfo(ctx, oauth2.StaticTokenSource(token))
		if err != nil {
			return auth.ExternalIdentity{}, fmt.Errorf("reading the user info: %w", err)
		}
		if info.Subject != id.Subject {
			return auth.ExternalIdentity{}, errors.New("the user info is for another user")
		}
		// Both from one answer: never one source's email with the other's word for it.
		claims = emailClaims{}
		if err := info.Claims(&claims); err != nil {
			return auth.ExternalIdentity{}, fmt.Errorf("reading the user info: %w", err)
		}
	}
	return auth.ExternalIdentity{
		Issuer: id.Issuer, Subject: id.Subject, Email: claims.Email,
		EmailVerified: claims.Verified != nil && bool(*claims.Verified),
	}, nil
}
