package mem0_test

import (
	"encoding/json/v2"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"

	"github.com/manab-pr/dolphin/internal/adapter/out/mem0"
	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/app/port/porttest"
	"github.com/manab-pr/dolphin/internal/domain"
)

// fakeMem0 imitates the endpoints of the Mem0 REST server that the client
// uses, and checks that requests have the shape the real server expects.
type fakeMem0 struct {
	t        *testing.T
	mu       sync.Mutex
	memories map[string]map[string]any // id -> payload
	next     int
}

const apiKey = "test-admin-key"

func (f *fakeMem0) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	reply := func(status int, v any) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(status)
		_ = json.MarshalWrite(w, v)
	}
	if r.Header.Get("X-API-Key") != apiKey {
		reply(http.StatusUnauthorized, map[string]any{"detail": "Invalid API key."})
		return
	}
	switch {
	case r.Method == http.MethodPost && r.URL.Path == "/memories":
		var req struct {
			Messages []struct {
				Role    string `json:"role"`
				Content string `json:"content"`
			} `json:"messages"`
			UserID   string         `json:"user_id"`
			Metadata map[string]any `json:"metadata"`
			Infer    *bool          `json:"infer"`
		}
		if err := json.UnmarshalRead(r.Body, &req, json.RejectUnknownMembers(true)); err != nil {
			f.t.Errorf("add body: %v", err)
		}
		if req.Infer == nil || *req.Infer {
			f.t.Error("notes must be stored with infer=false")
		}
		if req.UserID == "" || len(req.Messages) != 1 || req.Messages[0].Role != "user" {
			f.t.Errorf("add request = %+v", req)
		}
		f.next++
		id := "mem-" + string(rune('a'+f.next))
		f.memories[id] = map[string]any{"user_id": req.UserID, "data": req.Messages[0].Content, "metadata": req.Metadata}
		reply(http.StatusOK, map[string]any{"results": []any{map[string]any{"id": id, "memory": req.Messages[0].Content, "event": "ADD"}}})
	case r.Method == http.MethodPost && r.URL.Path == "/search":
		var req struct {
			Query   string         `json:"query"`
			Filters map[string]any `json:"filters"`
			TopK    int            `json:"top_k"`
		}
		if err := json.UnmarshalRead(r.Body, &req, json.RejectUnknownMembers(true)); err != nil {
			f.t.Errorf("search body: %v", err)
		}
		user, _ := req.Filters["user_id"].(string)
		if user == "" {
			reply(http.StatusBadRequest, map[string]any{"detail": "filters must contain at least one of: user_id, agent_id, run_id."})
			return
		}
		type hit struct {
			ID       string         `json:"id"`
			Memory   string         `json:"memory"`
			Score    float64        `json:"score"`
			Metadata map[string]any `json:"metadata"`
			UserID   string         `json:"user_id"`
		}
		var hits []hit
		for id, m := range f.memories {
			if m["user_id"] != user {
				continue
			}
			text := m["data"].(string)
			score := 0.0
			for _, w := range strings.Fields(strings.ToLower(req.Query)) {
				if len(w) > 3 && strings.Contains(strings.ToLower(text), strings.TrimSuffix(w, "s")) {
					score++
				}
			}
			if score > 0 {
				hits = append(hits, hit{ID: id, Memory: text, Score: score, Metadata: m["metadata"].(map[string]any), UserID: user})
			}
		}
		for i := range hits {
			for j := i + 1; j < len(hits); j++ {
				if hits[j].Score > hits[i].Score {
					hits[i], hits[j] = hits[j], hits[i]
				}
			}
		}
		reply(http.StatusOK, map[string]any{"results": hits[:min(len(hits), req.TopK)]})
	case r.Method == http.MethodDelete && strings.HasPrefix(r.URL.Path, "/memories/"):
		id := strings.TrimPrefix(r.URL.Path, "/memories/")
		if _, ok := f.memories[id]; !ok {
			reply(http.StatusNotFound, map[string]any{"detail": "Memory not found"})
			return
		}
		delete(f.memories, id)
		reply(http.StatusOK, map[string]any{"message": "Memory deleted successfully"})
	case r.Method == http.MethodGet && r.URL.Path == "/configure/providers":
		reply(http.StatusOK, map[string]any{"llm": []string{"openai"}, "embedder": []string{"openai"}})
	default:
		reply(http.StatusNotFound, map[string]any{"detail": "Not Found"})
	}
}

func newFake(t *testing.T) *httptest.Server {
	srv := httptest.NewServer(&fakeMem0{t: t, memories: map[string]map[string]any{}})
	t.Cleanup(srv.Close)
	return srv
}

func TestContractWithFakeServer(t *testing.T) {
	porttest.RunNoteMemory(t, func(t *testing.T) port.NoteMemory {
		return mem0.New(mem0.Config{URL: newFake(t).URL, APIKey: apiKey})
	})
}

// TestContractWithRealServer runs the contract against a real Mem0 server
// when DOLPHIN_TEST_MEM0_URL and DOLPHIN_TEST_MEM0_API_KEY are set.
func TestContractWithRealServer(t *testing.T) {
	url, key := os.Getenv("DOLPHIN_TEST_MEM0_URL"), os.Getenv("DOLPHIN_TEST_MEM0_API_KEY")
	if url == "" {
		t.Skip("DOLPHIN_TEST_MEM0_URL is not set")
	}
	c := mem0.New(mem0.Config{URL: url, APIKey: key})
	if err := c.Ping(t.Context()); err != nil {
		t.Fatalf("ping: %v", err)
	}
	porttest.RunNoteMemory(t, func(*testing.T) port.NoteMemory { return c })
}

func TestErrors(t *testing.T) {
	srv := newFake(t)
	ctx := t.Context()

	bad := mem0.New(mem0.Config{URL: srv.URL, APIKey: "wrong"})
	err := bad.Ping(ctx)
	if err == nil || !strings.Contains(err.Error(), "401") || !strings.Contains(err.Error(), "Invalid API key.") {
		t.Errorf("ping with a bad key: %v", err)
	}

	good := mem0.New(mem0.Config{URL: srv.URL, APIKey: apiKey})
	if err := good.Ping(ctx); err != nil {
		t.Errorf("ping: %v", err)
	}
	if err := good.Forget(ctx, "never-existed"); err != nil {
		t.Errorf("forgetting a missing memory: %v", err)
	}

	down := mem0.New(mem0.Config{URL: "http://127.0.0.1:1", APIKey: apiKey})
	if _, err := down.Recall(ctx, domain.NewID(), "x", 1); err == nil {
		t.Error("recall from an unreachable server succeeded")
	}
}
