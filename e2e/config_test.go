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
			assertStopsWithErrorMentioning(t, env, name)
		})
	}
}

// assertStopsWithErrorMentioning runs the server with env and checks that it
// exits with a non-zero code and an error log line naming setting.
func assertStopsWithErrorMentioning(t *testing.T, env servertest.Env, setting string) {
	t.Helper()
	res := servertest.Run(t, env)
	if res.ExitCode == 0 {
		t.Fatalf("server exited with 0, want non-zero; output:\n%s", res.Output)
	}
	if !anyErrorMentions(res.Logs, setting) {
		t.Fatalf("no error log line mentions %s; output:\n%s", setting, res.Output)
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
		"PUBLIC_URL":                     "not a url",
		"LOG_LEVEL":                      "loud",
		"AUTO_MIGRATE":                   "maybe",
		"SESSION_TTL":                    "a week",
		"CHANGE_REQUEST_TTL":             "14d",
		"CHANGE_REQUEST_EXPIRY_INTERVAL": "0s",
		"OTEL_EXPORTER_OTLP_ENDPOINT":    "collector:4318",
		"METRICS_ENABLED":                "sometimes",
	}
	for name, value := range cases {
		t.Run(name, func(t *testing.T) {
			env := servertest.DefaultEnv(t)
			env[name] = value
			assertStopsWithErrorMentioning(t, env, name)
		})
	}
}

func TestLogLevelAcceptsOnlyTheFourNamedLevels(t *testing.T) {
	env := servertest.DefaultEnv(t)
	env["LOG_LEVEL"] = "info+2"
	assertStopsWithErrorMentioning(t, env, "LOG_LEVEL")
}
