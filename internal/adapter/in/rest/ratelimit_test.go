package rest

import (
	"net/http/httptest"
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
	key := clientKey(r)
	if key == "" || key == "t:dph_SECRET" || len(key) != 18 {
		t.Errorf("key = %q", key)
	}
	r2 := httptest.NewRequest("GET", "/", nil)
	r2.RemoteAddr = "10.0.0.1:5555"
	if got := clientKey(r2); got != "a:10.0.0.1" {
		t.Errorf("key = %q", got)
	}
}
