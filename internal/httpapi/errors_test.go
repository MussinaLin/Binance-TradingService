package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

func TestStatusForError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{
			name:       "validation error",
			err:        wallet.ValidationError{Field: "coin", Message: "is required"},
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "wrapped validation error",
			err:        fmt.Errorf("submitting: %w", wallet.ValidationError{Field: "amount", Message: "bad"}),
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "duplicate client order id",
			err:        fmt.Errorf("%w: abc", wallet.ErrDuplicateClientOrderID),
			wantStatus: http.StatusConflict,
			wantCode:   "duplicate_client_order_id",
		},
		{
			name:       "not found",
			err:        fmt.Errorf("%w: abc", wallet.ErrNotFound),
			wantStatus: http.StatusNotFound,
			wantCode:   "not_found",
		},
		{
			name:       "binance business rejection",
			err:        &binance.APIError{HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "upstream_rejected",
		},
		{
			name:       "binance auth failure is not the caller's fault",
			err:        &binance.APIError{HTTPStatus: 401, Code: -2015, Msg: "bad key", Kind: binance.ErrKindAuth},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_error",
		},
		{
			name:       "rate limited",
			err:        &binance.APIError{HTTPStatus: 429, Code: -1003, Kind: binance.ErrKindRateLimit},
			wantStatus: http.StatusTooManyRequests,
			wantCode:   "rate_limited",
		},
		{
			name:       "binance server error",
			err:        &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_error",
		},
		{
			name:       "network failure means the outcome is unknown",
			err:        &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded"},
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   "upstream_timeout",
		},
		{
			name:       "anything else is our fault",
			err:        errors.New("boom"),
			wantStatus: http.StatusInternalServerError,
			wantCode:   "internal_error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, code := statusForError(tc.err)
			assert.Equal(t, tc.wantStatus, status)
			assert.Equal(t, tc.wantCode, code)
		})
	}
}

func TestRespondErrorWritesEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, wallet.ValidationError{Field: "network", Message: "is required"})

	assert.Equal(t, http.StatusBadRequest, rec.Code)

	var body struct {
		Error struct {
			Code        string `json:"code"`
			Message     string `json:"message"`
			BinanceCode *int   `json:"binance_code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, "invalid_request", body.Error.Code)
	assert.Contains(t, body.Error.Message, "network")
	assert.Nil(t, body.Error.BinanceCode)
}

func TestRespondErrorIncludesBinanceCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{
		HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected,
	})

	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)

	var body struct {
		Error struct {
			Code        string `json:"code"`
			Message     string `json:"message"`
			BinanceCode *int   `json:"binance_code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, "upstream_rejected", body.Error.Code)
	assert.Equal(t, "Insufficient balance.", body.Error.Message)
	require.NotNil(t, body.Error.BinanceCode)
	assert.Equal(t, -4026, *body.Error.BinanceCode)
}

func TestRespondErrorSetsRetryAfterOnRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{
		HTTPStatus: 429, Code: -1003, Kind: binance.ErrKindRateLimit, RetryAfter: 30_000_000_000,
	})

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "30", rec.Header().Get("Retry-After"))
}

// An internal error must not leak its detail to the caller; the log keeps it.
func TestRespondErrorHidesInternalDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, errors.New("pq: password authentication failed for user \"binance\""))

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "password")
	assert.Contains(t, rec.Body.String(), "internal_error")
}
