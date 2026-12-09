package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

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
		"note": {n.ID.String()}, "title": {"Backups"}, "type": {"reference"}, "path": {"reference/backups.md"},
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
