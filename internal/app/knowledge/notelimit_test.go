package knowledge_test

import (
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestNotesPerHour(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	notes := note.NewService(note.Deps{Tx: e.store, Access: e.access, Notes: e.store, Clock: e.clock, MaxPerHour: 3})
	for i := range 3 {
		if _, err := notes.Add(ctx, e.dev, "core", fmt.Sprintf("Fact number %d about the build.", i), nil); err != nil {
			t.Fatal(err)
		}
	}
	_, err := notes.Add(ctx, e.dev, "core", "One more fact.", nil)
	wantErr(t, err, domain.ErrConflict)
	if !strings.Contains(err.Error(), "3 notes in the last hour") {
		t.Errorf("message = %q", err)
	}
	// The limit is the token's own: another token goes on.
	if _, err := notes.Add(ctx, e.approver, "core", "A fact from someone else.", nil); err != nil {
		t.Errorf("another token: %v", err)
	}
	// The refusal is in the audit log.
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 20})
	if err != nil {
		t.Fatal(err)
	}
	denied := 0
	for _, ev := range events {
		if ev.Action == "note.add" && ev.Outcome == domain.AuditDenied {
			denied++
		}
	}
	if denied != 1 {
		t.Errorf("%d refused note.add events, want 1", denied)
	}
	// An hour later the token may add again.
	e.clock.now = e.clock.now.Add(61 * time.Minute)
	if _, err := notes.Add(ctx, e.dev, "core", "One more fact.", nil); err != nil {
		t.Errorf("after an hour: %v", err)
	}
}

// Notes added at the same moment share the limit: each does not see room
// for one more.
func TestNotesPerHourAtOnce(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	notes := note.NewService(note.Deps{Tx: e.store, Access: e.access, Notes: e.store, Clock: e.clock, MaxPerHour: 3})
	var wg sync.WaitGroup
	var added atomic.Int32
	for i := range 40 {
		wg.Go(func() {
			if _, err := notes.Add(ctx, e.dev, "core", fmt.Sprintf("Fact number %d about the build.", i), nil); err == nil {
				added.Add(1)
			}
		})
	}
	wg.Wait()
	if got := added.Load(); got != 3 {
		t.Errorf("%d notes were added at once, want 3", got)
	}
}
