package knowledge_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestProposalsAreAnnounced(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	want := func(kind port.ProposalEventKind, prop domain.Proposal, actor string, status domain.ProposalStatus) {
		t.Helper()
		if len(e.events) == 0 {
			t.Fatalf("no %s notice", kind)
		}
		got := e.events[len(e.events)-1]
		e.events = e.events[:len(e.events)-1]
		if got.Kind != kind || got.Project != "core" || got.Proposal.ID != prop.ID || got.Actor.Name != actor ||
			got.Proposal.Status != status || got.Proposal.Document.Project != "core" {
			t.Errorf("notice = %+v, want %s of %s by %s", got, kind, prop.ID, actor)
		}
		if len(e.events) != 0 {
			t.Errorf("extra notices: %+v", e.events)
		}
	}

	prop := e.propose(e.dev, createInput("a.md", "A", "a"))
	want(port.ProposalProposed, prop, "dev", domain.ProposalPending)
	if got := prop.ProposedTokenKind; got != domain.TokenAgent {
		t.Errorf("proposed via %s, want agent", got)
	}
	e.approve(prop)
	want(port.ProposalApproved, prop, "approver", domain.ProposalApproved)

	prop = e.propose(e.dev, createInput("b.md", "B", "b"))
	e.events = nil
	if _, err := e.knowledge.Reject(ctx, e.lead, prop.ID, "not needed"); err != nil {
		t.Fatal(err)
	}
	want(port.ProposalRejected, prop, "lead", domain.ProposalRejected)

	prop = e.propose(e.dev, createInput("c.md", "C", "c"))
	e.events = nil
	if _, err := e.knowledge.Withdraw(ctx, e.dev, prop.ID); err != nil {
		t.Fatal(err)
	}
	want(port.ProposalWithdrawn, prop, "dev", domain.ProposalWithdrawn)

	// Refusals announce nothing.
	if _, err := e.knowledge.Approve(ctx, e.approver, prop.ID, ""); err == nil {
		t.Fatal("approved a withdrawn proposal")
	}
	dup := createInput("a.md", "A", "dup")
	dup.Project = "core"
	if _, err := e.knowledge.Propose(ctx, e.dev, dup); err == nil {
		t.Fatal("proposed a path that exists")
	}
	if len(e.events) != 0 {
		t.Errorf("refusals sent notices: %+v", e.events)
	}
}
