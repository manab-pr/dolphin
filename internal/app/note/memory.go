package note

import (
	"context"
	"errors"
	"fmt"
	"time"
)

// SyncResult counts what one memory sync did.
type SyncResult struct {
	Remembered int
	Forgotten  int
}

const (
	syncBatch      = 100
	maxSyncBatches = 100
	memoryLockKey  = "note-memory"
)

// MemoryEnabled reports whether a NoteMemory is configured.
func (s *Service) MemoryEnabled() bool { return s.d.Memory != nil }

// SyncMemory brings NoteMemory in step with the note store: notes that are
// no longer active are forgotten, and active notes without a copy are
// remembered. It is safe to run at any time; a failure leaves the rest for
// the next run.
func (s *Service) SyncMemory(ctx context.Context) (SyncResult, error) {
	var res SyncResult
	if s.d.Memory == nil {
		return res, nil
	}
	unlock, err := s.d.Locker.Lock(ctx, memoryLockKey)
	if err != nil {
		return res, err
	}
	defer unlock()

	for range maxSyncBatches {
		gone, err := s.d.Notes.NotesToForget(ctx, syncBatch)
		if err != nil {
			return res, fmt.Errorf("list notes to forget: %w", err)
		}
		for _, r := range gone {
			if err := s.d.Memory.Forget(ctx, r.Ref); err != nil {
				return res, fmt.Errorf("forget note %s: %w", r.NoteID, err)
			}
			if err := s.d.Notes.SetNoteMemoryRef(ctx, r.NoteID, ""); err != nil {
				return res, fmt.Errorf("clear memory reference of note %s: %w", r.NoteID, err)
			}
			res.Forgotten++
		}

		todo, err := s.d.Notes.NotesToRemember(ctx, syncBatch)
		if err != nil {
			return res, fmt.Errorf("list notes to remember: %w", err)
		}
		for _, n := range todo {
			ref, err := s.d.Memory.Remember(ctx, n)
			if err != nil {
				return res, fmt.Errorf("remember note %s: %w", n.ID, err)
			}
			if err := s.d.Notes.SetNoteMemoryRef(ctx, n.ID, ref); err != nil {
				// Without the reference the copy could never be removed.
				return res, errors.Join(fmt.Errorf("record memory reference of note %s: %w", n.ID, err), s.d.Memory.Forget(ctx, ref))
			}
			res.Remembered++
		}
		if len(gone) < syncBatch && len(todo) < syncBatch {
			return res, nil
		}
	}
	return res, nil
}

// ResyncMemory copies every active note into NoteMemory again. Use it after
// pointing the hub at a new, empty memory; copies already in the old one
// are not removed.
func (s *Service) ResyncMemory(ctx context.Context) (cleared int, res SyncResult, err error) {
	if s.d.Memory == nil {
		return 0, res, nil
	}
	if cleared, err = s.d.Notes.ClearNoteMemoryRefs(ctx); err != nil {
		return 0, res, fmt.Errorf("clear memory references: %w", err)
	}
	res, err = s.SyncMemory(ctx)
	return cleared, res, err
}

// RunMemorySync syncs NoteMemory every interval, and soon after a note is
// added or dismissed, until ctx is done.
func (s *Service) RunMemorySync(ctx context.Context, interval time.Duration) {
	if s.d.Memory == nil {
		return
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		res, err := s.SyncMemory(ctx)
		switch {
		case ctx.Err() != nil:
			return
		case err != nil:
			s.d.Logger.WarnContext(ctx, "note memory sync failed; will retry", "error", err,
				"remembered", res.Remembered, "forgotten", res.Forgotten)
		case res != SyncResult{}:
			s.d.Logger.InfoContext(ctx, "note memory synced", "remembered", res.Remembered, "forgotten", res.Forgotten)
		}
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		case <-s.kick:
		}
	}
}

// kickMemorySync asks RunMemorySync to run soon. It never blocks.
func (s *Service) kickMemorySync() {
	select {
	case s.kick <- struct{}{}:
	default:
	}
}
