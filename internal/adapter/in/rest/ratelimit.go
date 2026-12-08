package rest

import (
	"crypto/sha256"
	"net"
	"net/http"
	"net/netip"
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
// bearer token, by web session, or else by address. Behind a proxy that is
// not trusted, every address is the proxy's, so sign-ins share a bucket.
func clientKey(r *http.Request, trusted []netip.Prefix) string {
	if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		sum := sha256.Sum256([]byte(strings.TrimSpace(secret)))
		return "t:" + string(sum[:16])
	}
	if c, err := r.Cookie(webSessionCookie); err == nil && c.Value != "" {
		sum := sha256.Sum256([]byte(c.Value))
		return "t:" + string(sum[:16])
	}
	return "a:" + clientAddr(r, trusted)
}

// clientAddr is the address the request came from. When it came through
// trusted proxies, such as a load balancer, it is the last address in
// X-Forwarded-For that is not one of them: a client can put anything at
// the start of that header, but each trusted proxy appends what it saw.
func clientAddr(r *http.Request, trusted []netip.Prefix) string {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}
	addr, err := netip.ParseAddr(host)
	if err != nil || !isTrusted(addr, trusted) {
		return host
	}
	var hops []string
	for _, v := range r.Header.Values("X-Forwarded-For") {
		for h := range strings.SplitSeq(v, ",") {
			hops = append(hops, strings.TrimSpace(h))
		}
	}
	for i := len(hops) - 1; i >= 0; i-- {
		hop, err := netip.ParseAddr(hops[i])
		if err != nil {
			// Not an address: stop trusting the header here.
			return host
		}
		if !isTrusted(hop, trusted) {
			return hop.Unmap().String()
		}
		host = hop.Unmap().String()
	}
	return host
}

func isTrusted(addr netip.Addr, trusted []netip.Prefix) bool {
	addr = addr.Unmap()
	for _, p := range trusted {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

// withRateLimit refuses requests beyond the client's rate with 429. Health
// probes are never limited.
func (s *server) withRateLimit(l *limiter, next http.Handler) http.Handler {
	if l == nil {
		return next
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/healthz" && r.URL.Path != "/readyz" && !l.allow(clientKey(r, s.trustedProxies), time.Now()) {
			w.Header().Set("Retry-After", "1")
			s.writeJSON(w, http.StatusTooManyRequests,
				dto.Error{Error: dto.ErrorDetail{Code: dto.CodeRateLimited, Message: errmsg.RateLimited}})
			return
		}
		next.ServeHTTP(w, r)
	})
}
