package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReport(t *testing.T) {
	m := newFakeMachine(t)
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	for _, name := range []string{"errors", "deploy"} {
		file := filepath.Join(t.TempDir(), name+".md")
		if err := os.WriteFile(file, []byte("# "+name+"\n\nReturn 422 for validation "+name+".\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		out := mustRun(t, m, "push", file, "--title", name, "--type", "convention")
		mustRun(t, m, "approve", strings.Fields(strings.TrimPrefix(out, "Proposal "))[0])
	}
	mustRun(t, m, "search", "validation errors")
	mustRun(t, m, "search", "kubernetes", "ingress")
	mustRun(t, m, "search", "Kubernetes  ingress")
	mustRun(t, m, "doc", "errors.md")

	out := mustRun(t, m, "report", "--unchanged", "0")
	for _, want := range []string{
		"Last 30 days: 0 context bundles and 3 searches over 2 documents.",
		"Not changed for 0 days (2):", "Searches that found nothing (1):", "kubernetes ingress",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("report lacks %q:\n%s", want, out)
		}
	}
	if !strings.Contains(out, "2      ") {
		t.Errorf("the repeated search is not counted twice:\n%s", out)
	}
	if strings.Contains(out, "Past their review date") {
		t.Errorf("no document has a review date:\n%s", out)
	}
	// A document past its review date is listed first; one with the day ahead is not.
	for path, by := range map[string]string{"errors.md": "2020-01-31", "deploy.md": "2999-01-01"} {
		file := filepath.Join(t.TempDir(), path)
		if err := os.WriteFile(file, []byte("# x\n\nChanged "+path+".\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		pushed := mustRun(t, m, "push", file, "--id", path, "--review-by", by)
		mustRun(t, m, "approve", strings.Fields(strings.TrimPrefix(pushed, "Proposal "))[0])
	}
	if doc := mustRun(t, m, "doc", "errors.md"); !strings.Contains(doc, "review by: 2020-01-31") {
		t.Errorf("the document does not show its review date:\n%s", doc)
	}
	out = mustRun(t, m, "report")
	if !strings.Contains(out, "Past their review date (1):") || !strings.Contains(out, "2020-01-31") || strings.Contains(out, "2999-01-01") {
		t.Errorf("report with a document past its review date:\n%s", out)
	}
	if _, err := runLocal(t, m, nil, "report", "--days", "400"); err == nil || !strings.Contains(err.Error(), "days must be between") {
		t.Errorf("--days 400: %v", err)
	}
}
