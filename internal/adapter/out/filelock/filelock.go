// Package filelock implements port.Locker across processes, with one lock
// file per key in a directory.
//
// dolphin's local mode runs one process per agent, all writing to the same
// knowledge store, so a lock within one process is not enough. The
// operating system releases a process's locks when it exits, so a crashed
// process never leaves a key locked.
package filelock

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// Poll intervals while another holder has the lock.
const (
	firstPoll = 5 * time.Millisecond
	maxPoll   = 100 * time.Millisecond
)

// Locker hands out one lock per key, shared by every process that uses the
// same directory.
type Locker struct {
	dir string
}

// New returns a locker keeping its lock files in dir, creating it if needed.
func New(dir string) (*Locker, error) {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, fmt.Errorf("create lock directory: %w", err)
	}
	return &Locker{dir: dir}, nil
}

// Lock blocks until key is free or ctx is done. The returned function
// releases the lock; calling it again does nothing.
func (l *Locker) Lock(ctx context.Context, key string) (func(), error) {
	// Keys may hold characters that are not allowed in file names.
	sum := sha256.Sum256([]byte(key))
	path := filepath.Join(l.dir, hex.EncodeToString(sum[:8])+".lock")
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, fmt.Errorf("open lock file: %w", err)
	}
	wait := firstPoll
	for {
		ok, err := tryLock(f)
		if err != nil {
			_ = f.Close()
			return nil, fmt.Errorf("lock %s: %w", path, err)
		}
		if ok {
			break
		}
		select {
		case <-ctx.Done():
			_ = f.Close()
			return nil, ctx.Err()
		case <-time.After(wait):
		}
		wait = min(2*wait, maxPoll)
	}
	return sync.OnceFunc(func() {
		_ = unlock(f)
		_ = f.Close()
	}), nil
}
