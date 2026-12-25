// Package memlimit tells Go how much memory the container may use. Go
// doesn't look: under load it lets garbage build up past the limit, and the
// kernel kills the server (docs/site/operate/capacity.md).
package memlimit

import (
	"io/fs"
	"math"
	"os"
	"runtime/debug"
	"strconv"
	"strings"
)

// share of the container's memory that Go aims to stay within. The rest is
// for what Go doesn't count, mainly the buffers of open connections.
const share = 0.8

// Set makes Go collect garbage sooner as it nears the container's memory
// limit, and returns the number of bytes it aims for. It does nothing and
// returns 0 without a limit, or if GOMEMLIMIT is set: Go follows that itself.
func Set(getenv func(string) string) int64 {
	if getenv("GOMEMLIMIT") != "" {
		return 0
	}
	target := goal(os.DirFS("/sys/fs/cgroup"))
	if target > 0 {
		debug.SetMemoryLimit(target)
	}
	return target
}

// goal reads the limit from the cgroup file system: version 2's file, or
// else version 1's.
func goal(cgroup fs.FS) int64 {
	for _, name := range []string{"memory.max", "memory/memory.limit_in_bytes"} {
		raw, err := fs.ReadFile(cgroup, name)
		if err != nil {
			continue
		}
		limit, err := strconv.ParseInt(strings.TrimSpace(string(raw)), 10, 64)
		// No limit is "max" in version 2, and a number near the largest in 1.
		if err != nil || limit <= 0 || limit > math.MaxInt64/2 {
			return 0
		}
		return int64(float64(limit) * share)
	}
	return 0
}
