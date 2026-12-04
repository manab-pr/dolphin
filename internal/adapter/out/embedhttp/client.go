// Package embedhttp implements port.Embedder on an OpenAI-compatible
// embeddings API: POST {base}/embeddings. OpenAI, Azure OpenAI's v1 API,
// Ollama, LM Studio, vLLM, llama.cpp's server and others speak it.
package embedhttp

import (
	"bytes"
	"context"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/manab-pr/dolphin/internal/app/port"
	"github.com/manab-pr/dolphin/internal/domain"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Config locates an embeddings API.
type Config struct {
	// URL is the API's base address, for example https://api.openai.com/v1
	// or http://localhost:11434/v1 for Ollama.
	URL string
	// APIKey is sent as a bearer token. Empty sends none, for servers that
	// need none.
	APIKey string
	// Model is the embedding model, such as text-embedding-3-small.
	Model string
	// Timeout bounds each request. Zero means 60 seconds.
	Timeout time.Duration
}

// Client calls an embeddings API.
type Client struct {
	url    string
	apiKey string
	model  string
	http   *http.Client
}

var _ port.Embedder = (*Client)(nil)

// New returns a client for the API in cfg.
func New(cfg Config) *Client {
	timeout := cfg.Timeout
	if timeout == 0 {
		timeout = 60 * time.Second
	}
	return &Client{
		url:    strings.TrimRight(cfg.URL, "/") + "/embeddings",
		apiKey: cfg.APIKey,
		model:  cfg.Model,
		http:   &http.Client{Timeout: timeout},
	}
}

// Model returns the configured model.
func (c *Client) Model() string { return c.model }

type request struct {
	Model string   `json:"model"`
	Input []string `json:"input"`
}

type response struct {
	Data []struct {
		Index     int       `json:"index"`
		Embedding []float32 `json:"embedding"`
	} `json:"data"`
}

// Embed embeds texts in one request.
func (c *Client) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if len(texts) == 0 {
		return nil, nil
	}
	body, err := json.Marshal(request{Model: c.model, Input: texts})
	if err != nil {
		return nil, fmt.Errorf("encode embeddings request: %w", err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.url, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if c.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+c.apiKey)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, fmt.Errorf("reach embedding endpoint: %w", err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256<<20))
	if err != nil {
		return nil, fmt.Errorf("read embeddings response: %w", err)
	}
	if resp.StatusCode >= 300 {
		err := fmt.Errorf(errmsg.EmbeddingsStatus, c.url, resp.Status, detail(raw))
		switch resp.StatusCode {
		case http.StatusBadRequest, http.StatusRequestEntityTooLarge, http.StatusUnprocessableEntity:
			// The input itself was refused; sending it again will not help.
			return nil, fmt.Errorf("%w: %w", domain.ErrInvalid, err)
		}
		return nil, err
	}
	var res response
	if err := json.Unmarshal(raw, &res, json.RejectUnknownMembers(false)); err != nil {
		return nil, fmt.Errorf("decode embeddings response: %w", err)
	}
	if len(res.Data) != len(texts) {
		return nil, fmt.Errorf(errmsg.EmbeddingsCount, len(res.Data), len(texts))
	}
	out := make([][]float32, len(texts))
	for _, d := range res.Data {
		if d.Index < 0 || d.Index >= len(texts) || out[d.Index] != nil {
			return nil, fmt.Errorf(errmsg.EmbeddingsIndex, d.Index)
		}
		if len(d.Embedding) == 0 {
			return nil, errors.New(errmsg.EmbeddingsEmpty)
		}
		out[d.Index] = d.Embedding
	}
	return out, nil
}

// detail extracts the message of an OpenAI-style error body,
// {"error": {"message": ...}} or {"error": "..."}, or returns the start of
// the body.
func detail(raw []byte) string {
	var body struct {
		Error any `json:"error"`
	}
	if json.Unmarshal(raw, &body, json.RejectUnknownMembers(false)) == nil {
		switch e := body.Error.(type) {
		case string:
			return e
		case map[string]any:
			if msg, ok := e["message"].(string); ok {
				return msg
			}
		}
	}
	const maxLen = 300
	s := strings.TrimSpace(string(raw))
	if len(s) > maxLen {
		s = s[:maxLen]
	}
	return s
}
