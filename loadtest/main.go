// Command loadtest measures how many streaming connections and flag fetches
// one server copy handles (docs/site/operate/capacity.md). run.sh runs it
// against a fresh server in Docker; it can also be pointed at any fresh
// install, which it sets up itself.
//
// It opens the streams as fast as it can, as after a restart, leaves them
// open to measure what idle ones cost, then changes a flag a few times and
// times how long each stream takes to hear. Last it fetches flags with the
// streams still open. It prints one JSON object.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	Streams       int     `json:"streams"`
	Flags         int     `json:"flags"`
	SnapshotBytes int     `json:"snapshot_bytes"`
	Opened        int     `json:"opened"`          // of Streams
	OpenSeconds   float64 `json:"open_seconds"`    // until the last had its snapshot
	OpenError     string  `json:"open_error"`      // the first, if any
	IdleCPU       float64 `json:"idle_cpu"`        // cores, with only pings
	IdleRSSMiB    float64 `json:"idle_rss_mib"`    // the process alone, without its sockets' buffers
	Goroutines    float64 `json:"goroutines"`      // while idle
	Changes       int     `json:"changes"`         // flag changes made
	Missed        int     `json:"missed"`          // streams that didn't hear within the limit, over all changes
	Change        spread  `json:"change"`          // from sending a change to a stream having it
	Dropped       int64   `json:"dropped"`         // streams that ended early
	Full          fetches `json:"fetch_200"`       // as many as it can
	NotModified   fetches `json:"fetch_304"`       // as many as it can, with If-None-Match
	Paced         fetches `json:"fetch_200_paced"` // at a fixed rate, while flags change
}

// spread is how long something took, in milliseconds.
type spread struct {
	P50 float64 `json:"p50_ms"`
	P99 float64 `json:"p99_ms"`
	Max float64 `json:"max_ms"`
}

type fetches struct {
	PerSecond float64 `json:"per_second"`
	Errors    int64   `json:"errors"`
	CPU       float64 `json:"cpu"` // cores the server used
	spread
}

func main() {
	log.SetFlags(log.Ltime)
	base := flag.String("url", "http://server:8080", "the server, freshly installed")
	streams := flag.Int("streams", 10_000, "streams to open")
	flagCount := flag.Int("flags", 100, "flags in the environment")
	dialers := flag.Int("dialers", 500, "streams being opened at once")
	idle := flag.Duration("idle", 30*time.Second, "how long to watch idle streams; longer than the server's 25s ping")
	changes := flag.Int("changes", 5, "flag changes")
	limit := flag.Duration("limit", 15*time.Second, "how long a change may take to reach every stream")
	fetchFor := flag.Duration("fetch", 8*time.Second, "how long each fetch test runs")
	clients := flag.Int("clients", 64, "connections fetching at once")
	rate := flag.Int("rate", 1000, "fetches per second in the paced test")
	flag.Parse()

	u, err := url.Parse(*base)
	if err != nil {
		log.Fatal(err)
	}
	t := &test{base: *base, host: u.Host, res: result{Streams: *streams, Flags: *flagCount}}
	if err := t.run(*dialers, *idle, *changes, *limit, *fetchFor, *clients, *rate); err != nil {
		log.Fatal(err)
	}
	if err := json.NewEncoder(os.Stdout).Encode(t.res); err != nil {
		log.Fatal(err)
	}
}

type test struct {
	base, host string
	key        string // the SDK key
	etag       string
	api        *http.Client
	revision   int
	res        result

	version  atomic.Int64 // the version streams are to hear of
	heard    chan time.Time
	dropped  atomic.Int64
	stopping atomic.Bool
}

func (t *test) run(dialers int, idle time.Duration, changes int, limit, fetchFor time.Duration, clients, rate int) error {
	if err := t.setUp(); err != nil {
		return fmt.Errorf("setting up: %w", err)
	}
	log.Printf("opening %d streams", t.res.Streams)
	conns := t.open(dialers)
	log.Printf("%d open in %.1fs %s", t.res.Opened, t.res.OpenSeconds, t.res.OpenError)

	before, err := t.scrape()
	if err != nil {
		return err
	}
	time.Sleep(idle)
	after, err := t.scrape()
	if err != nil {
		return err
	}
	t.res.IdleCPU = cores(before, after)
	t.res.IdleRSSMiB = after["process_resident_memory_bytes"] / (1 << 20)
	t.res.Goroutines = after["go_goroutines"]
	log.Printf("idle: %.2f cores, %.0f MiB", t.res.IdleCPU, t.res.IdleRSSMiB)

	var took []time.Duration
	for range changes {
		d, err := t.change(limit)
		if err != nil {
			return err
		}
		took = append(took, d...)
		t.res.Missed += t.res.Opened - len(d)
		time.Sleep(time.Second)
	}
	t.res.Changes, t.res.Change = changes, spreadOf(took)
	log.Printf("changes: %+v, %d missed", t.res.Change, t.res.Missed)

	if t.res.Full, err = t.fetch(fetchFor, clients, 0, ""); err != nil {
		return err
	}
	if _, t.etag, err = t.snapshot(); err != nil {
		return err
	}
	if t.res.NotModified, err = t.fetch(fetchFor, clients, 0, t.etag); err != nil {
		return err
	}
	stop := make(chan struct{})
	var changing sync.WaitGroup
	changing.Go(func() {
		for {
			select {
			case <-stop:
				return
			case <-time.After(2 * time.Second):
				if _, err := t.change(limit); err != nil {
					log.Print("changing a flag while fetching: ", err)
				}
			}
		}
	})
	t.res.Paced, err = t.fetch(fetchFor, clients, rate, "")
	close(stop)
	changing.Wait()
	log.Printf("fetches: %+v", []fetches{t.res.Full, t.res.NotModified, t.res.Paced})
	t.res.Dropped = t.dropped.Load()
	t.stopping.Store(true)
	for _, c := range conns {
		_ = c.Close()
	}
	return err
}

// call makes an admin API request, waiting out its rate limit.
func (t *test) call(method, path string, in, out any) error {
	body, err := json.Marshal(in)
	if err != nil {
		return err
	}
	for {
		req, err := http.NewRequestWithContext(context.Background(), method, t.base+path, bytes.NewReader(body))
		if err != nil {
			return err
		}
		req.Header.Set("Content-Type", "application/json")
		resp, err := t.api.Do(req)
		if err != nil {
			return err
		}
		raw, err := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		switch {
		case err != nil:
			return err
		case resp.StatusCode == http.StatusTooManyRequests:
			time.Sleep(time.Second)
			continue
		case resp.StatusCode > 299:
			return fmt.Errorf("%s %s answered %d: %s", method, path, resp.StatusCode, raw)
		case out != nil:
			return json.Unmarshal(raw, out)
		}
		return nil
	}
}

// setUp makes the first admin, an environment with flags, and an SDK key.
func (t *test) setUp() error {
	jar, err := cookiejar.New(nil)
	if err != nil {
		return err
	}
	t.api = &http.Client{Jar: insecureJar{jar}, Timeout: 30 * time.Second}
	ready := false
	for range 60 {
		if resp, err := t.api.Get(t.base + "/readyz"); err == nil { //nolint:noctx // the client has a timeout
			_ = resp.Body.Close()
			if ready = resp.StatusCode == http.StatusOK; ready {
				break
			}
		}
		time.Sleep(500 * time.Millisecond)
	}
	if !ready {
		return errors.New("the server did not become ready within 30s")
	}
	who := map[string]string{"email": "load@example.com", "password": "load-test-password"}
	if err := t.call("POST", "/api/v1/setup", who, nil); err != nil {
		return err
	}
	if err := t.call("POST", "/api/v1/auth/login", who, nil); err != nil {
		return err
	}
	if err := t.call("POST", "/api/v1/projects", map[string]string{"key": "load"}, nil); err != nil {
		return err
	}
	if err := t.call("POST", "/api/v1/projects/load/environments", map[string]string{"key": "prod"}, nil); err != nil {
		return err
	}
	for i := range t.res.Flags {
		if err := t.call("POST", "/api/v1/projects/load/flags",
			map[string]any{"key": fmt.Sprintf("feature-number-%04d", i), "type": "string", "value": "v0"}, nil); err != nil {
			return err
		}
	}
	t.revision = 1
	var key struct {
		Key string `json:"key"`
	}
	if err := t.call("POST", "/api/v1/projects/load/environments/prod/sdk-keys", map[string]any{}, &key); err != nil {
		return err
	}
	if t.key = key.Key; t.key == "" {
		return errors.New("the server returned no SDK key")
	}
	t.res.SnapshotBytes, t.etag, err = t.snapshot()
	return err
}

// insecureJar sends the session cookie over plain http, which its Secure
// flag forbids: in the test network there is no TLS.
type insecureJar struct{ http.CookieJar }

func (j insecureJar) SetCookies(u *url.URL, cookies []*http.Cookie) {
	for _, c := range cookies {
		c.Secure = false
	}
	j.CookieJar.SetCookies(u, cookies)
}

func (t *test) snapshot() (size int, etag string, err error) {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, t.base+"/sdk/v1/flags", nil)
	if err != nil {
		return 0, "", err
	}
	req.Header.Set("Authorization", "Bearer "+t.key)
	resp, err := t.api.Do(req)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(resp.Body)
	return len(body), resp.Header.Get("ETag"), err
}

// open opens every stream, dialers at a time, and waits for each to get its
// first snapshot. It uses plain connections: an http.Client would need more
// memory for each stream than the server does.
func (t *test) open(dialers int) []net.Conn {
	t.heard = make(chan time.Time, t.res.Streams)
	var (
		mu    sync.Mutex
		conns []net.Conn
		wg    sync.WaitGroup
		slots = make(chan struct{}, dialers)
	)
	start := time.Now()
	for range t.res.Streams {
		slots <- struct{}{}
		wg.Go(func() {
			defer func() { <-slots }()
			conn, events, err := t.openStream()
			mu.Lock()
			defer mu.Unlock()
			if err != nil {
				if t.res.OpenError == "" {
					t.res.OpenError = err.Error()
				}
				return
			}
			conns = append(conns, conn)
			go t.follow(events)
		})
	}
	wg.Wait()
	t.res.OpenSeconds, t.res.Opened = time.Since(start).Seconds(), len(conns)
	return conns
}

func (t *test) openStream() (net.Conn, *bufio.Reader, error) {
	conn, err := (&net.Dialer{Timeout: 30 * time.Second}).DialContext(context.Background(), "tcp", t.host)
	if err != nil {
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(30 * time.Second))
	events, err := func() (*bufio.Reader, error) {
		if _, err := fmt.Fprintf(conn, "GET /sdk/v1/stream HTTP/1.1\r\nHost: %s\r\nAuthorization: Bearer %s\r\nAccept: text/event-stream\r\n\r\n", t.host, t.key); err != nil {
			return nil, err
		}
		resp, err := http.ReadResponse(bufio.NewReaderSize(conn, 2048), nil) //nolint:bodyclose // it is the stream
		if err != nil {
			return nil, err
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("the stream answered %d", resp.StatusCode)
		}
		events := bufio.NewReaderSize(resp.Body, 1024)
		_, err = nextSnapshot(events)
		return events, err
	}()
	if err != nil {
		_ = conn.Close()
		return nil, nil, err
	}
	_ = conn.SetDeadline(time.Time{})
	return conn, events, nil
}

// follow reports when a stream has the version being waited for.
func (t *test) follow(events *bufio.Reader) {
	reported := int64(0)
	for {
		v, err := nextSnapshot(events)
		if err != nil {
			if !t.stopping.Load() {
				t.dropped.Add(1)
			}
			return
		}
		if want := t.version.Load(); want > reported && v >= want {
			reported = want
			t.heard <- time.Now()
		}
	}
}

// nextSnapshot reads one whole snapshot event and returns its version.
func nextSnapshot(r *bufio.Reader) (version int64, err error) {
	hasData := false
	for {
		line, err := r.ReadSlice('\n')
		long := errors.Is(err, bufio.ErrBufferFull)
		if err != nil && !long {
			return 0, err
		}
		if id, ok := bytes.CutPrefix(line, []byte("id: ")); ok {
			if version, err = strconv.ParseInt(string(bytes.TrimSpace(id)), 10, 64); err != nil {
				return 0, err
			}
		}
		hasData = hasData || bytes.HasPrefix(line, []byte("data: "))
		blank := len(line) == 1
		for long { // the rest of a long line
			_, err = r.ReadSlice('\n')
			if long = errors.Is(err, bufio.ErrBufferFull); err != nil && !long {
				return 0, err
			}
		}
		if blank && hasData {
			return version, nil
		}
	}
}

// change sets a flag and returns how long each open stream took to hear,
// counted from just before the request.
func (t *test) change(limit time.Duration) ([]time.Duration, error) {
	for len(t.heard) > 0 { // stragglers from an earlier change
		<-t.heard
	}
	_, etag, err := t.snapshot()
	if err != nil {
		return nil, err
	}
	version, err := strconv.ParseInt(strings.Trim(etag[strings.LastIndex(etag, "-")+1:], `"`), 10, 64)
	if err != nil {
		return nil, err
	}
	t.version.Store(version + 1)
	start := time.Now()
	if err := t.call("PUT", "/api/v1/projects/load/flags/feature-number-0000/values/prod",
		map[string]any{"value": fmt.Sprintf("v%d", t.revision), "expected_revision": t.revision}, nil); err != nil {
		return nil, err
	}
	t.revision++
	took := make([]time.Duration, 0, t.res.Opened)
	deadline := time.After(limit)
	for len(took) < t.res.Opened-int(t.dropped.Load()) {
		select {
		case at := <-t.heard:
			took = append(took, at.Sub(start))
		case <-deadline:
			return took, nil
		}
	}
	return took, nil
}

// fetch GETs /sdk/v1/flags over clients connections for a while: as fast as
// they are answered, or rate times a second in all. When paced, a fetch is
// timed from when it was due, so waiting for a busy server counts.
func (t *test) fetch(d time.Duration, clients, rate int, etag string) (fetches, error) {
	want := http.StatusOK
	if etag != "" {
		want = http.StatusNotModified
	}
	client := &http.Client{Timeout: 10 * time.Second, Transport: &http.Transport{MaxIdleConnsPerHost: clients}}
	defer client.CloseIdleConnections()
	before, err := t.scrape()
	if err != nil {
		return fetches{}, err
	}
	var (
		wg     sync.WaitGroup
		failed atomic.Int64
		all    = make([][]time.Duration, clients)
		start  = time.Now()
	)
	for i := range clients {
		wg.Go(func() {
			for n := 0; time.Since(start) < d; n++ {
				due := time.Now()
				if rate > 0 {
					due = start.Add(time.Duration(n*clients+i) * time.Second / time.Duration(rate))
					if due.Sub(start) >= d {
						return
					}
					time.Sleep(time.Until(due))
				}
				if err := t.fetchOnce(client, etag, want); err != nil {
					failed.Add(1)
					continue
				}
				all[i] = append(all[i], time.Since(due))
			}
		})
	}
	wg.Wait()
	took := slices.Concat(all...)
	f := fetches{PerSecond: float64(len(took)) / time.Since(start).Seconds(), Errors: failed.Load(), spread: spreadOf(took)}
	after, err := t.scrape()
	f.CPU = cores(before, after)
	return f, err
}

func (t *test) fetchOnce(client *http.Client, etag string, want int) error {
	req, err := http.NewRequestWithContext(context.Background(), http.MethodGet, t.base+"/sdk/v1/flags", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+t.key)
	if etag != "" {
		req.Header.Set("If-None-Match", etag)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if _, err := io.Copy(io.Discard, resp.Body); err != nil {
		return err
	}
	if resp.StatusCode != want {
		return fmt.Errorf("answered %d", resp.StatusCode)
	}
	return nil
}

// scrape reads the server's metrics without labels, and when.
func (t *test) scrape() (map[string]float64, error) {
	resp, err := t.api.Get(t.base + "/metrics") //nolint:noctx // the client has a timeout
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	m := map[string]float64{"at": float64(time.Now().UnixNano()) / 1e9}
	sc := bufio.NewScanner(resp.Body)
	for sc.Scan() {
		if name, value, ok := strings.Cut(sc.Text(), " "); ok && name != "#" {
			if v, err := strconv.ParseFloat(value, 64); err == nil {
				m[name] = v
			}
		}
	}
	return m, sc.Err()
}

func cores(before, after map[string]float64) float64 {
	const cpu = "process_cpu_seconds_total"
	return (after[cpu] - before[cpu]) / (after["at"] - before["at"])
}

func spreadOf(d []time.Duration) spread {
	if len(d) == 0 {
		return spread{}
	}
	slices.Sort(d)
	at := func(q float64) float64 { return float64(d[int(q*float64(len(d)-1))].Microseconds()) / 1000 }
	return spread{P50: at(.5), P99: at(.99), Max: at(1)}
}
