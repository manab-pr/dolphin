package porttest

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// RunNoteMemory runs the contract for port.NoteMemory. Queries share words
// with the notes they should find, so that keyword and semantic providers
// alike can pass it.
func RunNoteMemory(t *testing.T, newMemory func(t *testing.T) port.NoteMemory) {
	t.Run("remember, recall, forget", func(t *testing.T) {
		m, ctx := newMemory(t), t.Context()
		org, project, otherProject := domain.NewID(), domain.NewID(), domain.NewID()
		note := func(projectID domain.ID, text string) domain.Note {
			return domain.Note{
				ID: domain.NewID(), OrgID: org, ProjectID: projectID, AuthorID: domain.NewID(),
				TokenKind: domain.TokenAgent, Text: text, Status: domain.NoteActive, CreatedAt: baseTime,
			}
		}
		webhooks := note(project, "The payments service retries webhooks five times with exponential backoff.")
		staging := note(project, "The staging database is reset every Sunday night.")
		elsewhere := note(otherProject, "The payments service in the other project never retries webhooks.")

		refs := map[domain.ID]string{}
		for _, n := range []domain.Note{webhooks, staging, elsewhere} {
			ref, err := m.Remember(ctx, n)
			must(t, err)
			if ref == "" {
				t.Fatalf("Remember returned an empty reference for %q", n.Text)
			}
			refs[n.ID] = ref
		}

		matches, err := m.Recall(ctx, project, "how many times are payment webhooks retried", 5)
		must(t, err)
		if len(matches) == 0 || matches[0].NoteID != webhooks.ID {
			t.Fatalf("matches = %+v, want the webhooks note first", matches)
		}
		for _, match := range matches {
			if match.NoteID == elsewhere.ID {
				t.Fatal("Recall returned a note of another project")
			}
		}

		matches, err = m.Recall(ctx, project, "staging database reset", 1)
		must(t, err)
		if len(matches) != 1 || matches[0].NoteID != staging.ID {
			t.Fatalf("matches = %+v, want only the staging note", matches)
		}

		must(t, m.Forget(ctx, refs[webhooks.ID]))
		must(t, m.Forget(ctx, refs[webhooks.ID])) // already gone: not an error
		matches, err = m.Recall(ctx, project, "how many times are payment webhooks retried", 5)
		must(t, err)
		for _, match := range matches {
			if match.NoteID == webhooks.ID {
				t.Fatal("Recall returned a forgotten note")
			}
		}
	})
}
