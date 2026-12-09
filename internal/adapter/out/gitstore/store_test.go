package gitstore_test

import (
	"os/exec"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/gitstore"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/app/port/porttest"
	"github.com/manab-pr/dolphin/internal/domain"
)

func newStore(t *testing.T) *gitstore.Store {
	t.Helper()
	s, err := gitstore.New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	return s
}

func TestKnowledgeStoreContract(t *testing.T) {
	porttest.RunKnowledgeStore(t, func(t *testing.T) port.KnowledgeStore { return newStore(t) })
}

// TestRepositoryIsValidForGit checks the repository with the git command,
// so that people and tools can read it directly.
func TestRepositoryIsValidForGit(t *testing.T) {
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skip("git is not installed")
	}
	s := newStore(t)
	ctx := t.Context()
	org := domain.NewID()
	doc := domain.Document{
		ID: domain.NewID(), Project: "core", Path: "a/b/c.md", Title: "Deep", Type: domain.DocReference, Body: "deep",
	}
	other := domain.Document{
		ID: domain.NewID(), Project: "core", Path: "a.md", Title: "Shallow", Type: domain.DocReference, Body: "shallow",
	}
	rev, err := s.Commit(ctx, org, port.KnowledgeChange{
		Put:    []domain.Document{doc, other},
		Author: domain.Person{Name: "Ann", Email: "ann@acme.test"}, Committer: domain.Person{Name: "Bob", Email: "bob@acme.test"},
		Subject: "Add docs", ProposalID: domain.NewID(), ReviewerID: domain.NewID(),
	})
	if err != nil {
		t.Fatal(err)
	}

	run := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(ctx, gitBin, append([]string{"--git-dir", s.RepoPath(org)}, args...)...)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("fsck", "--strict", "--no-dangling")
	if got := run("rev-parse", "main"); got != rev {
		t.Errorf("main = %s, want %s", got, rev)
	}
	files := run("ls-tree", "-r", "--name-only", "main")
	if files != "projects/core/a.md\nprojects/core/a/b/c.md" {
		t.Errorf("files =\n%s", files)
	}
	content := run("show", "main:projects/core/a/b/c.md")
	if !strings.HasPrefix(content, "---\nid: "+doc.ID.String()+"\n") || !strings.HasSuffix(content, "---\n\ndeep") {
		t.Errorf("file content =\n%s", content)
	}
}

// TestNamesCannotForgeCommitHeaders makes sure a name stored before names
// were checked cannot rewrite who a commit says approved it.
func TestNamesCannotForgeCommitHeaders(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	org := domain.NewID()
	doc := domain.Document{ID: domain.NewID(), Project: "core", Path: "a.md", Title: "A", Type: domain.DocReference, Body: "a"}
	_, err := s.Commit(ctx, org, port.KnowledgeChange{
		Put:       []domain.Document{doc},
		Author:    domain.Person{Name: "M <m@x> 1 +0000\ncommitter Alice", Email: "m@x"},
		Committer: domain.Person{Name: "Bob", Email: "bob@acme.test"},
		Subject:   "Add", ProposalID: domain.NewID(), ReviewerID: domain.NewID(),
	})
	if err != nil {
		t.Fatal(err)
	}
	log, err := s.Log(ctx, org, "")
	if err != nil {
		t.Fatal(err)
	}
	if c := log[0]; c.Committer.Name != "Bob" || c.Committer.Email != "bob@acme.test" || strings.ContainsAny(c.Author.Name, "<>\n") {
		t.Errorf("commit people = %+v, %+v", c.Author, c.Committer)
	}
	if gitBin, err := exec.LookPath("git"); err == nil {
		out, err := exec.CommandContext(ctx, gitBin, "--git-dir", s.RepoPath(org), "fsck", "--strict", "--no-dangling").CombinedOutput()
		if err != nil {
			t.Errorf("git fsck: %v\n%s", err, out)
		}
	}
}
