package embedding_test

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/app/embedding"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

type fixture struct {
	store   *memory.Store
	project domain.Project
	user    domain.User
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	ctx := t.Context()
	s := memory.NewStore()
	org := domain.Org{ID: domain.NewID(), Slug: "acme", Name: "Acme"}
	user := domain.User{ID: domain.NewID(), OrgID: org.ID, Email: "a@acme.test", Name: "A"}
	project := domain.Project{ID: domain.NewID(), OrgID: org.ID, Slug: "core", Name: "Core"}
	for _, err := range []error{s.CreateOrg(ctx, org), s.CreateUser(ctx, user), s.CreateProject(ctx, project)} {
		if err != nil {
			t.Fatal(err)
		}
	}
	return fixture{store: s, project: project, user: user}
}

func (f fixture) index(t *testing.T, texts ...string) {
	t.Helper()
	var chunks []domain.Chunk
	for i, text := range texts {
		chunks = append(chunks, domain.Chunk{Ordinal: i, Text: text})
	}
	doc := port.IndexedDocument{
		Document:  domain.Document{ID: domain.NewID(), Path: "doc.md", Title: "Doc", Type: domain.DocReference, Version: "v1"},
		ProjectID: f.project.ID, Chunks: chunks,
	}
	if err := f.store.ReplaceDocuments(t.Context(), f.project.OrgID, "r", []port.IndexedDocument{doc}); err != nil {
		t.Fatal(err)
	}
}

func (f fixture) note(t *testing.T, text string) domain.Note {
	t.Helper()
	n := domain.Note{
		ID: domain.NewID(), OrgID: f.project.OrgID, ProjectID: f.project.ID, AuthorID: f.user.ID, TokenID: domain.NewID(),
		TokenKind: domain.TokenAgent, TokenLabel: "codex", Text: text, Status: domain.NoteActive,
	}
	if err := f.store.CreateNote(t.Context(), n); err != nil {
		t.Fatal(err)
	}
	return n
}

func newService(f fixture, e port.Embedder) *embedding.Service {
	return embedding.NewService(embedding.Deps{Vectors: f.store, Embedder: e, Locker: locallock.New()})
}

func sync(t *testing.T, s *embedding.Service) embedding.SyncResult {
	t.Helper()
	res, err := s.Sync(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return res
}

func TestSyncEmbedsWhatIsMissingOnce(t *testing.T) {
	f := newFixture(t)
	f.index(t, "Deploy with the pipeline.", "Roll back with revert.")
	f.note(t, "Deploys pause on Fridays.")
	e := memory.NewEmbedder("m1", []string{"deploy"})
	s := newService(f, e)

	if res := sync(t, s); res.Embedded != 3 || res.Refused != 0 {
		t.Fatalf("first sync = %+v, want 3 embedded", res)
	}
	calls := e.Calls
	if res := sync(t, s); res != (embedding.SyncResult{}) || e.Calls != calls {
		t.Errorf("second sync = %+v with %d more calls, want nothing to do", res, e.Calls-calls)
	}

	// A new model embeds everything again, and the old vectors go.
	s2 := newService(f, memory.NewEmbedder("m2", []string{"deploy"}))
	if res := sync(t, s2); res.Embedded != 3 || res.Pruned != 3 {
		t.Errorf("sync with a new model = %+v, want 3 embedded and 3 pruned", res)
	}
}

func TestSyncSkipsRefusedTexts(t *testing.T) {
	f := newFixture(t)
	f.index(t, "short one", "TOO-LONG text", "short two")
	f.note(t, "a short note")
	e := memory.NewEmbedder("m", []string{"short"})
	e.Refuse = "TOO-LONG"
	s := newService(f, e)

	if res := sync(t, s); res.Embedded != 3 || res.Refused != 1 {
		t.Fatalf("sync = %+v, want 3 embedded and 1 refused", res)
	}
	// The refused text is not sent again.
	calls := e.Calls
	if res := sync(t, s); res.Embedded != 0 || res.Refused != 0 || e.Calls != calls {
		t.Errorf("second sync = %+v with %d calls, want no retry of the refused text", res, e.Calls-calls)
	}
}

func TestSyncStopsWhileTheEmbedderIsDown(t *testing.T) {
	f := newFixture(t)
	f.note(t, "a note")
	e := memory.NewEmbedder("m", []string{"note"})
	e.Down = true
	s := newService(f, e)
	if _, err := s.Sync(t.Context()); !errors.Is(err, memory.ErrDown) {
		t.Fatalf("err = %v, want the embedder's error", err)
	}
	e.Down = false
	if res := sync(t, s); res.Embedded != 1 {
		t.Errorf("after recovery = %+v, want the note embedded", res)
	}
}

func TestOff(t *testing.T) {
	f := newFixture(t)
	f.note(t, "a note")
	s := newService(f, nil)
	if s.Enabled() || s.Model() != "" {
		t.Error("enabled without an embedder")
	}
	if res := sync(t, s); res != (embedding.SyncResult{}) {
		t.Errorf("sync = %+v", res)
	}
	if err := s.Check(t.Context()); err != nil {
		t.Error(err)
	}
	s.Run(t.Context(), 0) // returns at once
	s.Changed()
	s.Changed() // never blocks
}

func TestRunSyncsWhenChanged(t *testing.T) {
	f := newFixture(t)
	e := memory.NewEmbedder("m", []string{"note"})
	s := newService(f, e)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Run(ctx, 1<<62)
	}()
	f.note(t, "a note")
	s.Changed()
	for range 200 {
		todo, err := f.store.TextsToEmbed(t.Context(), "m", 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(todo) == 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	cancel()
	<-done
	if todo, _ := f.store.TextsToEmbed(t.Context(), "m", 10); len(todo) != 0 {
		t.Errorf("not embedded after Changed: %v", todo)
	}
}
