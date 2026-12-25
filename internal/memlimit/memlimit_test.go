package memlimit

import (
	"testing"
	"testing/fstest"
)

func TestGoal(t *testing.T) {
	const v1, v2 = "memory/memory.limit_in_bytes", "memory.max"
	for name, c := range map[string]struct {
		file, content string
		want          int64
	}{
		"version 2":           {v2, "1000000\n", 800000},
		"version 2, no limit": {v2, "max\n", 0},
		"version 1":           {v1, "1000000\n", 800000},
		"version 1, no limit": {v1, "9223372036854771712\n", 0},
		"not in a container":  {"other", "1", 0},
		"nonsense":            {v2, "-5", 0},
	} {
		if got := goal(fstest.MapFS{c.file: {Data: []byte(c.content)}}); got != c.want {
			t.Errorf("%s: goal = %d, want %d", name, got, c.want)
		}
	}
}

func TestGOMEMLIMITWins(t *testing.T) {
	if got := Set(func(string) string { return "1GiB" }); got != 0 {
		t.Errorf("Set = %d with GOMEMLIMIT set, want 0", got)
	}
}
