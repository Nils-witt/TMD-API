package middleware

import (
	"math"
	"net/http"
	"strconv"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/time/rate"

	"github.com/nils-witt/universal-go-api/internal/delivery/http/problem"
)

// limiterIdle is how long an idle caller's limiter is kept.
const limiterIdle = 10 * time.Minute

// RateLimit limits the requests of each caller with a token bucket: up to
// Burst requests at once, refilled at PerMinute per minute. Callers are the
// authenticated principal, or the client address before authentication.
// Limits are per instance.
type RateLimit struct {
	PerMinute int
	Burst     int
}

// RateLimiter answers 429 Too Many Requests (with Retry-After) to callers
// exceeding l. A zero PerMinute disables it.
func RateLimiter(l RateLimit) gin.HandlerFunc {
	if l.PerMinute <= 0 {
		return func(c *gin.Context) { c.Next() }
	}

	burst := max(l.Burst, 1)
	limiters := &limiterSet{
		limit: rate.Limit(float64(l.PerMinute) / 60), burst: burst,
		callers: map[string]*callerLimiter{}, now: time.Now,
	}

	return func(c *gin.Context) {
		key := "ip:" + c.ClientIP()
		if p, ok := PrincipalFrom(c); ok && p.Subject != "" {
			key = "sub:" + p.Subject
		}

		if wait, ok := limiters.allow(key); !ok {
			c.Header("Retry-After", strconv.Itoa(int(math.Ceil(wait.Seconds()))))
			problem.Write(c, http.StatusTooManyRequests, "rate limit exceeded, retry later")

			return
		}

		c.Next()
	}
}

type callerLimiter struct {
	lim  *rate.Limiter
	seen time.Time
}

type limiterSet struct {
	limit rate.Limit
	burst int
	now   func() time.Time

	mu        sync.Mutex
	callers   map[string]*callerLimiter
	lastSweep time.Time
}

// allow takes a token of key's bucket, or reports how long until one is
// available.
func (s *limiterSet) allow(key string) (time.Duration, bool) {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()

	if now.Sub(s.lastSweep) > time.Minute {
		for k, cl := range s.callers {
			if now.Sub(cl.seen) > limiterIdle {
				delete(s.callers, k)
			}
		}

		s.lastSweep = now
	}

	cl, ok := s.callers[key]
	if !ok {
		cl = &callerLimiter{lim: rate.NewLimiter(s.limit, s.burst)}
		s.callers[key] = cl
	}

	cl.seen = now

	r := cl.lim.ReserveN(now, 1)
	if delay := r.DelayFrom(now); delay > 0 {
		r.CancelAt(now)
		return delay, false
	}

	return 0, true
}

// OnlyWrites applies h to requests that change state (not GET, HEAD or
// OPTIONS) and lets the others through.
func OnlyWrites(h gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		switch c.Request.Method {
		case http.MethodGet, http.MethodHead, http.MethodOptions:
			c.Next()
		default:
			h(c)
		}
	}
}
