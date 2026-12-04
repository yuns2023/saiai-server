package middleware

import (
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

// localRateLimitMaxKeys bounds the per-window table; beyond it new clients
// are not counted (fail open) until the window rolls over.
const localRateLimitMaxKeys = 50000

// LocalIPRateLimiter is an in-process fixed-window limit per client IP
// (c.ClientIP(), i.e. the trusted-proxy chain of server.trusted_proxies). It
// has no Redis dependency, so it cannot fail closed when Redis is down; the
// limit is per replica.
type LocalIPRateLimiter struct {
	limit  int
	window time.Duration
	now    func() time.Time

	mu          sync.Mutex
	windowStart time.Time
	counts      map[string]int
}

// NewLocalIPRateLimiter allows limit requests per IP per window.
func NewLocalIPRateLimiter(limit int, window time.Duration) *LocalIPRateLimiter {
	return &LocalIPRateLimiter{limit: limit, window: window, now: time.Now, counts: map[string]int{}}
}

// Allow counts one request of ip.
func (l *LocalIPRateLimiter) Allow(ip string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if now.Sub(l.windowStart) >= l.window || now.Before(l.windowStart) {
		l.windowStart = now
		l.counts = map[string]int{}
	}
	n, ok := l.counts[ip]
	if !ok && len(l.counts) >= localRateLimitMaxKeys {
		return true
	}
	n++
	l.counts[ip] = n
	return n <= l.limit
}

// Middleware rejects over-limit requests with 429 (same body as RateLimiter).
func (l *LocalIPRateLimiter) Middleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if !l.Allow(c.ClientIP()) {
			abortRateLimit(c)
			return
		}
		c.Next()
	}
}
