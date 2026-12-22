// Package runner runs the provider conformance scenarios (SPEC §7.3)
// against a provider, through the provider's test adapter. See
// conformance/README.md for the scenario format and the adapter protocol.
package runner

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/biganashvili/toggler/conformance/fakeserver"
	"github.com/biganashvili/toggler/internal/snapshot"
	"gopkg.in/yaml.v3"
)

// Present, as an expected header value, means "sent, with any value".
const Present = "present"

// Cases are the behaviours SPEC §7.3 requires the suite to cover. Every
// scenario names the case it covers, and every case needs a scenario.
var Cases = map[string]string{
	"cold-start":    "cold start with no server → defaults and PROVIDER_NOT_READY; server appears → READY",
	"bootstrap":     "cold start with a bootstrap file and no server → bootstrap values",
	"not-modified":  "polling: 200 then 304 repeatedly → one change event",
	"value-changed": "value changed → new value within one poll interval / within 2s when streaming",
	"server-down":   "server goes down mid-run → last values kept, PROVIDER_STALE after the threshold, recovery",
	"stream-drops":  "stream drops → reconnect with Last-Event-ID; 3 failures → polling fallback",
	"flag-removed":  "archived flag disappears from the snapshot → FLAG_NOT_FOUND and code default",
	"type-mismatch": "type mismatch → TYPE_MISMATCH",
	"unauthorized":  "401 → PROVIDER_ERROR, last values kept",
	"usage":         "usage payload format and counts; reporting switched off → no usage calls",
	"slow-server":   "slow or hanging server → evaluation latency unaffected",
}

// Scenario is one conformance scenario.
type Scenario struct {
	Name        string `yaml:"name"`
	Covers      string `yaml:"covers"`
	Description string `yaml:"description"`
	Steps       []Step `yaml:"steps"`
}

// Step does exactly one thing.
type Step struct {
	Server     *ServerStep `yaml:"server,omitempty"`
	Init       *InitStep   `yaml:"init,omitempty"`
	Evaluate   *Evaluation `yaml:"evaluate,omitempty"`
	Expect     *Expect     `yaml:"expect,omitempty"`
	Eventually *Eventually `yaml:"eventually,omitempty"`
	Wait       Duration    `yaml:"wait,omitempty"`
	Shutdown   bool        `yaml:"shutdown,omitempty"`
}

// ServerStep changes the fake server.
type ServerStep struct {
	Flags       map[string]Flag `yaml:"flags,omitempty"` // the new snapshot; omitted keeps the current one
	SDK         string          `yaml:"sdk,omitempty"`   // up, down or unauthorized
	Latency     string          `yaml:"latency,omitempty"`
	Stream      string          `yaml:"stream,omitempty"` // up or refuse
	DropStreams bool            `yaml:"drop_streams,omitempty"`
}

// Flag is a served flag.
type Flag struct {
	Type  string `yaml:"type" json:"type"`
	Value any    `yaml:"value" json:"value"`
}

// InitStep creates the provider and initialises it.
type InitStep struct {
	Options   map[string]any  `yaml:"options,omitempty"`   // SPEC §7.1 options, durations as "5s"
	Bootstrap map[string]Flag `yaml:"bootstrap,omitempty"` // flags of a bootstrap snapshot
	// BootstrapFile passes the bootstrap as a file (options.bootstrapFile),
	// which the adapter writes and gives the provider as a path, instead of
	// as an object (options.bootstrap).
	BootstrapFile bool   `yaml:"bootstrap_file,omitempty"`
	ExpectStatus  string `yaml:"expect_status,omitempty"`
}

// Evaluation evaluates one flag and checks the result.
type Evaluation struct {
	Flag       string   `yaml:"flag"`
	Type       string   `yaml:"type"`
	Default    any      `yaml:"default"`
	Value      any      `yaml:"value"`
	Reason     string   `yaml:"reason,omitempty"`
	ErrorCode  string   `yaml:"error_code,omitempty"`
	MaxLatency Duration `yaml:"max_latency,omitempty"`
}

// Expect checks the provider's status and events, and what the fake server
// received.
type Expect struct {
	Status   string               `yaml:"status,omitempty"`
	Events   map[string]Count     `yaml:"events,omitempty"`   // by event type
	Changed  []string             `yaml:"changed,omitempty"`  // exactly the flag keys change events named, together
	Requests map[string]Requested `yaml:"requests,omitempty"` // by path, e.g. /sdk/v1/flags
	Usage    *UsageExpect         `yaml:"usage,omitempty"`
}

// Requested checks the requests made to one path.
type Requested struct {
	Count       Count  `yaml:"count"`
	LastEventID string `yaml:"last_event_id,omitempty"` // Present: the latest request sent one
	IfNoneMatch string `yaml:"if_none_match,omitempty"` // Present: the latest request sent one
}

// UsageExpect checks the usage reports, summed per flag.
type UsageExpect struct {
	Flags map[string]int64 `yaml:"flags"` // exact totals; an empty map means no reports at all
}

// Eventually retries its check until it passes or Within runs out.
type Eventually struct {
	Within   Duration    `yaml:"within"`
	Evaluate *Evaluation `yaml:"evaluate,omitempty"`
	Expect   *Expect     `yaml:"expect,omitempty"`
}

// Count is an exact count (1) or a range ({min: 1, max: 3}).
type Count struct {
	Min, Max *int
}

// UnmarshalYAML accepts a number or {min, max}.
func (c *Count) UnmarshalYAML(n *yaml.Node) error {
	var exact int
	if n.Kind == yaml.ScalarNode {
		if err := n.Decode(&exact); err != nil {
			return err
		}
		c.Min, c.Max = &exact, &exact
		return nil
	}
	var r struct {
		Min *int `yaml:"min"`
		Max *int `yaml:"max"`
	}
	dec := n.Decode
	if err := dec(&r); err != nil {
		return err
	}
	if r.Min == nil && r.Max == nil {
		return errors.New("a count needs min, max or both")
	}
	c.Min, c.Max = r.Min, r.Max
	return nil
}

// Allows reports whether n is within the count.
func (c Count) Allows(n int) bool {
	return (c.Min == nil || n >= *c.Min) && (c.Max == nil || n <= *c.Max)
}

func (c Count) String() string {
	switch {
	case c.Min != nil && c.Max != nil && *c.Min == *c.Max:
		return fmt.Sprint(*c.Min)
	case c.Min != nil && c.Max != nil:
		return fmt.Sprintf("%d to %d", *c.Min, *c.Max)
	case c.Min != nil:
		return fmt.Sprintf("at least %d", *c.Min)
	default:
		return fmt.Sprintf("at most %d", *c.Max)
	}
}

// Duration is a Go duration written as "5s".
type Duration time.Duration

// UnmarshalYAML reads "5s".
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Load reads every *.yaml scenario in dir of fsys, sorted by name.
func Load(fsys fs.FS, dir string) ([]Scenario, error) {
	files, err := fs.Glob(fsys, path.Join(dir, "*.yaml"))
	if err != nil {
		return nil, err
	}
	var all []Scenario
	names := map[string]bool{}
	for _, f := range files {
		raw, err := fs.ReadFile(fsys, f)
		if err != nil {
			return nil, err
		}
		sc, err := Parse(raw)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", f, err)
		}
		if names[sc.Name] {
			return nil, fmt.Errorf("%s: scenario name %q is used twice", f, sc.Name)
		}
		names[sc.Name] = true
		all = append(all, sc)
	}
	sort.Slice(all, func(i, j int) bool { return all[i].Name < all[j].Name })
	return all, nil
}

// Parse reads and checks one scenario.
func Parse(raw []byte) (Scenario, error) {
	var sc Scenario
	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(&sc); err != nil {
		return sc, err
	}
	return sc, sc.check()
}

func (sc Scenario) check() error {
	var problems []string
	add := func(format string, args ...any) { problems = append(problems, fmt.Sprintf(format, args...)) }
	if sc.Name == "" {
		add("name is required")
	}
	if _, ok := Cases[sc.Covers]; !ok {
		add("covers %q is not a SPEC §7.3 case", sc.Covers)
	}
	if len(sc.Steps) == 0 {
		add("no steps")
	}
	initialised := false
	for i, st := range sc.Steps {
		n := 0
		for _, set := range []bool{st.Server != nil, st.Init != nil, st.Evaluate != nil, st.Expect != nil,
			st.Eventually != nil, st.Wait != 0, st.Shutdown} {
			if set {
				n++
			}
		}
		if n != 1 {
			add("step %d must do exactly one thing, not %d", i+1, n)
			continue
		}
		if st.Init != nil {
			initialised = true
		}
		expect := st.Expect
		if st.Eventually != nil && st.Eventually.Expect != nil {
			expect = st.Eventually.Expect
		}
		needsProvider := st.Evaluate != nil || st.Shutdown || (st.Eventually != nil && st.Eventually.Evaluate != nil) ||
			(expect != nil && (expect.Status != "" || len(expect.Events) > 0 || len(expect.Changed) > 0))
		if needsProvider && !initialised {
			add("step %d uses the provider before an init step", i+1)
		}
		if expect != nil {
			for p, r := range expect.Requests {
				if (r.LastEventID != "" && r.LastEventID != Present) || (r.IfNoneMatch != "" && r.IfNoneMatch != Present) {
					add("step %d: requests to %s can only expect headers to be %q", i+1, p, Present)
				}
			}
		}
		if st.Init != nil && st.Init.BootstrapFile && st.Init.Bootstrap == nil {
			add("step %d: bootstrap_file needs bootstrap", i+1)
		}
		if st.Eventually != nil && (st.Eventually.Within <= 0 || (st.Eventually.Evaluate == nil) == (st.Eventually.Expect == nil)) {
			add("step %d: eventually needs within and exactly one of evaluate or expect", i+1)
		}
		for _, ev := range []*Evaluation{st.Evaluate, eventualEvaluation(st)} {
			if ev != nil && (ev.Flag == "" || !validType(ev.Type)) {
				add("step %d: evaluate needs a flag and a type (boolean, string, number or object)", i+1)
			}
		}
		if st.Server != nil {
			if err := fakeserver.ValidMode(fakeserver.Mode{SDK: st.Server.SDK, Latency: st.Server.Latency, Stream: st.Server.Stream}); err != nil {
				add("step %d: %v", i+1, err)
			}
			for k, f := range st.Server.Flags {
				if !validType(f.Type) {
					add("step %d: flag %q has type %q", i+1, k, f.Type)
				}
			}
		}
	}
	if len(problems) > 0 {
		return errors.New(strings.Join(problems, "; "))
	}
	return nil
}

func eventualEvaluation(st Step) *Evaluation {
	if st.Eventually == nil {
		return nil
	}
	return st.Eventually.Evaluate
}

func validType(t string) bool {
	switch t {
	case "boolean", "string", "number", "object":
		return true
	}
	return false
}

// bootstrapSnapshot renders flags as a GET /sdk/v1/flags body, with the
// server's own encoding.
func bootstrapSnapshot(flags map[string]Flag) (json.RawMessage, error) {
	encoded, err := encodeFlags(flags)
	if err != nil {
		return nil, err
	}
	snap, err := snapshot.New(fakeserver.EnvironmentID, fakeserver.Environment, 0, encoded)
	if err != nil {
		return nil, err
	}
	return snap.Body, nil
}

// encodeFlags turns scenario flags into served flags.
func encodeFlags(flags map[string]Flag) (map[string]snapshot.Flag, error) {
	out := make(map[string]snapshot.Flag, len(flags))
	for k, f := range flags {
		v, err := json.Marshal(f.Value)
		if err != nil {
			return nil, fmt.Errorf("flag %q: %w", k, err)
		}
		out[k] = snapshot.Flag{Type: f.Type, Value: v}
	}
	return out, nil
}
