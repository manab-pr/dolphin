package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestChangedFlagsDocuments(t *testing.T) {
	m := newFakeMachine(t)
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	file := filepath.Join(t.TempDir(), "api.md")
	if err := os.WriteFile(file, []byte("# API\n\nHow the API is built.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	approve := func(out string) {
		t.Helper()
		mustRun(t, m, "approve", strings.Fields(strings.TrimPrefix(out, "Proposal "))[0])
	}
	approve(mustRun(t, m, "push", file, "--title", "API", "--type", "architecture", "--code-paths", "internal/api,migrations/*.sql"))
	if doc := mustRun(t, m, "doc", "api.md"); !strings.Contains(doc, "code paths: internal/api, migrations/*.sql") || strings.Contains(doc, "code changed") {
		t.Fatalf("doc:\n%s", doc)
	}

	if out := mustRun(t, m, "changed", "web/app.ts"); !strings.Contains(out, "No document describes the changed code.") {
		t.Errorf("a change elsewhere:\n%s", out)
	}
	// From standard input, as a build passes git diff --name-only.
	withStdin := func(stdin string, args ...string) (string, error) {
		var out bytes.Buffer
		cmd, a := newRoot(func(string) string { return "" }, m.sys)
		defer a.close()
		cmd.SetOut(&out)
		cmd.SetErr(io.Discard)
		cmd.SetIn(strings.NewReader(stdin))
		cmd.SetArgs(args)
		err := cmd.ExecuteContext(t.Context())
		return out.String(), err
	}
	out, err := withStdin("README.md\n\ninternal/api/server.go\n", "changed", "-", "--ref", "abc123")
	if err != nil || !strings.Contains(out, "Flagged for review (1):") || !strings.Contains(out, "api.md") {
		t.Fatalf("changed -: %v\n%s", err, out)
	}
	if out, err := withStdin("\n", "changed", "-"); err != nil || !strings.Contains(out, "nothing to report") {
		t.Errorf("no changed files: %v\n%s", err, out)
	}
	if doc := mustRun(t, m, "doc", "api.md"); !strings.Contains(doc, "code changed: ") || !strings.Contains(doc, "internal/api/server.go") {
		t.Errorf("the document does not show its flag:\n%s", doc)
	}
	if rep := mustRun(t, m, "report"); !strings.Contains(rep, "Their code changed (1):") || !strings.Contains(rep, "internal/api/server.go") {
		t.Errorf("report:\n%s", rep)
	}

	if out := mustRun(t, m, "reviewed", "api.md"); !strings.Contains(out, "api.md is marked as still right.") {
		t.Errorf("reviewed:\n%s", out)
	}
	if _, err := runLocal(t, m, nil, "reviewed", "api.md"); err == nil || !strings.Contains(err.Error(), "not flagged") {
		t.Errorf("reviewed twice: %v", err)
	}
	if rep := mustRun(t, m, "report"); strings.Contains(rep, "Their code changed") {
		t.Errorf("report after the review:\n%s", rep)
	}

	// An empty list removes the code paths.
	approve(mustRun(t, m, "push", file, "--id", "api.md", "--code-paths", ""))
	if doc := mustRun(t, m, "doc", "api.md"); !strings.Contains(doc, "code paths: -") {
		t.Errorf("doc after removing the code paths:\n%s", doc)
	}
}
