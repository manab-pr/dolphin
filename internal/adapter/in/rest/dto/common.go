package dto

// Status is the body of the health endpoints.
type Status struct {
	Status string `json:"status"`
}

// Error is the body of every error response.
type Error struct {
	Error ErrorDetail `json:"error"`
}

// ErrorDetail describes what went wrong. Code is one of invalid,
// unauthenticated, forbidden, not_found, conflict, rate_limited or internal.
type ErrorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// Error codes.
const (
	CodeInvalid         = "invalid"
	CodeUnauthenticated = "unauthenticated"
	CodeForbidden       = "forbidden"
	CodeNotFound        = "not_found"
	CodeConflict        = "conflict"
	CodeRateLimited     = "rate_limited"
	CodeInternal        = "internal"
)

// List is the body of every list response.
type List[T any] struct {
	Items []T `json:"items"`
}

// Person names a user.
type Person struct {
	Name  string `json:"name"`
	Email string `json:"email"`
}
