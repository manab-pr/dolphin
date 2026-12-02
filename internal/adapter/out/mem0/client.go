// Package mem0 implements port.NoteMemory on a self-hosted Mem0 server
// (https://github.com/mem0ai/mem0, the REST server in its server/ folder).
//
// Notes are stored verbatim (infer=false), so Mem0 makes no LLM call; it
// only embeds the text. Each note is stored under a Mem0 user_id that names
// its project, which is how recall stays inside one project, and carries
// the note's id in its metadata.
package mem0

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Config locates a Mem0 server.
type Config struct {
	// URL is the server's base address, for example http://mem0:8000.
	URL string
	// APIKey is sent as X-API-Key: the server's ADMIN_API_KEY or a key
	// created in its dashboard (m0sk_...).
	APIKey string
	// Timeout bounds each request. Zero means 15 seconds.
	Timeout time.Duration
}

// Client talks to a Mem0 server.
type Client struct {
	base   string
	apiKey string
	http   *http.Client
}

var _ port.NoteMemory = (*Client)(nil)

// New returns a client for the server in cfg.
func New(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 15 * time.Second
	}
	return &Client{base: strings.TrimRight(cfg.URL, "/"), apiKey: cfg.APIKey, http: &http.Client{Timeout: timeout}}
}

// scope is the Mem0 user_id under which a project's notes are stored.
func scope(projectID domain.ID) string { return "dolphin-project-" + projectID.String() }

// metadataNoteID is the metadata key that carries the note's id.
const metadataNoteID = "dolphin_note_id"

type message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type addRequest struct {
	Messages []message      `json:"messages"`
	UserID   string         `json:"user_id"`
	Metadata map[string]any `json:"metadata"`
	Infer    bool           `json:"infer"`
}

type memory struct {
	ID       string         `json:"id"`
	Memory   string         `json:"memory"`
	Score    float64        `json:"score"`
	Metadata map[string]any `json:"metadata"`
}

type results struct {
	Results []memory `json:"results"`
}

// Remember stores the note's text verbatim.
func (c *Client) Remember(ctx context.Context, n domain.Note) (string, error) {
	req := addRequest{
		Messages: []message{{Role: "user", Content: n.Text}},
		UserID:   scope(n.ProjectID),
		Metadata: map[string]any{
			metadataNoteID:       n.ID.String(),
			"dolphin_org_id":     n.OrgID.String(),
			"dolphin_project_id": n.ProjectID.String(),
		},
		Infer: false,
	}
	var res results
	if err := c.do(ctx, http.MethodPost, "/memories", req, &res); err != nil {
		return "", err
	}
	if len(res.Results) == 0 || res.Results[0].ID == "" {
		return "", fmt.Errorf(errmsg.Mem0NoResult, n.ID)
	}
	return res.Results[0].ID, nil
}

// Forget deletes a stored note. A memory that is already gone is fine.
func (c *Client) Forget(ctx context.Context, ref string) error {
	err := c.do(ctx, http.MethodDelete, "/memories/"+url.PathEscape(ref), nil, nil)
	if errors.Is(err, errNotFound) {
		return nil
	}
	return err
}

type searchRequest struct {
	Query   string         `json:"query"`
	Filters map[string]any `json:"filters"`
	TopK    int            `json:"top_k"`
}

// Recall searches a project's notes. Mem0 ranks by meaning, mixed with its
// own keyword score.
func (c *Client) Recall(ctx context.Context, projectID domain.ID, query string, limit int) ([]port.MemoryMatch, error) {
	req := searchRequest{Query: query, Filters: map[string]any{"user_id": scope(projectID)}, TopK: limit}
	var res results
	if err := c.do(ctx, http.MethodPost, "/search", req, &res); err != nil {
		return nil, err
	}
	out := make([]port.MemoryMatch, 0, len(res.Results))
	for _, m := range res.Results {
		raw, _ := m.Metadata[metadataNoteID].(string)
		id, err := domain.ParseID(raw)
		if err != nil {
			continue // not one of ours
		}
		out = append(out, port.MemoryMatch{NoteID: id, Score: m.Score})
	}
	return out, nil
}

// Ping checks that the server is reachable and accepts the key.
func (c *Client) Ping(ctx context.Context) error {
	return c.do(ctx, http.MethodGet, "/configure/providers", nil, nil)
}

var errNotFound = errors.New(errmsg.Mem0NotFound)

// do sends a JSON request and decodes a JSON response into out, if given.
func (c *Client) do(ctx context.Context, method, path string, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode mem0 request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("X-API-Key", c.apiKey)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("reach mem0: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return fmt.Errorf("read mem0 response: %w", err)
	}
	if resp.StatusCode == http.StatusNotFound && method == http.MethodDelete {
		return errNotFound
	}
	if resp.StatusCode >= 300 {
		return fmt.Errorf(errmsg.Mem0Status, method, path, resp.Status, detail(raw))
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out, json.RejectUnknownMembers(false)); err != nil {
		return fmt.Errorf("decode mem0 response: %w", err)
	}
	return nil
}

// detail extracts the message of a FastAPI error body, {"detail": ...}.
func detail(raw []byte) string {
	var body struct {
		Detail any `json:"detail"`
	}
	if json.Unmarshal(raw, &body) == nil && body.Detail != nil {
		if s, ok := body.Detail.(string); ok {
			return s
		}
		if b, err := json.Marshal(body.Detail); err == nil {
			return string(b)
		}
	}
	const max = 300
	s := strings.TrimSpace(string(raw))
	if len(s) > max {
		s = s[:max]
	}
	return s
}
