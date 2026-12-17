package rest

import (
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/reqctx"
)

func TestLimiter(t *testing.T) {
	l := newLimiter(2) // burst of 4
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a, b := clientKeys{addr: "a"}, clientKeys{addr: "b"}
	for i := range 4 {
		if !l.allow(a, now) {
			t.Fatalf("request %d within the burst was refused", i)
		}
	}
	if l.allow(a, now) {
		t.Error("request beyond the burst was allowed")
	}
	if !l.allow(b, now) {
		t.Error("another client was limited by the first")
	}
	if !l.allow(a, now.Add(500*time.Millisecond)) {
		t.Error("the bucket did not refill at the rate")
	}
	if l.allow(a, now.Add(500*time.Millisecond)) {
		t.Error("the bucket refilled too much")
	}
	// Idle buckets are dropped.
	l.allow(clientKeys{addr: "c"}, now.Add(time.Hour))
	if _, ok := l.buckets["b"]; ok {
		t.Error("an idle bucket was kept")
	}
}

// A rate below one request every two seconds still lets requests through,
// at that rate: the bucket holds one, and is not forgotten before it is
// full again.
func TestLimiterBelowHalfARequestASecond(t *testing.T) {
	l := newLimiter(0.001) // one request every 1000 seconds
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	a := clientKeys{addr: "a"}
	if !l.allow(a, now) {
		t.Fatal("the first request was refused")
	}
	if l.allow(a, now.Add(time.Second)) {
		t.Error("a second request a second later was allowed")
	}
	// Another client's request, after the usual idle time, sweeps the buckets.
	if !l.allow(clientKeys{addr: "b"}, now.Add(idleBucketTTL+time.Minute)) {
		t.Error("another client was refused")
	}
	if l.allow(a, now.Add(idleBucketTTL+2*time.Minute)) {
		t.Error("the bucket was forgotten before it was full, and came back full")
	}
	if !l.allow(a, now.Add(1001*time.Second)) {
		t.Error("the bucket did not refill at the rate")
	}
}

func TestLimiterCredentials(t *testing.T) {
	l := newLimiter(2) // burst of 4
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)

	// A token the hub accepted gets a full burst of its own.
	tok := clientKeys{addr: "a", cred: "t:real"}
	if !l.allow(tok, now) {
		t.Fatal("the first request of a new token was refused")
	}
	l.accepted(tok, now)
	for i := range 4 {
		if !l.allow(tok, now) {
			t.Fatalf("request %d of an accepted token was refused", i)
		}
	}
	if l.allow(tok, now) {
		t.Error("the token went beyond its burst")
	}

	// Inventing a token per request gets no more than the address's rate.
	allowed := 0
	for i := range 1000 {
		if l.allow(clientKeys{addr: "b", cred: "t:junk" + strconv.Itoa(i)}, now) {
			allowed++
		}
	}
	if allowed > 4 {
		t.Errorf("%d requests with invented tokens were allowed, want at most the burst of 4", allowed)
	}
	if len(l.buckets) > 8 {
		t.Errorf("%d buckets after invented tokens; they should not each get one", len(l.buckets))
	}

	// An accepted token is not held back by its address's bucket.
	later := now.Add(2 * time.Second)
	for range 4 {
		l.allow(clientKeys{addr: "a"}, later)
	}
	if !l.allow(tok, later) {
		t.Error("an accepted token was limited by its address")
	}
}

// Invented tokens that are used again and again must not each refill on
// their own: together they get the address's rate.
func TestLimiterReusedInventedCredentials(t *testing.T) {
	l := newLimiter(20) // burst of 40
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	var creds []clientKeys
	allowed := 0
	const seconds = 60
	for tick := range seconds * 10 {
		now := start.Add(time.Duration(tick) * 100 * time.Millisecond)
		for {
			k := clientKeys{addr: "a:203.0.113.9", cred: "t:junk" + strconv.Itoa(len(creds))}
			creds = append(creds, k)
			if !l.allow(k, now) {
				break
			}
			allowed++
		}
		for _, k := range creds {
			for l.allow(k, now) {
				allowed++
			}
		}
	}
	if most := 40 + 20*seconds; allowed > most {
		t.Errorf("%d requests with invented tokens were allowed in %d s, want at most %d", allowed, seconds, most)
	}
}

// The middleware gives a credential its own bucket only once the request
// was authenticated.
func TestRateLimitLearnsAcceptedCredentials(t *testing.T) {
	s := &server{log: slog.New(slog.DiscardHandler)}
	l := newLimiter(1) // burst of 2
	h := s.withRateLimit(l, http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "Bearer dph_real" {
			reqctx.Authenticated(r.Context())
		}
	}))
	send := func(token string) int {
		r := httptest.NewRequest("GET", "/v1/me", nil)
		r.RemoteAddr = "203.0.113.9:4000"
		r.Header.Set("Authorization", "Bearer "+token)
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		return w.Code
	}
	if got := send("dph_real"); got != http.StatusOK {
		t.Fatalf("first request = %d", got)
	}
	// Invented tokens use up the address.
	for i := range 10 {
		send("dph_junk" + strconv.Itoa(i))
	}
	if got := send("dph_junk"); got != http.StatusTooManyRequests {
		t.Errorf("an invented token after the address's burst = %d, want 429", got)
	}
	if got := send("dph_real"); got != http.StatusOK {
		t.Errorf("the accepted token = %d, want 200: it has its own bucket", got)
	}
}

func TestLimiterIsBounded(t *testing.T) {
	l := newLimiter(1000)
	l.max = 100
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 10_000 {
		l.allow(clientKeys{addr: "10.0." + strconv.Itoa(i/250) + "." + strconv.Itoa(i%250)}, now)
	}
	if len(l.buckets) > l.max {
		t.Errorf("%d buckets, want at most %d", len(l.buckets), l.max)
	}
}

func TestClientKey(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.RemoteAddr = "10.0.0.1:5555"
	r.Header.Set("Authorization", "Bearer dph_SECRET")
	k := clientKey(r, nil)
	if k.addr != "a:10.0.0.1" || k.cred == "" || strings.Contains(k.cred, "SECRET") || len(k.cred) != 18 {
		t.Errorf("keys = %q", k)
	}
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "10.0.0.1:5555"
	if got := clientKey(r2, nil); got != (clientKeys{addr: "a:10.0.0.1"}) {
		t.Errorf("keys = %q", got)
	}
	// IPv6 clients are limited by their /64.
	r3 := httptest.NewRequest("GET", "/", nil)
	r3.RemoteAddr = "[2001:db8:1:2:aaaa::1]:5555"
	r4 := httptest.NewRequest("GET", "/", nil)
	r4.RemoteAddr = "[2001:db8:1:2:bbbb::2]:5555"
	if k3, k4 := clientKey(r3, nil), clientKey(r4, nil); k3.addr != "a:2001:db8:1:2::/64" || k3 != k4 {
		t.Errorf("IPv6 keys = %q, %q", k3, k4)
	}
}

func TestClientAddrBehindTrustedProxies(t *testing.T) {
	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("192.168.1.7/32")}
	tests := []struct {
		name, remote string
		xff          []string
		want         string
	}{
		{"direct", "203.0.113.9:4000", nil, "203.0.113.9"},
		{"untrusted proxy is not believed", "203.0.113.9:4000", []string{"198.51.100.1"}, "203.0.113.9"},
		{"behind the load balancer", "10.1.2.3:4000", []string{"198.51.100.1"}, "198.51.100.1"},
		{"a client cannot spoof the start of the header", "10.1.2.3:4000", []string{"1.2.3.4, 198.51.100.1"}, "198.51.100.1"},
		{"two trusted proxies", "10.1.2.3:4000", []string{"198.51.100.1, 192.168.1.7"}, "198.51.100.1"},
		{"several header lines", "10.1.2.3:4000", []string{"1.2.3.4", "198.51.100.1, 10.9.9.9"}, "198.51.100.1"},
		{"all hops trusted", "10.1.2.3:4000", []string{"10.4.4.4"}, "10.4.4.4"},
		{"no header", "10.1.2.3:4000", nil, "10.1.2.3"},
		{"garbage stops trust", "10.1.2.3:4000", []string{"198.51.100.1, not-an-ip"}, "10.1.2.3"},
		{"IPv4 in IPv6", "10.1.2.3:4000", []string{"::ffff:198.51.100.1"}, "198.51.100.1"},
		{"IPv6 client", "[fd00::1]:4000", []string{"2001:db8::5"}, "fd00::1"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			r := httptest.NewRequest("GET", "/", nil)
			r.RemoteAddr = tt.remote
			for _, v := range tt.xff {
				r.Header.Add("X-Forwarded-For", v)
			}
			if got := clientAddr(r, trusted); got != tt.want {
				t.Errorf("clientAddr = %q, want %q", got, tt.want)
			}
		})
	}
}
