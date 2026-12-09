package porttest

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

// RecordStore is everything the knowledge use cases need from the database.
type RecordStore interface {
	AccessStore
	port.SearchIndex
	port.ProposalRepo
	port.FlagStore
	port.NoteStore
	port.VectorIndex
}

// RunRecordStore runs the contract for the search index, proposal and note
// ports.
func RunRecordStore(t *testing.T, newStore func(t *testing.T) RecordStore) {
	t.Run("index", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		other := seed(t, s, "other")
		second := domain.Project{ID: domain.NewID(), OrgID: f.org.ID, Slug: "web", Name: "Web", CreatedAt: baseTime}
		must(t, s.CreateProject(ctx, second))

		rev, err := s.IndexedRevision(ctx, f.org.ID)
		must(t, err)
		equal(t, "revision before indexing", rev, "")

		auth := indexed(f.project, "decisions/auth.md", "Authentication", domain.DocDecision, []string{"security"}, false,
			domain.Chunk{Heading: "Tokens", Text: "Agents send bearer tokens."},
			domain.Chunk{Ordinal: 1, Heading: "Rotation", Text: "Rotate every ninety days."})
		style := indexed(f.project, "conventions/style.md", "Style guide", domain.DocConvention, nil, true,
			domain.Chunk{Text: "Wrap errors with context."})
		web := indexed(second, "a.md", "Web rotation", domain.DocReference, nil, false,
			domain.Chunk{Text: "Rotate the web keys."})
		elsewhere := indexed(other.project, "a.md", "Other org", domain.DocReference, nil, false,
			domain.Chunk{Text: "Rotate."})
		must(t, s.ReplaceDocuments(ctx, other.org.ID, "o1", []port.IndexedDocument{elsewhere}))
		must(t, s.ReplaceDocuments(ctx, f.org.ID, "r1", []port.IndexedDocument{auth, style, web}))

		rev, err = s.IndexedRevision(ctx, f.org.ID)
		must(t, err)
		equal(t, "revision", rev, "r1")

		got, err := s.DocumentByID(ctx, f.project.ID, auth.Document.ID)
		must(t, err)
		equal(t, "title", got.Title, "Authentication")
		equal(t, "project slug", got.Project, f.project.Slug)
		equal(t, "body", got.Body, auth.Document.Body)
		equal(t, "version", got.Version, auth.Document.Version)
		if !slices.Equal(got.Tags, []string{"security"}) {
			t.Errorf("tags = %v", got.Tags)
		}
		_, err = s.DocumentByID(ctx, second.ID, auth.Document.ID)
		wantErr(t, err, domain.ErrNotFound)
		got, err = s.DocumentByPath(ctx, f.project.ID, "conventions/style.md")
		must(t, err)
		equal(t, "by path", got.ID, style.Document.ID)
		_, err = s.DocumentByPath(ctx, f.project.ID, "missing.md")
		wantErr(t, err, domain.ErrNotFound)

		list, err := s.ListDocuments(ctx, f.project.ID, domain.DocumentFilter{})
		must(t, err)
		equal(t, "documents in project", len(list), 2)
		equal(t, "sorted by path", list[0].Path, "conventions/style.md")
		equal(t, "listing has no body", list[0].Body, "")
		for name, filter := range map[string]domain.DocumentFilter{
			"type":   {Type: domain.DocDecision},
			"tag":    {Tag: "security"},
			"pinned": {PinnedOnly: true},
		} {
			list, err := s.ListDocuments(ctx, f.project.ID, filter)
			must(t, err)
			want := auth.Document.ID
			if name == "pinned" {
				want = style.Document.ID
			}
			if len(list) != 1 || list[0].ID != want {
				t.Errorf("filter by %s = %v", name, list)
			}
		}

		hits, err := s.SearchChunks(ctx, f.project.ID, "How often do we rotate keys?", 10)
		must(t, err)
		if len(hits) != 1 || hits[0].Chunk.Heading != "Rotation" || hits[0].Document.ID != auth.Document.ID {
			t.Fatalf("hits = %+v, want only the rotation section of this project", hits)
		}
		equal(t, "hit has no body", hits[0].Document.Body, "")
		equal(t, "hit path", hits[0].Document.Path, "decisions/auth.md")
		if hits[0].Score <= 0 {
			t.Errorf("score = %v, want positive", hits[0].Score)
		}
		hits, err = s.SearchChunks(ctx, f.project.ID, "bearer wrap", 10)
		must(t, err)
		equal(t, "hits for any word", len(hits), 2)
		hits, err = s.SearchChunks(ctx, f.project.ID, "bearer wrap", 1)
		must(t, err)
		equal(t, "limited hits", len(hits), 1)
		// Common words such as "the" and "we" match nothing on their own.
		for _, q := range []string{"", "!!! ???", "zebra", "the and of we do"} {
			hits, err = s.SearchChunks(ctx, f.project.ID, q, 10)
			must(t, err)
			equal(t, "hits for "+q, len(hits), 0)
		}

		// A failed replace leaves the index as it was.
		dup := indexed(f.project, "decisions/auth.md", "Duplicate path", domain.DocReference, nil, false)
		err = s.ReplaceDocuments(ctx, f.org.ID, "r2", []port.IndexedDocument{auth, dup})
		wantErr(t, err, domain.ErrConflict)
		rev, err = s.IndexedRevision(ctx, f.org.ID)
		must(t, err)
		equal(t, "revision after failed replace", rev, "r1")
		list, err = s.ListDocuments(ctx, f.project.ID, domain.DocumentFilter{})
		must(t, err)
		equal(t, "documents after failed replace", len(list), 2)

		// Replacing drops what is no longer there and leaves other orgs alone.
		must(t, s.ReplaceDocuments(ctx, f.org.ID, "r3", []port.IndexedDocument{style}))
		_, err = s.DocumentByID(ctx, f.project.ID, auth.Document.ID)
		wantErr(t, err, domain.ErrNotFound)
		hits, err = s.SearchChunks(ctx, f.project.ID, "rotate", 10)
		must(t, err)
		equal(t, "hits after replace", len(hits), 0)
		_, err = s.DocumentByID(ctx, other.project.ID, elsewhere.Document.ID)
		must(t, err)
	})

	t.Run("proposals", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		docID := domain.NewID()
		newProposal := func(kind domain.ProposalKind) domain.Proposal {
			return domain.Proposal{
				ID: domain.NewID(), OrgID: f.org.ID, ProjectID: f.project.ID, Kind: kind,
				Document: domain.Document{
					ID: docID, Path: "a.md", Title: "A", Type: domain.DocReference, Owner: "ann", Tags: []string{"x"}, ReviewBy: "2027-01-31", CodePaths: []string{"internal/api"}, Body: "body",
				},
				Rationale: "because", ProposedBy: f.user.ID, ProposedTokenID: domain.NewID(),
				ProposedTokenKind: domain.TokenAgent, CreatedAt: baseTime, Status: domain.ProposalPending,
			}
		}
		create := newProposal(domain.ProposeCreate)
		must(t, s.CreateProposal(ctx, create))
		update := newProposal(domain.ProposeUpdate)
		update.BaseVersion, update.BasePath = "v1", "a.md"
		must(t, s.CreateProposal(ctx, update))
		wantErr(t, s.CreateProposal(ctx, create), domain.ErrConflict)

		got, err := s.ProposalByID(ctx, update.ID)
		must(t, err)
		equal(t, "kind", got.Kind, domain.ProposeUpdate)
		equal(t, "project slug", got.Document.Project, "core")
		equal(t, "doc id", got.Document.ID, docID)
		equal(t, "body", got.Document.Body, "body")
		equal(t, "base version", got.BaseVersion, "v1")
		equal(t, "base path", got.BasePath, "a.md")
		equal(t, "rationale", got.Rationale, "because")
		equal(t, "token kind", got.ProposedTokenKind, domain.TokenAgent)
		equal(t, "status", got.Status, domain.ProposalPending)
		if got.ReviewedBy != nil || got.DecidedAt != nil || got.SourceNoteID != nil {
			t.Errorf("undecided proposal has decision fields: %+v", got)
		}
		_, err = s.ProposalByID(ctx, domain.NewID())
		wantErr(t, err, domain.ErrNotFound)

		list, err := s.ListProposals(ctx, f.project.ID, domain.ProposalFilter{Limit: 10})
		must(t, err)
		equal(t, "proposals", len(list), 2)
		equal(t, "newest first", list[0].ID, update.ID)
		list, err = s.ListProposals(ctx, f.project.ID, domain.ProposalFilter{Limit: 10, Before: &update.ID})
		must(t, err)
		equal(t, "proposals before", len(list), 1)

		decidedAt := baseTime.Add(time.Hour)
		decision := domain.ProposalDecision{
			Status: domain.ProposalApproved, ReviewedBy: &f.user.ID, ReviewNote: "ok", CommitRevision: "c1", At: decidedAt,
		}
		must(t, s.DecideProposal(ctx, create.ID, decision))
		wantErr(t, s.DecideProposal(ctx, create.ID, decision), domain.ErrConflict)
		wantErr(t, s.DecideProposal(ctx, domain.NewID(), decision), domain.ErrNotFound)

		// A rewritten history gives the commit a new name.
		must(t, s.SetProposalRevision(ctx, create.ID, "renamed"))
		if got, err := s.ProposalByID(ctx, create.ID); err != nil || got.CommitRevision != "renamed" || got.Status != decision.Status {
			t.Errorf("after SetProposalRevision: %+v, %v", got, err)
		}
		must(t, s.SetProposalRevision(ctx, create.ID, decision.CommitRevision))
		wantErr(t, s.SetProposalRevision(ctx, domain.NewID(), "x"), domain.ErrNotFound)

		got, err = s.ProposalByID(ctx, create.ID)
		must(t, err)
		equal(t, "decided status", got.Status, domain.ProposalApproved)
		equal(t, "commit", got.CommitRevision, "c1")
		equal(t, "note", got.ReviewNote, "ok")
		if got.ReviewedBy == nil || *got.ReviewedBy != f.user.ID || got.DecidedAt == nil {
			t.Fatalf("decision fields = %+v", got)
		}
		sameTime(t, "decided at", *got.DecidedAt, decidedAt)

		pending, err := s.ListProposals(ctx, f.project.ID, domain.ProposalFilter{Status: domain.ProposalPending, Limit: 10})
		must(t, err)
		if len(pending) != 1 || pending[0].ID != update.ID {
			t.Errorf("pending = %v, want only the update", pending)
		}

		decision.At, decision.CommitRevision = decidedAt.Add(time.Hour), "c2"
		must(t, s.DecideProposal(ctx, update.ID, decision))
		history, err := s.ApprovedProposalsForDocument(ctx, docID)
		must(t, err)
		if len(history) != 2 || history[0].ID != create.ID || history[1].ID != update.ID {
			t.Errorf("history = %v, want create then update", history)
		}
	})

	t.Run("flags", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		a, b := domain.NewID(), domain.NewID()
		must(t, s.SetFlag(ctx, domain.DocumentFlag{DocumentID: a, ProjectID: f.project.ID, FlaggedAt: baseTime.Add(time.Hour), Ref: "abc", Paths: []string{"x/y.go"}}))
		must(t, s.SetFlag(ctx, domain.DocumentFlag{DocumentID: b, ProjectID: f.project.ID, FlaggedAt: baseTime}))
		// A document has one flag: a second replaces it.
		must(t, s.SetFlag(ctx, domain.DocumentFlag{DocumentID: a, ProjectID: f.project.ID, FlaggedAt: baseTime.Add(2 * time.Hour), Ref: "def", Paths: []string{"x/z.go", "x/y.go"}}))
		flags, err := s.ListFlags(ctx, f.project.ID)
		must(t, err)
		if len(flags) != 2 || flags[0].DocumentID != b || flags[1].DocumentID != a {
			t.Fatalf("flags = %+v, want the older first", flags)
		}
		equal(t, "ref", flags[1].Ref, "def")
		equal(t, "paths", len(flags[1].Paths), 2)
		equal(t, "paths of a flag without any", len(flags[0].Paths), 0)
		if !flags[1].FlaggedAt.Equal(baseTime.Add(2 * time.Hour)) {
			t.Errorf("flagged at %v", flags[1].FlaggedAt)
		}
		// Clearing is by project, and says whether there was a flag.
		gone, err := s.ClearFlag(ctx, domain.NewID(), a)
		must(t, err)
		equal(t, "cleared in another project", gone, false)
		gone, err = s.ClearFlag(ctx, f.project.ID, a)
		must(t, err)
		equal(t, "cleared", gone, true)
		gone, err = s.ClearFlag(ctx, f.project.ID, a)
		must(t, err)
		equal(t, "cleared twice", gone, false)
		// A project's flags go with it.
		must(t, s.DeleteProject(ctx, f.project.ID))
		flags, err = s.ListFlags(ctx, f.project.ID)
		must(t, err)
		equal(t, "flags of a deleted project", len(flags), 0)
	})

	t.Run("notes", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		newNote := func(text string) domain.Note {
			return domain.Note{
				ID: domain.NewID(), OrgID: f.org.ID, ProjectID: f.project.ID, AuthorID: f.user.ID, TokenID: domain.NewID(),
				TokenKind: domain.TokenAgent, TokenLabel: "cursor", Text: text, Tags: []string{"db"},
				Status: domain.NoteActive, CreatedAt: baseTime,
			}
		}
		migrations := newNote("Migrations run automatically when the hub starts.")
		flaky := newNote("The billing test is flaky on Mondays.")
		must(t, s.CreateNote(ctx, migrations))
		must(t, s.CreateNote(ctx, flaky))
		wantErr(t, s.CreateNote(ctx, migrations), domain.ErrConflict)
		for since, want := range map[time.Time]int{baseTime: 1, baseTime.Add(-time.Hour): 1, baseTime.Add(time.Second): 0} {
			n, err := s.CountNotesByToken(ctx, flaky.TokenID, since)
			must(t, err)
			equal(t, "notes of the token since "+since.Format(time.TimeOnly), n, want)
		}

		got, err := s.NoteByID(ctx, migrations.ID)
		must(t, err)
		equal(t, "text", got.Text, migrations.Text)
		equal(t, "label", got.TokenLabel, "cursor")
		equal(t, "kind", got.TokenKind, domain.TokenAgent)
		equal(t, "status", got.Status, domain.NoteActive)
		if !slices.Equal(got.Tags, []string{"db"}) {
			t.Errorf("tags = %v", got.Tags)
		}
		_, err = s.NoteByID(ctx, domain.NewID())
		wantErr(t, err, domain.ErrNotFound)

		hits, err := s.SearchNotes(ctx, f.project.ID, "when do migrations run?", 10)
		must(t, err)
		if len(hits) != 1 || hits[0].Note.ID != migrations.ID {
			t.Fatalf("hits = %+v, want the migrations note", hits)
		}

		changedAt := baseTime.Add(time.Minute)
		must(t, s.SetNoteStatus(ctx, migrations.ID, domain.NoteDismissed, f.user.ID, changedAt))
		wantErr(t, s.SetNoteStatus(ctx, migrations.ID, domain.NotePromoted, f.user.ID, changedAt), domain.ErrConflict)
		wantErr(t, s.SetNoteStatus(ctx, domain.NewID(), domain.NoteDismissed, f.user.ID, changedAt), domain.ErrNotFound)
		got, err = s.NoteByID(ctx, migrations.ID)
		must(t, err)
		equal(t, "status after dismiss", got.Status, domain.NoteDismissed)
		if got.StatusChangedBy == nil || *got.StatusChangedBy != f.user.ID || got.StatusChangedAt == nil {
			t.Fatalf("status change fields = %+v", got)
		}
		sameTime(t, "status changed at", *got.StatusChangedAt, changedAt)

		hits, err = s.SearchNotes(ctx, f.project.ID, "migrations", 10)
		must(t, err)
		equal(t, "dismissed notes are not searched", len(hits), 0)

		active, err := s.ListNotes(ctx, f.project.ID, domain.NoteFilter{Status: domain.NoteActive, Limit: 10})
		must(t, err)
		if len(active) != 1 || active[0].ID != flaky.ID {
			t.Errorf("active notes = %v", active)
		}
		all, err := s.ListNotes(ctx, f.project.ID, domain.NoteFilter{Limit: 10})
		must(t, err)
		equal(t, "all notes", len(all), 2)
		equal(t, "newest note first", all[0].ID, flaky.ID)

		// A proposal can point at the note it promotes.
		p := domain.Proposal{
			ID: domain.NewID(), OrgID: f.org.ID, ProjectID: f.project.ID, Kind: domain.ProposeCreate,
			Document:     domain.Document{ID: domain.NewID(), Path: "flaky.md", Title: "Flaky", Type: domain.DocReference, Body: "b"},
			SourceNoteID: &flaky.ID, MoreNoteIDs: []domain.ID{all[1].ID}, ProposedBy: f.user.ID, ProposedTokenID: domain.NewID(),
			ProposedTokenKind: domain.TokenHuman, CreatedAt: baseTime, Status: domain.ProposalPending,
		}
		must(t, s.CreateProposal(ctx, p))
		gotP, err := s.ProposalByID(ctx, p.ID)
		must(t, err)
		if gotP.SourceNoteID == nil || *gotP.SourceNoteID != flaky.ID {
			t.Errorf("source note = %v, want %v", gotP.SourceNoteID, flaky.ID)
		}
		// And at the further notes that go into the same document.
		if len(gotP.MoreNoteIDs) != 1 || gotP.MoreNoteIDs[0] != all[1].ID {
			t.Errorf("more notes = %v, want %v", gotP.MoreNoteIDs, all[1].ID)
		}
		listed, err := s.ListProposals(ctx, f.project.ID, domain.ProposalFilter{Limit: 10})
		must(t, err)
		if len(listed) != 1 || len(listed[0].MoreNoteIDs) != 1 {
			t.Errorf("listed proposals = %+v, want one with its further note", listed)
		}
	})

	t.Run("delete project", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		web := domain.Project{ID: domain.NewID(), OrgID: f.org.ID, Slug: "web", Name: "Web", CreatedAt: baseTime}
		must(t, s.CreateProject(ctx, web))

		// Everything that belongs to a project, for core and for web.
		type owned struct {
			token    domain.Token
			invite   domain.Invite
			note     domain.Note
			proposal domain.Proposal
			doc      port.IndexedDocument
		}
		fill := func(project domain.Project, word string) owned {
			o := owned{
				token: domain.Token{
					ID: domain.NewID(), UserID: f.user.ID, Kind: domain.TokenAgent, Label: word,
					Hash: domain.HashTokenSecret("token-" + word), ProjectID: &project.ID, CreatedAt: baseTime,
				},
				invite: domain.Invite{
					ID: domain.NewID(), OrgID: f.org.ID, Email: word + "@acme.test", Name: word,
					ProjectID: &project.ID, Role: domain.RoleReader, Hash: domain.HashTokenSecret("invite-" + word),
					CreatedBy: f.user.ID, CreatedAt: baseTime, ExpiresAt: baseTime.Add(time.Hour),
				},
				note: domain.Note{
					ID: domain.NewID(), OrgID: f.org.ID, ProjectID: project.ID, AuthorID: f.user.ID, TokenID: domain.NewID(),
					TokenKind: domain.TokenAgent, Text: "note about " + word, Status: domain.NoteActive, CreatedAt: baseTime,
				},
				doc: indexed(project, word+".md", word, domain.DocReference, nil, false, domain.Chunk{Text: "section about " + word}),
			}
			o.proposal = domain.Proposal{
				ID: domain.NewID(), OrgID: f.org.ID, ProjectID: project.ID, Kind: domain.ProposeCreate,
				Document:     domain.Document{ID: domain.NewID(), Path: "p.md", Title: "P", Type: domain.DocReference, Body: "b"},
				SourceNoteID: &o.note.ID, ProposedBy: f.user.ID, ProposedTokenID: domain.NewID(),
				ProposedTokenKind: domain.TokenAgent, CreatedAt: baseTime, Status: domain.ProposalPending,
			}
			must(t, s.UpsertMembership(ctx, domain.Membership{ProjectID: project.ID, UserID: f.user.ID, Role: domain.RoleAdmin, CreatedAt: baseTime}))
			must(t, s.CreateToken(ctx, o.token))
			must(t, s.CreateInvite(ctx, o.invite))
			must(t, s.CreateNote(ctx, o.note))
			must(t, s.CreateProposal(ctx, o.proposal))
			return o
		}
		core, kept := fill(f.project, "alpha"), fill(web, "beta")
		must(t, s.ReplaceDocuments(ctx, f.org.ID, "r1", []port.IndexedDocument{core.doc, kept.doc}))
		orgToken := domain.Token{
			ID: domain.NewID(), UserID: f.user.ID, Kind: domain.TokenHuman, Label: "laptop",
			Hash: domain.HashTokenSecret("org-wide"), CreatedAt: baseTime,
		}
		must(t, s.CreateToken(ctx, orgToken))
		event := domain.AuditEvent{
			ID: domain.NewID(), OccurredAt: baseTime, OrgID: f.org.ID, ActorUserID: f.user.ID,
			TokenKind: domain.TokenHuman, Action: "project.create", Outcome: domain.AuditOK, ProjectID: &f.project.ID,
			TargetType: "project", TargetID: "core",
		}
		must(t, s.Record(ctx, event))

		must(t, s.DeleteProject(ctx, f.project.ID))

		_, err := s.ProjectByID(ctx, f.project.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.Membership(ctx, f.project.ID, f.user.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.TokenByHash(ctx, core.token.Hash)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.InviteByHash(ctx, core.invite.Hash)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.ProposalByID(ctx, core.proposal.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.NoteByID(ctx, core.note.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.DocumentByID(ctx, f.project.ID, core.doc.Document.ID)
		wantErr(t, err, domain.ErrNotFound)
		hits, err := s.SearchChunks(ctx, f.project.ID, "alpha", 10)
		must(t, err)
		equal(t, "sections of the deleted project", len(hits), 0)
		notes, err := s.SearchNotes(ctx, f.project.ID, "alpha", 10)
		must(t, err)
		equal(t, "notes of the deleted project", len(notes), 0)

		// The other project, org-wide tokens and the audit log stay.
		_, err = s.ProjectByID(ctx, web.ID)
		must(t, err)
		_, err = s.Membership(ctx, web.ID, f.user.ID)
		must(t, err)
		_, err = s.TokenByHash(ctx, kept.token.Hash)
		must(t, err)
		_, err = s.TokenByHash(ctx, orgToken.Hash)
		must(t, err)
		_, err = s.InviteByHash(ctx, kept.invite.Hash)
		must(t, err)
		_, err = s.ProposalByID(ctx, kept.proposal.ID)
		must(t, err)
		_, err = s.NoteByID(ctx, kept.note.ID)
		must(t, err)
		_, err = s.DocumentByID(ctx, web.ID, kept.doc.Document.ID)
		must(t, err)
		hits, err = s.SearchChunks(ctx, web.ID, "beta", 10)
		must(t, err)
		equal(t, "sections of the other project", len(hits), 1)
		events, err := s.List(ctx, f.org.ID, domain.AuditFilter{Limit: 10})
		must(t, err)
		if !slices.ContainsFunc(events, func(e domain.AuditEvent) bool { return e.ID == event.ID }) {
			t.Error("the deleted project's audit event is gone")
		}

		wantErr(t, s.DeleteProject(ctx, f.project.ID), domain.ErrNotFound)
	})

	runVectorIndex(t, newStore)

	t.Run("transactions", func(t *testing.T) {
		s, ctx := newStore(t), t.Context()
		f := seed(t, s, "acme")
		boom := errors.New("boom")
		doc := indexed(f.project, "a.md", "A", domain.DocReference, nil, false, domain.Chunk{Text: "alpha"})
		note := domain.Note{
			ID: domain.NewID(), OrgID: f.org.ID, ProjectID: f.project.ID, AuthorID: f.user.ID, TokenID: domain.NewID(),
			TokenKind: domain.TokenHuman, Text: "alpha", Status: domain.NoteActive, CreatedAt: baseTime,
		}
		err := s.WithinTx(ctx, func(ctx context.Context) error {
			must(t, s.ReplaceDocuments(ctx, f.org.ID, "r1", []port.IndexedDocument{doc}))
			must(t, s.CreateNote(ctx, note))
			return boom
		})
		wantErr(t, err, boom)
		rev, err := s.IndexedRevision(ctx, f.org.ID)
		must(t, err)
		equal(t, "revision after rollback", rev, "")
		_, err = s.DocumentByID(ctx, f.project.ID, doc.Document.ID)
		wantErr(t, err, domain.ErrNotFound)
		_, err = s.NoteByID(ctx, note.ID)
		wantErr(t, err, domain.ErrNotFound)
	})
}

func indexed(project domain.Project, path, title string, docType domain.DocType, tags []string, pinned bool, chunks ...domain.Chunk) port.IndexedDocument {
	body := ""
	for _, c := range chunks {
		body += c.Text + "\n"
	}
	return port.IndexedDocument{
		ProjectID: project.ID,
		Document: domain.Document{
			ID: domain.NewID(), Project: project.Slug, Path: path, Title: title, Type: docType, Owner: "ann",
			Tags: tags, Pinned: pinned, Body: body, Version: "v-" + path,
		},
		Chunks: chunks,
	}
}
