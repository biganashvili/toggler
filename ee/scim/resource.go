package scim

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/mail"
	"regexp"
	"strings"
	"time"

	"github.com/biganashvili/toggler/internal/auth"
)

// The schemas used (RFC 7643, RFC 7644).
const (
	userSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	listSchema  = "urn:ietf:params:scim:api:messages:2.0:ListResponse"
	errorSchema = "urn:ietf:params:scim:api:messages:2.0:Error"
)

// scimError is a mistake in the request, answered with 400 and this
// scimType (RFC 7644 §3.12).
type scimError struct{ kind, detail string }

func (e *scimError) Error() string { return e.detail }

func invalid(kind, format string, args ...any) error {
	return &scimError{kind, fmt.Sprintf(format, args...)}
}

// user is a user as SCIM shows them.
type user struct {
	Schemas    []string `json:"schemas"`
	ID         string   `json:"id"`
	ExternalID string   `json:"externalId,omitempty"`
	UserName   string   `json:"userName"`
	Active     bool     `json:"active"`
	Emails     []email  `json:"emails"`
	Meta       meta     `json:"meta"`
}

type email struct {
	Value   string   `json:"value"`
	Type    string   `json:"type,omitempty"`
	Primary flexBool `json:"primary,omitempty"`
}

type meta struct {
	ResourceType string     `json:"resourceType"`
	Created      *time.Time `json:"created,omitempty"`
	Location     string     `json:"location"`
}

// flexBool is a boolean that some providers (Entra ID) send as a string.
type flexBool bool

func (b *flexBool) UnmarshalJSON(raw []byte) error {
	switch strings.ToLower(strings.Trim(string(raw), `"`)) {
	case "true":
		*b = true
	case "false":
		*b = false
	default:
		return errors.New("must be true or false")
	}
	return nil
}

// input is a user as a provider sends them. What Toggler has no use for,
// such as names, is ignored.
type input struct {
	UserName   string    `json:"userName"`
	ExternalID string    `json:"externalId"`
	Active     *flexBool `json:"active"`
	Emails     []email   `json:"emails"`
}

// provisioning is the user in describes: one with no active is active, and
// one with no email has the user name for it.
func (in input) provisioning() auth.Provisioning {
	p := auth.Provisioning{UserName: in.UserName, ExternalID: in.ExternalID, Active: in.Active == nil || bool(*in.Active)}
	if p.Email = mainEmail(in.Emails); p.Email == "" {
		p.Email = p.UserName
	}
	return p
}

// mainEmail is the primary email, else the work one, else the first.
func mainEmail(all []email) string {
	best, rank := "", 0
	for _, e := range all {
		r := 1
		if e.Primary {
			r = 3
		} else if strings.EqualFold(e.Type, "work") {
			r = 2
		}
		if e.Value != "" && r > rank {
			best, rank = e.Value, r
		}
	}
	return best
}

// patch is a PATCH request's body (RFC 7644 §3.5.2).
type patch struct {
	Operations []operation `json:"Operations"`
}

type operation struct {
	Op    string          `json:"op"`
	Path  string          `json:"path"`
	Value json.RawMessage `json:"value"`
}

// mainEmailPath matches the paths that name the one email a user has here,
// such as emails[type eq "work"].value.
var mainEmailPath = regexp.MustCompile(`(?i)^emails(\[\s*(type\s+eq\s+"work"|primary\s+eq\s+"?true"?)\s*\])?(\.value)?$`)

// apply makes the patch's changes to p, in order.
func (in patch) apply(p *auth.Provisioning) error {
	if len(in.Operations) == 0 {
		return invalid("invalidSyntax", "Operations is required")
	}
	// A user whose email is their user name keeps it that way, unless the
	// patch sets the email too.
	sameEmail, emailSet := strings.EqualFold(p.Email, p.UserName), false
	set := func(path string, value json.RawMessage) error {
		isEmail, err := setAttribute(p, path, value)
		emailSet = emailSet || isEmail
		return err
	}
	for _, op := range in.Operations {
		switch strings.ToLower(op.Op) {
		case "add", "replace":
			if op.Path != "" {
				if err := set(op.Path, op.Value); err != nil {
					return err
				}
				continue
			}
			var values map[string]json.RawMessage
			if err := json.Unmarshal(op.Value, &values); err != nil {
				return invalid("invalidValue", "without a path, value must be an object")
			}
			for path, value := range values {
				if err := set(path, value); err != nil {
					return err
				}
			}
		case "remove":
			switch path := attributeName(op.Path); {
			case path == "":
				return invalid("noTarget", "remove needs a path")
			case path == "externalid":
				p.ExternalID = ""
			case path == "username", path == "active", mainEmailPath.MatchString(path):
				return invalid("mutability", "%s can't be removed", op.Path)
			}
		default:
			return invalid("invalidSyntax", "op must be add, replace or remove")
		}
	}
	if _, err := mail.ParseAddress(p.UserName); sameEmail && !emailSet && err == nil {
		p.Email = p.UserName
	}
	return nil
}

// attributeName is path without the User schema's name, which may be spelled
// out, and in lower case, as SCIM names ignore case.
func attributeName(path string) string {
	path = strings.ToLower(strings.TrimSpace(path))
	return strings.TrimPrefix(path, strings.ToLower(userSchema)+":")
}

// setAttribute sets what path names, ignoring attributes Toggler has no use
// for. It reports whether that was the email.
func setAttribute(p *auth.Provisioning, path string, value json.RawMessage) (isEmail bool, err error) {
	bad := func() error { return invalid("invalidValue", "%s has a value of the wrong type", path) }
	switch name := attributeName(path); {
	case name == "username":
		if json.Unmarshal(value, &p.UserName) != nil {
			return false, bad()
		}
	case name == "externalid":
		if json.Unmarshal(value, &p.ExternalID) != nil {
			return false, bad()
		}
	case name == "active":
		var b *flexBool
		if json.Unmarshal(value, &b) != nil || b == nil {
			return false, bad()
		}
		p.Active = bool(*b)
	case mainEmailPath.MatchString(name):
		var one string
		if json.Unmarshal(value, &one) != nil {
			var list []email
			if json.Unmarshal(value, &list) != nil {
				var e email
				if json.Unmarshal(value, &e) != nil {
					return false, bad()
				}
				list = []email{e}
			}
			one = mainEmail(list)
		}
		if one == "" {
			return false, bad()
		}
		p.Email = one
		return true, nil
	}
	return false, nil
}

var filterPattern = regexp.MustCompile(`(?i)^\s*([a-z0-9:._]+|emails\[type eq "work"\]\.value)\s+eq\s+(".*")\s*$`)

// parseFilter reads the filters providers use to find a user.
func parseFilter(filter string) (auth.ProvisionedField, string, error) {
	if strings.TrimSpace(filter) == "" {
		return auth.ByAnything, "", nil
	}
	unsupported := invalid("invalidFilter", `only userName, externalId and emails.value can be filtered by, with eq and one "value"`)
	m := filterPattern.FindStringSubmatch(filter)
	var value string
	if m == nil || json.Unmarshal([]byte(m[2]), &value) != nil {
		return "", "", unsupported
	}
	switch name := attributeName(m[1]); {
	case name == "username":
		return auth.ByUserName, value, nil
	case name == "externalid":
		return auth.ByExternalID, value, nil
	case mainEmailPath.MatchString(name):
		return auth.ByEmail, value, nil
	}
	return "", "", unsupported
}
