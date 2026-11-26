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
