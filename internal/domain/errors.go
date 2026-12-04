// Package domain holds the entities and rules of the context hub.
//
// It imports only the standard library. Everything else in the hub depends
// on this package, and this package depends on nothing in the hub.
package domain

import (
	"errors"
	"fmt"

	"github.com/manab-pr/dolphin/internal/errmsg"
)

// Sentinel errors. Adapters translate their own failures into these, and
// inbound adapters translate these into protocol responses.
var (
	ErrNotFound        = errors.New(errmsg.NotFound)
	ErrConflict        = errors.New(errmsg.Conflict)
	ErrInvalid         = errors.New(errmsg.Invalid)
	ErrUnauthenticated = errors.New(errmsg.Unauthenticated)
	ErrForbidden       = errors.New(errmsg.Forbidden)
)

// Invalidf returns an ErrInvalid carrying a message that is safe to show to
// the caller.
func Invalidf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Forbiddenf returns an ErrForbidden carrying a message that is safe to show
// to the caller.
func Forbiddenf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrForbidden, fmt.Sprintf(format, args...))
}

// Conflictf returns an ErrConflict carrying a message that is safe to show to
// the caller.
func Conflictf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

// NotFoundf returns an ErrNotFound carrying a message that is safe to show to
// the caller.
func NotFoundf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrNotFound, fmt.Sprintf(format, args...))
}

// Unauthenticatedf returns an ErrUnauthenticated carrying a message that is
// safe to show to the caller.
func Unauthenticatedf(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrUnauthenticated, fmt.Sprintf(format, args...))
}
