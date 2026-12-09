package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

// contributor signs in a person who may add notes and propose in "core".
func (e *env) contributor() (domain.Principal, string) {
	e.t.Helper()
	ctx := e.t.Context()
	// The agent's owner, with a human token.
	_, secret, err := e.access.IssueToken(ctx, e.admin, issueFor(e.dev.UserID))
	if err != nil {
		e.t.Fatal(err)
	}
	p := e.auth(secret)
	return p, e.signIn(p)
}

func TestNotes(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	fromAgent, err := e.notes.Add(ctx, e.dev, "core", "The staging database is <b>reset</b> every night.", []string{"staging"})
	if err != nil {
		t.Fatal(err)
	}
	dev, session := e.contributor()

	res := e.do("GET", "/web/projects/core/notes", session, nil)
	want(t, res, http.StatusOK, "The staging database is &lt;b&gt;reset&lt;/b&gt; every night.", "through an agent", "staging",
		"/web/projects/core/propose?note="+fromAgent.ID.String(), `aria-current="page">Notes</a>`)

	// Add one.
	res = e.do("POST", "/web/projects/core/notes", session, url.Values{"text": {"Deploys freeze on Fridays."}, "tags": {"deploy, release"}})
	want(t, res, http.StatusSeeOther)
	res = e.do("GET", res.header.Get("Location"), session, nil)
	want(t, res, http.StatusOK, "Added.", "Deploys freeze on Fridays.", "release")
	mine, err := e.notes.List(ctx, dev, "core", domain.NoteFilter{Status: domain.NoteActive})
	if err != nil || len(mine) != 2 || mine[0].TokenKind != domain.TokenHuman {
		t.Fatalf("notes = %+v, %v", mine, err)
	}
	// An empty one is refused, and what was typed stays.
	want(t, e.do("POST", "/web/projects/core/notes", session, url.Values{"text": {" "}, "tags": {"keep-me"}}), http.StatusBadRequest, "keep-me")

	// A reader reads notes but adds none, and dismisses no one's.
	reader := e.signIn(e.reader)
	want(t, e.do("GET", "/web/projects/core/notes", reader, nil), http.StatusOK, "Deploys freeze")
	want(t, e.do("POST", "/web/projects/core/notes", reader, url.Values{"text": {"x"}}), http.StatusForbidden)
	want(t, e.do("POST", "/web/projects/core/notes/"+fromAgent.ID.String()+"/dismiss", reader, url.Values{}), http.StatusForbidden)

	// The author dismisses their own; agents stop seeing it.
	res = e.do("POST", "/web/projects/core/notes/"+fromAgent.ID.String()+"/dismiss", session, url.Values{"reason": {"no longer true"}})
	want(t, res, http.StatusSeeOther)
	res = e.do("GET", "/web/projects/core/notes", session, nil)
	if strings.Contains(res.body, "staging database") {
		t.Error("a dismissed note is still listed as active")
	}
	want(t, e.do("GET", "/web/projects/core/notes?status=dismissed", session, nil), http.StatusOK, "staging database", "dismissed")
	want(t, e.do("GET", "/web/projects/core/notes?status=bogus", session, nil), http.StatusBadRequest)
	want(t, e.do("GET", "/web/projects/nope/notes", session, nil), http.StatusNotFound)
}

func TestProposeFromAForm(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	dev, session := e.contributor()

	want(t, e.do("GET", "/web/projects/core/propose", session, nil), http.StatusOK, "Propose a document", `name="path"`)

	// A new document becomes a pending proposal by the person, not by an agent.
	form := url.Values{
		"title": {"Deploys"}, "type": {"runbook"}, "path": {"runbooks/deploy.md"}, "tags": {"deploy release"},
		"body": {"# Deploys\r\n\r\nRun the pipeline.\r\n"}, "rationale": {"Nobody remembers the steps."}, "pinned": {"1"},
	}
	res := e.do("POST", "/web/projects/core/propose", session, form)
	want(t, res, http.StatusSeeOther)
	loc := res.header.Get("Location")
	want(t, e.do("GET", loc, session, nil), http.StatusOK, "Proposed.", "runbooks/deploy.md", "Nobody remembers the steps.")
	id, err := domain.ParseID(strings.TrimSuffix(strings.TrimPrefix(loc, "/web/proposals/"), "?done=propose"))
	if err != nil {
		t.Fatal(err)
	}
	view, err := e.knowledge.GetProposal(ctx, dev, id)
	if err != nil {
		t.Fatal(err)
	}
	p := view.Proposal
	if p.Kind != domain.ProposeCreate || p.ProposedBy != dev.UserID || p.ProposedTokenKind != domain.TokenHuman || !p.Document.Pinned ||
		p.Document.Type != domain.DocRunbook || p.Document.Body != "# Deploys\n\nRun the pipeline.\n" || len(p.Document.Tags) != 2 {
		t.Fatalf("proposal = %+v", p)
	}
	// "Only mine" lists it; the proposer cannot approve it themselves.
	want(t, e.do("GET", "/web/proposals?by=me", session, nil), http.StatusOK, "runbooks/deploy.md")
	if res := e.do("GET", "/web/proposals?by=me", e.signIn(e.approver), nil); strings.Contains(res.body, "runbooks/deploy.md") {
		t.Error("someone else's proposal is listed as mine")
	}

	// What is wrong is said on the form, which keeps what was typed.
	bad := url.Values{"title": {"Kept title"}, "type": {"runbook"}, "path": {"../escape.md"}, "body": {"x"}, "rationale": {"y"}}
	want(t, e.do("POST", "/web/projects/core/propose", session, bad), http.StatusBadRequest, `class="error"`, "Kept title")
	want(t, e.do("POST", "/web/projects/core/propose", e.signIn(e.reader), form), http.StatusForbidden)

	// Changing a document: the form holds it, and proposes an update.
	if _, err := e.knowledge.Approve(ctx, e.approver, id, ""); err != nil {
		t.Fatal(err)
	}
	res = e.do("GET", "/web/projects/core/propose?doc=runbooks/deploy.md", session, nil)
	want(t, res, http.StatusOK, "Propose a change to Deploys", "Run the pipeline.", `name="doc" value="runbooks/deploy.md"`, "checked")
	current, err := e.knowledge.GetDocument(ctx, dev, "core", docRef("runbooks/deploy.md"), "")
	if err != nil {
		t.Fatal(err)
	}
	change := url.Values{
		"doc": {"runbooks/deploy.md"}, "version": {current.Document.Version}, "title": {"Deploys"}, "type": {"runbook"},
		"body": {"# Deploys\n\nRun the pipeline, then check the dashboard.\n"}, "rationale": {"One more step."}, "tags": {""},
	}
	res = e.do("POST", "/web/projects/core/propose", session, change)
	want(t, res, http.StatusSeeOther)
	want(t, e.do("GET", res.header.Get("Location"), session, nil), http.StatusOK, "update runbooks/deploy.md", "then check the dashboard")
	// A form filled from an older version is refused, not applied over newer text.
	change.Set("version", "stale")
	want(t, e.do("POST", "/web/projects/core/propose", session, change), http.StatusConflict, "then check the dashboard")

	// From a note: the note is promoted when the proposal is approved.
	n, err := e.notes.Add(ctx, e.dev, "core", "Backups run at 02:00 UTC.", nil)
	if err != nil {
		t.Fatal(err)
	}
	want(t, e.do("GET", "/web/projects/core/propose?note="+n.ID.String(), session, nil), http.StatusOK, "Backups run at 02:00 UTC.", "From a note")
	res = e.do("POST", "/web/projects/core/propose", session, url.Values{
		"notes": {n.ID.String()}, "title": {"Backups"}, "type": {"reference"}, "path": {"reference/backups.md"},
		"body": {"Backups run at 02:00 UTC.\n"}, "rationale": {"Proved right."},
	})
	want(t, res, http.StatusSeeOther)
	promoted, err := domain.ParseID(strings.TrimSuffix(strings.TrimPrefix(res.header.Get("Location"), "/web/proposals/"), "?done=propose"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Approve(ctx, e.approver, promoted, ""); err != nil {
		t.Fatal(err)
	}
	want(t, e.do("GET", "/web/projects/core/notes?status=promoted", session, nil), http.StatusOK, "Backups run at 02:00 UTC.")
}

// Notes that say the same thing are shown once, and several notes are
// dismissed together.
func TestSeveralNotesIntoOneDocument(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	add := func(text string, tags ...string) domain.Note {
		t.Helper()
		n, err := e.notes.Add(ctx, e.dev, "core", text, tags)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	a := add("Deploys freeze on Fridays.", "deploy")
	again := add("deploys freeze on fridays", "deploy")
	b := add("Deploys need two approvals.", "deploy", "review")
	left := add("The cache is Redis.")
	session := e.signIn(e.approver)
	want(t, e.do("GET", "/web/projects/core/notes", session, nil), http.StatusOK,
		"Make ticked one document", `formaction="/web/projects/core/propose"`)

	// The ticked notes fill the form, each text once.
	ids := a.ID.String() + "," + again.ID.String() + "," + b.ID.String()
	q := url.Values{"ids": {a.ID.String() + "," + again.ID.String(), b.ID.String()}, "reason": {""}}
	res := e.do("GET", "/web/projects/core/propose?"+q.Encode(), session, nil)
	want(t, res, http.StatusOK, "From 3 notes", "- Deploys freeze on Fridays.\n- Deploys need two approvals.",
		`name="notes" value="`+ids+`"`, `value="deploy, review"`)
	if strings.Contains(res.body, "deploys freeze on fridays") {
		t.Error("a note that repeats another is in the text twice")
	}
	want(t, e.do("GET", "/web/projects/core/propose?ids=", session, nil), http.StatusBadRequest)
	want(t, e.do("GET", "/web/projects/core/propose?ids="+domain.NewID().String(), session, nil), http.StatusNotFound)

	res = e.do("POST", "/web/projects/core/propose", session, url.Values{
		"notes": {ids}, "title": {"Deploys"}, "type": {"runbook"}, "path": {"runbooks/deploys.md"},
		"body": {"- Fridays\n- Two approvals\n"}, "rationale": {"Proved right."},
	})
	want(t, res, http.StatusSeeOther)
	id, err := domain.ParseID(strings.TrimSuffix(strings.TrimPrefix(res.header.Get("Location"), "/web/proposals/"), "?done=propose"))
	if err != nil {
		t.Fatal(err)
	}
	// Someone else approves: nobody approves their own proposal.
	if _, err := e.knowledge.Approve(ctx, e.admin, id, ""); err != nil {
		t.Fatal(err)
	}
	active, err := e.notes.List(ctx, e.admin, "core", domain.NoteFilter{Status: domain.NoteActive, Limit: 50})
	if err != nil || len(active) != 1 || active[0].ID != left.ID {
		t.Errorf("active notes after approval = %+v, %v; want only the one not ticked", active, err)
	}
}

func TestNotesGroupedAndDismissedTogether(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	add := func(p domain.Principal, text string) domain.Note {
		t.Helper()
		n, err := e.notes.Add(ctx, p, "core", text, nil)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	first := add(e.dev, "The staging database resets on Sundays.")
	again := add(e.dev, "the staging  database resets on sundays")
	third := add(e.approver, "The staging database resets on Sundays!")
	other := add(e.dev, "Deploys freeze on Fridays.")
	keep := add(e.dev, "The cache is Redis.")
	approver := e.signIn(e.approver)

	res := e.do("GET", "/web/projects/core/notes", approver, nil)
	want(t, res, http.StatusOK, "said 2 more times", `form="bulk"`, "Dismiss ticked",
		`value="`+first.ID.String()+","+again.ID.String()+","+third.ID.String()+`"`)
	if n := strings.Count(res.body, "staging database resets"); n != 1 {
		t.Errorf("the repeated note is shown %d times, want once", n)
	}

	// A contributor may not dismiss what others wrote: nothing of theirs goes.
	_, dev := e.contributor()
	form := url.Values{"ids": {first.ID.String() + "," + again.ID.String() + "," + third.ID.String(), other.ID.String()}, "reason": {"no longer true"}}
	if res := e.do("POST", "/web/projects/core/notes/dismiss", dev, form); res.status != http.StatusForbidden {
		t.Errorf("a contributor dismissing an approver's note: status %d", res.status)
	}
	if active, err := e.notes.List(ctx, e.approver, "core", domain.NoteFilter{Status: domain.NoteActive}); err != nil || len(active) != 5 {
		t.Fatalf("a refused dismissal took some notes: %d left, %v", len(active), err)
	}
	for _, bad := range []url.Values{{}, {"ids": {"not-an-id"}}, {"ids": {first.ID.String() + ","}}} {
		if res := e.do("POST", "/web/projects/core/notes/dismiss", approver, bad); res.status != http.StatusBadRequest {
			t.Errorf("%v: status %d, want 400", bad, res.status)
		}
	}
	// A note of another project is not found, whoever asks.
	if _, err := e.access.CreateProject(ctx, e.admin, access.CreateProjectInput{Slug: "elsewhere", Name: "Elsewhere"}); err != nil {
		t.Fatal(err)
	}
	foreign, err := e.notes.Add(ctx, e.admin, "elsewhere", "Not of this project.", nil)
	if err != nil {
		t.Fatal(err)
	}
	want(t, e.do("POST", "/web/projects/core/notes/dismiss", approver, url.Values{"ids": {foreign.ID.String()}}), http.StatusNotFound)

	res = e.do("POST", "/web/projects/core/notes/dismiss", approver, form)
	want(t, res, http.StatusSeeOther)
	res = e.do("GET", res.header.Get("Location"), approver, nil)
	want(t, res, http.StatusOK, "The cache is Redis.", "Dismissed 4.")
	// The same form sent again, from a page that is now old, changes nothing.
	want(t, e.do("POST", "/web/projects/core/notes/dismiss", approver, form), http.StatusSeeOther)
	active, err := e.notes.List(ctx, e.approver, "core", domain.NoteFilter{Status: domain.NoteActive})
	if err != nil || len(active) != 1 || active[0].ID != keep.ID {
		t.Errorf("active notes = %+v, %v", active, err)
	}
	if strings.Contains(res.body, "Deploys freeze") {
		t.Error("a dismissed note is still listed")
	}
}

func TestFindWhereANoteBelongs(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	doc := e.approve("# Deploy\n\n## Freezes\n\nDeploys freeze on Fridays after noon.\n").Document
	note, err := e.notes.Add(ctx, e.dev, "core", "Deploys also freeze on the last day of the quarter.", []string{"deploy"})
	if err != nil {
		t.Fatal(err)
	}
	stray, err := e.notes.Add(ctx, e.dev, "core", "Zebra crossings need paint.", nil)
	if err != nil {
		t.Fatal(err)
	}
	_, session := e.contributor()
	place := "/web/projects/core/notes/" + note.ID.String() + "/place"
	want(t, e.do("GET", "/web/projects/core/notes", session, nil), http.StatusOK, place, "Find where it belongs")

	add := "/web/projects/core/propose?doc=" + strings.ReplaceAll(doc.Path, "/", "%2f") + "&amp;note=" + note.ID.String()
	want(t, e.do("GET", place, session, nil), http.StatusOK, "Deploys also freeze on the last day", doc.Path, "Freezes", add, "Make it a new document")
	want(t, e.do("GET", "/web/projects/core/notes/"+stray.ID.String()+"/place", session, nil), http.StatusOK,
		"No document says anything close to it.", "Make it a new document")
	want(t, e.do("GET", "/web/projects/core/notes/"+domain.NewID().String()+"/place", session, nil), http.StatusNotFound)
	// Readers propose nothing, so they are not shown where to.
	want(t, e.do("GET", place, e.signIn(e.reader), nil), http.StatusForbidden)

	// Looking is not a search: the usage report counts none.
	rep, err := e.knowledge.Usage(ctx, e.approver, "core", 0)
	if err != nil || rep.Searches != 0 || len(rep.Misses) != 0 {
		t.Errorf("usage after placing notes: %d searches, %d misses, %v", rep.Searches, len(rep.Misses), err)
	}

	// The form holds the document with the note at its end, and the proposal promotes the note.
	form := "/web/projects/core/propose?doc=" + doc.Path + "&note=" + note.ID.String()
	res := e.do("GET", form, session, nil)
	want(t, res, http.StatusOK, "after noon.\n\nDeploys also freeze on the last day of the quarter.", "The note is at the end of the text",
		`name="notes" value="`+note.ID.String()+`"`, `name="doc" value="`+doc.Path+`"`)
	cur, err := e.knowledge.GetDocument(ctx, e.approver, "core", knowledge.DocumentRef{Path: doc.Path}, "")
	if err != nil {
		t.Fatal(err)
	}
	res = e.do("POST", "/web/projects/core/propose", session, url.Values{
		"doc": {doc.Path}, "notes": {note.ID.String()}, "version": {cur.Document.Version}, "title": {cur.Document.Title},
		"type": {string(cur.Document.Type)}, "rationale": {"Proved right."},
		"body": {"# Deploy\n\n## Freezes\n\nDeploys freeze on Fridays after noon, and on the last day of the quarter.\n"},
	})
	want(t, res, http.StatusSeeOther)
	id, err := domain.ParseID(strings.TrimSuffix(strings.TrimPrefix(res.header.Get("Location"), "/web/proposals/"), "?done=propose"))
	if err != nil {
		t.Fatal(err)
	}
	prop, err := e.knowledge.Approve(ctx, e.approver, id, "")
	if err != nil || prop.Kind != domain.ProposeUpdate {
		t.Fatalf("approve: %+v, %v", prop, err)
	}
	active, err := e.notes.List(ctx, e.admin, "core", domain.NoteFilter{Status: domain.NoteActive, Limit: 50})
	if err != nil || len(active) != 1 || active[0].ID != stray.ID {
		t.Errorf("active notes after approval = %+v, %v; want only the stray one", active, err)
	}
}
