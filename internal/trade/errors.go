package trade

import (
	"fmt"

	"github.com/infquant/binance-trading-service/internal/domainerr"
)

// These are aliases of the shared sentinels in internal/domainerr, so
// internal/httpapi maps wallet and trade failures through one errors.Is chain.
var (
	ErrInvalidRequest         = domainerr.ErrInvalidRequest
	ErrDuplicateClientOrderID = domainerr.ErrDuplicateClientOrderID
	ErrNotFound               = domainerr.ErrNotFound
)

// ValidationError names the offending field so the caller can fix its request
// without guessing.
type ValidationError = domainerr.ValidationError

func invalid(field, message string) error {
	return domainerr.Invalid(field, message)
}

// SubmitFailure carries the handles a caller needs to reconcile an order whose
// outcome this service could not record. It wraps the underlying cause so
// errors.Is/As still reach it, and so existing status mapping is unchanged.
//
// It is separate from wallet.SubmitFailure rather than shared with it: the
// handles genuinely differ, and a Binance order id is an int64 while a
// withdrawal id is a string.
type SubmitFailure struct {
	// ClientOrderID is always set. It is the only handle that exists when the
	// submission timed out before Binance answered.
	ClientOrderID string
	// BinanceOrderID is set only when Binance accepted the order and our own
	// bookkeeping write then failed. Its presence means the order was placed.
	BinanceOrderID *int64
	Err            error
}

func (e *SubmitFailure) Error() string { return e.Err.Error() }

func (e *SubmitFailure) Unwrap() error { return e.Err }

// DuplicateSubmission wraps ErrDuplicateClientOrderID with the record from the
// original submission, so a caller retrying for idempotency can learn what
// happened the first time. Existing is nil when that record could not be
// fetched -- the 409 must still be returned rather than masked by that failure.
type DuplicateSubmission struct {
	ClientOrderID string
	Existing      *Order
}

func (e *DuplicateSubmission) Error() string {
	return fmt.Sprintf("duplicate client order id: %s", e.ClientOrderID)
}

func (e *DuplicateSubmission) Unwrap() error { return ErrDuplicateClientOrderID }
