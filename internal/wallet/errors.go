package wallet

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

func invalid(field, message string) error {
	return ValidationError{Field: field, Message: message}
}

// SubmitFailure carries the handles a caller needs to reconcile a withdrawal
// whose outcome this service could not record. It wraps the underlying cause so
// errors.Is/As still reach it, and so existing status mapping is unchanged.
type SubmitFailure struct {
	// ClientOrderID is always set. It is the only handle that exists when the
	// submission timed out before Binance answered.
	ClientOrderID string
	// BinanceWithdrawID is set only when Binance accepted the withdrawal and our
	// own bookkeeping write then failed. Its presence means the money moved.
	BinanceWithdrawID string
	Err               error
}

func (e *SubmitFailure) Error() string { return e.Err.Error() }

func (e *SubmitFailure) Unwrap() error { return e.Err }

// DuplicateSubmission wraps ErrDuplicateClientOrderID with the record from the
// original submission, so a caller retrying for idempotency can learn what
// happened the first time. Existing is nil when that record could not be
// fetched -- the 409 must still be returned rather than masked by that failure.
type DuplicateSubmission struct {
	ClientOrderID string
	Existing      *Withdrawal
}

func (e *DuplicateSubmission) Error() string {
	return fmt.Sprintf("duplicate client order id: %s", e.ClientOrderID)
}

func (e *DuplicateSubmission) Unwrap() error { return ErrDuplicateClientOrderID }
