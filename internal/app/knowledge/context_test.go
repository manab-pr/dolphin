package knowledge_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestContextAssembly(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	asm := assembly.NewService(assembly.Deps{Access: e.access, Index: e.store, Notes: e.store, Users: e.store})

	pinned := createInput("conventions/basics.md", "Basics", "# Basics\n\nAll services log in JSON. Retry policy is in the retries doc.")
	pinned.Pinned = new(true)
	basics := e.approve(e.propose(e.dev, pinned)).Document
	retries := e.approve(e.propose(e.dev, createInput("conventions/retries.md", "Retries",
		"# Retries\n\n## Backoff\n\nRetry with exponential backoff.\n\n## Limits\n\nGive up after five attempts."))).Document
	e.approve(e.propose(e.dev, createInput("architecture/storage.md", "Storage", "# Storage\n\nPostgres holds the index.")))
	retryNote, err := e.notes.Add(ctx, e.dev, "core", "The payments API ignores retry headers.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.notes.Add(ctx, e.dev, "core", "Unrelated observation about lunch.", nil); err != nil {
		t.Fatal(err)
	}

	b, err := asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", Task: "add retry with backoff to the client"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Pinned) != 1 || b.Pinned[0].ID != basics.ID || b.Pinned[0].Body == "" {
		t.Errorf("pinned = %+v, want the basics document in full", b.Pinned)
	}
	if len(b.Sections) == 0 || b.Sections[0].Document.ID != retries.ID || b.Sections[0].Chunk.Heading != "Backoff" {
		t.Errorf("first section = %+v, want the backoff section of the retries doc", b.Sections)
	}
	for _, s := range b.Sections {
		if s.Document.ID == basics.ID {
			t.Error("a pinned document is repeated as a section")
		}
		if s.Document.Path == "architecture/storage.md" {
			t.Error("an unrelated document matched")
		}
	}
	if len(b.Notes) != 1 || b.Notes[0].Note.ID != retryNote.ID || b.Notes[0].AuthorEmail != "dev@acme.test" {
		t.Errorf("notes = %+v, want only the retry note with its author", b.Notes)
	}
	if b.Revision == "" || b.EstimatedTokens <= 0 || len(b.Omitted) != 0 {
		t.Errorf("revision %q, tokens %d, omitted %v", b.Revision, b.EstimatedTokens, b.Omitted)
	}

	again, err := asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", Task: "add retry with backoff to the client"})
	if err != nil || !reflect.DeepEqual(b, again) {
		t.Errorf("the same request gave a different bundle")
	}

	// No task: pinned documents and recent notes only.
	b, err = asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core"})
	if err != nil || len(b.Pinned) != 1 || len(b.Sections) != 0 || len(b.Notes) != 2 {
		t.Errorf("no-task bundle = %+v, %v", b, err)
	}

	// A tight budget keeps canonical knowledge first and lists what it cut.
	big := createInput("conventions/big.md", "Big", strings.Repeat("retry backoff detail. ", 150))
	big.Pinned = new(true)
	e.approve(e.propose(e.dev, big))
	b, err = asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", Task: "retry backoff", MaxTokens: assembly.MinContextTokens})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Omitted) == 0 {
		t.Error("nothing was omitted from a tight budget")
	}
	if b.EstimatedTokens > assembly.MinContextTokens {
		t.Errorf("estimated tokens %d exceed the budget %d", b.EstimatedTokens, assembly.MinContextTokens)
	}

	for _, max := range []int{assembly.MinContextTokens - 1, assembly.MaxContextTokens + 1, -1} {
		_, err := asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", MaxTokens: max})
		wantErr(t, err, domain.ErrInvalid)
	}

	res, err := asm.Search(ctx, e.dev, "core", "attempts", 0, true)
	if err != nil || len(res.Sections) != 1 || res.Sections[0].Chunk.Heading != "Limits" {
		t.Errorf("search = %+v, %v", res, err)
	}
	_, err = asm.Search(ctx, e.dev, "core", "  ", 0, false)
	wantErr(t, err, domain.ErrInvalid)

	// Every knowledge read is audited.
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 1})
	if err != nil || events[0].Action != "knowledge.search" || events[0].ActorUserID != e.dev.UserID {
		t.Errorf("last audit = %+v, %v", events, err)
	}
}
