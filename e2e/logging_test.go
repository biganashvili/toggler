package e2e

import (
	"net/http"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

func TestLogsAreJSONAtTheConfiguredLevel(t *testing.T) {
	countDebug := func(level string) int {
		env := servertest.DefaultEnv(t)
		env["LOG_LEVEL"] = level
		srv := servertest.Start(t, env)
		resp, err := http.Get(srv.URL + "/healthz")
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		res := srv.Stop(t)

		n := 0
		for _, l := range res.Logs {
			if l.Msg() == "<not JSON>" {
				t.Fatalf("log line is not JSON: %v", l["raw"])
			}
			if l.Level() == "DEBUG" {
				n++
			}
		}
		return n
	}

	if n := countDebug("debug"); n == 0 {
		t.Error("LOG_LEVEL=debug: want debug lines, got none")
	}
	if n := countDebug("info"); n != 0 {
		t.Errorf("LOG_LEVEL=info: want no debug lines, got %d", n)
	}
}
