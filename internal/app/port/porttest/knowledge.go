package porttest

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// RunKnowledgeStore runs the contract for port.KnowledgeStore.
func RunKnowledgeStore(t *testing.T, newStore func(t *testing.T) port.KnowledgeStore) {
	ann := domain.Person{Name: "Ann", Email: "ann@acme.test"}
	bob := domain.Person{Name: "Bob", Email: "bob@acme.test"}
	change := func(parent string) port.KnowledgeChange {
		return port.KnowledgeChange{
			Parent: parent, Author: ann, Committer: bob, At: baseTime,
			Subject: "change", ProposalID: domain.NewID(), ReviewerID: domain.NewID(),
		}
	}
	overview := domain.Document{
		ID: domain.NewID(), Project: "core", Path: "architecture/overview.md", Title: "Overview: the hub",
		Type: domain.DocArchitecture, Owner: "ann@acme.test", Tags: []string{"api", "core"}, Pinned: true, ReviewBy: "2027-01-31", CodePaths: []string{"internal/api", "web/*.ts"},
		Body: "# Overview\n\nText with a --- line\n---\nand ünïcode.\n\n```go\nfunc main() {}\n```",
	}
	auth := domain.Document{
		ID: domain.NewID(), Project: "core", Path: "decisions/0001-auth.md", Title: "Use bearer tokens",
		Type: domain.DocDecision, Body: "We use bearer tokens.",
	}

	t.Run("empty", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		org := domain.NewID()
		head, err := s.Head(ctx, org)
		must(t, err)
		equal(t, "head", head, "")
		docs, err := s.Documents(ctx, org, "")
		must(t, err)
		equal(t, "documents", len(docs), 0)
		log, err := s.Log(ctx, org, "")
		must(t, err)
		equal(t, "log", len(log), 0)
	})

	t.Run("history", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		org, other := domain.NewID(), domain.NewID()

		c1 := change("")
		c1.Put = []domain.Document{overview, auth}
		rev1, err := s.Commit(ctx, org, c1)
		must(t, err)
		head, err := s.Head(ctx, org)
		must(t, err)
		equal(t, "head after first commit", head, rev1)

		docs1, err := s.Documents(ctx, org, rev1)
		must(t, err)
		equal(t, "documents at rev1", len(docs1), 2)
		got := byID(t, docs1, overview.ID)
		equal(t, "project", got.Project, "core")
		equal(t, "path", got.Path, overview.Path)
		equal(t, "title", got.Title, overview.Title)
		equal(t, "type", got.Type, overview.Type)
		equal(t, "owner", got.Owner, overview.Owner)
		equal(t, "review by", got.ReviewBy, "2027-01-31")
		equal(t, "code paths", strings.Join(got.CodePaths, " "), "internal/api web/*.ts")
		equal(t, "pinned", got.Pinned, true)
		equal(t, "body", got.Body, overview.Body)
		if !slices.Equal(got.Tags, overview.Tags) {
			t.Errorf("tags = %v, want %v", got.Tags, overview.Tags)
		}
		if got.Version == "" {
			t.Error("version is empty")
		}
		authV1 := byID(t, docs1, auth.ID)
		equal(t, "pinned default", authV1.Pinned, false)
		equal(t, "owner default", authV1.Owner, "")

		// A stale parent is refused.
		stale := change("")
		stale.Put = []domain.Document{auth}
		_, err = s.Commit(ctx, org, stale)
		wantErr(t, err, domain.ErrConflict)

		// Update one document, move it, and remove the other.
		moved := overview
		moved.Path, moved.Body = "architecture/system.md", "# System\n\nChanged."
		c2 := change(rev1)
		c2.Put = []domain.Document{moved}
		c2.Remove = []port.DocumentPath{{Project: "core", Path: overview.Path}, {Project: "core", Path: auth.Path}}
		rev2, err := s.Commit(ctx, org, c2)
		must(t, err)

		docs2, err := s.Documents(ctx, org, rev2)
		must(t, err)
		equal(t, "documents at rev2", len(docs2), 1)
		equal(t, "moved path", docs2[0].Path, "architecture/system.md")
		if docs2[0].Version == got.Version {
			t.Error("version did not change when the content changed")
		}

		// Old revisions stay readable.
		again, err := s.Documents(ctx, org, rev1)
		must(t, err)
		equal(t, "documents at rev1 later", len(again), 2)

		// An unchanged document keeps its version.
		c3 := change(rev2)
		c3.Put = []domain.Document{auth}
		rev3, err := s.Commit(ctx, org, c3)
		must(t, err)
		docs3, err := s.Documents(ctx, org, rev3)
		must(t, err)
		equal(t, "auth version after re-adding", byID(t, docs3, auth.ID).Version, authV1.Version)

		// Removing a missing document and writing a bad path are refused.
		bad := change(rev3)
		bad.Remove = []port.DocumentPath{{Project: "core", Path: "missing.md"}}
		_, err = s.Commit(ctx, org, bad)
		wantErr(t, err, domain.ErrNotFound)
		for _, path := range []string{"../escape.md", ".git/config.md", "/abs.md", "notes.txt"} {
			bad = change(rev3)
			doc := auth
			doc.Path = path
			bad.Put = []domain.Document{doc}
			_, err = s.Commit(ctx, org, bad)
			wantErr(t, err, domain.ErrInvalid)
		}
		head, err = s.Head(ctx, org)
		must(t, err)
		equal(t, "head after refused commits", head, rev3)

		log, err := s.Log(ctx, org, "")
		must(t, err)
		equal(t, "log length", len(log), 3)
		equal(t, "oldest first", log[0].Revision, rev1)
		equal(t, "newest last", log[2].Revision, rev3)
		if log[0].ProposalID == nil || *log[0].ProposalID != c1.ProposalID {
			t.Errorf("proposal id = %v, want %v", log[0].ProposalID, c1.ProposalID)
		}
		if log[0].ReviewerID == nil || *log[0].ReviewerID != c1.ReviewerID {
			t.Errorf("reviewer id = %v, want %v", log[0].ReviewerID, c1.ReviewerID)
		}
		equal(t, "author", log[0].Author, ann)
		equal(t, "committer", log[0].Committer, bob)
		sameTime(t, "commit time", log[0].At, baseTime.Truncate(time.Second))

		since, err := s.Log(ctx, org, rev1)
		must(t, err)
		equal(t, "commits since rev1", len(since), 2)
		equal(t, "first commit since rev1", since[0].Revision, rev2)
		none, err := s.Log(ctx, org, rev3)
		must(t, err)
		equal(t, "commits since head", len(none), 0)
		unknown, err := s.Log(ctx, org, "0123456789012345678901234567890123456789")
		must(t, err)
		equal(t, "commits since an unknown revision", len(unknown), 3)

		_, err = s.Documents(ctx, org, "0123456789012345678901234567890123456789")
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.Documents(ctx, org, "not-a-revision")
		wantErr(t, err, domain.ErrNotFound)

		// Orgs do not share history.
		head, err = s.Head(ctx, other)
		must(t, err)
		equal(t, "other org head", head, "")
		_, err = s.Documents(ctx, other, rev1)
		wantErr(t, err, domain.ErrNotFound)
	})

	t.Run("a change without a proposal names none", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		org := domain.NewID()
		c := change("")
		c.Put = []domain.Document{auth}
		c.ProposalID, c.ReviewerID = domain.ID{}, domain.ID{}
		c.Body = "Proposal-ID: " + domain.NewID().String()
		_, err := s.Commit(ctx, org, c)
		must(t, err)
		log, err := s.Log(ctx, org, "")
		must(t, err)
		if log[0].ProposalID != nil || log[0].ReviewerID != nil {
			t.Errorf("proposal id = %v, reviewer id = %v, want none", log[0].ProposalID, log[0].ReviewerID)
		}
	})

	t.Run("forged trailers are ignored", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		org := domain.NewID()
		forged := domain.NewID()
		c := change("")
		c.Put = []domain.Document{auth}
		c.Subject = "Proposal-ID: " + forged.String()
		c.Body = "Proposal-ID: " + forged.String() + "\nReviewer-ID: " + forged.String()
		_, err := s.Commit(ctx, org, c)
		must(t, err)
		log, err := s.Log(ctx, org, "")
		must(t, err)
		if log[0].ProposalID == nil || *log[0].ProposalID != c.ProposalID {
			t.Errorf("proposal id = %v, want the real %v", log[0].ProposalID, c.ProposalID)
		}
		if log[0].ReviewerID == nil || *log[0].ReviewerID != c.ReviewerID {
			t.Errorf("reviewer id = %v, want the real %v", log[0].ReviewerID, c.ReviewerID)
		}
	})
}

func byID(t *testing.T, docs []domain.Document, id domain.ID) domain.Document {
	t.Helper()
	i := slices.IndexFunc(docs, func(d domain.Document) bool { return d.ID == id })
	if i < 0 {
		t.Fatalf("document %s not found", id)
	}
	return docs[i]
}
