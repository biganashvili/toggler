package servertest

import (
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/pb33f/libopenapi"
	validator "github.com/pb33f/libopenapi-validator"
	"github.com/pb33f/libopenapi-validator/paths"
	v3 "github.com/pb33f/libopenapi/datamodel/high/v3"
)

// The OpenAPI spec is the contract for every endpoint. Client checks each
// response against it, and a full test run fails if a documented operation
// was never exercised. Together these keep spec and handlers in step.

var contract struct {
	model     *v3.Document
	validator validator.Validator

	mu        sync.Mutex
	exercised map[string]bool // "GET /sdk/v1/flags"
}

// specPath is api/openapi.yaml at the repository root.
func specPath() string {
	_, file, _, _ := runtime.Caller(0)
	return filepath.Join(filepath.Dir(file), "..", "..", "api", "openapi.yaml")
}

func loadContract() error {
	raw, err := os.ReadFile(specPath())
	if err != nil {
		return fmt.Errorf("reading the OpenAPI spec: %w", err)
	}
	doc, err := libopenapi.NewDocument(raw)
	if err != nil {
		return fmt.Errorf("parsing the OpenAPI spec: %w", err)
	}
	v, errs := validator.NewValidator(doc)
	if len(errs) > 0 {
		return fmt.Errorf("building the OpenAPI validator: %v", errs)
	}
	if ok, verrs := v.ValidateDocument(); !ok {
		return fmt.Errorf("the OpenAPI spec is not valid OpenAPI: %s", describe(verrs))
	}
	m, err := doc.BuildV3Model()
	if err != nil {
		return fmt.Errorf("building the OpenAPI model: %w", err)
	}
	contract.model = &m.Model
	contract.validator = v
	contract.exercised = map[string]bool{}
	return nil
}

var contractOnce struct {
	sync.Once
	err error
}

// ContractClient is Client for test packages that don't run the server
// through Main, such as the conformance fake server's: it loads the spec on
// first use. Main's check that every operation was exercised doesn't apply.
func ContractClient(t testing.TB) *http.Client {
	t.Helper()
	contractOnce.Do(func() {
		if contract.model == nil {
			contractOnce.err = loadContract()
		}
	})
	if contractOnce.err != nil {
		t.Fatal(contractOnce.err)
	}
	return Client()
}

// Client is the HTTP client tests use to talk to the server. Each response
// must match the OpenAPI spec, or the request returns an error.
func Client() *http.Client { return &http.Client{Transport: checkingTransport{}} }

type checkingTransport struct{}

func (checkingTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	resp, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return nil, err
	}
	pathItem, findErrs, pattern := paths.FindPath(req, contract.model, nil)
	operation := req.Method + " " + pattern
	documented := len(findErrs) == 0 && pattern != ""
	if strings.HasPrefix(resp.Header.Get("Content-Type"), "text/event-stream") {
		return checkStream(req, resp, pathItem, documented, operation)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		return nil, err
	}
	resp.Body = io.NopCloser(bytes.NewReader(body))

	if !documented {
		// Only "no such endpoint" answers are allowed for undocumented routes,
		// and 402 on the paths reserved for paid features (see the spec's
		// description): their operations are documented as they are built.
		if resp.StatusCode == http.StatusNotFound || resp.StatusCode == http.StatusMethodNotAllowed ||
			resp.StatusCode == http.StatusPaymentRequired && reservedForPaid(req.URL.Path) {
			return resp, nil
		}
		return nil, fmt.Errorf("%s %s answered %d but is not in the OpenAPI spec", req.Method, req.URL.Path, resp.StatusCode)
	}

	markExercised(operation)

	check := *resp
	check.Body = io.NopCloser(bytes.NewReader(body))
	if ok, verrs := contract.validator.ValidateHttpResponse(req, &check); !ok {
		return nil, fmt.Errorf("%s %s: response %d does not match the OpenAPI spec: %s\nbody: %s",
			req.Method, req.URL.Path, resp.StatusCode, describe(verrs), body)
	}
	return resp, nil
}

// checkStream checks a server-sent events response without reading its
// body, which never ends: the operation must document this status with a
// text/event-stream response. Event contents are left to the tests.
func checkStream(req *http.Request, resp *http.Response, pathItem *v3.PathItem, documented bool, operation string) (*http.Response, error) {
	if documented {
		documented = false
		op := pathItem.GetOperations().GetOrZero(strings.ToLower(req.Method))
		if op != nil && op.Responses != nil {
			if r := op.Responses.Codes.GetOrZero(fmt.Sprint(resp.StatusCode)); r != nil && r.Content != nil {
				documented = r.Content.GetOrZero("text/event-stream") != nil
			}
		}
	}
	if !documented {
		_ = resp.Body.Close()
		return nil, fmt.Errorf("%s %s: a %d event stream is not in the OpenAPI spec", req.Method, req.URL.Path, resp.StatusCode)
	}
	markExercised(operation)
	return resp, nil
}

func markExercised(operation string) {
	contract.mu.Lock()
	defer contract.mu.Unlock()
	contract.exercised[operation] = true
}

// Writes lists the documented operations that aren't reads, such as
// "POST /api/v1/projects".
func Writes() []string {
	var out []string
	for p := contract.model.Paths.PathItems.First(); p != nil; p = p.Next() {
		for op := p.Value().GetOperations().First(); op != nil; op = op.Next() {
			if op.Key() != "get" {
				out = append(out, strings.ToUpper(op.Key())+" "+p.Key())
			}
		}
	}
	return out
}

// unexercised lists documented operations no test called through Client.
func unexercised() []string {
	contract.mu.Lock()
	defer contract.mu.Unlock()
	var missing []string
	for p := contract.model.Paths.PathItems.First(); p != nil; p = p.Next() {
		for op := p.Value().GetOperations().First(); op != nil; op = op.Next() {
			key := strings.ToUpper(op.Key()) + " " + p.Key()
			if !contract.exercised[key] {
				missing = append(missing, key)
			}
		}
	}
	sort.Strings(missing)
	return missing
}

// fullRun reports whether every test ran, i.e. no -run or -skip filter.
func fullRun() bool {
	for _, name := range []string{"test.run", "test.skip"} {
		if f := flag.Lookup(name); f != nil && f.Value.String() != "" {
			return false
		}
	}
	return true
}

// describe formats validation errors for a failure message.
func describe(errs any) string { return fmt.Sprintf("%v", errs) }

// paidPrefixes are the paths reserved for paid features, as the spec's
// description lists them.
var paidPrefixes = []string{"/api/v1/sso", "/api/v1/scim", "/api/v1/roles", "/api/v1/audit/export", "/api/v1/audit/retention"}

func reservedForPaid(path string) bool {
	for _, p := range paidPrefixes {
		if rest, ok := strings.CutPrefix(path, p); ok && (rest == "" || rest[0] == '/') {
			return true
		}
	}
	return false
}
