package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// writeTree writes files below a new directory and returns it.
func writeTree(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		path := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestImportPathTitleAndType(t *testing.T) {
	for _, c := range []struct{ rel, prefix, path, docType string }{
		{"CLAUDE.md", "", "claude.md", "convention"},
		{"AGENTS.md", "backend", "backend/agents.md", "convention"},
		{".cursor/rules/Go Style.mdc", "", "cursor/rules/go-style.md", "convention"},
		{".cursorrules", "", "cursorrules.md", "convention"},
		{".github/copilot-instructions.md", "", "github/copilot-instructions.md", "convention"},
		{"docs/adr/0003-Use_Postgres.md", "", "docs/adr/0003-use_postgres.md", "decision"},
		{"docs/ADR-0004.markdown", "", "docs/adr-0004.md", "decision"},
		{"docs/runbooks/deploy.md", "", "docs/runbooks/deploy.md", "runbook"},
		{"docs/architecture.md", "", "docs/architecture.md", "architecture"},
		{"docs/Über uns (neu).md", "", "docs/ber-uns-neu.md", "reference"},
		{"notes/glossary.md", "", "notes/glossary.md", "reference"},
		{"site/Intro.mdx", "", "site/intro.md", "reference"},
	} {
		if got := importPath(c.rel, c.prefix); got != c.path {
			t.Errorf("importPath(%q, %q) = %q, want %q", c.rel, c.prefix, got, c.path)
		}
		if got := guessDocType(c.rel); got != c.docType {
			t.Errorf("guessDocType(%q) = %q, want %q", c.rel, got, c.docType)
		}
	}
	for _, c := range []struct{ text, rel, title, body string }{
		{"# Error handling\n\nWrap them.\n", "errors.md", "Error handling", "# Error handling\n\nWrap them.\n"},
		{"---\ntitle: \"Go rules\"\nglobs: \"*.go\"\n---\n# Heading\n", "go.mdc", "Go rules", "# Heading\n"},
		{"---\ndescription: Rules for tests\n---\nUse table tests.\n", "tests.mdc", "Rules for tests", "Use table tests.\n"},
		{"```sh\n# not a title\n```\n\nText.\n", "deploy-to_prod.md", "Deploy to prod", "```sh\n# not a title\n```\n\nText.\n"},
		{"---\nnot front matter", "x.md", "X", "---\nnot front matter"},
		{"# " + strings.Repeat("long ", 60) + "\n", "x.md", strings.TrimSpace(strings.Repeat("long ", 24)), ""},
	} {
		meta, body := frontMatter(c.text)
		if got := importTitle(meta, body, c.rel); got != c.title {
			t.Errorf("title of %q = %q, want %q", c.rel, got, c.title)
		}
		if c.body != "" && body != c.body {
			t.Errorf("body of %q = %q, want %q", c.rel, body, c.body)
		}
	}
}

func TestImport(t *testing.T) {
	m := newFakeMachine(t)
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	root := writeTree(t, map[string]string{
		"CLAUDE.md":                    "# Working here\n\nRun task check before pushing.\n",
		"docs/adr/0001-postgres.md":    "# Use PostgreSQL\n\nWe use PostgreSQL.\n",
		"docs/runbooks/deploy.md":      "---\ntitle: Deploying\n---\nPush the tag.\n",
		".cursor/rules/go.mdc":         "---\ndescription: Go rules\nglobs: \"*.go\"\n---\nWrap errors.\n",
		"docs/empty.md":                "  \n",
		"docs/binary.md":               "\xff\xfe\x00",
		"CHANGELOG.md":                 "# Changes\n",
		"node_modules/pkg/README.md":   "# Not ours\n",
		".git/description.md":          "# Not ours\n",
		"docs/diagram.png":             "png",
		"docs/a/b/c/d/e/f/too-deep.md": "# Deep\n",
	})

	out := mustRun(t, m, "import", root, "--dry-run")
	for _, want := range []string{
		"claude.md", "convention", "docs/adr/0001-postgres.md", "decision", "docs/runbooks/deploy.md", "runbook", "Deploying",
		"cursor/rules/go.md", "Go rules", "is empty", "is not UTF-8 text", "Would propose 4 (4 new, 0 changed). Nothing was sent.",
	} {
		if !strings.Contains(out, want) {
			t.Errorf("dry run lacks %q:\n%s", want, out)
		}
	}
	for _, not := range []string{"changelog", "node_modules", "description.md", "diagram"} {
		if strings.Contains(strings.ToLower(out), not) {
			t.Errorf("dry run takes %q:\n%s", not, out)
		}
	}
	if !strings.Contains(out, "too-deep.md") || !strings.Contains(out, "skipped") {
		t.Errorf("a path too deep for a document is not reported:\n%s", out)
	}
	if out := mustRun(t, m, "proposals"); strings.Contains(out, "claude.md") {
		t.Fatalf("a dry run proposed something:\n%s", out)
	}

	out = mustRun(t, m, "import", root, "--tags", "imported")
	if !strings.Contains(out, "Proposed 4 (4 new, 0 changed)") {
		t.Fatalf("import = %s", out)
	}
	// Run again before anything is reviewed: nothing is proposed twice.
	out = mustRun(t, m, "import", root)
	if !strings.Contains(out, "Nothing to propose.") || strings.Count(out, "waiting for review") != 4 {
		t.Fatalf("second import = %s", out)
	}

	// Approve one, and it is left alone until its file changes.
	var id string
	for line := range strings.SplitSeq(mustRun(t, m, "proposals"), "\n") {
		if strings.Contains(line, "docs/runbooks/deploy.md") {
			id = strings.Fields(line)[0]
		}
	}
	if id == "" {
		t.Fatal("the runbook's proposal is not listed")
	}
	mustRun(t, m, "approve", id)
	if doc := mustRun(t, m, "doc", "docs/runbooks/deploy.md"); !strings.Contains(doc, "# Deploying") ||
		!strings.Contains(doc, "type: runbook") || !strings.Contains(doc, "tags: imported") || strings.Contains(doc, "title: Deploying") {
		t.Errorf("document = %s", doc)
	}
	deploy := filepath.Join(root, "docs", "runbooks", "deploy.md")
	out = mustRun(t, m, "import", deploy, "--prefix", "docs/runbooks", "--dry-run")
	if !strings.Contains(out, "unchanged") {
		t.Errorf("an approved, unchanged file = %s", out)
	}
	if err := os.WriteFile(deploy, []byte("---\ntitle: Deploying\n---\nPush the tag, then watch the rollout.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	out = mustRun(t, m, "import", deploy, "--prefix", "docs/runbooks")
	if !strings.Contains(out, "Proposed 1 (0 new, 1 changed)") {
		t.Errorf("a changed file = %s", out)
	}
	if out := mustRun(t, m, "proposals"); !strings.Contains(out, "update") {
		t.Errorf("the change is not a proposal to update:\n%s", out)
	}
}

func TestImportRefusals(t *testing.T) {
	m := newFakeMachine(t)
	mustRun(t, m, "init", "--name", "Solo Dev", "--email", "solo@example.com")
	root := writeTree(t, map[string]string{"notes.txt": "text", "README.md": "# One\n", "readme.mdc": "# Two\n"})
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"import", filepath.Join(root, "missing")}, "no such file"},
		{[]string{"import", t.TempDir()}, "found no Markdown"},
		{[]string{"import", root, "--type", "poem"}, "type must be one of"},
		{[]string{"import", root, "--prefix", "../up"}, "up"},
	} {
		if out, err := runLocal(t, m, nil, c.args...); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: err = %v, out = %s", c.args, err, out)
		}
	}
	// A file that is named is taken whatever it is called.
	if out := mustRun(t, m, "import", filepath.Join(root, "notes.txt"), "--dry-run"); !strings.Contains(out, "notes.txt.md") {
		t.Errorf("a named file = %s", out)
	}
	out := mustRun(t, m, "import", root, "--dry-run")
	if !strings.Contains(out, "comes to the same document as") || !strings.Contains(out, "Would propose 1 ") {
		t.Errorf("two files for one document = %s", out)
	}
}
