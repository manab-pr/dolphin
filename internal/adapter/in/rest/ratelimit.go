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
	"github.com/manab-pr/dolphin/internal/app/reqctx"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// limiter is a token bucket per client. It protects the hub from a runaway
// agent loop and from one client flooding it.
//
// It runs before the hub knows whether a credential is real, so a request
// is counted against its address until the hub has accepted its bearer
// token or web session once. From then on that credential has a bucket of
// its own, and people behind one address do not hold each other back. A
// client that invents tokens never gets such a bucket: all it sends counts
// against its address.
type limiter struct {
	rate  float64 // tokens added per second
	burst float64
	idle  time.Duration // how long an unused bucket is kept
	max   int           // most buckets kept

	mu      sync.Mutex
	buckets map[string]*bucket
	sweep   time.Time
}

type bucket struct {
	tokens float64
	last   time.Time
}

const (
	// idleBucketTTL is how long an unused bucket is kept, unless it takes
	// longer to fill. After that long it is full anyway, so dropping it
	// changes nothing.
	idleBucketTTL = 10 * time.Minute
	// maxBuckets bounds the limiter's memory. A dropped bucket comes back
	// full; a credential whose bucket was dropped counts against its
	// address until the hub accepts it again.
	maxBuckets = 100_000
)

func newLimiter(rate float64) *limiter {
	// A bucket must be able to hold one whole token, or no request would
	// ever pass: below half a request a second, twice the rate is less
	// than one.
	burst := max(1, 2*rate)
	// An idle bucket is dropped only once it would be full again, which
	// at a low rate takes longer than idleBucketTTL.
	idle := max(idleBucketTTL, time.Duration(min(burst/rate, 24*60*60)*float64(time.Second)))
	return &limiter{rate: rate, burst: burst, idle: idle, max: maxBuckets, buckets: map[string]*bucket{}}
}

// clientKeys are the buckets a request is counted against: its address,
// and its credential when it sends one.
type clientKeys struct {
	addr string
	cred string
}

// allow takes one token from the client's bucket and reports whether there
// was one: the credential's bucket when the hub has accepted it before,
// otherwise the address's.
func (l *limiter) allow(k clientKeys, now time.Time) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.prune(now)
	if k.cred != "" {
		if _, ok := l.buckets[k.cred]; ok {
			return l.bucket(k.cred, now, l.burst).take()
		}
	}
	return l.bucket(k.addr, now, l.burst).take()
}

// accepted gives a credential the hub just accepted a bucket of its own,
// if it has none.
func (l *limiter) accepted(k clientKeys, now time.Time) {
	if k.cred == "" {
		return
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.bucket(k.cred, now, l.burst)
}

// bucket returns the bucket for key, refilled to now, creating it with
// tokens if there is none.
func (l *limiter) bucket(key string, now time.Time, tokens float64) *bucket {
	b, ok := l.buckets[key]
	if !ok {
		b = &bucket{tokens: tokens, last: now}
		l.buckets[key] = b
		return b
	}
	b.tokens = min(l.burst, b.tokens+now.Sub(b.last).Seconds()*l.rate)
	b.last = now
	return b
}

func (b *bucket) take() bool {
	if b.tokens < 1 {
		return false
	}
	b.tokens--
	return true
}

// prune drops idle buckets every idleBucketTTL, and some buckets whenever
// there are too many.
func (l *limiter) prune(now time.Time) {
	if now.Sub(l.sweep) > idleBucketTTL || len(l.buckets) >= l.max {
		for k, b := range l.buckets {
			if now.Sub(b.last) > l.idle {
				delete(l.buckets, k)
			}
		}
		l.sweep = now
	}
	// Still full: drop a tenth, in the map's random order.
	if len(l.buckets) >= l.max {
		n := l.max / 10
		for k := range l.buckets {
			if n == 0 {
				break
			}
			delete(l.buckets, k)
			n--
		}
	}
}

// webSessionCookie is the web page's session cookie.
const webSessionCookie = "dolphin_session"

// clientKey identifies the caller without keeping the secret in memory: by
// address, and by bearer token or web session when it sends one. Behind a
// proxy that is not trusted, every address is the proxy's.
func clientKey(r *http.Request, trusted []netip.Prefix) clientKeys {
	k := clientKeys{addr: "a:" + addrGroup(clientAddr(r, trusted))}
	if secret, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer "); ok {
		sum := sha256.Sum256([]byte(strings.TrimSpace(secret)))
		k.cred = "t:" + string(sum[:16])
	} else if c, err := r.Cookie(webSessionCookie); err == nil && c.Value != "" {
		sum := sha256.Sum256([]byte(c.Value))
		k.cred = "t:" + string(sum[:16])
	}
	return k
}

// addrGroup is the unit an address is limited by: the address itself for
// IPv4, and its /64 network for IPv6, which one subscriber usually holds
// whole.
func addrGroup(addr string) string {
	a, err := netip.ParseAddr(addr)
	if err != nil || !a.Is6() || a.Is4In6() {
		return addr
	}
	p, err := a.Prefix(64)
	if err != nil {
		return addr
	}
	return p.String()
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
		if r.URL.Path == "/healthz" || r.URL.Path == "/readyz" {
			next.ServeHTTP(w, r)
			return
		}
		k := clientKey(r, s.trustedProxies)
		if !l.allow(k, time.Now()) {
			w.Header().Set("Retry-After", "1")
			s.writeJSON(w, http.StatusTooManyRequests,
				dto.Error{Error: dto.ErrorDetail{Code: dto.CodeRateLimited, Message: errmsg.RateLimited}})
			return
		}
		// Authenticating the request tells the limiter its credential is real.
		ctx := reqctx.WithAuthenticated(r.Context(), func() { l.accepted(k, time.Now()) })
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
