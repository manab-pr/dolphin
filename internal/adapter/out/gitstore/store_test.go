package gitstore_test

import (
	"errors"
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

// TestPurge checks that after a purge nothing in the repository holds the
// project's documents or the messages of the commits about them: not the
// history, and not the files on disk.
func TestPurge(t *testing.T) {
	s := newStore(t)
	ctx := t.Context()
	org := domain.NewID()
	ann := domain.Person{Name: "Ann", Email: "ann@acme.test"}
	commit := func(parent, subject, body string, put []domain.Document, remove []port.DocumentPath) string {
		t.Helper()
		rev, err := s.Commit(ctx, org, port.KnowledgeChange{
			Parent: parent, Put: put, Remove: remove, Author: ann, Committer: ann,
			Subject: subject, Body: body, ProposalID: domain.NewID(), ReviewerID: domain.NewID(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return rev
	}
	doc := func(project, path, body string) domain.Document {
		return domain.Document{ID: domain.NewID(), Project: project, Path: path, Title: path, Type: domain.DocReference, Body: body}
	}
	const secret = "PURGE-ME-7f3a"

	first := commit("", "create web/a.md", "kept", []domain.Document{doc("web", "a.md", "web one")}, nil)
	r2 := commit(first, "create core/s.md", "why: "+secret, []domain.Document{doc("core", "s.md", "the key is "+secret)}, nil)
	r3 := commit(r2, "create web/b.md", "kept too", []domain.Document{doc("web", "b.md", "web two")}, nil)
	r4 := commit(r3, "Delete project core", "", nil, []port.DocumentPath{{Project: "core", Path: "s.md"}})
	last := commit(r4, "create web/c.md", "", []domain.Document{doc("web", "c.md", "web three")}, nil)

	head, err := s.Purge(ctx, org, "core")
	if err != nil {
		t.Fatal(err)
	}
	if head == last || head == "" {
		t.Fatalf("head = %q, want a new one", head)
	}
	if got, _ := s.Head(ctx, org); got != head {
		t.Errorf("Head = %q, want %q", got, head)
	}
	log, err := s.Log(ctx, org, "")
	if err != nil {
		t.Fatal(err)
	}
	// The two commits about core alone are gone; the one before them is untouched.
	if len(log) != 3 || log[0].Revision != first {
		t.Fatalf("log = %+v, want 3 commits starting with %s", log, first)
	}
	docs, err := s.Documents(ctx, org, head)
	if err != nil || len(docs) != 3 {
		t.Fatalf("documents at head = %d, %v; want web's 3", len(docs), err)
	}
	for _, old := range []string{r2, r3, r4, last} {
		if _, err := s.Documents(ctx, org, old); !errors.Is(err, domain.ErrNotFound) {
			t.Errorf("old revision %s is still there: %v", old, err)
		}
	}

	// Nothing on disk holds the secret, zipped or not: read every object back.
	if gitBin, err := exec.LookPath("git"); err == nil {
		git := func(args ...string) string {
			out, err := exec.CommandContext(ctx, gitBin, append([]string{"--git-dir", s.RepoPath(org)}, args...)...).CombinedOutput()
			if err != nil {
				t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
			}
			return string(out)
		}
		git("fsck", "--strict")
		for line := range strings.SplitSeq(strings.TrimSpace(git("cat-file", "--batch-all-objects", "--batch-check")), "\n") {
			hash, _, _ := strings.Cut(line, " ")
			if strings.Contains(git("cat-file", "-p", hash), secret) || strings.Contains(git("cat-file", "-p", hash), "core") {
				t.Errorf("object %s still holds the purged project", hash)
			}
		}
	}

	// Purging again changes nothing, and the store still takes commits.
	again, err := s.Purge(ctx, org, "core")
	if err != nil || again != head {
		t.Errorf("second purge = %q, %v; want %q", again, err, head)
	}
	commit(head, "create web/d.md", "", []domain.Document{doc("web", "d.md", "web four")}, nil)

	// A history that held nothing else is left empty.
	only := domain.NewID()
	if _, err := s.Commit(ctx, only, port.KnowledgeChange{Put: []domain.Document{doc("core", "s.md", secret)}, Author: ann, Committer: ann, Subject: "create"}); err != nil {
		t.Fatal(err)
	}
	if head, err := s.Purge(ctx, only, "core"); err != nil || head != "" {
		t.Errorf("purge of the only project = %q, %v; want an empty history", head, err)
	}
	if head, err := s.Head(ctx, only); err != nil || head != "" {
		t.Errorf("Head after purging everything = %q, %v", head, err)
	}
}
