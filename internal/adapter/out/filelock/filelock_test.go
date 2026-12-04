package filelock_test

import (
	"bufio"
	"context"
	"errors"
	"os"
	"os/exec"
	"sync"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/filelock"
)

func newLocker(t *testing.T, dir string) *filelock.Locker {
	t.Helper()
	l, err := filelock.New(dir)
	if err != nil {
		t.Fatal(err)
	}
	return l
}

func TestMutualExclusionWithinAProcess(t *testing.T) {
	l := newLocker(t, t.TempDir())
	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		inside  int
		maxSeen int
	)
	for range 20 {
		wg.Go(func() {
			unlock, err := l.Lock(t.Context(), "org:1")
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
	l := newLocker(t, t.TempDir())
	unlockA, err := l.Lock(t.Context(), "a")
	if err != nil {
		t.Fatal(err)
	}
	defer unlockA()
	unlockB, err := l.Lock(t.Context(), "b")
	if err != nil {
		t.Fatalf("another key must not wait: %v", err)
	}
	unlockB()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	if _, err := l.Lock(ctx, "a"); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("err = %v, want the deadline", err)
	}
}

// helperEnv makes the test binary act as another process holding a lock.
const helperEnv = "DOLPHIN_FILELOCK_HELPER_DIR"

func TestMain(m *testing.M) {
	if dir := os.Getenv(helperEnv); dir != "" {
		l, err := filelock.New(dir)
		if err != nil {
			os.Exit(2)
		}
		if _, err := l.Lock(context.Background(), "org:1"); err != nil {
			os.Exit(3)
		}
		_, _ = os.Stdout.WriteString("locked\n")
		time.Sleep(time.Minute) // until the parent kills it
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestExclusionAcrossProcessesAndReleaseOnExit(t *testing.T) {
	dir := t.TempDir()
	child := exec.Command(os.Args[0], "-test.run=^$")
	child.Env = append(os.Environ(), helperEnv+"="+dir)
	out, err := child.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := child.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
	if line, err := bufio.NewReader(out).ReadString('\n'); err != nil || line != "locked\n" {
		t.Fatalf("helper said %q, %v", line, err)
	}

	l := newLocker(t, dir)
	ctx, cancel := context.WithTimeout(t.Context(), 200*time.Millisecond)
	defer cancel()
	if _, err := l.Lock(ctx, "org:1"); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("got the lock another process holds: %v", err)
	}

	// A process that dies releases its locks.
	_ = child.Process.Kill()
	_ = child.Wait()
	ctx, cancel = context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	unlock, err := l.Lock(ctx, "org:1")
	if err != nil {
		t.Fatalf("lock after the holder died: %v", err)
	}
	unlock()
}
