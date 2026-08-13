package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// fakeWalletService records what the handlers asked for and returns scripted
// results, so the tests cover translation and validation only.
type fakeWalletService struct {
	submitCalls []wallet.SubmitWithdrawal
	submitResp  wallet.Withdrawal
	submitErr   error

	listWithdrawalsCalls []wallet.WithdrawalQuery
	listWithdrawalsResp  []wallet.Withdrawal
	listWithdrawalsErr   error

	getWithdrawalIDs  []string
	getWithdrawalResp wallet.Withdrawal
	getWithdrawalErr  error

	listRequestsCalls []wallet.WithdrawalRequestQuery
	listRequestsResp  []wallet.Withdrawal
	listRequestsErr   error

	getRequestIDs  []string
	getRequestResp wallet.Withdrawal
	getRequestErr  error

	listDepositsCalls []wallet.DepositQuery
	listDepositsResp  []wallet.Deposit
	listDepositsErr   error
}

func (f *fakeWalletService) SubmitWithdrawal(_ context.Context, in wallet.SubmitWithdrawal) (wallet.Withdrawal, error) {
	f.submitCalls = append(f.submitCalls, in)
	return f.submitResp, f.submitErr
}

func (f *fakeWalletService) ListWithdrawals(_ context.Context, q wallet.WithdrawalQuery) ([]wallet.Withdrawal, error) {
	f.listWithdrawalsCalls = append(f.listWithdrawalsCalls, q)
	return f.listWithdrawalsResp, f.listWithdrawalsErr
}

func (f *fakeWalletService) GetWithdrawal(_ context.Context, id string) (wallet.Withdrawal, error) {
	f.getWithdrawalIDs = append(f.getWithdrawalIDs, id)
	return f.getWithdrawalResp, f.getWithdrawalErr
}

func (f *fakeWalletService) ListWithdrawalRequests(_ context.Context, q wallet.WithdrawalRequestQuery) ([]wallet.Withdrawal, error) {
	f.listRequestsCalls = append(f.listRequestsCalls, q)
	return f.listRequestsResp, f.listRequestsErr
}

func (f *fakeWalletService) GetWithdrawalRequest(_ context.Context, id string) (wallet.Withdrawal, error) {
	f.getRequestIDs = append(f.getRequestIDs, id)
	return f.getRequestResp, f.getRequestErr
}

func (f *fakeWalletService) ListDeposits(_ context.Context, q wallet.DepositQuery) ([]wallet.Deposit, error) {
	f.listDepositsCalls = append(f.listDepositsCalls, q)
	return f.listDepositsResp, f.listDepositsErr
}

func doJSON(t *testing.T, svc WalletService, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	router := newTestRouter(t, svc, fakePinger{})

	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func submittedWithdrawal() wallet.Withdrawal {
	clientOrderID := "abc123"
	binanceID := "binance-1"
	state := wallet.SubmitStateSubmitted
	status := wallet.WithdrawStatusProcessing
	code := 4
	network := "ETH"
	fee := decimal.RequireFromString("0.004")
	applyTime := time.Date(2026, 8, 12, 9, 14, 0, 0, time.UTC)
	createdAt := time.Date(2026, 8, 12, 9, 13, 0, 0, time.UTC)

	return wallet.Withdrawal{
		ClientOrderID:     &clientOrderID,
		BinanceWithdrawID: &binanceID,
		SubmitState:       &state,
		Status:            &status,
		StatusCode:        &code,
		Coin:              "USDT",
		Network:           &network,
		Address:           "0x94df",
		Amount:            decimal.RequireFromString("8.91"),
		TransactionFee:    &fee,
		ApplyTime:         &applyTime,
		CreatedAt:         &createdAt,
	}
}

func TestSubmitWithdrawalReturns201AndTranslatesTheBody(t *testing.T) {
	svc := &fakeWalletService{submitResp: submittedWithdrawal()}

	rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals", `{
	  "coin": "USDT",
	  "network": "ETH",
	  "address": "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
	  "amount": "8.91",
	  "address_tag": "101764890",
	  "client_order_id": "abc123",
	  "name": "treasury",
	  "wallet_type": 1,
	  "transaction_fee_flag": true
	}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	require.Len(t, svc.submitCalls, 1)
	sent := svc.submitCalls[0]
	assert.Equal(t, "USDT", sent.Coin)
	assert.Equal(t, "ETH", sent.Network)
	assert.True(t, decimal.RequireFromString("8.91").Equal(sent.Amount))
	assert.Equal(t, "101764890", sent.AddressTag)
	assert.Equal(t, "abc123", sent.ClientOrderID)
	assert.Equal(t, "treasury", sent.Name)
	require.NotNil(t, sent.WalletType)
	assert.Equal(t, 1, *sent.WalletType)
	require.NotNil(t, sent.TransactionFeeFlag)
	assert.True(t, *sent.TransactionFeeFlag)

	var body withdrawalResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "8.91", body.Amount, "the amount is a string, never a JSON number")
	require.NotNil(t, body.TransactionFee)
	assert.Equal(t, "0.004", *body.TransactionFee)
	require.NotNil(t, body.ApplyTime)
	assert.Equal(t, "2026-08-12T09:14:00Z", *body.ApplyTime, "times are RFC3339 UTC")
	require.NotNil(t, body.SubmitState)
	assert.Equal(t, "submitted", *body.SubmitState)
	require.NotNil(t, body.Status)
	assert.Equal(t, "processing", *body.Status)
}

func TestSubmitWithdrawalRejectsMissingFields(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"no coin", `{"network":"ETH","address":"0xa","amount":"1"}`},
		{"no network", `{"coin":"USDT","address":"0xa","amount":"1"}`},
		{"no address", `{"coin":"USDT","network":"ETH","amount":"1"}`},
		{"no amount", `{"coin":"USDT","network":"ETH","address":"0xa"}`},
		{"empty body", `{}`},
		{"malformed json", `{"coin":`},
		{"wallet type out of range", `{"coin":"USDT","network":"ETH","address":"0xa","amount":"1","wallet_type":2}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeWalletService{}

			rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals", tc.body)

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "invalid_request")
			assert.Empty(t, svc.submitCalls, "an invalid body must not reach the service")
		})
	}
}

// An unknown field must never be silently dropped. addressTag instead of
// address_tag is the case that matters most: on XRP, XLM, EOS, ATOM and
// BNB-BEP2, a withdrawal submitted with no destination tag is routinely
// unrecoverable fund loss.
func TestSubmitWithdrawalRejectsUnknownFields(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals",
		`{"coin":"XRP","network":"XRP","address":"rEb8TK3gBgk5auZkwc6sHnwrGVJH8DuaLh","amount":"1","addressTag":"123"}`)

	require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
	assert.Contains(t, rec.Body.String(), "invalid_request")
	assert.Empty(t, svc.submitCalls, "a request with an unknown field must never reach the service")
}

func TestSubmitWithdrawalRejectsNonNumericAmount(t *testing.T) {
	for _, amount := range []string{`"abc"`, `"1.2.3"`, `""`} {
		svc := &fakeWalletService{}
		body := fmt.Sprintf(`{"coin":"USDT","network":"ETH","address":"0xa","amount":%s}`, amount)

		rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals", body)

		require.Equal(t, http.StatusBadRequest, rec.Code, "amount %s", amount)
		assert.Empty(t, svc.submitCalls)
	}
}

// A JSON number for amount is rejected rather than silently coerced, because
// float parsing is exactly the precision loss this API is designed to avoid.
func TestSubmitWithdrawalRejectsNumericAmount(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals",
		`{"coin":"USDT","network":"ETH","address":"0xa","amount":8.91}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.submitCalls)
}

func TestSubmitWithdrawalMapsServiceErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"duplicate", fmt.Errorf("%w: abc", wallet.ErrDuplicateClientOrderID), http.StatusConflict, "duplicate_client_order_id"},
		{"validation", wallet.ValidationError{Field: "amount", Message: "must be greater than zero"}, http.StatusBadRequest, "invalid_request"},
		{"binance rejection", &binance.APIError{HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected}, http.StatusUnprocessableEntity, "upstream_rejected"},
		{"timeout", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "deadline exceeded"}, http.StatusGatewayTimeout, "upstream_timeout"},
		{"binance 5xx", &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer}, http.StatusBadGateway, "upstream_error"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeWalletService{submitErr: tc.err}

			rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals",
				`{"coin":"USDT","network":"ETH","address":"0xa","amount":"1"}`)

			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.wantCode)
		})
	}
}

func TestListWithdrawalsTranslatesQueryParameters(t *testing.T) {
	svc := &fakeWalletService{listWithdrawalsResp: []wallet.Withdrawal{submittedWithdrawal()}}

	rec := doJSON(t, svc, http.MethodGet,
		"/v1/withdrawals?coin=usdt&status=completed&client_order_id=abc123"+
			"&start_time=2026-08-10T00:00:00Z&end_time=2026-08-12T00:00:00Z&offset=10&limit=50", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Len(t, svc.listWithdrawalsCalls, 1)
	q := svc.listWithdrawalsCalls[0]
	assert.Equal(t, "usdt", q.Coin, "normalisation is the domain's job, not the handler's")
	require.NotNil(t, q.Status)
	assert.Equal(t, wallet.WithdrawStatusCompleted, *q.Status)
	assert.Equal(t, "abc123", q.ClientOrderID)
	require.NotNil(t, q.StartTime)
	assert.Equal(t, time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC), q.StartTime.UTC())
	require.NotNil(t, q.EndTime)
	assert.Equal(t, 10, q.Offset)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 50, *q.Limit)

	var body struct {
		Items  []withdrawalResponse `json:"items"`
		Offset int                  `json:"offset"`
		Limit  int                  `json:"limit"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Len(t, body.Items, 1)
	assert.Equal(t, 10, body.Offset)
	assert.Equal(t, 50, body.Limit)
}

func TestListWithdrawalsWithNoParameters(t *testing.T) {
	svc := &fakeWalletService{listWithdrawalsResp: []wallet.Withdrawal{}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals", "")

	require.Equal(t, http.StatusOK, rec.Code)

	q := svc.listWithdrawalsCalls[0]
	assert.Nil(t, q.Status)
	assert.Nil(t, q.StartTime)
	assert.Nil(t, q.EndTime)
	assert.Nil(t, q.Limit)
	assert.Equal(t, 0, q.Offset)

	// An empty result is an empty array, never null: callers should not need to
	// handle both.
	assert.Contains(t, rec.Body.String(), `"items":[]`)
}

func TestListWithdrawalsRejectsMalformedParameters(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{"bad time format", "start_time=2026-08-10&end_time=2026-08-12T00:00:00Z"},
		{"unix millis instead of rfc3339", "start_time=1700000000000&end_time=1700086400000"},
		{"non numeric offset", "offset=abc"},
		{"non numeric limit", "limit=many"},
		{"unknown status", "status=teleported"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeWalletService{}

			rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals?"+tc.query, "")

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "invalid_request")
			assert.Empty(t, svc.listWithdrawalsCalls)
		})
	}
}

func TestGetWithdrawal(t *testing.T) {
	svc := &fakeWalletService{getWithdrawalResp: submittedWithdrawal()}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals/binance-1", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"binance-1"}, svc.getWithdrawalIDs)

	var body withdrawalResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.NotNil(t, body.BinanceWithdrawID)
	assert.Equal(t, "binance-1", *body.BinanceWithdrawID)
}

func TestGetWithdrawalReturns404(t *testing.T) {
	svc := &fakeWalletService{getWithdrawalErr: fmt.Errorf("%w: nope", wallet.ErrNotFound)}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals/nope", "")

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "not_found")
}

func TestListWithdrawalRequestsTranslatesSubmitState(t *testing.T) {
	svc := &fakeWalletService{listRequestsResp: []wallet.Withdrawal{submittedWithdrawal()}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests?submit_state=pending&coin=USDT&limit=5", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	q := svc.listRequestsCalls[0]
	require.NotNil(t, q.SubmitState)
	assert.Equal(t, wallet.SubmitStatePending, *q.SubmitState)
	assert.Equal(t, "USDT", q.Coin)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 5, *q.Limit)
}

func TestListWithdrawalRequestsRejectsUnknownSubmitState(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests?submit_state=teleported", "")

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.listRequestsCalls)
}

// The response shape that matters after a timeout: pending, with a null status.
func TestGetWithdrawalRequestRendersPendingAsNullStatus(t *testing.T) {
	clientOrderID := "abc123"
	state := wallet.SubmitStatePending
	network := "ETH"
	createdAt := time.Date(2026, 8, 12, 9, 13, 0, 0, time.UTC)

	svc := &fakeWalletService{getRequestResp: wallet.Withdrawal{
		ClientOrderID: &clientOrderID,
		SubmitState:   &state,
		Coin:          "USDT",
		Network:       &network,
		Address:       "0x94df",
		Amount:        decimal.RequireFromString("8.91"),
		CreatedAt:     &createdAt,
	}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests/abc123", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"abc123"}, svc.getRequestIDs)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, "pending", body["submit_state"])
	assert.Nil(t, body["status"], "a null status is the explicit outcome-unknown signal")
	assert.Nil(t, body["binance_withdraw_id"])
	assert.Contains(t, rec.Body.String(), `"status":null`, "the field is present and null, not omitted")
}

func TestGetWithdrawalRequestReturns404(t *testing.T) {
	svc := &fakeWalletService{getRequestErr: fmt.Errorf("%w: nope", wallet.ErrNotFound)}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests/nope", "")

	assert.Equal(t, http.StatusNotFound, rec.Code)
}
