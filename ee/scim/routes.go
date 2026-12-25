// Package scim is user provisioning, a paid feature (PLAN P6): a company's
// identity provider creates, updates and disables users through SCIM v2
// (RFC 7643, RFC 7644). See ../LICENSE.
package scim

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/biganashvili/toggler/internal/api"
	"github.com/biganashvili/toggler/internal/app"
	"github.com/biganashvili/toggler/internal/apperr"
	"github.com/biganashvili/toggler/internal/audit"
	"github.com/biganashvili/toggler/internal/auth"
	"github.com/biganashvili/toggler/internal/license"
	"github.com/google/uuid"
)

const (
	basePath     = "/api/v1/scim/v2"
	tokenPath    = "/api/v1/scim/token" //nolint:gosec // a path, not a credential
	contentType  = "application/scim+json"
	maxBody      = 1 << 20
	defaultCount = 100
	maxCount     = 200
)

// provider is who the audit log says made SCIM's changes.
var provider = audit.Actor{Type: audit.ActorSystem, Display: "user provisioning (SCIM)"}

// Extension adds SCIM to the API.
func Extension(d app.Deps, host *api.Host) {
	h := &handler{
		host: host, auth: d.Auth, logger: d.Logger, baseURL: d.PublicURL.JoinPath(basePath),
		tokens: &tokens{pool: d.Pool, tenant: d.Tenant},
	}
	host.HandleAdmin("GET "+tokenPath, h.getToken)
	host.HandleAdmin("POST "+tokenPath, h.createToken)
	host.HandleAdmin("DELETE "+tokenPath, h.revokeToken)

	handle := func(method, path string, f func(*http.Request) (reply, error)) {
		host.HandlePublic(method+" "+basePath+path, h.scim(f))
	}
	// Those who leave are shut out even once the license is read-only.
	ungated := func(method, path string, f func(*http.Request) (reply, error)) {
		host.HandleUngatedWrite(method+" "+basePath+path, h.scim(f))
	}
	handle("GET", "/Users", h.list)
	handle("POST", "/Users", h.create)
	handle("GET", "/Users/{id}", h.get)
	ungated("PUT", "/Users/{id}", h.replace)
	ungated("PATCH", "/Users/{id}", h.patch)
	ungated("DELETE", "/Users/{id}", h.remove)
	handle("GET", "/ServiceProviderConfig", h.config)
	handle("GET", "/ResourceTypes", h.resourceTypes)
	handle("GET", "/Schemas", h.schemas)
}

type handler struct {
	host    *api.Host
	auth    *auth.Service
	tokens  *tokens
	baseURL *url.URL
	logger  *slog.Logger
}

// settings is what an admin needs to connect the provider. Plain is the new
// token, the only time it is shown.
type settings struct {
	BaseURL string  `json:"base_url"`
	Token   *token  `json:"token"`
	Plain   *string `json:"plain_token,omitempty"`
}

func (h *handler) getToken(w http.ResponseWriter, r *http.Request) {
	t, err := h.tokens.get(r.Context())
	h.host.Respond(w, r, http.StatusOK, settings{BaseURL: h.baseURL.String(), Token: t}, err)
}

func (h *handler) createToken(w http.ResponseWriter, r *http.Request) {
	by := h.host.Actor(r)
	if by.Type == audit.ActorAPIToken {
		// As with API tokens, a leaked one must not make itself a successor.
		h.host.Respond(w, r, 0, nil, apperr.Forbidden("an API token can't create a SCIM token; sign in to create one"))
		return
	}
	t, plain, err := h.tokens.create(r.Context(), by)
	w.Header().Set("Cache-Control", "no-store")
	h.host.Respond(w, r, http.StatusCreated, settings{BaseURL: h.baseURL.String(), Token: t, Plain: &plain}, err)
}

func (h *handler) revokeToken(w http.ResponseWriter, r *http.Request) {
	h.host.Done(w, r, h.tokens.revoke(r.Context(), h.host.Actor(r)))
}

// reply is a successful SCIM answer; a nil body means none.
type reply struct {
	status   int
	body     any
	location string
}

// scim answers with what f returns, for requests that carry the SCIM token.
func (h *handler) scim(f func(*http.Request) (reply, error)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		scheme, plain, _ := strings.Cut(r.Header.Get("Authorization"), " ")
		ok := false
		if strings.EqualFold(scheme, "Bearer") {
			var err error
			if ok, err = h.tokens.authenticate(r.Context(), strings.TrimSpace(plain)); err != nil {
				h.fail(w, r, err)
				return
			}
		}
		if !ok {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeError(w, http.StatusUnauthorized, "", "the SCIM token is missing or not valid")
			return
		}
		r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		a, err := f(r)
		if err != nil {
			h.fail(w, r, err)
			return
		}
		if a.location != "" {
			w.Header().Set("Location", a.location)
		}
		if a.body == nil {
			w.WriteHeader(a.status)
			return
		}
		write(w, a.status, a.body)
	}
}

// fail maps an error to a SCIM error (RFC 7644 §3.12).
func (h *handler) fail(w http.ResponseWriter, r *http.Request, err error) {
	var (
		bad      *scimError
		field    *apperr.InvalidError
		conflict *apperr.ConflictError
	)
	switch {
	case errors.Is(err, errReadOnly):
		api.WriteProblem(w, http.StatusPaymentRequired, err.Error()) // as the license gate answers
	case errors.As(err, &bad):
		writeError(w, http.StatusBadRequest, bad.kind, bad.detail)
	case errors.As(err, &field):
		writeError(w, http.StatusBadRequest, "invalidValue", field.Error())
	case errors.Is(err, auth.ErrProvisionedExists):
		writeError(w, http.StatusConflict, "uniqueness", err.Error())
	case errors.As(err, &conflict):
		writeError(w, http.StatusConflict, "", conflict.Error())
	case errors.Is(err, apperr.ErrNotFound):
		writeError(w, http.StatusNotFound, "", err.Error())
	default:
		h.logger.Error("SCIM request failed", "method", r.Method, "path", r.URL.Path, "err", err)
		writeError(w, http.StatusInternalServerError, "", "the server failed; its log has details")
	}
}

func writeError(w http.ResponseWriter, status int, kind, detail string) {
	body := map[string]any{"schemas": []string{errorSchema}, "status": strconv.Itoa(status), "detail": detail}
	if kind != "" {
		body["scimType"] = kind
	}
	write(w, status, body)
}

func write(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", contentType)
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}

// decode reads the body, ignoring what it doesn't know: providers send
// attributes of their own.
func decode(r *http.Request, v any) error {
	if mt, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type")); mt != contentType && mt != "application/json" {
		return invalid("invalidSyntax", "the body must be %s", contentType)
	}
	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(v); err != nil || dec.Decode(&struct{}{}) != io.EOF {
		return invalid("invalidSyntax", "the body is not valid JSON for this request")
	}
	return nil
}

func (h *handler) location(path string) string { return h.baseURL.String() + "/" + path }

func (h *handler) view(u auth.ProvisionedUser) user {
	return user{
		Schemas: []string{userSchema}, ID: u.ID.String(), ExternalID: u.ExternalID, UserName: u.UserName,
		Active: u.DisabledAt == nil, Emails: []email{{Value: u.Email, Type: "work", Primary: true}},
		Meta: meta{ResourceType: "User", Created: &u.CreatedAt, Location: h.location("Users/" + u.ID.String())},
	}
}

func (h *handler) answer(status int, u auth.ProvisionedUser, err error) (reply, error) {
	if err != nil {
		return reply{}, err
	}
	v := h.view(u)
	return reply{status, v, v.Meta.Location}, nil
}

func pathID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(r.PathValue("id"))
	if err != nil {
		return uuid.Nil, apperr.NotFound("user")
	}
	return id, nil
}

func (h *handler) list(r *http.Request) (reply, error) {
	q := r.URL.Query()
	field, value, err := parseFilter(q.Get("filter"))
	if err != nil {
		return reply{}, err
	}
	start, err := number(q, "startIndex", 1)
	if err != nil {
		return reply{}, err
	}
	count, err := number(q, "count", defaultCount)
	if err != nil {
		return reply{}, err
	}
	// Out of range counts as the nearest end (RFC 7644 §3.4.2.4).
	start, count = max(start, 1), min(max(count, 0), maxCount)
	found, total, err := h.auth.FindProvisioned(r.Context(), field, value, start-1, count)
	if err != nil {
		return reply{}, err
	}
	users := make([]any, len(found))
	for i, u := range found {
		users[i] = h.view(u)
	}
	return listOf(users, total, start), nil
}

func number(q url.Values, name string, otherwise int) (int, error) {
	s := q.Get(name)
	if s == "" {
		return otherwise, nil
	}
	n, err := strconv.ParseInt(s, 10, 32)
	if err != nil {
		return 0, invalid("invalidValue", "%s must be a whole number", name)
	}
	return int(n), nil
}

func listOf(resources []any, total, start int) reply {
	return reply{status: http.StatusOK, body: map[string]any{
		"schemas": []string{listSchema}, "totalResults": total, "startIndex": start,
		"itemsPerPage": len(resources), "Resources": resources,
	}}
}

func (h *handler) create(r *http.Request) (reply, error) {
	var in input
	if err := decode(r, &in); err != nil {
		return reply{}, err
	}
	u, err := h.auth.Provision(r.Context(), provider, in.provisioning())
	return h.answer(http.StatusCreated, u, err)
}

func (h *handler) get(r *http.Request) (reply, error) {
	id, err := pathID(r)
	if err != nil {
		return reply{}, err
	}
	u, err := h.auth.GetProvisioned(r.Context(), id)
	return h.answer(http.StatusOK, u, err)
}

func (h *handler) replace(r *http.Request) (reply, error) {
	id, err := pathID(r)
	if err != nil {
		return reply{}, err
	}
	var in input
	if err := decode(r, &in); err != nil {
		return reply{}, err
	}
	return h.edit(r, id, func(p *auth.Provisioning) error {
		active := p.Active
		*p = in.provisioning()
		if in.Active == nil {
			p.Active = active // silence must not let a disabled user back in
		}
		return nil
	})
}

// errReadOnly is why an edit is refused once the license is read-only.
var errReadOnly = errors.New("the license has expired: until a new one is installed, users can only be disabled or deleted")

// edit makes a change to a user. Once the license is read-only, one that
// disables them does only that, and any other is refused.
func (h *handler) edit(r *http.Request, id uuid.UUID, change func(*auth.Provisioning) error) (reply, error) {
	writable, err := h.host.Writable(r.Context(), license.SCIM)
	if err != nil {
		return reply{}, err
	}
	u, err := h.auth.EditProvisioned(r.Context(), provider, id, func(p *auth.Provisioning) error {
		before := *p
		if err := change(p); err != nil || writable || *p == before {
			return err
		}
		if !before.Active || p.Active {
			return errReadOnly
		}
		*p = before
		p.Active = false
		return nil
	})
	return h.answer(http.StatusOK, u, err)
}

func (h *handler) patch(r *http.Request) (reply, error) {
	id, err := pathID(r)
	if err != nil {
		return reply{}, err
	}
	var in patch
	if err := decode(r, &in); err != nil {
		return reply{}, err
	}
	return h.edit(r, id, in.apply)
}

func (h *handler) remove(r *http.Request) (reply, error) {
	id, err := pathID(r)
	if err != nil {
		return reply{}, err
	}
	return reply{status: http.StatusNoContent}, h.auth.Deprovision(r.Context(), provider, id)
}

// The rest tells providers what is supported (RFC 7644 §4).

func (h *handler) config(*http.Request) (reply, error) {
	no := map[string]any{"supported": false}
	return reply{status: http.StatusOK, body: map[string]any{
		"schemas":        []string{"urn:ietf:params:scim:schemas:core:2.0:ServiceProviderConfig"},
		"patch":          map[string]any{"supported": true},
		"bulk":           map[string]any{"supported": false, "maxOperations": 0, "maxPayloadSize": 0},
		"filter":         map[string]any{"supported": true, "maxResults": maxCount},
		"changePassword": no, "sort": no, "etag": no,
		"authenticationSchemes": []any{map[string]any{
			"type": "oauthbearertoken", "name": "SCIM token", "description": "The token an admin creates in Toggler, as a bearer token.",
		}},
		"meta": meta{ResourceType: "ServiceProviderConfig", Location: h.location("ServiceProviderConfig")},
	}}, nil
}

func (h *handler) resourceTypes(*http.Request) (reply, error) {
	return listOf([]any{map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:ResourceType"},
		"id":      "User", "name": "User", "endpoint": "/Users", "schema": userSchema,
		"meta": meta{ResourceType: "ResourceType", Location: h.location("ResourceTypes/User")},
	}}, 1, 1), nil
}

func (h *handler) schemas(*http.Request) (reply, error) {
	attribute := func(name, kind string, required bool, uniqueness string, sub ...any) map[string]any {
		a := map[string]any{
			"name": name, "type": kind, "multiValued": name == "emails", "required": required,
			"caseExact": name == "externalId", "mutability": "readWrite", "returned": "default", "uniqueness": uniqueness,
		}
		if len(sub) > 0 {
			a["subAttributes"] = sub
		}
		return a
	}
	return listOf([]any{map[string]any{
		"schemas": []string{"urn:ietf:params:scim:schemas:core:2.0:Schema"},
		"id":      userSchema, "name": "User", "description": "A Toggler user",
		"attributes": []any{
			attribute("userName", "string", true, "server"),
			attribute("externalId", "string", false, "none"),
			attribute("active", "boolean", false, "none"),
			attribute("emails", "complex", false, "none",
				attribute("value", "string", true, "server"), attribute("type", "string", false, "none"), attribute("primary", "boolean", false, "none")),
		},
		"meta": meta{ResourceType: "Schema", Location: h.location("Schemas/" + userSchema)},
	}}, 1, 1), nil
}
