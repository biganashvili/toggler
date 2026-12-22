// Command toggler-conformance runs the provider conformance suite against a
// provider's test adapter, or serves the fake server on its own.
//
//	toggler-conformance run --adapter http://localhost:7000
//	toggler-conformance serve --sdk-addr :8081 --control-addr :8082
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"os/signal"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/biganashvili/toggler/conformance"
	"github.com/biganashvili/toggler/conformance/fakeserver"
	"github.com/biganashvili/toggler/conformance/runner"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	os.Exit(run(ctx, os.Args[1:], os.Stdout, os.Stderr))
}

const usage = `usage:
  toggler-conformance run --adapter URL [--sdk-addr ADDR] [--control-addr ADDR] [--server-url URL] [--only NAME,...]
  toggler-conformance serve [--sdk-addr ADDR] [--control-addr ADDR]
  toggler-conformance list
`

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printf(stderr, "%s", usage)
		return 2
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(stderr)
	adapterURL := fs.String("adapter", "", "base URL of the provider's test adapter")
	sdkAddr := fs.String("sdk-addr", "127.0.0.1:0", "where the fake server's SDK API listens")
	controlAddr := fs.String("control-addr", "127.0.0.1:0", "where the fake server's control API listens")
	serverURL := fs.String("server-url", "", "the SDK API's base URL as the provider reaches it (default: from --sdk-addr)")
	only := fs.String("only", "", "comma-separated scenario names to run (default: all)")
	if err := fs.Parse(args[1:]); err != nil {
		return 2
	}

	scenarios, err := runner.Load(conformance.Scenarios, "scenarios")
	if err != nil {
		println(stderr, err)
		return 1
	}

	switch args[0] {
	case "list":
		for _, sc := range scenarios {
			printf(stdout, "%-28s %s\n", sc.Name, runner.Cases[sc.Covers])
		}
		return 0

	case "serve":
		srv, err := fakeserver.Start(*sdkAddr, *controlAddr)
		if err != nil {
			println(stderr, err)
			return 1
		}
		defer srv.Close()
		printf(stdout, "fake server: SDK API %s, control API %s (SDK key %s)\n", srv.SDKURL(), srv.ControlURL(), fakeserver.SDKKey)
		<-ctx.Done()
		return 0

	case "run":
		if *adapterURL == "" {
			println(stderr, "run needs --adapter")
			return 2
		}
		if *only != "" {
			wanted := map[string]bool{}
			for _, n := range strings.Split(*only, ",") {
				if n = strings.TrimSpace(n); n != "" {
					wanted[n] = true
				}
			}
			scenarios = slices.DeleteFunc(scenarios, func(sc runner.Scenario) bool { return !wanted[sc.Name] })
			for _, sc := range scenarios {
				delete(wanted, sc.Name)
			}
			if len(wanted) > 0 {
				printf(stderr, "--only names unknown scenarios %v; see toggler-conformance list\n", slices.Sorted(maps.Keys(wanted)))
				return 2
			}
		}
		srv, err := fakeserver.Start(*sdkAddr, *controlAddr)
		if err != nil {
			println(stderr, err)
			return 1
		}
		defer srv.Close()
		outcomes := runner.Run(ctx, runner.Config{AdapterURL: *adapterURL, Server: srv, ServerURL: *serverURL}, scenarios)
		failed := 0
		for _, o := range outcomes {
			verdict := "PASS"
			if !o.Passed {
				verdict, failed = "FAIL", failed+1
			}
			printf(stdout, "%s  %-28s %6s\n", verdict, o.Scenario, o.Took.Round(100*time.Millisecond))
			if !o.Passed {
				printf(stdout, "      %s\n", o.Failure)
			}
		}
		printf(stdout, "\n%d of %d scenarios passed\n", len(outcomes)-failed, len(outcomes))
		if failed > 0 {
			return 1
		}
		return 0

	default:
		printf(stderr, "%s", usage)
		return 2
	}
}

// printf and println write to the console; there is nothing useful to do
// if that fails.
func printf(w io.Writer, format string, args ...any) { _, _ = fmt.Fprintf(w, format, args...) }

func println(w io.Writer, args ...any) { _, _ = fmt.Fprintln(w, args...) }
