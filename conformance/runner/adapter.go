package runner

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// adapter talks to a provider's test adapter over the protocol described in
// conformance/README.md.
type adapter struct {
	base   string
	client *http.Client
}

// Result is a flag evaluation as the adapter reports it.
type Result struct {
	Value     any    `json:"value"`
	Reason    string `json:"reason"`
	ErrorCode string `json:"errorCode,omitempty"`
}

// Event is a provider event as the adapter reports it.
type Event struct {
	Type         string   `json:"type"`
	FlagsChanged []string `json:"flagsChanged,omitempty"`
}

func (a adapter) init(ctx context.Context, baseURL, sdkKey string, options map[string]any) (string, error) {
	var out struct {
		Status string `json:"status"`
	}
	err := a.call(ctx, "POST", "/init", map[string]any{"baseUrl": baseURL, "sdkKey": sdkKey, "options": options}, &out)
	return out.Status, err
}

func (a adapter) evaluate(ctx context.Context, e *Evaluation) (Result, time.Duration, error) {
	var out Result
	began := time.Now()
	err := a.call(ctx, "POST", "/evaluate", map[string]any{"flag": e.Flag, "type": e.Type, "default": e.Default}, &out)
	return out, time.Since(began), err
}

func (a adapter) status(ctx context.Context) (string, error) {
	var out struct {
		Status string `json:"status"`
	}
	err := a.call(ctx, "GET", "/status", nil, &out)
	return out.Status, err
}

func (a adapter) events(ctx context.Context) ([]Event, error) {
	var out struct {
		Events []Event `json:"events"`
	}
	err := a.call(ctx, "GET", "/events", nil, &out)
	return out.Events, err
}

func (a adapter) shutdown(ctx context.Context) error {
	return a.call(ctx, "POST", "/shutdown", map[string]any{}, nil)
}

func (a adapter) call(ctx context.Context, method, path string, in, out any) error {
	return jsonCall(ctx, a.client, "adapter", method, a.base+path, in, out)
}

// jsonCall sends in as JSON and decodes a 2xx answer into out.
func jsonCall(ctx context.Context, client *http.Client, who, method, url string, in, out any) error {
	var body io.Reader
	if in != nil {
		b, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, url, body)
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("%s %s %s: %w", who, method, req.URL.Path, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(resp.Body)
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("%s %s %s answered %d: %s", who, method, req.URL.Path, resp.StatusCode, raw)
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s %s %s: %w in %s", who, method, req.URL.Path, err, raw)
	}
	return nil
}
