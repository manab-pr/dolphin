package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestUsagePage(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	e.approve("# Errors\n\nHandlers return 422.\n")
	docs, _, err := e.knowledge.ListDocuments(ctx, e.admin, "core", domain.DocumentFilter{})
	if err != nil || len(docs) != 1 {
		t.Fatalf("documents = %v, %v", docs, err)
	}
	path := "/web/projects/core/usage"
	approver := e.signIn(e.approver)

	res := e.do("GET", path, approver, nil)
	want(t, res, http.StatusOK, `aria-current="page">Usage</a>`, "Last 30 days", "Not read (1)", docs[0].Path,
		"Past their review date (0)", "Searches that found nothing (0)", "<strong>30 days</strong>", `usage?days=90`)

	// Reading the document takes it off the list.
	if _, err := e.knowledge.GetDocument(ctx, e.approver, "core", knowledge.DocumentRef{Path: docs[0].Path}, ""); err != nil {
		t.Fatal(err)
	}
	res = e.do("GET", path+"?days=7", approver, nil)
	want(t, res, http.StatusOK, "Last 7 days", "Not read (0)", "Every document was read in this period.")
	if strings.Contains(res.body, "<script") {
		t.Error("the page has a script")
	}

	// A review date through the form: shown on the document, and here once it is past.
	form := url.Values{"doc": {docs[0].Path}, "version": {docs[0].Version}, "title": {docs[0].Title}, "type": {string(docs[0].Type)},
		"body": {"# Errors\n\nHandlers return 422.\n"}, "rationale": {"Check it yearly."}, "review_by": {"2020-01-31"}}
	_, dev := e.contributor()
	res = e.do("POST", "/web/projects/core/propose", dev, form)
	want(t, res, http.StatusSeeOther)
	id, err := domain.ParseID(strings.TrimSuffix(strings.TrimPrefix(res.header.Get("Location"), "/web/proposals/"), "?done=propose"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Approve(ctx, e.approver, id, ""); err != nil {
		t.Fatal(err)
	}
	want(t, e.do("GET", "/web/projects/core/docs/"+docs[0].Path, approver, nil), http.StatusOK, "Review by: 2020-01-31", "due for review")
	want(t, e.do("GET", "/web/projects/core/propose?doc="+docs[0].Path, approver, nil), http.StatusOK, `type="date" value="2020-01-31"`)
	want(t, e.do("GET", path, approver, nil), http.StatusOK, "Past their review date (1)", "<td>2020-01-31</td>")
	bad := url.Values{"path": {"x.md"}, "title": {"X"}, "type": {"reference"}, "body": {"x\n"}, "rationale": {"x"}, "review_by": {"tomorrow"}}
	want(t, e.do("POST", "/web/projects/core/propose", dev, bad), http.StatusBadRequest, "YYYY-MM-DD")

	// Code paths through the form; a reported change flags the document until an approver says it is still right.
	cur, err := e.knowledge.GetDocument(ctx, e.approver, "core", knowledge.DocumentRef{Path: docs[0].Path}, "")
	if err != nil {
		t.Fatal(err)
	}
	form.Set("version", cur.Document.Version)
	form.Set("code_paths", "internal/api\r\nmigrations/*.sql\r\n")
	res = e.do("POST", "/web/projects/core/propose", dev, form)
	want(t, res, http.StatusSeeOther)
	if id, err = domain.ParseID(strings.TrimSuffix(strings.TrimPrefix(res.header.Get("Location"), "/web/proposals/"), "?done=propose")); err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Approve(ctx, e.approver, id, ""); err != nil {
		t.Fatal(err)
	}
	docPage := "/web/projects/core/docs/" + docs[0].Path
	res = e.do("GET", docPage, approver, nil)
	want(t, res, http.StatusOK, "Describes: <code>internal/api</code>, <code>migrations/*.sql</code>")
	if strings.Contains(res.body, "It is still right") {
		t.Error("a document nobody flagged offers to be marked as still right")
	}
	want(t, e.do("GET", "/web/projects/core/propose?doc="+docs[0].Path, approver, nil), http.StatusOK, "internal/api\nmigrations/*.sql</textarea>")
	if _, err := e.knowledge.ReportCodeChange(ctx, e.dev, "core", knowledge.CodeChange{Paths: []string{"internal/api/server.go"}, Ref: "abc123"}); err != nil {
		t.Fatal(err)
	}
	want(t, e.do("GET", docPage, approver, nil), http.StatusOK, "The code this document describes changed on", "(abc123)",
		"<code>internal/api/server.go</code>", "It is still right")
	want(t, e.do("GET", path, approver, nil), http.StatusOK, "Their code changed (1)", "<code>internal/api/server.go</code>")
	reviewed := url.Values{"doc": {docs[0].Path}}
	want(t, e.do("POST", "/web/projects/core/reviewed", dev, reviewed), http.StatusForbidden)
	res = e.do("POST", "/web/projects/core/reviewed", approver, reviewed)
	want(t, res, http.StatusSeeOther)
	res = e.do("GET", res.header.Get("Location"), approver, nil)
	want(t, res, http.StatusOK, "Marked as still right.")
	if strings.Contains(res.body, "It is still right") {
		t.Error("the flag is still shown after the review")
	}
	want(t, e.do("POST", "/web/projects/core/reviewed", approver, reviewed), http.StatusConflict)
	want(t, e.do("GET", path, approver, nil), http.StatusOK, "Their code changed (0)")

	want(t, e.do("GET", path+"?days=9999", approver, nil), http.StatusBadRequest)
	// It shows what people searched for, so readers do not see it.
	want(t, e.do("GET", path, e.signIn(e.reader), nil), http.StatusForbidden)
	want(t, e.do("GET", "/web/projects/nope/usage", approver, nil), http.StatusNotFound)
}

func TestHomeShowsWhatWaits(t *testing.T) {
	e := newEnv(t, false)
	ctx := t.Context()
	session := e.signIn(e.reader)
	res := e.do("GET", "/web/", session, nil)
	want(t, res, http.StatusOK, "core")
	for _, not := range []string{"old note", "to review", "with changed code"} {
		if strings.Contains(res.body, not) {
			t.Errorf("an empty project shows %q", not)
		}
	}

	in := knowledge.ProposeInput{
		Project: "core", Kind: domain.ProposeCreate, Path: "architecture/api.md", Title: "API", Type: domain.DocArchitecture,
		Body: "How the API is built.\n", Rationale: "x", ReviewBy: "2020-01-31", CodePaths: []string{"internal/api"},
	}
	prop, err := e.knowledge.Propose(ctx, e.dev, in)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.Approve(ctx, e.approver, prop.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := e.knowledge.ReportCodeChange(ctx, e.dev, "core", knowledge.CodeChange{Paths: []string{"internal/api/x.go"}}); err != nil {
		t.Fatal(err)
	}
	for _, text := range []string{"The cache is Redis.", "Deploys freeze on Fridays."} {
		if _, err := e.notes.Add(ctx, e.dev, "core", text, nil); err != nil {
			t.Fatal(err)
		}
	}
	// New notes do not wait yet.
	res = e.do("GET", "/web/", session, nil)
	want(t, res, http.StatusOK, "1 to review", "1 with changed code")
	if strings.Contains(res.body, "old note") {
		t.Error("notes just added count as old")
	}
	e.clock.ahead.Add(int64(15 * 24 * time.Hour))
	want(t, e.do("GET", "/web/", e.signIn(e.reader), nil), http.StatusOK, "2 old notes", "1 to review", "1 with changed code")
}
