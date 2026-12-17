package bootstrap_test

import (
	"encoding/json/v2"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
	"github.com/manab-pr/dolphin/internal/adapter/out/postgres/pgtest"
	"github.com/manab-pr/dolphin/internal/app/access"
	"github.com/manab-pr/dolphin/internal/app/assembly"
	"github.com/manab-pr/dolphin/internal/app/knowledge"
	"github.com/manab-pr/dolphin/internal/bootstrap"
	"github.com/manab-pr/dolphin/internal/domain"
)

// fakeEmbeddingsAPI serves the test embedder over the OpenAI API.
func fakeEmbeddingsAPI(t *testing.T) string {
	t.Helper()
	e := memory.NewEmbedder("concepts", []string{"ship", "deploy", "release"}, []string{"pause", "freeze"})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Input []string `json:"input"`
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &req); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		vectors, _ := e.Embed(r.Context(), req.Input)
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		out := struct {
			Data []item `json:"data"`
		}{}
		for i, v := range vectors {
			out.Data = append(out.Data, item{i, v})
		}
		_ = json.MarshalWrite(w, out)
	}))
	t.Cleanup(srv.Close)
	return srv.URL
}

// An agent's note is embedded by its own dolphin mcp process, so another
// agent finds it by meaning.
func TestLocalAgentsFindNotesByMeaning(t *testing.T) {
	home := t.TempDir()
	cfg, err := bootstrap.EmbeddingsConfig{URL: fakeEmbeddingsAPI(t), Model: "concepts"}.Check()
	if err != nil {
		t.Fatal(err)
	}
	if err := bootstrap.WriteLocalEmbeddings(home, cfg); err != nil {
		t.Fatal(err)
	}
	writer, reader := openLocal(t, home), openLocal(t, home)
	if _, err := writer.InitLocal(t.Context(), "Solo", "solo@example.com"); err != nil {
		t.Fatal(err)
	}
	codex, err := writer.LocalAgentToken(t.Context(), "codex")
	if err != nil {
		t.Fatal(err)
	}
	claude, err := reader.LocalAgentToken(t.Context(), "claude")
	if err != nil {
		t.Fatal(err)
	}
	agentA, agentB := connectAgent(t, writer, codex), connectAgent(t, reader, claude)
	callTool(t, agentA, "add_note", map[string]any{"text": "Deploys are frozen during the holidays"})

	deadline := time.Now().Add(10 * time.Second)
	for {
		out := callTool(t, agentB, "get_context", map[string]any{"task": "can I ship today?"})
		if strings.Contains(out, "Deploys are frozen") {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("the note was not found by meaning:\n%s", out)
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func TestLocalEmbeddingsSettings(t *testing.T) {
	home := t.TempDir()
	if c, err := bootstrap.ReadLocalEmbeddings(home); err != nil || c.Enabled() {
		t.Fatalf("no file = %+v, %v; want off", c, err)
	}
	if err := bootstrap.WriteLocalEmbeddings(home, bootstrap.EmbeddingsConfig{}); err != nil {
		t.Fatalf("turning off what is off: %v", err)
	}
	if _, err := (bootstrap.EmbeddingsConfig{URL: "http://x"}).Check(); err == nil {
		t.Error("a URL without a model was accepted")
	}
	c, err := (bootstrap.EmbeddingsConfig{Model: "text-embedding-3-small", APIKey: "sk"}).Check()
	if err != nil || c.URL != bootstrap.OpenAIURL {
		t.Errorf("default URL = %+v, %v", c, err)
	}
	if _, err := (bootstrap.EmbeddingsConfig{Model: "m", URL: "https://user:pw@example.com/v1"}).Check(); err == nil {
		t.Error("a URL with a password was accepted; keys belong in the API key")
	}
}

// The hub finds knowledge by meaning through pgvector.
func TestHubFindsByMeaning(t *testing.T) {
	_, dbURL := pgtest.New(t)
	ctx := t.Context()
	cfg := bootstrap.Config{
		DatabaseURL: dbURL, DataDir: t.TempDir(), AutoMigrate: true,
		Embeddings: bootstrap.EmbeddingsConfig{URL: fakeEmbeddingsAPI(t), Model: "concepts"},
	}
	app, err := bootstrap.New(ctx, cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(app.Close)
	if err := app.Migrate(ctx); err != nil {
		t.Fatal(err)
	}
	res, err := app.Access.Bootstrap(ctx, access.BootstrapInput{OrgSlug: "acme", OrgName: "Acme", Email: "lead@acme.test", Name: "Lead"})
	if err != nil {
		t.Fatal(err)
	}
	p, err := app.Access.Authenticate(ctx, res.Secret)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Access.CreateProject(ctx, p, access.CreateProjectInput{Slug: "core", Name: "Core", AllowSelfApproval: true}); err != nil {
		t.Fatal(err)
	}
	prop, err := app.Knowledge.Propose(ctx, p, knowledge.ProposeInput{
		Project: "core", Kind: domain.ProposeCreate, Path: "runbooks/ops.md", Title: "Operations", Type: domain.DocRunbook,
		Body: "## Pipeline\n\nDeploys go through the pipeline.\n\n## Lunch\n\nThe canteen opens at noon.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := app.Knowledge.Approve(ctx, p, prop.ID, ""); err != nil {
		t.Fatal(err)
	}
	if _, err := app.Notes.Add(ctx, p, "core", "Releases freeze in December", nil); err != nil {
		t.Fatal(err)
	}
	if res, err := app.Embeddings.Sync(ctx); err != nil || res.Embedded != 3 {
		t.Fatalf("sync = %+v, %v; want two sections and a note", res, err)
	}

	b, err := app.Assembly.Context(ctx, p, assembly.ContextInput{Project: "core", Task: "can we ship now?"})
	if err != nil {
		t.Fatal(err)
	}
	if len(b.Sections) == 0 || b.Sections[0].Chunk.Heading != "Pipeline" {
		t.Errorf("sections = %+v, want the pipeline first", b.Sections)
	}
	if len(b.Notes) != 1 || b.Notes[0].Note.Text != "Releases freeze in December" {
		t.Errorf("notes = %+v", b.Notes)
	}
}

// A password someone put in the embeddings URL is not repeated in the
// error that refuses the URL.
func TestEmbeddingsURLErrorHidesThePassword(t *testing.T) {
	for _, raw := range []string{"https://u:SECRET@api.acme.test/v1", "https://u:SECRET^x@api.acme.test/v1", "ftp://u:SECRET@api.acme.test"} {
		_, err := bootstrap.EmbeddingsConfig{URL: raw, Model: "m"}.Check()
		if err == nil {
			t.Errorf("%q accepted", raw)
			continue
		}
		if msg := err.Error(); strings.Contains(msg, "SECRET") || !strings.Contains(msg, "api.acme.test") {
			t.Errorf("error for %q = %q, want the host and not the password", raw, msg)
		}
	}
}
