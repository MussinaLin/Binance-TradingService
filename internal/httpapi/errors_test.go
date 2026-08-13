package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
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

	var body struct {
		Error struct {
			ClientOrderID     string `json:"client_order_id"`
			BinanceWithdrawID string `json:"binance_withdraw_id"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Empty(t, body.Error.ClientOrderID, "an ordinary internal error carries no reconciliation handles")
	assert.Empty(t, body.Error.BinanceWithdrawID)
}

// A timeout before Binance answered carries the client order id -- the only
// handle a caller has, since the service generated it in the common case. Losing
// it makes the README's recovery procedure unreachable.
func TestRespondErrorSurfacesClientOrderIDOnTimeout(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &wallet.SubmitFailure{
		ClientOrderID: "generated-id",
		Err:           &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded"},
	})

	assert.Equal(t, http.StatusGatewayTimeout, rec.Code)

	var body struct {
		Error struct {
			Code              string `json:"code"`
			ClientOrderID     string `json:"client_order_id"`
			BinanceWithdrawID string `json:"binance_withdraw_id"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "upstream_timeout", body.Error.Code)
	assert.Equal(t, "generated-id", body.Error.ClientOrderID)
	assert.Empty(t, body.Error.BinanceWithdrawID)
}

// The worst state this service can reach: Binance accepted the withdrawal, our
// own write failed. It must not look like an ordinary internal error.
func TestRespondErrorSubmittedButUnrecordedCarriesBothIDs(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &wallet.SubmitFailure{
		ClientOrderID:     "generated-id",
		BinanceWithdrawID: "binance-123",
		Err:               errors.New("withdrawal was submitted to binance as binance-123 but recording it failed: connection reset"),
	})

	assert.Equal(t, http.StatusInternalServerError, rec.Code)

	var body struct {
		Error struct {
			Code              string `json:"code"`
			Message           string `json:"message"`
			ClientOrderID     string `json:"client_order_id"`
			BinanceWithdrawID string `json:"binance_withdraw_id"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "submitted_but_unrecorded", body.Error.Code)
	assert.Equal(t, "generated-id", body.Error.ClientOrderID)
	assert.Equal(t, "binance-123", body.Error.BinanceWithdrawID)
	assert.Contains(t, body.Error.Message, "was submitted",
		"the message must state the withdrawal happened, not that it failed")
}

// A network failure's Msg comes from Go's net/http, which for a signed GET wraps
// the full request URL -- including a valid HMAC signature. It must never reach
// a response body.
func TestRespondErrorDoesNotLeakSignedURLOnNetworkFailure(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{
		Kind: binance.ErrKindNetwork,
		Msg: `Get "https://api.binance.com/sapi/v1/capital/deposit/hisrec?coin=USDT&recvWindow=5000&` +
			`timestamp=1700000000000&signature=deadbeefcafebabe0011223344556677": dial tcp: lookup api.binance.com: no such host`,
	})

	assert.Equal(t, http.StatusGatewayTimeout, rec.Code)
	assert.NotContains(t, rec.Body.String(), "signature=")
	assert.NotContains(t, rec.Body.String(), "api.binance.com")
}

// A non-network upstream message is still bounded, in case something unexpected
// (a WAF page, a proxy error page) ever lands in it.
func TestRespondErrorTruncatesLongUpstreamMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{
		HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: strings.Repeat("x", 10_000),
	})

	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.LessOrEqual(t, len(body.Error.Message), maxUpstreamMessageBytes)
}

// An empty upstream message must not render as a blank string in the body.
func TestRespondErrorHandlesEmptyUpstreamMessage(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: ""})

	var body struct {
		Error struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.NotEmpty(t, body.Error.Message)
}

// Spec §7.1 promises the existing record comes back alongside the 409.
func TestRespondErrorDuplicateIncludesExistingRecord(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	existing := submittedWithdrawal()
	respondError(c, &wallet.DuplicateSubmission{ClientOrderID: "abc123", Existing: &existing})

	assert.Equal(t, http.StatusConflict, rec.Code)

	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
		Withdrawal *withdrawalResponse `json:"withdrawal"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "duplicate_client_order_id", body.Error.Code)
	require.NotNil(t, body.Withdrawal)
	require.NotNil(t, body.Withdrawal.ClientOrderID)
	assert.Equal(t, "abc123", *body.Withdrawal.ClientOrderID)
}

// When the original record could not be fetched, the 409 must still come back
// rather than being masked by that secondary failure -- just without the record.
func TestRespondErrorDuplicateWithoutExistingRecordFallsBackCleanly(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &wallet.DuplicateSubmission{ClientOrderID: "abc123"})

	assert.Equal(t, http.StatusConflict, rec.Code)
	assert.NotContains(t, rec.Body.String(), `"withdrawal"`)
}
