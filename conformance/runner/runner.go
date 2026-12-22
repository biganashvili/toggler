package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"reflect"
	"sort"
	"strings"
	"time"

	"github.com/biganashvili/toggler/conformance/fakeserver"
)

// Config says what to run against.
type Config struct {
	AdapterURL string // the provider's test adapter
	Server     *fakeserver.Server
	// ServerURL is the fake server's SDK base URL as the provider reaches
	// it; defaults to Server.SDKURL().
	ServerURL string
	// StepTimeout bounds each adapter call; defaults to 30s.
	StepTimeout time.Duration
}

// Outcome is one scenario's result.
type Outcome struct {
	Scenario string
	Covers   string
	Passed   bool
	Failure  string // which step failed, and why
	Took     time.Duration
}

// Run runs the scenarios in order. Each starts from a reset fake server and
// a fresh provider, which is shut down afterwards even if a step failed.
func Run(ctx context.Context, cfg Config, scenarios []Scenario) []Outcome {
	if cfg.ServerURL == "" {
		cfg.ServerURL = cfg.Server.SDKURL()
	}
	if cfg.StepTimeout == 0 {
		cfg.StepTimeout = 30 * time.Second
	}
	out := make([]Outcome, 0, len(scenarios))
	for _, sc := range scenarios {
		began := time.Now()
		err := run(ctx, cfg, sc)
		o := Outcome{Scenario: sc.Name, Covers: sc.Covers, Passed: err == nil, Took: time.Since(began)}
		if err != nil {
			o.Failure = err.Error()
		}
		out = append(out, o)
	}
	return out
}

type scenarioRun struct {
	cfg      Config
	adapter  adapter
	control  *http.Client
	initDone bool
	shutDown bool
}

func run(ctx context.Context, cfg Config, sc Scenario) (err error) {
	r := &scenarioRun{
		cfg:     cfg,
		adapter: adapter{base: strings.TrimRight(cfg.AdapterURL, "/"), client: &http.Client{Timeout: cfg.StepTimeout}},
		control: &http.Client{Timeout: 10 * time.Second},
	}
	if err := r.controlCall(ctx, "POST", "/control/reset", nil, nil); err != nil {
		return fmt.Errorf("resetting the fake server: %w", err)
	}
	defer func() {
		if r.initDone && !r.shutDown {
			if serr := r.adapter.shutdown(ctx); serr != nil && err == nil {
				err = fmt.Errorf("shutting the provider down after the last step: %w", serr)
			}
		}
	}()
	for i, st := range sc.Steps {
		if err := r.step(ctx, st); err != nil {
			return fmt.Errorf("step %d (%s): %w", i+1, describe(st), err)
		}
	}
	return nil
}

func describe(st Step) string {
	switch {
	case st.Server != nil:
		return "server"
	case st.Init != nil:
		return "init"
	case st.Evaluate != nil:
		return "evaluate " + st.Evaluate.Flag
	case st.Expect != nil:
		return "expect"
	case st.Eventually != nil:
		return "eventually"
	case st.Wait != 0:
		return "wait " + time.Duration(st.Wait).String()
	default:
		return "shutdown"
	}
}

func (r *scenarioRun) step(ctx context.Context, st Step) error {
	switch {
	case st.Server != nil:
		return r.server(ctx, st.Server)
	case st.Init != nil:
		return r.init(ctx, st.Init)
	case st.Evaluate != nil:
		return r.evaluate(ctx, st.Evaluate)
	case st.Expect != nil:
		return r.expect(ctx, st.Expect)
	case st.Eventually != nil:
		return r.eventually(ctx, st.Eventually)
	case st.Wait != 0:
		select {
		case <-time.After(time.Duration(st.Wait)):
			return nil
		case <-ctx.Done():
			return ctx.Err()
		}
	default:
		r.shutDown = true
		return r.adapter.shutdown(ctx)
	}
}

func (r *scenarioRun) server(ctx context.Context, s *ServerStep) error {
	if s.Flags != nil {
		if err := r.controlCall(ctx, "PUT", "/control/snapshot", map[string]any{"flags": s.Flags}, nil); err != nil {
			return err
		}
	}
	if s.SDK != "" || s.Latency != "" || s.Stream != "" {
		mode := fakeserver.Mode{SDK: s.SDK, Latency: s.Latency, Stream: s.Stream}
		if err := r.controlCall(ctx, "PUT", "/control/mode", mode, nil); err != nil {
			return err
		}
	}
	if s.DropStreams {
		return r.controlCall(ctx, "POST", "/control/drop-streams", nil, nil)
	}
	return nil
}

func (r *scenarioRun) init(ctx context.Context, in *InitStep) error {
	options := map[string]any{}
	for k, v := range in.Options {
		options[k] = v
	}
	if in.Bootstrap != nil {
		raw, err := snapshotJSON(in.Bootstrap)
		if err != nil {
			return err
		}
		options["bootstrap"] = raw
	}
	status, err := r.adapter.init(ctx, r.cfg.ServerURL, fakeserver.SDKKey, options)
	r.initDone = true
	if err != nil {
		return err
	}
	if in.ExpectStatus != "" && status != in.ExpectStatus {
		return fmt.Errorf("status after initialize() is %s, want %s", status, in.ExpectStatus)
	}
	return nil
}

func (r *scenarioRun) evaluate(ctx context.Context, e *Evaluation) error {
	got, took, err := r.adapter.evaluate(ctx, e)
	if err != nil {
		return err
	}
	var problems []string
	if !sameJSON(got.Value, e.Value) {
		problems = append(problems, fmt.Sprintf("value %v, want %v", got.Value, e.Value))
	}
	if e.Reason != "" && got.Reason != e.Reason {
		problems = append(problems, fmt.Sprintf("reason %s, want %s", got.Reason, e.Reason))
	}
	if got.ErrorCode != e.ErrorCode {
		problems = append(problems, fmt.Sprintf("error code %q, want %q", got.ErrorCode, e.ErrorCode))
	}
	if e.MaxLatency > 0 && took > time.Duration(e.MaxLatency) {
		problems = append(problems, fmt.Sprintf("took %v, want at most %v", took.Round(time.Millisecond), time.Duration(e.MaxLatency)))
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s: %s", e.Flag, strings.Join(problems, "; "))
	}
	return nil
}

// sameJSON compares values as JSON, so 50 and 50.0 are equal.
func sameJSON(a, b any) bool {
	ja, err1 := json.Marshal(a)
	jb, err2 := json.Marshal(b)
	if err1 != nil || err2 != nil {
		return false
	}
	var va, vb any
	_ = json.Unmarshal(ja, &va)
	_ = json.Unmarshal(jb, &vb)
	return reflect.DeepEqual(va, vb)
}

func (r *scenarioRun) expect(ctx context.Context, e *Expect) error {
	var problems []string
	if e.Status != "" {
		status, err := r.adapter.status(ctx)
		if err != nil {
			return err
		}
		if status != e.Status {
			problems = append(problems, fmt.Sprintf("status %s, want %s", status, e.Status))
		}
	}
	if len(e.Events) > 0 || len(e.Changed) > 0 {
		events, err := r.adapter.events(ctx)
		if err != nil {
			return err
		}
		counts := map[string]int{}
		changed := map[string]bool{}
		for _, ev := range events {
			counts[ev.Type]++
			for _, k := range ev.FlagsChanged {
				changed[k] = true
			}
		}
		for _, typ := range sortedKeys(e.Events) {
			if want := e.Events[typ]; !want.Allows(counts[typ]) {
				problems = append(problems, fmt.Sprintf("%d %s events, want %s", counts[typ], typ, want))
			}
		}
		for _, k := range e.Changed {
			if !changed[k] {
				problems = append(problems, fmt.Sprintf("no PROVIDER_CONFIGURATION_CHANGED named %q", k))
			}
		}
	}
	if len(e.Requests) > 0 {
		var requests []fakeserver.Request
		if err := r.controlCall(ctx, "GET", "/control/requests", nil, &requests); err != nil {
			return err
		}
		for _, p := range sortedKeys(e.Requests) {
			want := e.Requests[p]
			var matching []fakeserver.Request
			for _, req := range requests {
				if req.Path == p {
					matching = append(matching, req)
				}
			}
			if !want.Count.Allows(len(matching)) {
				problems = append(problems, fmt.Sprintf("%d requests to %s, want %s", len(matching), p, want.Count))
			}
			var latest fakeserver.Request
			if len(matching) > 0 {
				latest = matching[len(matching)-1]
			}
			if want.LastEventID == "present" && latest.LastEventID == "" {
				problems = append(problems, fmt.Sprintf("the latest request to %s sent no Last-Event-ID", p))
			}
			if want.IfNoneMatch == "present" && latest.IfNoneMatch == "" {
				problems = append(problems, fmt.Sprintf("the latest request to %s sent no If-None-Match", p))
			}
		}
	}
	if e.Usage != nil {
		var reports []fakeserver.UsageReport
		if err := r.controlCall(ctx, "GET", "/control/usage", nil, &reports); err != nil {
			return err
		}
		totals := map[string]int64{}
		for _, rep := range reports {
			for k, n := range rep.Flags {
				totals[k] += n
			}
		}
		if len(e.Usage.Flags) == 0 && len(reports) > 0 {
			problems = append(problems, fmt.Sprintf("%d usage reports, want none", len(reports)))
		} else if len(e.Usage.Flags) > 0 && !reflect.DeepEqual(totals, e.Usage.Flags) {
			problems = append(problems, fmt.Sprintf("usage totals %v, want %v", totals, e.Usage.Flags))
		}
	}
	if len(problems) > 0 {
		return fmt.Errorf("%s", strings.Join(problems, "; "))
	}
	return nil
}

func (r *scenarioRun) eventually(ctx context.Context, e *Eventually) error {
	deadline := time.Now().Add(time.Duration(e.Within))
	for {
		var err error
		if e.Evaluate != nil {
			err = r.evaluate(ctx, e.Evaluate)
		} else {
			err = r.expect(ctx, e.Expect)
		}
		if err == nil {
			return nil
		}
		if time.Now().After(deadline) {
			return fmt.Errorf("not within %v: %w", time.Duration(e.Within), err)
		}
		select {
		case <-time.After(100 * time.Millisecond):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

func (r *scenarioRun) controlCall(ctx context.Context, method, path string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, r.cfg.Server.ControlURL()+path, body)
	if err != nil {
		return err
	}
	resp, err := r.control.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	raw, _ := io.ReadAll(resp.Body)
	if resp.StatusCode >= 300 {
		return fmt.Errorf("fake server %s %s answered %d: %s", method, path, resp.StatusCode, raw)
	}
	if out != nil {
		return json.Unmarshal(raw, out)
	}
	return nil
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
