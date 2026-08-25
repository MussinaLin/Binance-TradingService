// Package domainerr holds the error sentinels and the validation error type
// shared by this service's domain packages. It exists so internal/wallet and
// internal/trade can report the same error classes without importing each
// other, and so internal/httpapi maps the whole set with one errors.Is chain.
package domainerr

import (
	"errors"
	"fmt"
)

var (
	// ErrInvalidRequest marks a caller mistake. Every ValidationError unwraps to
	// it, so the HTTP layer can map the whole class with one errors.Is check.
	ErrInvalidRequest = errors.New("invalid request")
	// ErrDuplicateClientOrderID means this client order id was already submitted.
	ErrDuplicateClientOrderID = errors.New("duplicate client order id")
	// ErrNotFound means no such record exists.
	ErrNotFound = errors.New("record not found")
)

// ValidationError names the offending field so the caller can fix its request
// without guessing.
type ValidationError struct {
	Field   string
	Message string
}

func (e ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// Unwrap ties every validation failure to ErrInvalidRequest.
func (e ValidationError) Unwrap() error { return ErrInvalidRequest }

// Invalid builds a ValidationError. Domain packages wrap it in their own
// unexported invalid() so their call sites stay short.
func Invalid(field, message string) error {
	return ValidationError{Field: field, Message: message}
}
