package flags

import (
	"bytes"
	"encoding/json"
	"math"

	"github.com/biganashvili/toggler/internal/apperr"
)

// normalize checks that t is a flag type and raw is a value of it and returns it in canonical
// compact JSON (PLAN F2). Numbers are float64 (SPEC §2).
func (t Type) normalize(raw json.RawMessage) (json.RawMessage, error) {
	bad := func(want string) error { return apperr.Invalid("value", "must be "+want+" for a "+string(t)+" flag") }
	// Decoding JSON null leaves a Go value unchanged, so it would slip
	// through below as false, "" or 0. A flag value is never null.
	if trimmed := bytes.TrimSpace(raw); len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
		return nil, apperr.Invalid("value", "is required and can't be null")
	}
	var v any
	switch t {
	case Boolean:
		var b bool
		if json.Unmarshal(raw, &b) != nil {
			return nil, bad("true or false")
		}
		v = b
	case String:
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return nil, bad("a string")
		}
		v = s
	case Number:
		var n float64
		if json.Unmarshal(raw, &n) != nil || math.IsInf(n, 0) || math.IsNaN(n) {
			return nil, bad("a finite number")
		}
		v = n
	case Object:
		var o map[string]any
		if json.Unmarshal(raw, &o) != nil || o == nil {
			return nil, bad("a JSON object")
		}
		v = o
	default:
		return nil, apperr.Invalid("type", "must be boolean, string, number or object")
	}
	return json.Marshal(v)
}

// Change is what a change that may need approval did: applied it at once,
// giving the result, or requested it. Exactly one is set.
type Change[T any] struct {
	Applied   *T
	Requested *ChangeRequest
}
