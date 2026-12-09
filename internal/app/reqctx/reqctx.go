// Package reqctx carries per-request metadata through the use cases.
package reqctx

import "context"

type requestIDKey struct{}

// WithRequestID returns a context carrying the inbound request's ID.
func WithRequestID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, requestIDKey{}, id)
}

// RequestID returns the inbound request's ID, or "" if there is none.
func RequestID(ctx context.Context) string {
	id, _ := ctx.Value(requestIDKey{}).(string)
	return id
}

type authenticatedKey struct{}

// WithAuthenticated returns a context that calls fn when the request's
// credential turns out to be a real one. The rate limiter uses it to learn
// which credentials deserve an allowance of their own.
func WithAuthenticated(ctx context.Context, fn func()) context.Context {
	return context.WithValue(ctx, authenticatedKey{}, fn)
}

// Authenticated reports that the request's credential was accepted.
func Authenticated(ctx context.Context) {
	if fn, ok := ctx.Value(authenticatedKey{}).(func()); ok {
		fn()
	}
}

type clientKey struct{}

// Client says where a request came from.
type Client struct {
	// Address is the client's network address, as the hub works it out
	// behind its proxies.
	Address string
	// Agent is the program's own description of itself, such as a
	// browser's User-Agent header.
	Agent string
}

// WithClient returns a context carrying where the request came from.
func WithClient(ctx context.Context, c Client) context.Context {
	return context.WithValue(ctx, clientKey{}, c)
}

// ClientOf returns where the request came from, or the zero Client when
// there is no request, as in local mode.
func ClientOf(ctx context.Context) Client {
	c, _ := ctx.Value(clientKey{}).(Client)
	return c
}
