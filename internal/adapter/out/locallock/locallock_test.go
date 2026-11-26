package locallock_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
)

func TestMutualExclusion(t *testing.T) {
	l := locallock.New()
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		inside  int
		maxSeen int
	)
	for range 50 {
		wg.Go(func() {
			unlock, err := l.Lock(t.Context(), "k")
			if err != nil {
				t.Error(err)
				return
			}
			mu.Lock()
			inside++
			maxSeen = max(maxSeen, inside)
			mu.Unlock()
			time.Sleep(time.Millisecond)
			mu.Lock()
			inside--
			mu.Unlock()
			unlock()
			unlock() // a second call is harmless
		})
	}
	wg.Wait()
	if maxSeen != 1 {
		t.Errorf("%d holders at once, want 1", maxSeen)
	}
}

func TestKeysAreIndependentAndWaitsCanBeCancelled(t *testing.T) {
	l := locallock.New()
	unlockA, err := l.Lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	unlockB, err := l.Lock(t.Context(), "b")
	if err != nil {
		t.Fatalf("a different key was blocked: %v", err)
	}
	unlockB()

	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if _, err := l.Lock(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("waiting on a held key: %v, want a deadline error", err)
	}
	unlockA()
	unlock, err := l.Lock(t.Context(), "a")
	if err != nil {
		t.Fatalf("the key was not released: %v", err)
	}
	unlock()
}
