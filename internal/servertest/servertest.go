// Package servertest runs the real server program against a real Postgres
// database, so tests observe it only from the outside: HTTP, logs, exit code.
//
// Tests need TOGGLER_TEST_DATABASE_URL: a Postgres URL whose user may create
// databases. Each test gets a fresh database of its own.
package servertest

import (
	"bufio"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/biganashvili/toggler/internal/license"
	"github.com/jackc/pgx/v5"
)

const serverPackage = "github.com/biganashvili/toggler/cmd/server"

var binary string

// licenseKey signs test licenses. The server under test is built to check
// licenses against its public half instead of the real one.
var licenseKey ed25519.PrivateKey

const (
	startTimeout = 15 * time.Second // to start listening, or to exit on its own
	stopTimeout  = 10 * time.Second // to exit after SIGTERM
)

// Main builds the server program once, then runs the package's tests.
// Call it from TestMain.
func Main(m *testing.M) {
	dir, err := os.MkdirTemp("", "toggler-servertest-")
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	binary = filepath.Join(dir, "server")
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
	licenseKey = priv
	ldflags := "-X github.com/biganashvili/toggler/internal/license.publicKey=" + base64.StdEncoding.EncodeToString(pub)
	build := exec.Command("go", "build", "-ldflags", ldflags, "-o", binary, serverPackage)
	build.Stdout, build.Stderr = os.Stderr, os.Stderr
	if err := build.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "servertest: building the server failed:", err)
		os.Exit(1)
	}
	if err := loadContract(); err != nil {
		fmt.Fprintln(os.Stderr, "servertest:", err)
		os.Exit(1)
	}
	code := m.Run()
	os.RemoveAll(dir)
	if code == 0 && fullRun() {
		if missing := unexercised(); len(missing) > 0 {
			fmt.Fprintf(os.Stderr, "servertest: OpenAPI operations no test exercised:\n  %s\n", strings.Join(missing, "\n  "))
			code = 1
		}
	}
	os.Exit(code)
}

func adminURL(t testing.TB) string {
	t.Helper()
	u := os.Getenv("TOGGLER_TEST_DATABASE_URL")
	if u == "" {
		t.Fatal("TOGGLER_TEST_DATABASE_URL is not set: point it at a Postgres server where the user can create databases")
	}
	return u
}

// NewDatabase creates an empty database that is dropped when the test ends,
// and returns its URL.
func NewDatabase(t testing.TB) string {
	t.Helper()
	admin := adminURL(t)
	ctx := context.Background()
	conn, err := pgx.Connect(ctx, admin)
	if err != nil {
		t.Fatalf("connecting to the test Postgres: %v", err)
	}
	defer conn.Close(ctx)

	b := make([]byte, 6)
	_, _ = rand.Read(b)
	name := "toggler_test_" + hex.EncodeToString(b)
	if _, err := conn.Exec(ctx, "CREATE DATABASE "+name); err != nil {
		t.Fatalf("creating test database: %v", err)
	}
	t.Cleanup(func() {
		c, err := pgx.Connect(context.Background(), admin)
		if err != nil {
			t.Logf("dropping test database %s: %v", name, err)
			return
		}
		defer c.Close(context.Background())
		if _, err := c.Exec(context.Background(), "DROP DATABASE IF EXISTS "+name+" WITH (FORCE)"); err != nil {
			t.Logf("dropping test database %s: %v", name, err)
		}
	})

	u, err := url.Parse(admin)
	if err != nil {
		t.Fatalf("parsing TOGGLER_TEST_DATABASE_URL: %v", err)
	}
	u.Path = "/" + name
	return u.String()
}

// Env is the complete environment the server process sees. Delete a key to
// leave that variable unset.
type Env map[string]string

// DefaultEnv is a valid configuration with a fresh database and a free port.
func DefaultEnv(t testing.TB) Env {
	t.Helper()
	return Env{
		"DATABASE_URL": NewDatabase(t),
		"PUBLIC_URL":   "http://localhost:8080",
		"LISTEN_ADDR":  "127.0.0.1:0",
		"LOG_LEVEL":    "debug",
	}
}

// Server is a running server process.
type Server struct {
	// URL is the base URL the server listens on, e.g. http://127.0.0.1:53211.
	URL  string
	proc *process
}

// Logs returns every log line the server has written so far.
func (s *Server) Logs() []LogLine { return s.proc.logs() }

// Stop sends SIGTERM and waits for the process to exit.
func (s *Server) Stop(t testing.TB) Result {
	t.Helper()
	_ = s.proc.cmd.Process.Signal(syscall.SIGTERM)
	return s.proc.wait(t, stopTimeout)
}

// Start runs the server and waits until it has started: listening and, with
// AUTO_MIGRATE on, migrated. The process is stopped when the test ends.
func Start(t testing.TB, env Env) *Server {
	t.Helper()
	s := Launch(t, env)
	s.AwaitStarted(t)
	return s
}

// StartMany launches n copies of the server at the same moment, all with the
// same env, then waits until every one has started.
func StartMany(t testing.TB, env Env, n int) []*Server {
	t.Helper()
	procs := make([]*process, n)
	for i := range procs {
		procs[i] = startProcess(t, env)
	}
	servers := make([]*Server, n)
	for i, p := range procs {
		servers[i] = &Server{URL: awaitLog(t, p, "listening"), proc: p}
		servers[i].AwaitStarted(t)
	}
	return servers
}

// Launch runs the server and returns as soon as it is listening, possibly
// before it has finished migrating.
func Launch(t testing.TB, env Env) *Server {
	t.Helper()
	p := startProcess(t, env)
	return &Server{URL: awaitLog(t, p, "listening"), proc: p}
}

// AwaitStarted waits until the server logs that it has fully started.
func (s *Server) AwaitStarted(t testing.TB) {
	t.Helper()
	awaitLog(t, s.proc, "started")
}

// awaitLog waits for a log line with the given msg and returns http://<addr>
// if the line carries an addr.
func awaitLog(t testing.TB, p *process, msg string) string {
	t.Helper()
	deadline := time.After(startTimeout)
	for {
		for _, l := range p.logs() {
			if l.Msg() == msg {
				addr, _ := l["addr"].(string)
				return "http://" + addr
			}
		}
		select {
		case <-p.done:
			r := p.result()
			t.Fatalf("server exited with code %d before logging %q; logs:\n%s", r.ExitCode, msg, r.Output)
		case <-deadline:
			t.Fatalf("server did not log %q within %s; logs:\n%s", msg, startTimeout, p.output())
		case <-time.After(20 * time.Millisecond):
		}
	}
}

// Run runs the server and waits for it to exit on its own, e.g. because its
// configuration is invalid.
func Run(t testing.TB, env Env) Result {
	t.Helper()
	return startProcess(t, env).wait(t, startTimeout)
}

// Result is how a server process ended.
type Result struct {
	ExitCode int
	Logs     []LogLine
	Output   string // everything the process wrote, for failure messages
}

// LogLine is one JSON log line.
type LogLine map[string]any

func (l LogLine) Msg() string   { s, _ := l["msg"].(string); return s }
func (l LogLine) Level() string { s, _ := l["level"].(string); return s }

type process struct {
	cmd  *exec.Cmd
	done chan struct{}

	mu       sync.Mutex
	raw      strings.Builder
	lines    []LogLine
	exitCode int
}

func startProcess(t testing.TB, env Env) *process {
	t.Helper()
	if binary == "" {
		t.Fatal("servertest.Main was not called from TestMain")
	}
	cmd := exec.Command(binary)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH")}
	for k, v := range env {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	pr, pw := io.Pipe()
	cmd.Stdout, cmd.Stderr = pw, pw
	p := &process{cmd: cmd, done: make(chan struct{})}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting server: %v", err)
	}
	readDone := make(chan struct{})
	go func() { p.read(pr); close(readDone) }()
	go func() {
		err := cmd.Wait()
		pw.Close()
		<-readDone
		code := 0
		var ee *exec.ExitError
		if errors.As(err, &ee) {
			code = ee.ExitCode()
		}
		p.mu.Lock()
		p.exitCode = code
		p.mu.Unlock()
		close(p.done)
	}()
	t.Cleanup(func() {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Signal(syscall.SIGTERM)
			select {
			case <-p.done:
			case <-time.After(stopTimeout):
				_ = cmd.Process.Kill()
				<-p.done
			}
		}
	})
	return p
}

func (p *process) read(r io.Reader) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		p.mu.Lock()
		p.raw.WriteString(line + "\n")
		var l LogLine
		if json.Unmarshal([]byte(line), &l) == nil {
			p.lines = append(p.lines, l)
		} else {
			p.lines = append(p.lines, LogLine{"msg": "<not JSON>", "raw": line})
		}
		p.mu.Unlock()
	}
}

func (p *process) logs() []LogLine {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]LogLine(nil), p.lines...)
}

func (p *process) output() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.raw.String()
}

func (p *process) result() Result {
	p.mu.Lock()
	defer p.mu.Unlock()
	return Result{ExitCode: p.exitCode, Logs: append([]LogLine(nil), p.lines...), Output: p.raw.String()}
}

func (p *process) wait(t testing.TB, timeout time.Duration) Result {
	t.Helper()
	select {
	case <-p.done:
	case <-time.After(timeout):
		_ = p.cmd.Process.Kill()
		<-p.done
		t.Fatalf("server did not exit within %s; logs:\n%s", timeout, p.output())
	}
	return p.result()
}

// Connect opens a connection to databaseURL that is closed when the test ends.
// Use it to check what the server left in the database, e.g. its migrations.
func Connect(t testing.TB, databaseURL string) *pgx.Conn {
	t.Helper()
	conn, err := pgx.Connect(context.Background(), databaseURL)
	if err != nil {
		t.Fatalf("connecting to %s: %v", databaseURL, err)
	}
	t.Cleanup(func() { conn.Close(context.Background()) })
	return conn
}

// With returns a copy of env with key set to value.
func (e Env) With(key, value string) Env {
	c := make(Env, len(e)+1)
	for k, v := range e {
		c[k] = v
	}
	c[key] = value
	return c
}

// CutOffDatabase stops anyone from connecting to databaseURL's database and
// ends the connections already open, as if Postgres had gone away. The
// database is still dropped when the test ends.
func CutOffDatabase(t testing.TB, databaseURL string) {
	t.Helper()
	u, err := url.Parse(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	name := strings.TrimPrefix(u.Path, "/")
	conn := Connect(t, adminURL(t))
	ctx := context.Background()
	if _, err := conn.Exec(ctx, "ALTER DATABASE "+name+" WITH ALLOW_CONNECTIONS false"); err != nil {
		t.Fatalf("cutting off %s: %v", name, err)
	}
	if _, err := conn.Exec(ctx,
		"SELECT pg_terminate_backend(pid) FROM pg_stat_activity WHERE datname = $1 AND pid <> pg_backend_pid()", name); err != nil {
		t.Fatalf("ending connections to %s: %v", name, err)
	}
}

// SignLicense returns a license file for l that the server under test accepts.
func SignLicense(t testing.TB, l license.License) string {
	t.Helper()
	raw, err := license.Sign(l, licenseKey)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

// SignLicenseWithOtherKey returns a well-formed license file for l signed by
// a key the server doesn't trust.
func SignLicenseWithOtherKey(t testing.TB, l license.License) string {
	t.Helper()
	_, other, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := license.Sign(l, other)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
