package porttest

import (
	"math"
	"slices"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// runVectorIndex is the contract for port.VectorIndex, run by
// RunRecordStore.
func runVectorIndex(t *testing.T, newStore func(t *testing.T) RecordStore) {
	t.Run("vectors", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other")
		second := domain.Project{ID: domain.NewID(), OrgID: f.org.ID, Slug: "web", Name: "Web", CreatedAt: baseTime}
		must(t, s.CreateProject(ctx, second))

		deploy := domain.Chunk{Heading: "Deploys", Text: "Ship with the release pipeline."}
		rollback := domain.Chunk{Ordinal: 1, Heading: "Rollback", Text: "Revert the last release."}
		ops := indexed(f.project, "ops.md", "Operations", domain.DocRunbook, nil, false, deploy, rollback)
		web := indexed(second, "web.md", "Web", domain.DocReference, nil, false, domain.Chunk{Text: "Ship the web app."})
		elsewhere := indexed(other.project, "x.md", "Other", domain.DocReference, nil, false, domain.Chunk{Text: "Elsewhere."})
		must(t, s.ReplaceDocuments(ctx, f.org.ID, "r1", []port.IndexedDocument{ops, web}))
		must(t, s.ReplaceDocuments(ctx, other.org.ID, "o1", []port.IndexedDocument{elsewhere}))

		newNote := func(project domain.Project, text string) domain.Note {
			n := domain.Note{
				ID: domain.NewID(), OrgID: project.OrgID, ProjectID: project.ID, AuthorID: f.user.ID, TokenID: domain.NewID(),
				TokenKind: domain.TokenAgent, TokenLabel: "codex", Text: text, Status: domain.NoteActive, CreatedAt: baseTime,
			}
			if project.OrgID == other.org.ID {
				n.AuthorID = other.user.ID
			}
			must(t, s.CreateNote(ctx, n))
			return n
		}
		freeze := newNote(f.project, "Deploys freeze on Fridays.")
		twin := newNote(f.project, "Deploys freeze on Fridays.") // same text, so the same vector
		flaky := newNote(f.project, "The billing test is flaky.")
		newNote(other.project, "Another org's note.")

		// Each text gets a vector; the test picks them so that nearness is
		// known.
		vectors := map[string][]float32{
			deploy.EmbeddingText("Operations"):                           {1, 0, 0},
			rollback.EmbeddingText("Operations"):                         {0, 1, 0},
			domain.Chunk{Text: "Ship the web app."}.EmbeddingText("Web"): {1, 0, 0},
			domain.Chunk{Text: "Elsewhere."}.EmbeddingText("Other"):      {1, 0, 0},
			freeze.Text:           {2, 0, 0.5}, // not unit length
			flaky.Text:            {0, 0, 1},
			"Another org's note.": {1, 0, 0},
		}

		todo, err := s.TextsToEmbed(ctx, "m1", 100)
		must(t, err)
		texts := []string{}
		for _, x := range todo {
			if x.Key == "" {
				t.Errorf("empty key for %q", x.Text)
			}
			texts = append(texts, x.Text)
		}
		want := []string{}
		for text := range vectors {
			want = append(want, text)
		}
		slices.Sort(texts)
		slices.Sort(want)
		if !slices.Equal(texts, want) {
			t.Fatalf("texts to embed:\n%q\nwant every section and active note once, across orgs:\n%q", texts, want)
		}
		limited, err := s.TextsToEmbed(ctx, "m1", 2)
		must(t, err)
		equal(t, "limit", len(limited), 2)

		var embedded []port.EmbeddedText
		for _, x := range todo {
			embedded = append(embedded, port.EmbeddedText{Key: x.Key, Vector: vectors[x.Text]})
		}
		must(t, s.SaveVectors(ctx, "m1", embedded[:3]))
		must(t, s.SaveVectors(ctx, "m1", embedded)) // saving a key again is fine
		todo, err = s.TextsToEmbed(ctx, "m1", 100)
		must(t, err)
		equal(t, "nothing left to embed", len(todo), 0)
		todo, err = s.TextsToEmbed(ctx, "m2", 100)
		must(t, err)
		equal(t, "another model needs its own vectors", len(todo), len(vectors))

		chunks, err := s.NearestChunks(ctx, f.project.ID, "m1", []float32{0.9, 0.1, 0}, 10)
		must(t, err)
		if len(chunks) != 2 || chunks[0].Chunk.Heading != "Deploys" || chunks[1].Chunk.Heading != "Rollback" {
			t.Fatalf("nearest chunks = %+v, want this project's two sections, nearest first", chunks)
		}
		got := chunks[0]
		equal(t, "path", got.Document.Path, "ops.md")
		equal(t, "project", got.Document.Project, f.project.Slug)
		equal(t, "body left out", got.Document.Body, "")
		equal(t, "text", got.Chunk.Text, deploy.Text)
		equal(t, "ordinal", chunks[1].Chunk.Ordinal, 1)
		near(t, "cosine similarity", got.Score, 0.9/math.Sqrt(0.82))
		chunks, err = s.NearestChunks(ctx, f.project.ID, "m1", []float32{1, 0, 0}, 1)
		must(t, err)
		equal(t, "chunk limit", len(chunks), 1)
		chunks, err = s.NearestChunks(ctx, f.project.ID, "m2", []float32{1, 0, 0}, 10)
		must(t, err)
		equal(t, "no vectors for another model", len(chunks), 0)

		notes, err := s.NearestNotes(ctx, f.project.ID, "m1", []float32{0, 0, 1}, 10)
		must(t, err)
		if len(notes) != 3 || notes[0].Note.ID != flaky.ID {
			t.Fatalf("nearest notes = %+v, want this project's three notes, flaky first", notes)
		}
		near(t, "note similarity", notes[0].Score, 1)
		near(t, "unnormalised vector", notes[1].Score, 0.5/math.Sqrt(4.25))
		equal(t, "note text", notes[0].Note.Text, flaky.Text)

		// A dismissed note is no longer found, and its vector goes once no
		// active note shares it.
		must(t, s.SetNoteStatus(ctx, flaky.ID, domain.NoteDismissed, f.user.ID, baseTime))
		must(t, s.SetNoteStatus(ctx, twin.ID, domain.NoteDismissed, f.user.ID, baseTime))
		notes, err = s.NearestNotes(ctx, f.project.ID, "m1", []float32{0, 0, 1}, 10)
		must(t, err)
		if len(notes) != 1 || notes[0].Note.ID != freeze.ID {
			t.Errorf("after dismissing = %+v, want only the freeze note", notes)
		}

		// Changing one section leaves the other's vector in place.
		changed := domain.Chunk{Ordinal: 1, Heading: "Rollback", Text: "Revert the last two releases."}
		ops2 := indexed(f.project, "ops.md", "Operations", domain.DocRunbook, nil, false, deploy, changed)
		must(t, s.ReplaceDocuments(ctx, f.org.ID, "r2", []port.IndexedDocument{ops2, web}))
		todo, err = s.TextsToEmbed(ctx, "m1", 100)
		must(t, err)
		if len(todo) != 1 || todo[0].Text != changed.EmbeddingText("Operations") {
			t.Fatalf("after a change, texts to embed = %+v, want only the changed section", todo)
		}

		must(t, s.SaveVectors(ctx, "m2", []port.EmbeddedText{{Key: todo[0].Key, Vector: []float32{1, 1, 1}}}))
		removed, err := s.PruneVectors(ctx, "m1")
		must(t, err)
		// The dismissed flaky note, the old rollback section, and m2's one.
		equal(t, "pruned", removed, 3)
		todo, err = s.TextsToEmbed(ctx, "m1", 100)
		must(t, err)
		equal(t, "pruning keeps what is needed", len(todo), 1)
		chunks, err = s.NearestChunks(ctx, f.project.ID, "m1", []float32{1, 0, 0}, 10)
		must(t, err)
		equal(t, "the unchanged section is still found", len(chunks), 1)
	})
}

func near(t *testing.T, what string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 1e-4 {
		t.Errorf("%s = %v, want %v", what, got, want)
	}
}
