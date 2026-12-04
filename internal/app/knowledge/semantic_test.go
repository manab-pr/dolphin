package knowledge_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/embedding"
)

// The embedder knows that shipping, deploying and releasing are one thing,
// and pausing and freezing another.
func semanticEmbedder() *memory.Embedder {
	return memory.NewEmbedder("test-model",
		[]string{"ship", "deploy", "release", "rollout"},
		[]string{"pause", "freeze", "halt"},
		[]string{"database", "postgres"},
	)
}

func TestSearchByMeaning(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	emb := semanticEmbedder()
	sync := embedding.NewService(embedding.Deps{Vectors: e.store, Embedder: emb, Locker: locallock.New()})
	asm := assembly.NewService(assembly.Deps{
		Access: e.access, Index: e.store, Notes: e.store, Users: e.store, Vectors: e.store, Embedder: emb,
	})

	runbook := e.approve(e.propose(e.dev, createInput("runbooks/deploy.md", "Deploys",
		"## Pipeline\n\nDeploys go through the pipeline after review.\n\n## Storage\n\nPostgres backups run nightly."))).Document
	freeze, err := e.notes.Add(ctx, e.dev, "core", "Deploys are frozen during the holidays.", nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.notes.Add(ctx, e.dev, "core", "The lunch menu changed.", nil); err != nil {
		t.Fatal(err)
	}

	// No word of the question is in the runbook or the note.
	const question = "how do we ship? is it paused?"
	before, err := asm.Search(ctx, e.dev, "core", question, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(before.Sections) != 0 || len(before.Notes) != 0 {
		t.Fatalf("before embedding = %+v, want no keyword match", before)
	}

	if res, err := sync.Sync(ctx); err != nil || res.Embedded != 4 {
		t.Fatalf("sync = %+v, %v; want two sections and two notes embedded", res, err)
	}
	res, err := asm.Search(ctx, e.dev, "core", question, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sections) == 0 || res.Sections[0].Document.ID != runbook.ID || res.Sections[0].Chunk.Heading != "Pipeline" {
		t.Errorf("sections = %+v, want the pipeline section first", res.Sections)
	}
	if len(res.Notes) == 0 || res.Notes[0].Note.ID != freeze.ID {
		t.Errorf("notes = %+v, want the freeze note first", res.Notes)
	}

	// A section found both by words and by meaning outranks one found by
	// meaning alone.
	res, err = asm.Search(ctx, e.dev, "core", "postgres ship release", 5, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sections) != 2 || res.Sections[0].Chunk.Heading != "Storage" {
		t.Errorf("sections = %+v, want Storage (words and meaning) before Pipeline (meaning)", res.Sections)
	}

	b, err := asm.Context(ctx, e.dev, assembly.ContextInput{Project: "core", Task: "ship the release"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Sections) == 0 || b.Sections[0].Chunk.Heading != "Pipeline" || len(b.Notes) == 0 || b.Notes[0].Note.ID != freeze.ID {
		t.Errorf("context = %+v", b)
	}

	// A dismissed note is no longer found by meaning.
	if _, err := e.notes.Dismiss(ctx, e.dev, "core", freeze.ID, "over"); err != nil {
		t.Fatal(err)
	}
	res, err = asm.Search(ctx, e.dev, "core", question, 5, true)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range res.Notes {
		if n.Note.ID == freeze.ID {
			t.Error("found a dismissed note")
		}
	}

	// If the embedder is down, search still answers by keyword.
	emb.Down = true
	res, err = asm.Search(ctx, e.dev, "core", "pipeline", 5, true)
	if err != nil {
		t.Fatalf("search with the embedder down: %v", err)
	}
	if len(res.Sections) != 1 || res.Sections[0].Chunk.Heading != "Pipeline" {
		t.Errorf("keyword fallback = %+v", res.Sections)
	}
}

func TestChangesAskForEmbedding(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	n, err := e.notes.Add(ctx, e.dev, "core", "a note", nil)
	if err != nil {
		t.Fatal(err)
	}
	if e.changes != 1 {
		t.Errorf("changes after adding a note = %d, want 1", e.changes)
	}
	if _, err := e.notes.Dismiss(ctx, e.dev, "core", n.ID, ""); err != nil {
		t.Fatal(err)
	}
	if e.changes != 2 {
		t.Errorf("changes after dismissing = %d, want 2", e.changes)
	}
	e.approve(e.propose(e.dev, createInput("a.md", "A", "# A\n\nText.")))
	if e.changes < 3 {
		t.Errorf("changes after an approval = %d, want at least 3", e.changes)
	}
	// Rejecting changes nothing searchable.
	before := e.changes
	if _, err := e.knowledge.Reject(ctx, e.approver, e.propose(e.dev, createInput("b.md", "B", "b")).ID, "not needed"); err != nil {
		t.Fatal(err)
	}
	if e.changes != before {
		t.Errorf("a rejection asked for embedding")
	}
}

// A question nothing answers by meaning does not pull in unrelated sections.
func TestUnrelatedSectionsAreLeftOut(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	emb := semanticEmbedder()
	sync := embedding.NewService(embedding.Deps{Vectors: e.store, Embedder: emb, Locker: locallock.New()})
	asm := assembly.NewService(assembly.Deps{
		Access: e.access, Index: e.store, Notes: e.store, Users: e.store, Vectors: e.store, Embedder: emb,
	})
	e.approve(e.propose(e.dev, createInput("ops.md", "Operations",
		"## Pipeline\n\nDeploys go through the pipeline.\n\n## Storage\n\nPostgres backups run nightly.")))
	if _, err := sync.Sync(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := asm.Search(ctx, e.dev, "core", "when do deploys happen", 5, false)
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Sections) != 1 || res.Sections[0].Chunk.Heading != "Pipeline" {
		t.Errorf("sections = %+v, want only the pipeline", res.Sections)
	}
}
