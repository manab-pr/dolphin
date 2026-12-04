// Package eval measures how well search finds the right knowledge.
//
// TestRetrieval asks the questions in testdata/retrieval/queries.json of
// the documents in testdata/retrieval/docs, and reports for each way of
// searching the share of questions whose document is in the top five
// sections (recall@5) and the mean reciprocal rank of that document's
// first section (MRR). Most questions use other words than the document,
// as people and agents do.
//
// Keyword search always runs. To measure an embedding model too, set
//
//	DOLPHIN_EVAL_EMBEDDINGS_MODEL    for example nomic-embed-text
//	DOLPHIN_EVAL_EMBEDDINGS_URL      default OpenAI's API
//	DOLPHIN_EVAL_EMBEDDINGS_API_KEY  if the API needs one
//
// and run: task eval
package eval

import (
	"cmp"
	"encoding/json/v2"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/embedhttp"
	"github.com/manab-pr/dolphin/internal/adapter/out/locallock"
	"github.com/manab-pr/dolphin/internal/adapter/out/sqlite"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/embedding"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
)

type question struct {
	Q   string `json:"q"`
	Doc string `json:"doc"`
}

// scores are the eval's measures for one way of searching.
type scores struct {
	recall5, mrr float64
	missed       []string
}

func TestRetrieval(t *testing.T) {
	ctx := t.Context()
	raw, err := os.ReadFile(filepath.Join("testdata", "retrieval", "queries.json"))
	if err != nil {
		t.Fatal(err)
	}
	var questions []question
	if err := json.Unmarshal(raw, &questions); err != nil {
		t.Fatal(err)
	}

	// Local mode's store, so keyword search is SQLite's FTS5 with stemming.
	db, err := sqlite.Open(ctx, filepath.Join(t.TempDir(), "eval.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if _, err := db.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	users, store := sqlite.NewAccessStore(db), sqlite.NewKnowledgeStore(db)
	acc := access.NewService(access.Deps{
		Tx: db, Orgs: users, Users: users, Projects: users, Members: users, Tokens: users, Invites: users, Audit: sqlite.NewAuditLog(db),
		Clock: clock{},
	})
	res, err := acc.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "eval", OrgName: "Eval", Email: "e@eval.test", Name: "E"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := acc.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	project, err := acc.CreateProject(ctx, p, access.CreateProjectInput{Slug: "core", Name: "Core"})
	if err != nil {
		t.Fatal(err)
	}
	docs := loadDocs(t, project)
	if err := store.ReplaceDocuments(ctx, p.OrgID, "eval", docs); err != nil {
		t.Fatal(err)
	}
	for _, q := range questions {
		if !hasDoc(docs, q.Doc) {
			t.Fatalf("question %q names %s, which is not in the corpus", q.Q, q.Doc)
		}
	}

	keyword := assembly.NewService(assembly.Deps{Access: acc, Index: store, Notes: store, Users: users})
	base := measure(t, keyword, p, questions)
	report(t, "keyword", base)

	model := os.Getenv("DOLPHIN_EVAL_EMBEDDINGS_MODEL")
	if model == "" {
		t.Log("set DOLPHIN_EVAL_EMBEDDINGS_MODEL (and _URL, _API_KEY) to measure search with embeddings too")
		return
	}
	embedder := embedhttp.New(embedhttp.Config{
		URL:    cmp.Or(os.Getenv("DOLPHIN_EVAL_EMBEDDINGS_URL"), "https://api.openai.com/v1"),
		APIKey: os.Getenv("DOLPHIN_EVAL_EMBEDDINGS_API_KEY"),
		Model:  model,
	})
	sync := embedding.NewService(embedding.Deps{Vectors: store, Embedder: embedder, Locker: locallock.New(), Logger: slog.New(slog.DiscardHandler)})
	if r, err := sync.Sync(ctx); err != nil || r.Refused > 0 {
		t.Fatalf("embed the corpus: %+v, %v", r, err)
	}
	hybrid := assembly.NewService(assembly.Deps{
		Access: acc, Index: store, Notes: store, Users: users, Vectors: store, Embedder: embedder,
	})
	got := measure(t, hybrid, p, questions)
	report(t, "keyword + "+model, got)
	if got.recall5 < base.recall5 {
		t.Errorf("with embeddings, recall@5 fell from %.2f to %.2f", base.recall5, got.recall5)
	}
}

func loadDocs(t *testing.T, project domain.Project) []port.IndexedDocument {
	t.Helper()
	dir := filepath.Join("testdata", "retrieval", "docs")
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var docs []port.IndexedDocument
	for _, e := range entries {
		body, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		title, _, _ := strings.Cut(strings.TrimPrefix(string(body), "# "), "\n")
		docs = append(docs, port.IndexedDocument{
			Document: domain.Document{
				ID: domain.NewID(), Project: project.Slug, Path: e.Name(), Title: title, Type: domain.DocReference,
				Body: string(body), Version: "v1",
			},
			ProjectID: project.ID,
			Chunks:    domain.ChunkDocument(string(body)),
		})
	}
	return docs
}

func hasDoc(docs []port.IndexedDocument, path string) bool {
	for _, d := range docs {
		if d.Document.Path == path {
			return true
		}
	}
	return false
}

func measure(t *testing.T, s *assembly.Service, p domain.Principal, questions []question) scores {
	t.Helper()
	var sc scores
	for _, q := range questions {
		res, err := s.Search(t.Context(), p, "core", q.Q, 10, false)
		if err != nil {
			t.Fatal(err)
		}
		rank := 0
		for i, h := range res.Sections {
			if h.Document.Path == q.Doc {
				rank = i + 1
				break
			}
		}
		if rank > 0 && rank <= 5 {
			sc.recall5++
		} else {
			sc.missed = append(sc.missed, q.Q)
		}
		if rank > 0 {
			sc.mrr += 1 / float64(rank)
		}
	}
	n := float64(len(questions))
	sc.recall5 /= n
	sc.mrr /= n
	return sc
}

func report(t *testing.T, name string, sc scores) {
	t.Helper()
	t.Logf("%-40s recall@5 %.2f   MRR %.2f", name, sc.recall5, sc.mrr)
	if testing.Verbose() && len(sc.missed) > 0 {
		t.Logf("  not in the top five: %s", strings.Join(quoteAll(sc.missed), ", "))
	}
}

func quoteAll(s []string) []string {
	out := make([]string, len(s))
	for i, x := range s {
		out[i] = fmt.Sprintf("%q", x)
	}
	return out
}
