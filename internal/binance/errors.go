package binance

import (
	"fmt"
	"time"
)

// ErrKind classifies a Binance failure so the domain layer can decide on an
// HTTP status without knowing individual Binance error codes.
type ErrKind int

const (
	// ErrKindNetwork means the request never got a well-formed response:
	// a transport failure or a timeout. The outcome is unknown.
	ErrKindNetwork ErrKind = iota
	// ErrKindAuth means the API key, its permissions, its IP allowlist, or the
	// signature was rejected. The request was not executed.
	ErrKindAuth
	// ErrKindRateLimit means a request or weight limit was hit, or the IP is
	// banned (HTTP 418). The request was not executed.
	ErrKindRateLimit
	// ErrKindRejected means Binance understood the request and declined it on
	// business grounds. The request was not executed.
	ErrKindRejected
	// ErrKindServer means Binance returned 5xx. The request may or may not have
	// been executed.
	ErrKindServer
)

func (k ErrKind) String() string {
	switch k {
	case ErrKindNetwork:
		return "network"
	case ErrKindAuth:
		return "auth"
	case ErrKindRateLimit:
		return "rate_limit"
	case ErrKindRejected:
		return "rejected"
	case ErrKindServer:
		return "server"
	default:
		return "unknown"
	}
}

// APIError is a Binance error response. Code and Msg come from Binance's
// {"code":-1022,"msg":"..."} body; Code is 0 when the body was not in that form.
type APIError struct {
	HTTPStatus int
	Code       int
	Msg        string
	Kind       ErrKind
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("binance: http %d, code %d, kind %s: %s",
		e.HTTPStatus, e.Code, e.Kind, e.Msg)
}

// Classify maps an HTTP status and Binance error code onto an ErrKind.
func Classify(httpStatus, code int) ErrKind {
	switch code {
	case -1022, -2014, -2015:
		return ErrKindAuth
	case -1003:
		return ErrKindRateLimit
	}

	switch {
	case httpStatus == 418 || httpStatus == 429:
		return ErrKindRateLimit
	case httpStatus >= 500:
		return ErrKindServer
	default:
		return ErrKindRejected
	}
}
