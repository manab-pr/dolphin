package knowledge_test

import (
	"context"
	"errors"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/app/note"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// semantic stands in for a provider that matches by meaning: for the
// queries it knows, it returns the notes it was told to, whatever their
// words. Otherwise it behaves like the in-memory NoteMemory.
type semantic struct {
	*memory.NoteMemory
	answers map[string][]domain.ID
	fail    bool
}

func (s *semantic) Recall(ctx context.Context, projectID domain.ID, query string, limit int) ([]port.MemoryMatch, error) {
	if s.fail {
		return nil, errors.New("mem0 is down")
	}
	if ids, ok := s.answers[query]; ok {
		out := []port.MemoryMatch{}
		for _, id := range ids {
			out = append(out, port.MemoryMatch{NoteID: id, Score: 0.9})
		}
		return out, nil
	}
	return s.NoteMemory.Recall(ctx, projectID, query, limit)
}

func noteIDs(views []assembly.NoteView) []domain.ID {
	out := []domain.ID{}
	for _, v := range views {
		out = append(out, v.Note.ID)
	}
	return out
}

func TestNoteMemory(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	mem := &semantic{NoteMemory: memory.NewNoteMemory(), answers: map[string][]domain.ID{}}
	notes := note.NewService(note.Deps{Tx: e.store, Access: e.access, Notes: e.store, Clock: e.clock, Memory: mem, Locker: locallock.New()})
	asm := assembly.NewService(assembly.Deps{Access: e.access, Index: e.store, Notes: e.store, Users: e.store, Memory: mem})

	retries, err := notes.Add(ctx, e.dev, "core", "The payments API ignores retry headers.", nil)
	if err != nil {
		t.Fatal(err)
	}
	freeze, err := notes.Add(ctx, e.dev, "core", "Deploys freeze on Fridays after noon.", nil)
	if err != nil {
		t.Fatal(err)
	}

	res, err := notes.SyncMemory(ctx)
	if err != nil || res != (note.SyncResult{Remembered: 2}) {
		t.Fatalf("first sync = %+v, %v", res, err)
	}
	res, err = notes.SyncMemory(ctx)
	if err != nil || res != (note.SyncResult{}) {
		t.Fatalf("second sync = %+v, %v; want nothing to do", res, err)
	}

	// A question that shares no word with the note finds it by meaning.
	mem.answers["when can we ship a release?"] = []domain.ID{freeze.ID, domain.NewID()} // the second is unknown: skipped
	b, err := asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", Task: "when can we ship a release?"})
	if err != nil {
		t.Fatal(err)
	}
	if got := noteIDs(b.Notes); len(got) != 1 || got[0] != freeze.ID {
		t.Fatalf("notes = %v, want the freeze note found by meaning", got)
	}

	// Matches by meaning come first, then matches by words, without
	// duplicates.
	mem.answers["payments retry headers"] = []domain.ID{freeze.ID, retries.ID}
	sr, err := asm.Search(ctx, e.dev, "core", "payments retry headers", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := noteIDs(sr.Notes); len(got) != 2 || got[0] != freeze.ID || got[1] != retries.ID {
		t.Fatalf("search notes = %v, want freeze then retries", got)
	}

	// A dismissed note is never shown, even before its copy is removed.
	if _, err := notes.Dismiss(ctx, e.dev, "core", freeze.ID, "no longer true"); err != nil {
		t.Fatal(err)
	}
	b, err = asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", Task: "when can we ship a release?"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Notes) != 0 {
		t.Fatalf("notes = %v, want none: the only match is dismissed", noteIDs(b.Notes))
	}
	res, err = notes.SyncMemory(ctx)
	if err != nil || res != (note.SyncResult{Forgotten: 1}) {
		t.Fatalf("sync after dismiss = %+v, %v", res, err)
	}

	// A promoted note is forgotten too.
	prop := e.propose(e.dev, knowledge.ProposeInput{
		Kind: domain.ProposeCreate, Path: "payments.md", Title: "Payments", Type: domain.DocReference,
		Body: "The payments API ignores retry headers.", FromNote: &retries.ID,
	})
	e.approve(prop)
	res, err = notes.SyncMemory(ctx)
	if err != nil || res != (note.SyncResult{Forgotten: 1}) {
		t.Fatalf("sync after promotion = %+v, %v", res, err)
	}

	// When the memory fails, search still answers by words.
	still, err := notes.Add(ctx, e.dev, "core", "The cache warms at six.", nil)
	if err != nil {
		t.Fatal(err)
	}
	mem.fail = true
	sr, err = asm.Search(ctx, e.dev, "core", "cache warms", 10, true)
	if err != nil {
		t.Fatal(err)
	}
	if got := noteIDs(sr.Notes); len(got) != 1 || got[0] != still.ID {
		t.Fatalf("search notes with the memory down = %v", got)
	}

	// Resync copies every active note again.
	cleared, res, err := notes.ResyncMemory(ctx)
	if err != nil || cleared != 0 || res != (note.SyncResult{Remembered: 1}) {
		t.Fatalf("resync = %d, %+v, %v", cleared, res, err)
	}
}
