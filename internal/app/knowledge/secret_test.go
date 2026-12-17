package knowledge_test

import (
	"fmt"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestSecretsAreRefused(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	value := "q7Rk2ZpX9vLm4TnB8wYc3HdF6sJa1GeU"
	leak := "DB_PASSWORD=" + value

	// A note: refused, with the kind and line and without the value, and audited without the text.
	_, err := e.notes.Add(ctx, e.dev, "core", "The staging database:\n"+leak, nil)
	wantErr(t, err, domain.ErrInvalid)
	if msg := err.Error(); !strings.Contains(msg, "line 2") || strings.Contains(msg, value) {
		t.Errorf("message = %q", msg)
	}
	if notes, err := e.notes.List(ctx, e.admin, "core", domain.NoteFilter{Limit: 10}); err != nil || len(notes) != 0 {
		t.Errorf("notes after the refusal = %v, %v", notes, err)
	}
	events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 50})
	if err != nil {
		t.Fatal(err)
	}
	denied := 0
	for _, ev := range events {
		if strings.Contains(ev.TargetID+fmt.Sprint(ev.Detail), value) {
			t.Errorf("the audit log holds the value: %+v", ev)
		}
		if ev.Action == "note.add" && ev.Outcome == domain.AuditDenied {
			denied++
		}
	}
	if denied != 1 {
		t.Errorf("%d refusals of note.add in the audit log, want 1", denied)
	}

	// A proposal: in its text, its rationale or its title.
	for _, in := range []knowledge.ProposeInput{
		createInput("a.md", "A", "Setup.\n\n"+leak),
		func() knowledge.ProposeInput { in := createInput("a.md", "A", "fine"); in.Rationale = leak; return in }(),
		createInput("a.md", "ghp_"+value+"abcd1234", "fine"),
	} {
		in.Project = "core"
		_, err := e.knowledge.Propose(ctx, e.dev, in)
		wantErr(t, err, domain.ErrInvalid)
		if strings.Contains(err.Error(), value) {
			t.Errorf("message repeats the value: %v", err)
		}
	}

	// A deletion has a rationale too, and it reaches the same people.
	doc := e.approve(e.propose(e.dev, createInput("gone.md", "Gone", "fine")))
	del := knowledge.ProposeInput{Project: "core", Kind: domain.ProposeDelete, DocumentID: &doc.Document.ID, BaseVersion: e.get(doc.Document.ID).Document.Version, Rationale: leak}
	_, err = e.knowledge.Propose(ctx, e.dev, del)
	wantErr(t, err, domain.ErrInvalid)
	if err != nil && strings.Contains(err.Error(), value) {
		t.Errorf("message repeats the value: %v", err)
	}
	del.Rationale = "replaced by the runbook"
	if _, err := e.knowledge.Propose(ctx, e.dev, del); err != nil {
		t.Errorf("a deletion with a plain rationale: %v", err)
	}

	// Text that came in before the hub looked is stopped at approval.
	project, err := e.store.ProjectBySlug(ctx, e.dev.OrgID, "core")
	if err != nil {
		t.Fatal(err)
	}
	old := domain.Proposal{
		ID: domain.NewID(), OrgID: e.dev.OrgID, ProjectID: project.ID, Kind: domain.ProposeCreate,
		Document:   domain.Document{ID: domain.NewID(), Project: "core", Path: "old.md", Title: "Old", Type: domain.DocReference, Body: leak + "\n"},
		ProposedBy: e.dev.UserID, ProposedTokenID: e.dev.TokenID, ProposedTokenKind: e.dev.TokenKind,
		CreatedAt: e.clock.now, Status: domain.ProposalPending,
	}
	if err := e.store.CreateProposal(ctx, old); err != nil {
		t.Fatal(err)
	}
	_, err = e.knowledge.Approve(ctx, e.approver, old.ID, "")
	wantErr(t, err, domain.ErrInvalid)
	if got, err := e.store.ProposalByID(ctx, old.ID); err != nil || got.Status != domain.ProposalPending {
		t.Errorf("the proposal after the refused approval = %s, %v", got.Status, err)
	}
	// It can still be rejected.
	if _, err := e.knowledge.Reject(ctx, e.approver, old.ID, "holds a password"); err != nil {
		t.Errorf("reject: %v", err)
	}
}
