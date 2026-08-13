// Package httpapi exposes the service over HTTP using gin.
package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// errPanic maps a recovered panic onto the generic internal error path.
var errPanic = errors.New("handler panicked")

// errorBody is the single error shape every failing response uses.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// BinanceCode is Binance's own error code, present only when the failure
	// came from Binance.
	BinanceCode *int `json:"binance_code,omitempty"`
}

// statusForError maps a domain or upstream error onto an HTTP status and a stable
// machine-readable code.
//
// The distinction that matters: a Binance auth failure or 5xx is OUR problem, not
// the caller's, so it becomes 502 rather than passing Binance's 401 through. A
// network failure becomes 504 because the outcome is genuinely unknown.
func statusForError(err error) (int, string) {
	switch {
	case errors.Is(err, wallet.ErrInvalidRequest):
		return http.StatusBadRequest, "invalid_request"
	case errors.Is(err, wallet.ErrDuplicateClientOrderID):
		return http.StatusConflict, "duplicate_client_order_id"
	case errors.Is(err, wallet.ErrNotFound):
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

	return http.StatusInternalServerError, "internal_error"
}

// respondError writes the error envelope and aborts the handler chain. The full
// error is attached to the gin context so the logging middleware records it even
// when the response body is deliberately vague.
func respondError(c *gin.Context, err error) {
	status, code := statusForError(err)

	_ = c.Error(err) // recorded by the logging middleware

	body := errorBody{Error: errorDetail{Code: code}}

	var apiErr *binance.APIError
	switch {
	case status == http.StatusInternalServerError:
		// Never leak internal detail: it can carry connection strings and
		// credentials. The log has the real message.
		body.Error.Message = "an internal error occurred"
	case errors.As(err, &apiErr):
		body.Error.Message = apiErr.Msg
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
