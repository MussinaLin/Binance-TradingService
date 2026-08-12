package binance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intPtr(v int) *int    { return &v }
func boolPtr(v bool) *bool { return &v }

func TestWithdrawApplySendsAllParameters(t *testing.T) {
	var gotPath string
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(`{"id":"7213fea8e94b4a5593d507237e5a555b"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	resp, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin:               "USDT",
		Network:            "ETH",
		Address:            "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		AddressTag:         "101764890",
		Amount:             "8.91000000",
		WithdrawOrderID:    "abc123",
		Name:               "treasury wallet",
		WalletType:         intPtr(1),
		TransactionFeeFlag: boolPtr(true),
	})
	require.NoError(t, err)

	assert.Equal(t, "7213fea8e94b4a5593d507237e5a555b", resp.ID)
	assert.Equal(t, "/sapi/v1/capital/withdraw/apply", gotPath)
	assert.Equal(t, "USDT", gotForm.Get("coin"))
	assert.Equal(t, "ETH", gotForm.Get("network"))
	assert.Equal(t, "0x94df8b352de7f46f64b01d3666bf6e936e44ce60", gotForm.Get("address"))
	assert.Equal(t, "101764890", gotForm.Get("addressTag"))
	assert.Equal(t, "8.91000000", gotForm.Get("amount"))
	assert.Equal(t, "abc123", gotForm.Get("withdrawOrderId"))
	assert.Equal(t, "treasury wallet", gotForm.Get("name"))
	assert.Equal(t, "1", gotForm.Get("walletType"))
	assert.Equal(t, "true", gotForm.Get("transactionFeeFlag"))
	assert.NotEmpty(t, gotForm.Get("signature"))
}

func TestWithdrawApplyOmitsEmptyOptionalParameters(t *testing.T) {
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(`{"id":"x"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin:    "BTC",
		Network: "BTC",
		Address: "bc1qexample",
		Amount:  "0.01",
	})
	require.NoError(t, err)

	// Sending an empty addressTag or a zero walletType would change Binance's
	// behaviour, so absent optional fields must not be transmitted at all.
	for _, key := range []string{"addressTag", "withdrawOrderId", "name", "walletType", "transactionFeeFlag"} {
		_, present := gotForm[key]
		assert.False(t, present, "expected %s to be absent", key)
	}
}

// The single most important behavioural guarantee in the service.
func TestWithdrawApplyIsNeverRetried(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(5))

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin: "USDT", Network: "ETH", Address: "0xabc", Amount: "1",
	})
	require.Error(t, err)

	assert.Equal(t, int32(1), atomic.LoadInt32(&calls),
		"a withdrawal timeout cannot be distinguished from a delivered request")
}

func TestWithdrawApplyReturnsClassifiedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-4026,"msg":"Insufficient balance."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin: "USDT", Network: "ETH", Address: "0xabc", Amount: "1",
	})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, ErrKindRejected, apiErr.Kind)
	assert.Equal(t, -4026, apiErr.Code)
}
