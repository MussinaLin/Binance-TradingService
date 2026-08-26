// Package httpapi exposes the service over HTTP using gin.
package httpapi

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/domainerr"
	"github.com/infquant/binance-trading-service/internal/trade"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// errPanic maps a recovered panic onto the generic internal error path.
var errPanic = errors.New("handler panicked")

// codeSubmittedButUnrecorded is the one deliberately detailed exception to the
// "never leak internal error detail" rule: it exists precisely so a caller can
// tell "your money moved, our bookkeeping did not" apart from an ordinary bug.
const codeSubmittedButUnrecorded = "submitted_but_unrecorded"

// codeOrderPlacedButUnrecorded is the order counterpart of
// codeSubmittedButUnrecorded: Binance accepted the order and our own bookkeeping
// write failed. It exists so a caller can tell that apart from an ordinary bug.
const codeOrderPlacedButUnrecorded = "order_placed_but_unrecorded"

// maxUpstreamMessageBytes bounds how much of a Binance error message reaches a
// response body. Binance's own JSON error messages are always short; this only
// guards against something unexpected (a WAF page, an unusually large body).
const maxUpstreamMessageBytes = 300

// errorBody is the single error shape every failing response uses.
type errorBody struct {
	Error errorDetail `json:"error"`
	// Withdrawal carries the record from the original submission on a duplicate
	// client_order_id conflict (409), so a caller retrying for idempotency can
	// learn what happened the first time. Present only for that one condition,
	// and only when the record could be fetched.
	Withdrawal *withdrawalResponse `json:"withdrawal,omitempty"`
	// Order carries the record from the original submission on a duplicate
	// client_order_id conflict (409), the counterpart of Withdrawal above.
	// Present only for that one condition, and only when the record could be
	// fetched.
	Order *orderResponse `json:"order,omitempty"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// BinanceCode is Binance's own error code, present only when the failure
	// came from Binance.
	BinanceCode *int `json:"binance_code,omitempty"`
	// ClientOrderID is the reconciliation handle for a withdrawal submission
	// whose outcome this service could not confirm. Present whenever the
	// underlying error is a *wallet.SubmitFailure.
	ClientOrderID string `json:"client_order_id,omitempty"`
	// BinanceWithdrawID is set only when Binance accepted the withdrawal and our
	// own bookkeeping write then failed. Its presence means the money moved.
	BinanceWithdrawID string `json:"binance_withdraw_id,omitempty"`
	// BinanceOrderID is set only when Binance accepted the order and our own
	// bookkeeping write then failed. Its presence means the order was placed.
	BinanceOrderID *int64 `json:"binance_order_id,omitempty"`
}

// statusForError maps a domain or upstream error onto an HTTP status and a stable
// machine-readable code.
//
// The distinction that matters: a Binance auth failure or 5xx is OUR problem, not
// the caller's, so it becomes 502 rather than passing Binance's 401 through. A
// network failure becomes 504 because the outcome is genuinely unknown. And a
// *wallet.SubmitFailure whose BinanceWithdrawID is set means Binance accepted the
// withdrawal and our own bookkeeping failed -- the worst state this service can
// reach -- so it gets its own code rather than folding into "internal_error".
func statusForError(err error) (int, string) {
	switch {
	case errors.Is(err, domainerr.ErrInvalidRequest):
		return http.StatusBadRequest, "invalid_request"
	case errors.Is(err, domainerr.ErrDuplicateClientOrderID):
		return http.StatusConflict, "duplicate_client_order_id"
	case errors.Is(err, domainerr.ErrNotFound):
		return http.StatusNotFound, "not_found"
	}

	var apiErr *binance.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Kind {
		case binance.ErrKindRejected:
			return http.StatusUnprocessableEntity, "upstream_rejected"
		case binance.ErrKindRateLimit:
			return http.StatusTooManyRequests, "rate_limited"
		case binance.ErrKindNetwork:
			return http.StatusGatewayTimeout, "upstream_timeout"
		case binance.ErrKindAuth, binance.ErrKindServer:
			// A misconfigured API key is an operator problem, not a client one.
			return http.StatusBadGateway, "upstream_error"
		}
	}

	var submitFailure *wallet.SubmitFailure
	if errors.As(err, &submitFailure) && submitFailure.BinanceWithdrawID != "" {
		return http.StatusInternalServerError, codeSubmittedButUnrecorded
	}

	var orderFailure *trade.SubmitFailure
	if errors.As(err, &orderFailure) && orderFailure.BinanceOrderID != nil {
		return http.StatusInternalServerError, codeOrderPlacedButUnrecorded
	}

	return http.StatusInternalServerError, "internal_error"
}

// respondError writes the error envelope and aborts the handler chain. The full
// error is attached to the gin context so the logging middleware records it even
// when the response body is deliberately vague.
func respondError(c *gin.Context, err error) {
	status, code := statusForError(err)

	_ = c.Error(err) // recorded by the logging middleware

	body := errorBody{Error: errorDetail{Code: code}}

	var submitFailure *wallet.SubmitFailure
	if errors.As(err, &submitFailure) {
		body.Error.ClientOrderID = submitFailure.ClientOrderID
		body.Error.BinanceWithdrawID = submitFailure.BinanceWithdrawID
	}

	var orderFailure *trade.SubmitFailure
	if errors.As(err, &orderFailure) {
		body.Error.ClientOrderID = orderFailure.ClientOrderID
		body.Error.BinanceOrderID = orderFailure.BinanceOrderID
	}

	var dup *wallet.DuplicateSubmission
	if errors.As(err, &dup) && dup.Existing != nil {
		resp := toWithdrawalResponse(*dup.Existing)
		body.Withdrawal = &resp
	}

	var orderDup *trade.DuplicateSubmission
	if errors.As(err, &orderDup) && orderDup.Existing != nil {
		resp := toOrderResponse(*orderDup.Existing)
		body.Order = &resp
	}

	var apiErr *binance.APIError
	switch {
	case code == codeSubmittedButUnrecorded:
		// The one deliberate exception to "never leak detail": this message is
		// manufactured here, not copied from anywhere internal, and it exists so
		// the caller does not mistake a bookkeeping failure for a failed withdrawal.
		body.Error.Message = fmt.Sprintf(
			"the withdrawal was submitted to binance as %s but recording it failed; "+
				"reconcile using client_order_id %s",
			submitFailure.BinanceWithdrawID, submitFailure.ClientOrderID)
	case code == codeOrderPlacedButUnrecorded:
		// The same deliberate exception to "never leak detail" as its withdrawal
		// counterpart: this message is manufactured here so the caller does not
		// mistake a bookkeeping failure for an order that never happened.
		body.Error.Message = fmt.Sprintf(
			"the order was placed on binance as %d but recording it failed; "+
				"reconcile using client_order_id %s",
			*orderFailure.BinanceOrderID, orderFailure.ClientOrderID)
	case status == http.StatusInternalServerError:
		// Never leak internal detail: it can carry connection strings and
		// credentials. The log has the real message.
		body.Error.Message = "an internal error occurred"
	case errors.As(err, &apiErr):
		body.Error.Message = upstreamMessage(apiErr)
		if apiErr.Code != 0 {
			binanceCode := apiErr.Code
			body.Error.BinanceCode = &binanceCode
		}
		if apiErr.RetryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(int(apiErr.RetryAfter.Seconds())))
		}
	default:
		body.Error.Message = err.Error()
	}

	c.AbortWithStatusJSON(status, body)
}

// upstreamMessage renders a Binance error for the response body. A network
// failure's Msg is transport-layer text (from Go's net/http, wrapping a request
// URL) which for a signed GET includes the full query string -- signature and
// all. That must never reach a caller, so it is replaced outright. Everything
// else is Binance's own short JSON message, truncated defensively in case
// something unexpected (a WAF HTML page, a proxy error page) lands in it.
func upstreamMessage(apiErr *binance.APIError) string {
	if apiErr.Kind == binance.ErrKindNetwork {
		return "the upstream request did not complete"
	}
	msg := apiErr.Msg
	if msg == "" {
		return "the upstream request failed"
	}
	if len(msg) > maxUpstreamMessageBytes {
		msg = msg[:maxUpstreamMessageBytes]
	}
	return msg
}
