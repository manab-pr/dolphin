package main

import (
	"encoding/json/v2"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/memory"
)

// embeddingServer serves an OpenAI-compatible embeddings API backed by the
// test embedder, which knows that shipping and deploying are one thing.
func embeddingServer(t *testing.T) (*httptest.Server, *memory.Embedder, *string) {
	t.Helper()
	e := memory.NewEmbedder("concepts", []string{"ship", "deploy", "release"}, []string{"pause", "freeze"})
	var auth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		auth = r.Header.Get("Authorization")
		var req struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		raw, _ := io.ReadAll(r.Body)
		if r.URL.Path != "/v1/embeddings" || json.Unmarshal(raw, &req) != nil {
			http.Error(w, `{"error":"bad request"}`, http.StatusBadRequest)
			return
		}
		vectors, err := e.Embed(r.Context(), req.Input)
		if err != nil {
			http.Error(w, `{"error":"down"}`, http.StatusServiceUnavailable)
			return
		}
		type item struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		}
		var out struct {
			Data []item `json:"data"`
		}
		for i, v := range vectors {
			out.Data = append(out.Data, item{i, v})
		}
		_ = json.MarshalWrite(w, out)
	}))
	t.Cleanup(srv.Close)
	return srv, e, &auth
}

func TestLocalEmbeddings(t *testing.T) {
	m := newFakeMachine(t)
	srv, emb, auth := embeddingServer(t)
	mustRun(t, m, "init", "--name", "Solo", "--email", "solo@example.com")
	mustRun(t, m, "note", "Deploys are frozen during the holidays")

	if out := mustRun(t, m, "embeddings", "status"); !strings.Contains(out, "Embeddings off") {
		t.Errorf("status = %q", out)
	}
	// Without embeddings, a question in other words finds nothing.
	if out := mustRun(t, m, "search", "can we ship today", "--notes"); strings.Contains(out, "frozen") {
		t.Fatalf("keyword search found the note: %q", out)
	}

	out, err := runLocal(t, m, map[string]string{"DOLPHIN_EMBEDDINGS_API_KEY": "sk-local"},
		"embeddings", "set", "--model", "concepts", "--url", srv.URL+"/v1")
	if err != nil {
		t.Fatalf("set: %v\n%s", err, out)
	}
	if !strings.Contains(out, "Embeddings on: concepts at "+srv.URL+"/v1") || !strings.Contains(out, "Embedded 1 texts") {
		t.Errorf("set = %q", out)
	}
	if strings.Contains(out, "goes to") {
		t.Errorf("warned about sending text for an API on this machine: %q", out)
	}
	if *auth != "Bearer sk-local" {
		t.Errorf("authorization = %q", *auth)
	}
	info, err := os.Stat(filepath.Join(m.sys.home, ".dolphin", "embeddings.json"))
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("embeddings.json: %v; want mode 0600", err)
	}
	if out := mustRun(t, m, "embeddings", "status"); !strings.Contains(out, "API key: set") {
		t.Errorf("status = %q", out)
	}

	out = mustRun(t, m, "search", "can we ship today", "--notes")
	if !strings.Contains(out, "Deploys are frozen") {
		t.Errorf("search by meaning = %q", out)
	}

	// A note added from the CLI is embedded before the command ends.
	mustRun(t, m, "note", "Releases pause for the audit")
	texts := emb.Texts
	if out := mustRun(t, m, "embeddings", "sync"); !strings.Contains(out, "Embedded 0 texts") || emb.Texts != texts {
		t.Errorf("sync after the CLI's own note = %q; it should have been embedded already", out)
	}

	if out := mustRun(t, m, "embeddings", "off"); !strings.Contains(out, "Embeddings off") {
		t.Errorf("off = %q", out)
	}
	if _, err := os.Stat(filepath.Join(m.sys.home, ".dolphin", "embeddings.json")); !os.IsNotExist(err) {
		t.Errorf("embeddings.json after off: %v", err)
	}
}

func TestLocalEmbeddingsRefusals(t *testing.T) {
	m := newFakeMachine(t)
	srv, emb, _ := embeddingServer(t)
	mustRun(t, m, "init", "--name", "Solo", "--email", "solo@example.com")

	emb.Down = true
	_, err := runLocal(t, m, nil, "embeddings", "set", "--model", "concepts", "--url", srv.URL+"/v1")
	if err == nil || !strings.Contains(err.Error(), "nothing was saved") {
		t.Errorf("set with the API down: %v", err)
	}
	if _, statErr := os.Stat(filepath.Join(m.sys.home, ".dolphin", "embeddings.json")); !os.IsNotExist(statErr) {
		t.Error("saved settings that do not work")
	}
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"--model", "text-embedding-3-small"}, "needs an API key"},
		{[]string{"--model", "m", "--url", "ftp://x"}, "http(s) URL"},
		{[]string{"--model", "bad model"}, "not a valid model name"},
	} {
		_, err := runLocal(t, m, nil, append([]string{"embeddings", "set"}, tc.args...)...)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("set %v: %v, want %q", tc.args, err, tc.want)
		}
	}
	// A team hub's embeddings are set on the server.
	_, err = runLocal(t, m, map[string]string{"DOLPHIN_URL": "https://hub.example.com"}, "embeddings", "status")
	if err == nil || !strings.Contains(err.Error(), "set on the server") {
		t.Errorf("status against a hub: %v", err)
	}
}
