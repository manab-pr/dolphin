package embedhttp_test

import (
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/embedhttp"
	"github.com/manab-pr/dolphin/internal/domain"
)

type seen struct {
	path, auth string
	body       map[string]any
}

func server(t *testing.T, status int, reply string) (*httptest.Server, *seen) {
	t.Helper()
	s := &seen{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.path, s.auth = r.URL.Path, r.Header.Get("Authorization")
		raw, _ := io.ReadAll(r.Body)
		_ = json.Unmarshal(raw, &s.body)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_, _ = io.WriteString(w, reply)
	}))
	t.Cleanup(srv.Close)
	return srv, s
}

func TestEmbed(t *testing.T) {
	// The provider may return vectors in any order; index says which.
	srv, s := server(t, 200, `{"object":"list","data":[
		{"object":"embedding","index":1,"embedding":[0,1]},
		{"object":"embedding","index":0,"embedding":[1,0]}],"usage":{"prompt_tokens":4}}`)
	c := embedhttp.New(embedhttp.Config{URL: srv.URL + "/v1/", APIKey: "sk-test", Model: "text-embedding-3-small"})
	if c.Model() != "text-embedding-3-small" {
		t.Errorf("model = %q", c.Model())
	}
	got, err := c.Embed(t.Context(), []string{"first", "second"})
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || !slices.Equal(got[0], []float32{1, 0}) || !slices.Equal(got[1], []float32{0, 1}) {
		t.Errorf("vectors = %v", got)
	}
	if s.path != "/v1/embeddings" || s.auth != "Bearer sk-test" || s.body["model"] != "text-embedding-3-small" {
		t.Errorf("request = %+v", s)
	}
	if in, _ := s.body["input"].([]any); len(in) != 2 || in[0] != "first" {
		t.Errorf("input = %v", s.body["input"])
	}
}

func TestEmbedWithoutKeySendsNoAuthorization(t *testing.T) {
	srv, s := server(t, 200, `{"data":[{"index":0,"embedding":[1]}]}`)
	if _, err := embedhttp.New(embedhttp.Config{URL: srv.URL, Model: "nomic-embed-text"}).Embed(t.Context(), []string{"x"}); err != nil {
		t.Fatal(err)
	}
	if s.auth != "" {
		t.Errorf("authorization = %q", s.auth)
	}
}

func TestEmbedErrors(t *testing.T) {
	for _, tc := range []struct {
		name, reply string
		status      int
		invalid     bool
		want        string
	}{
		{"refused input", `{"error":{"message":"maximum context length is 8192 tokens"}}`, 400, true, "maximum context length"},
		{"bad key", `{"error":{"message":"Incorrect API key provided"}}`, 401, false, "Incorrect API key"},
		{"overloaded", `upstream busy`, 503, false, "upstream busy"},
		{"ollama style", `{"error":"model \"x\" not found"}`, 404, false, `model "x" not found`},
		{"too few vectors", `{"data":[{"index":0,"embedding":[1]}]}`, 200, false, "returned 1 vectors for 2 texts"},
		{"unknown index", `{"data":[{"index":0,"embedding":[1]},{"index":5,"embedding":[1]}]}`, 200, false, "text 5"},
		{"repeated index", `{"data":[{"index":0,"embedding":[1]},{"index":0,"embedding":[1]}]}`, 200, false, "text 0"},
		{"empty vector", `{"data":[{"index":0,"embedding":[]},{"index":1,"embedding":[1]}]}`, 200, false, "empty vector"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, _ := server(t, tc.status, tc.reply)
			_, err := embedhttp.New(embedhttp.Config{URL: srv.URL, Model: "m"}).Embed(t.Context(), []string{"a", "b"})
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to mention %q", err, tc.want)
			}
			if errors.Is(err, domain.ErrInvalid) != tc.invalid {
				t.Errorf("invalid = %t, want %t", errors.Is(err, domain.ErrInvalid), tc.invalid)
			}
		})
	}
}

func TestEmbedNothing(t *testing.T) {
	got, err := embedhttp.New(embedhttp.Config{URL: "http://127.0.0.1:1", Model: "m"}).Embed(t.Context(), nil)
	if err != nil || got != nil {
		t.Errorf("= %v, %v; want no request", got, err)
	}
}
