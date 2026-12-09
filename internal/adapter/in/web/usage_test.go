package web_test

import (
	"net/http"
	"net/url"
	"strings"
	"testing"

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

	want(t, e.do("GET", path+"?days=9999", approver, nil), http.StatusBadRequest)
	// It shows what people searched for, so readers do not see it.
	want(t, e.do("GET", path, e.signIn(e.reader), nil), http.StatusForbidden)
	want(t, e.do("GET", "/web/projects/nope/usage", approver, nil), http.StatusNotFound)
}
