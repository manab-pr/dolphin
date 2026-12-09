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
	if _, err := runLocal(t, m, nil, "report", "--days", "400"); err == nil || !strings.Contains(err.Error(), "days must be between") {
		t.Errorf("--days 400: %v", err)
	}
}
