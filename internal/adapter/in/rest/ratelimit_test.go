package rest

import (
	"net/http/httptest"
	"net/netip"
	"testing"
	"time"
)

func TestLimiter(t *testing.T) {
	l := newLimiter(2) // burst of 4
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := range 4 {
		if !l.allow("a", now) {
			t.Fatalf("request %d within the burst was refused", i)
		}
	}
	if l.allow("a", now) {
		t.Error("request beyond the burst was allowed")
	}
	if !l.allow("b", now) {
		t.Error("another client was limited by the first")
	}
	if !l.allow("a", now.Add(500*time.Millisecond)) {
		t.Error("the bucket did not refill at the rate")
	}
	if l.allow("a", now.Add(500*time.Millisecond)) {
		t.Error("the bucket refilled too much")
	}
	// Idle buckets are dropped.
	l.allow("c", now.Add(time.Hour))
	if _, ok := l.buckets["b"]; ok {
		t.Error("an idle bucket was kept")
	}
}

func TestClientKeyHidesTheSecret(t *testing.T) {
	r := httptest.NewRequest("GET", "/", nil)
	r.Header.Set("Authorization", "Bearer dph_SECRET")
	key := clientKey(r, nil)
	if key == "" || key == "t:dph_SECRET" || len(key) != 18 {
		t.Errorf("key = %q", key)
	}
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "10.0.0.1:5555"
	if got := clientKey(r2, nil); got != "a:10.0.0.1" {
		t.Errorf("key = %q", got)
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
