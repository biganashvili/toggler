package api

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/license"
)

// licenseView is GET and PUT /license's body: the license's status, what it
// grants, and the access each paid feature has, for the UI's banner and
// locked features.
type licenseView struct {
	Status   license.Status         `json:"status"`
	License  *licenseDetail         `json:"license"`
	Features []licenseFeatureAccess `json:"features"`
}

type licenseDetail struct {
	ID          string            `json:"id"`
	Licensee    string            `json:"licensee"`
	IssuedAt    time.Time         `json:"issued_at"`
	ExpiresAt   time.Time         `json:"expires_at"`
	ReadOnlyAt  time.Time         `json:"read_only_at"`
	InstalledAt time.Time         `json:"installed_at"`
	Features    []license.Feature `json:"features"`
}

type licenseFeatureAccess struct {
	Feature license.Feature `json:"feature"`
	Access  license.Access  `json:"access"`
}

func viewLicense(in *license.Installed, now time.Time) licenseView {
	var l *license.License
	v := licenseView{Features: []licenseFeatureAccess{}}
	if in != nil {
		l = &in.License
		v.License = &licenseDetail{
			ID: l.ID, Licensee: l.Licensee, IssuedAt: l.IssuedAt, ExpiresAt: l.ExpiresAt,
			ReadOnlyAt: l.ReadOnlyAt(), InstalledAt: in.InstalledAt, Features: l.Features,
		}
		if v.License.Features == nil {
			v.License.Features = []license.Feature{}
		}
	}
	v.Status = license.StatusOf(l, now)
	for _, f := range license.Features {
		v.Features = append(v.Features, licenseFeatureAccess{Feature: f, Access: license.AccessTo(l, f, now)})
	}
	return v
}

func (h *Handler) getLicense(w http.ResponseWriter, r *http.Request) {
	cur, err := h.licenses.Current(r.Context())
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, viewLicense(cur, time.Now()))
}

func (h *Handler) putLicense(w http.ResponseWriter, r *http.Request) {
	var in struct {
		License string `json:"license"`
	}
	if !h.decode(w, r, &in) {
		return
	}
	installed, err := h.licenses.Install(r.Context(), actor(r), in.License)
	if err != nil {
		h.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, viewLicense(&installed, time.Now()))
}

// paidRoutes are the path prefixes of the paid (/ee) features (SPEC §5).
// Each one is gated here, ahead of routing, so a paid route added later
// can't be registered without the gate.
var paidRoutes = []struct {
	prefix  string
	feature license.Feature
}{
	{"/api/v1/sso", license.SSO},
	{"/api/v1/scim", license.SCIM},
	{"/api/v1/roles", license.Roles},
	{"/api/v1/audit/export", license.AuditExport},
	{"/api/v1/audit/retention", license.AuditExport},
}

// paidFeature is the paid feature path belongs to, if any.
func paidFeature(path string) (license.Feature, bool) {
	for _, p := range paidRoutes {
		if rest, ok := strings.CutPrefix(path, p.prefix); ok && (rest == "" || rest[0] == '/') {
			return p.feature, true
		}
	}
	return "", false
}

// requireLicense answers 402 on a paid route unless the current license
// covers its feature, and on any write once the license is read-only, except
// on routes that decide for themselves (Host.HandleUngatedWrite).
// Nothing else looks at the license: above all, not flag serving (ADR-0009).
func (h *Handler) requireLicense(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		feature, paid := paidFeature(r.URL.Path)
		if !paid {
			next.ServeHTTP(w, r)
			return
		}
		cur, err := h.licenses.Current(r.Context())
		if err != nil {
			h.fail(w, r, err)
			return
		}
		var l *license.License
		if cur != nil {
			l = &cur.License
		}
		switch license.AccessTo(l, feature, time.Now()) {
		case license.Locked:
			WriteProblem(w, http.StatusPaymentRequired,
				fmt.Sprintf("this is a paid feature (%s): install a license that covers it", feature))
			return
		case license.ReadOnly:
			if _, pattern := h.mux.Handler(r); !h.ungatedWrites[pattern] && r.Method != http.MethodGet && r.Method != http.MethodHead {
				WriteProblem(w, http.StatusPaymentRequired,
					fmt.Sprintf("the license expired on %s: paid features are read-only until a new license is installed",
						l.ExpiresAt.Format(time.DateOnly)))
				return
			}
		}
		next.ServeHTTP(w, r)
	})
}
