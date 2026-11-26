// Package locallock implements port.Locker within one process.
//
// It is correct while a single hub instance writes to the knowledge store,
// which v1 requires anyway because the repositories live on local disk.
// Running several instances needs a shared lock, such as a PostgreSQL
// advisory lock, behind the same port.
package locallock

import (
	"context"
	"sync"
)

// Locker hands out one lock per key. Locks for unused keys are dropped.
type Locker struct {
	mu    sync.Mutex
	locks map[string]*entry
}

type entry struct {
	ch   chan struct{} // holds one value while the lock is held
	refs int
}

// New returns an empty locker.
func New() *Locker { return &Locker{locks: map[string]*entry{}} }

// Lock blocks until key is free or ctx is done.
func (l *Locker) Lock(ctx context.Context, key string) (func(), error) {
	l.mu.Lock()
	e, ok := l.locks[key]
	if !ok {
		e = &entry{ch: make(chan struct{}, 1)}
		l.locks[key] = e
	}
	e.refs++
	l.mu.Unlock()

	select {
	case e.ch <- struct{}{}:
	case <-ctx.Done():
		l.release(key, e)
		return nil, ctx.Err()
	}
	var once sync.Once
	return func() {
		once.Do(func() {
			<-e.ch
			l.release(key, e)
		})
	}, nil
}

func (l *Locker) release(key string, e *entry) {
	l.mu.Lock()
	defer l.mu.Unlock()
	e.refs--
	if e.refs == 0 {
		delete(l.locks, key)
	}
}
