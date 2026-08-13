package binance

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name       string
		httpStatus int
		code       int
		want       ErrKind
	}{
		{"bad signature is auth", 401, -1022, ErrKindAuth},
		{"invalid api key is auth", 401, -2015, ErrKindAuth},
		{"invalid listen key is auth", 400, -2014, ErrKindAuth},
		{"invalid api-key id is auth", 422, -2008, ErrKindAuth},
		{"not authorized to execute is auth", 401, -1002, ErrKindAuth},
		{"not found unauthenticated unauthorized is auth", 401, -1099, ErrKindAuth},
		{"timestamp outside recvwindow is auth", 400, -1021, ErrKindAuth},
		{"too many requests code is rate limit", 400, -1003, ErrKindRateLimit},
		{"http 429 is rate limit", 429, -1000, ErrKindRateLimit},
		{"http 418 is rate limit", 418, 0, ErrKindRateLimit},
		{"business rejection is rejected", 400, -1013, ErrKindRejected},
		{"insufficient balance is rejected", 400, -4026, ErrKindRejected},
		{"server error is server", 500, 0, ErrKindServer},
		{"bad gateway is server", 502, 0, ErrKindServer},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Classify(tc.httpStatus, tc.code))
		})
	}
}

func TestAPIErrorMessageCarriesCodeAndMsg(t *testing.T) {
	err := &APIError{HTTPStatus: 400, Code: -1013, Msg: "Invalid quantity.", Kind: ErrKindRejected}

	assert.Contains(t, err.Error(), "-1013")
	assert.Contains(t, err.Error(), "Invalid quantity.")
	assert.Contains(t, err.Error(), "400")
}

func TestAPIErrorRetryAfterIsCarried(t *testing.T) {
	err := &APIError{HTTPStatus: 429, Kind: ErrKindRateLimit, RetryAfter: 30 * time.Second}

	assert.Equal(t, 30*time.Second, err.RetryAfter)
}
