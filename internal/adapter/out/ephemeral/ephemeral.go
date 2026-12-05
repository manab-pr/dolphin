// Package ephemeral keeps short-lived values in process memory, such as
// one-time sign-in codes. Values are lost when the process stops, which is
// what codes valid for minutes need. It fits the hub, which runs as one
// process.
package ephemeral

import (
	"sync"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// Map holds values until they are taken or expire.
type Map[K comparable, V any] struct {
	mu      sync.Mutex
	entries map[K]entry[V]
	// limit bounds the entries, so that a flood of requests cannot use up
	// memory. When it is reached, new values are refused.
	limit int
}

type entry[V any] struct {
	v       V
	expires time.Time
}

// NewMap returns a map holding at most limit values.
func NewMap[K comparable, V any](limit int) *Map[K, V] {
	return &Map[K, V]{entries: map[K]entry[V]{}, limit: limit}
}

// Put keeps v under k until expires, and reports whether there was room.
// Expired values are dropped first.
func (m *Map[K, V]) Put(k K, v V, expires, now time.Time) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) >= m.limit {
		for key, e := range m.entries {
			if !now.Before(e.expires) {
				delete(m.entries, key)
			}
		}
		if len(m.entries) >= m.limit {
			return false
		}
	}
	m.entries[k] = entry[V]{v: v, expires: expires}
	return true
}

// Take returns the value under k and forgets it. It reports false if there
// is none or it expired at now.
func (m *Map[K, V]) Take(k K, now time.Time) (V, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	e, ok := m.entries[k]
	delete(m.entries, k)
	if !ok || !now.Before(e.expires) {
		var zero V
		return zero, false
	}
	return e.v, true
}

// SignInCodes implements port.SignInCodes.
type SignInCodes struct {
	m *Map[domain.TokenHash, domain.SignInCode]
}

var _ port.SignInCodes = (*SignInCodes)(nil)

// maxSignInCodes bounds the codes waiting to be used.
const maxSignInCodes = 10000

// NewSignInCodes returns an empty code store.
func NewSignInCodes() *SignInCodes {
	return &SignInCodes{m: NewMap[domain.TokenHash, domain.SignInCode](maxSignInCodes)}
}

func (s *SignInCodes) PutSignInCode(hash domain.TokenHash, code domain.SignInCode, now time.Time) bool {
	return s.m.Put(hash, code, code.ExpiresAt, now)
}

func (s *SignInCodes) TakeSignInCode(hash domain.TokenHash, now time.Time) (domain.SignInCode, bool) {
	return s.m.Take(hash, now)
}
