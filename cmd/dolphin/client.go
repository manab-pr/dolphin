package main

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

	"github.com/manab-pr/dolphin/internal/adapter/in/rest/dto"
	"github.com/manab-pr/dolphin/internal/errmsg"
)

// client calls the hub's REST API. Requests and responses are the DTOs of
// package dto, the same types the hub uses.
type client struct {
	base  string
	token string
	http  *http.Client
}

func newClient(base, token string) (*client, error) {
	if token == "" {
		return nil, errors.New(errmsg.TokenNotSet)
	}
	return newAnonymousClient(base, token)
}

// newAnonymousClient is a client that may have no token, for logging in.
func newAnonymousClient(base, token string) (*client, error) {
	base = hubBase(base)
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil {
		return nil, fmt.Errorf(errmsg.HubURLInvalid, base)
	}
	return &client{base: base, token: token, http: &http.Client{Timeout: 60 * time.Second}}, nil
}

// hubBase is a hub address in the form the client keeps, so that two
// spellings of one address compare equal.
func hubBase(raw string) string { return strings.TrimRight(strings.TrimSpace(raw), "/") }

// do sends a request with an optional JSON body and decodes a JSON
// response into out when out is not nil.
func (c *client) do(ctx context.Context, method, path string, query url.Values, body, out any) error {
	var reader io.Reader
	if body != nil {
		raw, err := json.Marshal(body)
		if err != nil {
			return fmt.Errorf("encode request: %w", err)
		}
		reader = bytes.NewReader(raw)
	}
	target := c.base + path
	if len(query) > 0 {
		target += "?" + query.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, target, reader)
	if err != nil {
		return err
	}
	if c.token != "" {
		req.Header.Set("Authorization", "Bearer "+c.token)
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return fmt.Errorf("reach the hub at %s: %w", c.base, err)
	}
	defer func() { _ = resp.Body.Close() }()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	if err != nil {
		return fmt.Errorf("read response: %w", err)
	}
	if resp.StatusCode >= 300 {
		e := &hubError{status: resp.StatusCode, statusText: resp.Status}
		var body dto.Error
		if json.Unmarshal(raw, &body) == nil && body.Error.Message != "" {
			e.message, e.code = body.Error.Message, body.Error.Code
		}
		return e
	}
	if out == nil || len(raw) == 0 {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("decode response: %w", err)
	}
	return nil
}

func projectPath(project, rest string) string {
	return "/v1/projects/" + url.PathEscape(project) + rest
}

// hubError is a refusal from the hub.
type hubError struct {
	status        int
	statusText    string
	message, code string
}

func (e *hubError) Error() string {
	if e.message == "" {
		return fmt.Sprintf(errmsg.HubAnswered, e.statusText)
	}
	return fmt.Sprintf(errmsg.HubError, e.message, e.code)
}

// isUnauthenticated reports whether the hub refused the token itself.
func isUnauthenticated(err error) bool {
	e, ok := errors.AsType[*hubError](err)
	return ok && e.status == http.StatusUnauthorized
}
