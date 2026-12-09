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
	return m.PutLimited(k, v, expires, now, nil, 0)
}

// PutLimited is Put that also refuses v when max values already held
// share its group, as told by same. It lets one user not take all the room.
func (m *Map[K, V]) PutLimited(k K, v V, expires, now time.Time, same func(V) bool, max int) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.entries) >= m.limit || same != nil {
		group := 0
		for key, e := range m.entries {
			switch {
			case !now.Before(e.expires):
				delete(m.entries, key)
			case same != nil && same(e.v):
				group++
			}
		}
		if len(m.entries) >= m.limit || (same != nil && group >= max) {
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

const (
	// maxSignInCodes bounds the codes waiting to be used.
	maxSignInCodes = 10000
	// maxSignInCodesPerUser stops one user, or a stolen token, from
	// using up the room every user needs to sign in.
	maxSignInCodesPerUser = 20
)

// NewSignInCodes returns an empty code store.
func NewSignInCodes() *SignInCodes {
	return &SignInCodes{m: NewMap[domain.TokenHash, domain.SignInCode](maxSignInCodes)}
}

func (s *SignInCodes) PutSignInCode(hash domain.TokenHash, code domain.SignInCode, now time.Time) bool {
	same := func(c domain.SignInCode) bool { return c.UserID == code.UserID }
	return s.m.PutLimited(hash, code, code.ExpiresAt, now, same, maxSignInCodesPerUser)
}

func (s *SignInCodes) TakeSignInCode(hash domain.TokenHash, now time.Time) (domain.SignInCode, bool) {
	return s.m.Take(hash, now)
}
