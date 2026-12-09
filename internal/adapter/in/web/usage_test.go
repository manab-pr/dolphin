package web_test

import (
	"net/http"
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
		"Searches that found nothing (0)", "<strong>30 days</strong>", `usage?days=90`)

	// Reading the document takes it off the list.
	if _, err := e.knowledge.GetDocument(ctx, e.approver, "core", knowledge.DocumentRef{Path: docs[0].Path}, ""); err != nil {
		t.Fatal(err)
	}
	res = e.do("GET", path+"?days=7", approver, nil)
	want(t, res, http.StatusOK, "Last 7 days", "Not read (0)", "Every document was read in this period.")
	if strings.Contains(res.body, "<script") {
		t.Error("the page has a script")
	}

	want(t, e.do("GET", path+"?days=9999", approver, nil), http.StatusBadRequest)
	// It shows what people searched for, so readers do not see it.
	want(t, e.do("GET", path, e.signIn(e.reader), nil), http.StatusForbidden)
	want(t, e.do("GET", "/web/projects/nope/usage", approver, nil), http.StatusNotFound)
}
