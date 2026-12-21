package e2e

import (
	"strings"
	"testing"

	"github.com/biganashvili/toggler/internal/servertest"
)

func TestMissingRequiredSettingStopsServerWithClearError(t *testing.T) {
	for _, name := range []string{"DATABASE_URL", "PUBLIC_URL"} {
		t.Run(name, func(t *testing.T) {
			env := servertest.DefaultEnv(t)
			delete(env, name)

			res := servertest.Run(t, env)

			if res.ExitCode == 0 {
				t.Fatalf("server exited with 0, want non-zero; output:\n%s", res.Output)
			}
			if !anyErrorMentions(res.Logs, name) {
				t.Fatalf("no error log line mentions %s; output:\n%s", name, res.Output)
			}
		})
	}
}

func anyErrorMentions(logs []servertest.LogLine, s string) bool {
	for _, l := range logs {
		if l.Level() != "ERROR" {
			continue
		}
		for _, v := range l {
			if str, ok := v.(string); ok && strings.Contains(str, s) {
				return true
			}
		}
	}
	return false
}

func TestInvalidSettingStopsServerWithClearError(t *testing.T) {
	cases := map[string]string{
		"PUBLIC_URL":   "not a url",
		"LOG_LEVEL":    "loud",
		"AUTO_MIGRATE": "maybe",
		"SESSION_TTL":  "a week",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			env := servertest.DefaultEnv(t)
			env[name] = value

			res := servertest.Run(t, env)

			if res.ExitCode == 0 {
				t.Fatalf("server exited with 0, want non-zero; output:\n%s", res.Output)
			}
			if !anyErrorMentions(res.Logs, name) {
				t.Fatalf("no error log line mentions %s; output:\n%s", name, res.Output)
			}
		})
	}
}
