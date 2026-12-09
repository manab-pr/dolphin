package knowledge_test

import (
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestPendingDigest(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	const week = 7 * 24 * time.Hour
	if d, err := e.knowledge.PendingDigest(ctx, week); err != nil || len(d.Projects) != 0 {
		t.Fatalf("an empty hub: %+v, %v", d, err)
	}
	for _, slug := range []string{"quiet", "notes-only"} {
		if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: slug, Name: slug}); err != nil {
			t.Fatal(err)
		}
	}
	propose := func(path string) domain.Proposal {
		return e.propose(e.dev, knowledge.ProposeInput{Kind: domain.ProposeCreate, Path: path, Title: path, Type: domain.DocReference, Body: "# x\n"})
	}
	oldest := propose("a.md")
	e.clock.now = e.clock.now.Add(time.Hour)
	propose("b.md")
	e.approve(propose("decided.md")) // no longer waits
	note := func(project, text string) domain.Note {
		n, err := e.notes.Add(ctx, e.admin, project, text, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	note("core", "An old note.")
	dismissed := note("core", "An old note that was dismissed.")
	note("notes-only", "Another old note.")
	note("notes-only", "And one more.")
	if _, err := e.notes.Dismiss(ctx, e.admin, "core", dismissed.ID, ""); err != nil {
		t.Fatal(err)
	}
	e.clock.now = e.clock.now.Add(week + time.Hour)
	note("core", "A new note, which does not wait yet.")

	d, err := e.knowledge.PendingDigest(ctx, week)
	if err != nil {
		t.Fatal(err)
	}
	if d.NoteAge != week || len(d.Projects) != 2 {
		t.Fatalf("digest = %+v", d)
	}
	// Where proposals wait comes first; the project where nothing waits is left out.
	core, notesOnly := d.Projects[0], d.Projects[1]
	if core.Project != "core" || core.Proposals != 2 || !core.OldestProposal.Equal(oldest.CreatedAt) || core.Notes != 1 || core.More {
		t.Errorf("core = %+v, oldest proposal made %v", core, oldest.CreatedAt)
	}
	if notesOnly.Project != "notes-only" || notesOnly.Proposals != 0 || notesOnly.Notes != 2 {
		t.Errorf("notes-only = %+v", notesOnly)
	}
}
