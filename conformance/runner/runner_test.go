package runner_test

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/biganashvili/toggler/conformance/fakeserver"
	"github.com/biganashvili/toggler/conformance/runner"
)

// stub is a test adapter around a toy provider: each evaluation fetches the
// snapshot from the server it was given. Its fields make it misbehave.
type stub struct {
	mu        sync.Mutex
	baseURL   string
	shutdowns int
	inits     int
	events    []runner.Event

	options     map[string]any // the latest init's options
	wrongValue  bool           // evaluations return the default
	slow        time.Duration  // evaluations take this long
	usageOnStop map[string]int64
	extraEvents []runner.Event // reported after PROVIDER_READY
}

func (s *stub) handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST /init", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			BaseURL string
			Options map[string]any
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		s.mu.Lock()
		s.baseURL, s.inits, s.options = in.BaseURL, s.inits+1, in.Options
		// /init starts a fresh provider: events count from here.
		s.events = append([]runner.Event{{Type: "PROVIDER_READY"}}, s.extraEvents...)
		s.mu.Unlock()
		writeJSON(w, map[string]any{"status": "READY"})
	})
	mux.HandleFunc("POST /evaluate", func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Flag    string
			Default any
		}
		_ = json.NewDecoder(r.Body).Decode(&in)
		time.Sleep(s.slow)
		value, reason, code := in.Default, "DEFAULT", "FLAG_NOT_FOUND"
		if f, ok := s.fetch()[in.Flag]; ok && !s.wrongValue {
			value, reason, code = f.Value, "STATIC", ""
		}
		writeJSON(w, map[string]any{"value": value, "reason": reason, "errorCode": code})
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, map[string]any{"status": "READY"})
	})
	mux.HandleFunc("GET /events", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		defer s.mu.Unlock()
		writeJSON(w, map[string]any{"events": s.events})
	})
	mux.HandleFunc("POST /shutdown", func(w http.ResponseWriter, r *http.Request) {
		s.mu.Lock()
		s.shutdowns++
		usage, base := s.usageOnStop, s.baseURL
		s.mu.Unlock()
		if usage != nil {
			body, _ := json.Marshal(map[string]any{
				"window_start": "2026-12-21T10:00:00Z", "window_end": "2026-12-21T10:01:00Z", "flags": usage,
			})
			req, _ := http.NewRequest("POST", base+"/sdk/v1/usage", bytes.NewReader(body))
			req.Header.Set("Authorization", "Bearer "+fakeserver.SDKKey)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}
		writeJSON(w, map[string]any{})
	})
	return mux
}

func (s *stub) fetch() map[string]runner.Flag {
	s.mu.Lock()
	base := s.baseURL
	s.mu.Unlock()
	req, _ := http.NewRequest("GET", base+"/sdk/v1/flags", nil)
	req.Header.Set("Authorization", "Bearer "+fakeserver.SDKKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	var body struct{ Flags map[string]runner.Flag }
	_ = json.NewDecoder(resp.Body).Decode(&body)
	return body.Flags
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(v)
}

// runWith runs YAML scenarios against s and a fresh fake server.
func runWith(t *testing.T, s *stub, scenarios ...string) []runner.Outcome {
	t.Helper()
	fake, err := fakeserver.Start("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fake.Close)
	adapter := httptest.NewServer(s.handler())
	t.Cleanup(adapter.Close)
	var parsed []runner.Scenario
	for _, y := range scenarios {
		sc, err := runner.Parse([]byte(y))
		if err != nil {
			t.Fatalf("scenario: %v\n%s", err, y)
		}
		parsed = append(parsed, sc)
	}
	return runner.Run(context.Background(), runner.Config{AdapterURL: adapter.URL, Server: fake}, parsed)
}

const servesValue = `
name: serves-value
covers: value-changed
steps:
  - server: {flags: {new-checkout: {type: boolean, value: true}}}
  - init: {options: {mode: polling}, expect_status: READY}
  - evaluate: {flag: new-checkout, type: boolean, default: false, value: true, reason: STATIC}
  - evaluate: {flag: missing, type: number, default: 7, value: 7, error_code: FLAG_NOT_FOUND}
  - expect:
      status: READY
      events: {PROVIDER_READY: 1}
      requests: {/sdk/v1/flags: {count: 2}}
`

func TestAProviderThatBehavesPasses(t *testing.T) {
	s := &stub{}

	got := runWith(t, s, servesValue)

	if !got[0].Passed {
		t.Fatalf("failed: %s", got[0].Failure)
	}
	if s.shutdowns != 1 {
		t.Errorf("provider shut down %d times, want once at the end", s.shutdowns)
	}
}

func TestAWrongValueFailsAtThatStepAndTheProviderIsStillShutDown(t *testing.T) {
	s := &stub{wrongValue: true}

	got := runWith(t, s, servesValue)

	if got[0].Passed || !strings.Contains(got[0].Failure, "step 3 (evaluate new-checkout): new-checkout: value false, want true") {
		t.Errorf("outcome %+v", got[0])
	}
	if s.shutdowns != 1 {
		t.Errorf("provider shut down %d times after a failure, want 1", s.shutdowns)
	}
}

func TestEachScenarioStartsFromAResetServer(t *testing.T) {
	second := strings.Replace(servesValue, "name: serves-value", "name: again", 1)

	got := runWith(t, &stub{}, servesValue, second)

	if !got[1].Passed {
		t.Errorf("the second scenario saw the first one's state: %s", got[1].Failure)
	}
}

func TestEventuallyRetriesUntilItsTimeRunsOut(t *testing.T) {
	scenario := func(within string) string {
		return `
name: eventually
covers: value-changed
steps:
  - server: {flags: {banner-text: {type: string, value: old}}}
  - init: {}
  - eventually: {within: ` + within + `, evaluate: {flag: banner-text, type: string, default: "", value: new}}
`
	}
	s := &stub{}
	fake, err := fakeserver.Start("127.0.0.1:0", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(fake.Close)
	adapter := httptest.NewServer(s.handler())
	t.Cleanup(adapter.Close)
	run := func(within string) runner.Outcome {
		sc, err := runner.Parse([]byte(scenario(within)))
		if err != nil {
			t.Fatal(err)
		}
		// The value changes 300ms into the run, behind the scenario's back.
		go func() {
			time.Sleep(300 * time.Millisecond)
			body := strings.NewReader(`{"flags": {"banner-text": {"type": "string", "value": "new"}}}`)
			req, _ := http.NewRequest("PUT", fake.ControlURL()+"/control/snapshot", body)
			if resp, err := http.DefaultClient.Do(req); err == nil {
				resp.Body.Close()
			}
		}()
		return runner.Run(context.Background(), runner.Config{AdapterURL: adapter.URL, Server: fake}, []runner.Scenario{sc})[0]
	}

	if o := run("2s"); !o.Passed {
		t.Errorf("within 2s: %s", o.Failure)
	}
	if o := run("100ms"); o.Passed || !strings.Contains(o.Failure, "not within 100ms") {
		t.Errorf("within 100ms: %+v", o)
	}
}

func TestLatencyUsageAndEventExpectationsAreChecked(t *testing.T) {
	cases := []struct {
		name     string
		stub     *stub
		scenario string
		failure  string // "" means it must pass
	}{
		{"slow evaluation", &stub{slow: 200 * time.Millisecond}, `
name: x
covers: slow-server
steps:
  - init: {}
  - evaluate: {flag: f, type: boolean, default: true, value: true, error_code: FLAG_NOT_FOUND, max_latency: 50ms}
`, "want at most 50ms"},
		{"usage counted", &stub{usageOnStop: map[string]int64{"f": 3}}, `
name: x
covers: usage
steps:
  - init: {}
  - shutdown: true
  - expect: {usage: {flags: {f: 3}}}
`, ""},
		{"usage wrong", &stub{usageOnStop: map[string]int64{"f": 2}}, `
name: x
covers: usage
steps:
  - init: {}
  - shutdown: true
  - expect: {usage: {flags: {f: 3}}}
`, "usage totals map[f:2], want map[f:3]"},
		{"usage when off", &stub{usageOnStop: map[string]int64{"f": 1}}, `
name: x
covers: usage
steps:
  - init: {}
  - shutdown: true
  - expect: {usage: {flags: {}}}
`, "1 usage reports, want none"},
		{"missing event", &stub{}, `
name: x
covers: not-modified
steps:
  - init: {}
  - expect: {events: {PROVIDER_CONFIGURATION_CHANGED: {min: 1}}}
`, "0 PROVIDER_CONFIGURATION_CHANGED events, want at least 1"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := runWith(t, tc.stub, tc.scenario)[0]
			if tc.failure == "" && !got.Passed {
				t.Errorf("failed: %s", got.Failure)
			}
			if tc.failure != "" && (got.Passed || !strings.Contains(got.Failure, tc.failure)) {
				t.Errorf("outcome %+v, want a failure containing %q", got, tc.failure)
			}
		})
	}
}

func TestMalformedScenariosAreRejected(t *testing.T) {
	for name, y := range map[string]string{
		"unknown case":         "name: x\ncovers: nope\nsteps: [{wait: 1s}]",
		"unknown field":        "name: x\ncovers: usage\nsteps: [{wiat: 1s}]",
		"two things at once":   "name: x\ncovers: usage\nsteps: [{wait: 1s, shutdown: true}]",
		"provider before init": "name: x\ncovers: usage\nsteps: [{evaluate: {flag: f, type: boolean, default: false, value: false}}]",
		"bad flag type":        "name: x\ncovers: usage\nsteps: [{server: {flags: {f: {type: date, value: 1}}}}]",
		"bad server mode":      "name: x\ncovers: usage\nsteps: [{server: {sdk: sideways}}]",
		"bad header check":     "name: x\ncovers: usage\nsteps: [{expect: {requests: {/sdk/v1/flags: {count: 1, last_event_id: \"7\"}}}}]",
		"changed before init":  "name: x\ncovers: usage\nsteps: [{eventually: {within: 1s, expect: {changed: [f]}}}]",
	} {
		if _, err := runner.Parse([]byte(y)); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
}

func TestChangedMustNameExactlyTheChangedFlags(t *testing.T) {
	scenario := `
name: x
covers: value-changed
steps:
  - init: {}
  - expect: {changed: [a]}
`
	adapterWith := func(changed ...string) *stub {
		return &stub{extraEvents: []runner.Event{{Type: "PROVIDER_CONFIGURATION_CHANGED", FlagsChanged: changed}}}
	}
	if o := runWith(t, adapterWith("a"), scenario)[0]; !o.Passed {
		t.Errorf("exactly a: %s", o.Failure)
	}
	if o := runWith(t, adapterWith("a", "b"), scenario)[0]; o.Passed || !strings.Contains(o.Failure, "want exactly [a]") {
		t.Errorf("a and b: %+v", o)
	}
}

func TestBootstrapGoesAsAnObjectOrAsAFile(t *testing.T) {
	for _, asFile := range []bool{false, true} {
		s := &stub{}
		y := `
name: x
covers: bootstrap
steps:
  - init: {bootstrap: {f: {type: number, value: 25}}, bootstrap_file: ` + map[bool]string{false: "false", true: "true"}[asFile] + `}
`
		if o := runWith(t, s, y)[0]; !o.Passed {
			t.Fatalf("%s", o.Failure)
		}
		key, other := "bootstrap", "bootstrapFile"
		if asFile {
			key, other = other, key
		}
		snap, _ := s.options[key].(map[string]any)
		flags, _ := snap["flags"].(map[string]any)
		f, _ := flags["f"].(map[string]any)
		if snap["environment"] != fakeserver.Environment || f["value"] != 25.0 || s.options[other] != nil {
			t.Errorf("as file %v: options %v", asFile, s.options)
		}
	}
}

func TestAProviderInitialisedAgainAfterAShutdownStepIsShutDownToo(t *testing.T) {
	s := &stub{}

	o := runWith(t, s, `
name: x
covers: usage
steps:
  - init: {}
  - shutdown: true
  - init: {}
`)[0]

	if !o.Passed || s.shutdowns != 2 {
		t.Errorf("passed %v, %d shutdowns; want 2 (%s)", o.Passed, s.shutdowns, o.Failure)
	}
}

func TestAShutdownStepIsTheOnlyShutdown(t *testing.T) {
	s := &stub{}

	o := runWith(t, s, "name: x\ncovers: usage\nsteps: [{init: {}}, {shutdown: true}]")[0]

	if !o.Passed || s.shutdowns != 1 {
		t.Errorf("passed %v, %d shutdowns; want 1 (%s)", o.Passed, s.shutdowns, o.Failure)
	}
}
