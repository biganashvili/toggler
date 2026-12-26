package api

import (
	"net"
	"net/http"
	"strconv"
	"time"

	"github.com/biganashvili/toggler/internal/ratelimit"
)

// limits are the rate limits on /api/v1 (PLAN S2). The SDK and OFREP
// endpoints are not limited.
type limits struct {
	apiPerIP        *ratelimit.Limiter // every /api/v1 request
	apiPerUser      *ratelimit.Limiter // every signed-in request
	authPerIP       *ratelimit.Limiter // login, setup and password attempts
	loginPerEmail   *ratelimit.Limiter // login attempts per account
	passwordPerUser *ratelimit.Limiter // password change attempts per signed-in user
}

func newLimits() limits {
	return limits{
		apiPerIP:        ratelimit.New(600, 100*time.Millisecond), // 600 at once, 10/s after
		apiPerUser:      ratelimit.New(300, 200*time.Millisecond), // 300 at once, 5/s after
		authPerIP:       ratelimit.New(20, 3*time.Second),         // 20 at once, 20/min after
		loginPerEmail:   ratelimit.New(5, 12*time.Second),         // 5 at once, 5/min after
		passwordPerUser: ratelimit.New(5, 12*time.Second),         // the same
	}
}

// clientIP is the address the request came from. Proxy headers such as
// X-Forwarded-For are not trusted.
func clientIP(r *http.Request) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		return r.RemoteAddr
	}
	return host
}

// allow takes one event for key from l, writing a 429 problem and returning
// false if none is left.
func allow(w http.ResponseWriter, l *ratelimit.Limiter, key string) bool {
	ok, wait := l.Allow(key)
	if !ok {
		w.Header().Set("Retry-After", strconv.Itoa(ratelimit.RetryAfterSeconds(wait)))
		WriteProblem(w, http.StatusTooManyRequests, "too many requests; try again later")
	}
	return ok
}

// limitPerIP applies the per-IP limit to every request.
func (h *Handler) limitPerIP(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if allow(w, h.limits.apiPerIP, clientIP(r)) {
			next.ServeHTTP(w, r)
		}
	})
}
