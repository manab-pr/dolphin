package rest

import (
	"crypto/sha256"
	"net"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// limiter is a token bucket per client: per bearer token when one is sent,
// otherwise per remote address. It protects the hub from a runaway agent
// loop, not from a determined attacker.
type limiter struct {
	rate  float64 // tokens added per second
	burst float64

	mu      sync.Mutex
	buckets map[string]*bucket
	sweep   time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

// idleBucketTTL is how long an unused bucket is kept. After that long it
// would be full anyway, so dropping it changes nothing.
const idleBucketTTL = 10 * time.Minute

func newLimiter(rate float64) *limiter {
	return &limiter{rate: rate, burst: 2 * rate, buckets: map[string]*bucket{}}
}

// allow takes one token from the client's bucket and reports whether there
// was one.
func (l *limiter) allow(key string, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	if now.Sub(l.sweep) > idleBucketTTL {
		for k, b := range l.buckets {
			if now.Sub(b.last) > idleBucketTTL {
				delete(l.buckets, k)
			}
		}
		l.sweep = now
	}
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: l.burst, last: now}
		l.buckets[key] = b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// webSessionCookie is the web page's session cookie.
const webSessionCookie = "dolphin_session"

// clientKey identifies the caller without keeping the secret in memory: by
// bearer token, by web session, or else by address. Behind a proxy every
// address is the proxy's, so only sign-ins share a bucket.
func clientKey(r *http.Request) string {
	if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		sum := sha256.Sum256([]byte(strings.TrimSpace(secret)))
		return "t:" + string(sum[:16])
	}
	if c, err := r.Cookie(webSessionCookie); err == nil && c.Value != "" {
		sum := sha256.Sum256([]byte(c.Value))
		return "t:" + string(sum[:16])
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	return "a:" + host
}

// withRateLimit refuses requests beyond the client's rate with 429. Health
// probes are never limited.
func (s *server) withRateLimit(l *limiter, next http.Handler) http.Handler {
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" && !l.allow(clientKey(r), time.Now()) {
			w.Header().Set("Retry-After", "1")
			s.writeJSON(w, http.StatusTooManyRequests,
				dto.Error{Error: dto.ErrorDetail{Code: dto.CodeRateLimited, Message: errmsg.RateLimited}})
			return
		}
		next.ServeHTTP(w, r)
	})
}
