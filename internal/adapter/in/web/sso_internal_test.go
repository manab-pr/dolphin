package web

import (
	"strconv"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
)

func TestPendingSSOGivesWayToNewSignIns(t *testing.T) {
	a := &ssoAttempts{m: map[string]pendingSSO{}, max: 3}
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	attempt := func(i int) pendingSSO {
		return pendingSSO{attempt: access.SSOAttempt{State: "s" + strconv.Itoa(i), ExpiresAt: now.Add(time.Duration(i) * time.Minute)}}
	}
	// A flood fills the table; a real sign-in still gets in, and the
	// oldest pending one gives way.
	for i := 1; i <= 3; i++ {
		a.put(attempt(i), now)
	}
	a.put(attempt(9), now)
	if len(a.m) != 3 {
		t.Errorf("%d pending, want 3", len(a.m))
	}
	if _, ok := a.take("s9"); !ok {
		t.Error("the new sign-in was refused")
	}
	if _, ok := a.take("s1"); ok {
		t.Error("the oldest sign-in was kept")
	}
	// Expired ones go first: s2 expired at 2 minutes, while s3 is kept.
	a.put(attempt(4), now)
	a.put(attempt(5), now.Add(150*time.Second))
	if _, ok := a.take("s2"); ok {
		t.Error("an expired sign-in was kept")
	}
	if _, ok := a.take("s3"); !ok {
		t.Error("a sign-in was dropped although an expired one could go")
	}
}
