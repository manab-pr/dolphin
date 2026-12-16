package knowledge_test

import (
	"testing"

	"github.com/manab-pr/dolphin/internal/domain"
)

// Everything an agent is shown is in the audit log, listings included. A
// person's listings are not, since the web page lists on every view.
func TestAgentListingsAreAudited(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	agent := e.dev
	doc := e.approve(e.propose(e.dev, createInput("a.md", "A", "Text.")))
	pending := e.propose(e.dev, createInput("b.md", "B", "Text."))
	if _, err := e.notes.Add(ctx, e.dev, "core", "A fact about the build.", nil); err != nil {
		t.Fatal(err)
	}

	reads := map[string]func(domain.Principal) error{
		"document.list": func(p domain.Principal) error {
			_, _, err := e.knowledge.ListDocuments(ctx, p, "core", domain.DocumentFilter{})
			return err
		},
		"document.history": func(p domain.Principal) error {
			_, err := e.knowledge.History(ctx, p, "core", doc.Document.ID)
			return err
		},
		"proposal.list": func(p domain.Principal) error {
			_, err := e.knowledge.ListProposals(ctx, p, "core", domain.ProposalFilter{})
			return err
		},
		"proposal.read": func(p domain.Principal) error {
			_, err := e.knowledge.GetProposal(ctx, p, pending.ID)
			return err
		},
		"note.list": func(p domain.Principal) error {
			_, err := e.notes.List(ctx, p, "core", domain.NoteFilter{})
			return err
		},
	}
	count := func(action string) int {
		t.Helper()
		events, err := e.access.ListAudit(ctx, e.admin, domain.AuditFilter{Limit: 200})
		if err != nil {
			t.Fatal(err)
		}
		n := 0
		for _, ev := range events {
			if ev.Action == action {
				if ev.TokenID != agent.TokenID || ev.Detail["results"] == "" {
					t.Errorf("%s event = %+v", action, ev)
				}
				n++
			}
		}
		return n
	}
	for action, read := range reads {
		if err := read(e.approver); err != nil {
			t.Fatalf("%s as a person: %v", action, err)
		}
		if n := count(action); n != 0 {
			t.Errorf("%s by a person made %d events, want none", action, n)
		}
		if err := read(agent); err != nil {
			t.Fatalf("%s as an agent: %v", action, err)
		}
		if n := count(action); n != 1 {
			t.Errorf("%s by an agent made %d events, want 1", action, n)
		}
	}
}
