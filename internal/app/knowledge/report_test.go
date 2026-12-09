package knowledge_test

import (
	"errors"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestUsageReport(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	doc := func(path string) domain.ID {
		return e.approve(e.propose(e.dev, knowledge.ProposeInput{
			Kind: domain.ProposeCreate, Path: path, Title: path, Type: domain.DocReference, Body: "# " + path + "\n\nText.\n",
		})).Document.ID
	}
	read, bundled, unread := doc("read.md"), doc("bundled.md"), doc("unread.md")
	core, err := e.access.AuthorizeProject(ctx, e.admin, "core", domain.RoleReader)
	if err != nil {
		t.Fatal(err)
	}
	record := func(p domain.Principal, action string, detail map[string]string) {
		t.Helper()
		if err := e.access.Record(ctx, p, action, &core.ID, "project", "core", detail); err != nil {
			t.Fatal(err)
		}
	}

	// Long ago, and so outside the report.
	e.get(unread)
	e.clock.now = e.clock.now.Add(40 * 24 * time.Hour)
	changed := e.clock.now
	e.approve(e.propose(e.dev, knowledge.ProposeInput{
		Kind: domain.ProposeUpdate, DocumentID: &read, BaseVersion: e.get(read).Document.Version, Body: "# read.md\n\nNew text.\n",
	}))
	e.clock.now = e.clock.now.Add(time.Hour)
	e.get(read) // an agent
	if _, err := e.knowledge.GetDocument(ctx, e.approver, "core", knowledge.DocumentRef{ID: &read}, ""); err != nil {
		t.Fatal(err)
	}
	last := e.clock.now
	// As the search and context use cases record them.
	record(e.dev, "context.get", map[string]string{assembly.DetailDocs: bundled.String() + " " + domain.NewID().String()})
	record(e.dev, "knowledge.search", map[string]string{"query": "How do we  deploy?", "results": "0"})
	record(e.approver, "knowledge.search", map[string]string{"query": "how do we deploy?", "results": "0"})
	record(e.dev, "knowledge.search", map[string]string{"query": "rate limits", "results": "0"})
	record(e.dev, "knowledge.search", map[string]string{"query": "errors", "results": "2", assembly.DetailDocs: bundled.String()})
	record(e.dev, "knowledge.search", map[string]string{"query": "from an older hub"})

	rep, err := e.knowledge.Usage(ctx, e.approver, "core", 0)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Days != 30 || rep.Searches != 5 || rep.Contexts != 1 || rep.Truncated {
		t.Errorf("report = %+v", rep)
	}
	if len(rep.Documents) != 3 || rep.Documents[0].Document.ID != unread || rep.Documents[0].Reads != 0 || rep.Documents[0].LastReadAt != nil {
		t.Fatalf("documents = %+v", rep.Documents)
	}
	for _, d := range rep.Documents {
		if d.Document.Body != "" {
			t.Errorf("%s comes with its body", d.Document.Path)
		}
		switch d.Document.ID {
		case read:
			// Three reads in the window: two by the agent, one of them to make the update.
			if d.Reads != 3 || d.AgentReads != 2 || d.LastReadAt == nil || d.LastReadAt.Before(last) || d.LastChangedAt == nil || d.LastChangedAt.Before(changed) || !d.LastChangedAt.Before(last) {
				t.Errorf("read.md = %+v", d)
			}
		case bundled:
			if d.Reads != 2 || d.AgentReads != 2 {
				t.Errorf("bundled.md = %+v", d)
			}
		}
	}
	if len(rep.Misses) != 2 || rep.Misses[0].Query != "how do we deploy?" || rep.Misses[0].Count != 2 || rep.Misses[1].Query != "rate limits" {
		t.Errorf("misses = %+v", rep.Misses)
	}

	// It shows what others searched for: approvers only, and within bounds.
	if _, err := e.knowledge.Usage(ctx, e.dev, "core", 0); !errors.Is(err, domain.ErrForbidden) {
		t.Errorf("a contributor got the report: %v", err)
	}
	for _, days := range []int{-1, 366} {
		if _, err := e.knowledge.Usage(ctx, e.approver, "core", days); !errors.Is(err, domain.ErrInvalid) {
			t.Errorf("days = %d: %v", days, err)
		}
	}
	if rep, err := e.knowledge.Usage(ctx, e.approver, "core", 60); err != nil || rep.Documents[0].Document.ID != unread || rep.Documents[0].Reads != 1 {
		t.Errorf("over 60 days the old read is not counted, or the document read longest ago is not first: %+v, %v", rep.Documents, err)
	}
}
