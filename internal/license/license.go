// Package license checks license files offline against a public key built
// into the server (PLAN P7, ADR-0009). Paid features (/ee) unlock with a
// license; flag serving never looks at one, so nothing under /sdk or /ofrep
// may import this package.
package license

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

// A license file is one line of text:
//
//	toggler-license-v1.<payload>.<signature>
//
// payload is the License as JSON and signature the Ed25519 signature of
// everything before the last dot, both base64url without padding. The
// license tool, kept out of this repository, writes them with the private
// key.
const prefix = "toggler-license-v1."

// publicKey is the base64 Ed25519 key licenses are checked against. Test
// builds replace it with -ldflags "-X <this package>.publicKey=...", so
// tests can sign licenses of their own.
var publicKey = "0Rj1Vv8ikhhwvsdO4SgMdj/w9R8bhU76de6ZYXdfQR4="

// Feature is a paid feature a license can cover (PLAN P6).
type Feature string

// The paid features.
const (
	SSO         Feature = "sso"          // OIDC and SAML single sign-on
	SCIM        Feature = "scim"         // SCIM v2 user provisioning
	Roles       Feature = "roles"        // fine-grained roles
	AuditExport Feature = "audit_export" // audit export and retention policies
)

// Features are all the paid features, in the order the UI lists them.
var Features = []Feature{SSO, SCIM, Roles, AuditExport}

// From WarnBefore ahead of expiry a warning banner shows. For Grace after
// expiry paid features keep working, with the banner; then they become read-only.
const (
	WarnBefore = 30 * 24 * time.Hour
	Grace      = 30 * 24 * time.Hour
)

// License is what a license file grants.
type License struct {
	ID        string    `json:"id"`
	Licensee  string    `json:"licensee"`
	IssuedAt  time.Time `json:"issued_at"`
	ExpiresAt time.Time `json:"expires_at"`
	Features  []Feature `json:"features"`
}

// ErrInvalid means a license file is malformed or its signature doesn't match.
var ErrInvalid = errors.New("not a valid Toggler license")

// Parse checks raw against the built-in public key and returns the license.
func Parse(raw string) (License, error) {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil || len(key) != ed25519.PublicKeySize {
		return License{}, fmt.Errorf("the built-in license key is broken: %w", ErrInvalid)
	}
	return ParseWith(raw, ed25519.PublicKey(key))
}

// ParseWith checks raw against key and returns the license.
func ParseWith(raw string, key ed25519.PublicKey) (License, error) {
	raw = strings.TrimSpace(raw)
	body, ok := strings.CutPrefix(raw, prefix)
	if !ok {
		return License{}, ErrInvalid
	}
	payload, sig, ok := strings.Cut(body, ".")
	if !ok {
		return License{}, ErrInvalid
	}
	sigBytes, err := base64.RawURLEncoding.DecodeString(sig)
	if err != nil || !ed25519.Verify(key, []byte(prefix+payload), sigBytes) {
		return License{}, ErrInvalid
	}
	js, err := base64.RawURLEncoding.DecodeString(payload)
	if err != nil {
		return License{}, ErrInvalid
	}
	var l License
	if err := json.Unmarshal(js, &l); err != nil {
		return License{}, ErrInvalid
	}
	if l.ID == "" || l.Licensee == "" || l.IssuedAt.IsZero() || !l.ExpiresAt.After(l.IssuedAt) {
		return License{}, ErrInvalid
	}
	return l, nil
}

// Sign writes l as a license file signed with key. Only tests and the
// license tool hold a private key to call it with.
func Sign(l License, key ed25519.PrivateKey) (string, error) {
	js, err := json.Marshal(l)
	if err != nil {
		return "", err
	}
	signed := prefix + base64.RawURLEncoding.EncodeToString(js)
	return signed + "." + base64.RawURLEncoding.EncodeToString(ed25519.Sign(key, []byte(signed))), nil
}

// Status is where a license is in its life, or none without one.
type Status string

// The statuses, in order.
const (
	None     Status = "none"     // no license installed
	Active   Status = "active"   // more than WarnBefore left
	Expiring Status = "expiring" // expires within WarnBefore: banner
	InGrace  Status = "grace"    // expired less than Grace ago: banner, still writable
	Expired  Status = "expired"  // expired Grace ago or more: paid features read-only
)

// StatusOf is l's status at now; a nil l has none.
func StatusOf(l *License, now time.Time) Status {
	switch {
	case l == nil:
		return None
	case now.Before(l.ExpiresAt.Add(-WarnBefore)):
		return Active
	case now.Before(l.ExpiresAt):
		return Expiring
	case now.Before(l.ReadOnlyAt()):
		return InGrace
	default:
		return Expired
	}
}

// ReadOnlyAt is when the grace period ends and paid features become read-only.
func (l License) ReadOnlyAt() time.Time { return l.ExpiresAt.Add(Grace) }

// Access is what a caller may do with a paid feature.
type Access string

// The kinds of access.
const (
	Locked    Access = "locked"    // no license, or it doesn't cover the feature
	Available Access = "available" // read and write
	ReadOnly  Access = "read_only" // the license expired past its grace period
)

// AccessTo is the access l gives to f at now; a nil l gives none.
func AccessTo(l *License, f Feature, now time.Time) Access {
	switch {
	case l == nil || !slices.Contains(l.Features, f):
		return Locked
	case StatusOf(l, now) == Expired:
		return ReadOnly
	default:
		return Available
	}
}
