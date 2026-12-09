package knowledge_test

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/domain"
)

func TestMatchCodePath(t *testing.T) {
	for _, c := range []struct {
		pattern, file string
		want          bool
	}{
		{"internal/api", "internal/api/server.go", true},
		{"internal/api", "internal/api/v2/handlers/users.go", true},
		{"internal/api", "internal/apiserver/main.go", false},
		{"internal/api/**", "internal/api/v2/users.go", true},
		{"Makefile", "Makefile", true},
		{"Makefile", "tools/Makefile", false},
		{"migrations/*.sql", "migrations/0001_init.sql", true},
		{"migrations/*.sql", "migrations/old/0001_init.sql", false},
		{"services/*/api", "services/billing/api/routes.go", true},
		{"services/*/api", "services/billing/worker/run.go", false},
		{"internal/api", "./internal/api/server.go", true},
	} {
		if got := domain.MatchCodePath(c.pattern, c.file); got != c.want {
			t.Errorf("MatchCodePath(%q, %q) = %t, want %t", c.pattern, c.file, got, c.want)
		}
	}
}

func TestCodePathsFlagDocuments(t *testing.T) {
	e := newEnv(t)
	ctx := t.Context()
	in := createInput("architecture/api.md", "API", "How the API is built.")
	in.CodePaths = []string{"./internal/api/", "internal/api", "migrations/*.sql"}
	api := e.approve(e.propose(e.dev, in)).Document
	other := e.approve(e.propose(e.dev, createInput("runbooks/deploy.md", "Deploy", "How to deploy."))).Document
	if got := e.get(api.ID).Document.CodePaths; !slices.Equal(got, []string{"internal/api", "migrations/*.sql"}) {
		t.Fatalf("code paths = %v, want them in order without the repeat", got)
	}

	// A change elsewhere flags nothing.
	flagged, err := e.knowledge.ReportCodeChange(ctx, e.dev, "core", knowledge.CodeChange{Paths: []string{"web/app.ts", " "}})
	if err != nil || len(flagged) != 0 {
		t.Fatalf("a change elsewhere flagged %v, %v", flagged, err)
	}
	if v := e.get(api.ID); v.Flag != nil {
		t.Fatalf("flag after a change elsewhere: %+v", v.Flag)
	}
	e.clock.now = e.clock.now.Add(time.Hour)
	flagged, err = e.knowledge.ReportCodeChange(ctx, e.dev, "core", knowledge.CodeChange{
		Paths: []string{"README.md", "internal/api/server.go", "migrations/0007_x.sql"}, Ref: " abc123 ",
	})
	if err != nil || len(flagged) != 1 || flagged[0].ID != api.ID {
		t.Fatalf("flagged = %v, %v; want the API document", flagged, err)
	}
	flag := e.get(api.ID).Flag
	if flag == nil || flag.Ref != "abc123" || !slices.Equal(flag.Paths, []string{"internal/api/server.go", "migrations/0007_x.sql"}) || flag.FlaggedAt.IsZero() {
		t.Fatalf("flag = %+v", flag)
	}
	if e.get(other.ID).Flag != nil {
		t.Error("a document without code paths was flagged")
	}
	// It shows in the report and counts in the digest.
	rep, err := e.knowledge.Usage(ctx, e.admin, "core", 0)
	if err != nil {
		t.Fatal(err)
	}
	for _, d := range rep.Documents {
		if (d.Flag != nil) != (d.Document.ID == api.ID) {
			t.Errorf("report: %s flag = %+v", d.Document.Path, d.Flag)
		}
	}
	if d, err := e.knowledge.PendingDigest(ctx, time.Hour); err != nil || len(d.Projects) != 1 || d.Projects[0].Flagged != 1 {
		t.Errorf("digest = %+v, %v; want one flagged document", d, err)
	}

	// Only a person who approves says it is still right, and only once.
	_, err = e.knowledge.MarkReviewed(ctx, e.dev, "core", knowledge.DocumentRef{ID: &api.ID})
	wantErr(t, err, domain.ErrForbidden)
	if _, err := e.knowledge.MarkReviewed(ctx, e.approver, "core", knowledge.DocumentRef{Path: api.Path}); err != nil {
		t.Fatal(err)
	}
	if e.get(api.ID).Flag != nil {
		t.Error("the flag stayed after the document was marked reviewed")
	}
	_, err = e.knowledge.MarkReviewed(ctx, e.approver, "core", knowledge.DocumentRef{Path: api.Path})
	wantErr(t, err, domain.ErrConflict)

	// An approved change to the document removes the flag too.
	if _, err := e.knowledge.ReportCodeChange(ctx, e.dev, "core", knowledge.CodeChange{Paths: []string{"internal/api/x.go"}}); err != nil {
		t.Fatal(err)
	}
	cur := e.get(api.ID).Document
	e.approve(e.propose(e.dev, knowledge.ProposeInput{Kind: domain.ProposeUpdate, DocumentID: &api.ID, BaseVersion: cur.Version, Body: "How the API is built now."}))
	if v := e.get(api.ID); v.Flag != nil || !slices.Equal(v.Document.CodePaths, []string{"internal/api", "migrations/*.sql"}) {
		t.Errorf("after an approved change: flag %+v, code paths %v", v.Flag, v.Document.CodePaths)
	}
	// An empty list removes the code paths; that alone is a change.
	cur = e.get(api.ID).Document
	e.approve(e.propose(e.dev, knowledge.ProposeInput{Kind: domain.ProposeUpdate, DocumentID: &api.ID, BaseVersion: cur.Version, CodePaths: []string{}}))
	if got := e.get(api.ID).Document.CodePaths; len(got) != 0 {
		t.Errorf("code paths after removing them = %v", got)
	}

	// What is refused.
	for _, bad := range []knowledge.CodeChange{
		{}, {Paths: []string{"", "  "}}, {Paths: []string{strings.Repeat("a", 1001)}},
		{Paths: []string{"a"}, Ref: strings.Repeat("r", 301)}, {Paths: make([]string, 5001)},
	} {
		for i := range bad.Paths {
			if len(bad.Paths) > 5000 {
				bad.Paths[i] = "f"
			}
		}
		_, err := e.knowledge.ReportCodeChange(ctx, e.dev, "core", bad)
		wantErr(t, err, domain.ErrInvalid)
	}
	for _, bad := range []string{"/etc/passwd", "../secrets", "a/../b", "a\\b", "[", strings.Repeat("a", 201)} {
		in := createInput("x.md", "X", "x")
		in.Project, in.CodePaths = "core", []string{bad}
		_, err := e.knowledge.Propose(ctx, e.dev, in)
		wantErr(t, err, domain.ErrInvalid)
	}
	reader := e.member("reader2@acme.test", domain.TokenHuman, domain.RoleReader)
	_, err = e.knowledge.ReportCodeChange(ctx, reader, "core", knowledge.CodeChange{Paths: []string{"a"}})
	wantErr(t, err, domain.ErrForbidden)
}
