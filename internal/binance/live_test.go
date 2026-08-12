//go:build live

// These tests call the real Binance API. They exist to answer one question:
// does our signing, routing, and API-key permission set actually work?
//
// Run with: make test-live
//
// SAFETY: no test here may move funds. The read endpoints are safe by nature.
// The withdraw endpoint is exercised only with a request Binance is guaranteed
// to reject before it does anything, and the assertion is about WHICH error
// comes back. Never change this file to send a withdrawal that could succeed:
// Binance's spot testnet does not serve /sapi/* endpoints, so there is no
// sandbox — a valid withdrawal request here moves real money.
package binance

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func liveClient(t *testing.T) *Client {
	t.Helper()

	key := os.Getenv("BINANCE_API_KEY")
	secret := os.Getenv("BINANCE_API_SECRET")
	if key == "" || secret == "" {
		t.Skip("BINANCE_API_KEY and BINANCE_API_SECRET are not set; skipping live test")
	}

	baseURL := os.Getenv("BINANCE_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.binance.com"
	}

	c := New(baseURL, key, secret,
		WithHTTPClient(&http.Client{Timeout: 20 * time.Second}),
		WithRecvWindow(10000), // a generous window; a live runner's clock may drift
	)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, c.SyncTime(ctx), "clock sync against Binance failed")

	return c
}

func liveContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func TestLiveDepositHistory(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := liveContext(t)
	defer cancel()

	records, err := c.DepositHistory(ctx, DepositHistoryQuery{Limit: intPtr(10)})
	require.NoError(t, err, "deposit history call failed")

	// An account with no deposits in the last 90 days legitimately returns an
	// empty list, so the assertion is about reachability and decoding, not count.
	assert.NotNil(t, records)
	t.Logf("deposit history returned %d record(s)", len(records))

	for _, rec := range records {
		assert.NotEmpty(t, rec.Coin)
		assert.NotEmpty(t, rec.Amount)
		if rec.InsertTime > 0 {
			assert.False(t, FromUnixMillis(rec.InsertTime).IsZero())
		}
	}
}

func TestLiveWithdrawHistory(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := liveContext(t)
	defer cancel()

	records, err := c.WithdrawHistory(ctx, WithdrawHistoryQuery{Limit: intPtr(10)})
	require.NoError(t, err, "withdraw history call failed")

	assert.NotNil(t, records)
	t.Logf("withdraw history returned %d record(s)", len(records))

	for _, rec := range records {
		assert.NotEmpty(t, rec.Coin)
		assert.NotEmpty(t, rec.Amount)
		if rec.ApplyTime != "" {
			_, err := ParseTime(rec.ApplyTime)
			assert.NoError(t, err, "applyTime %q did not parse", rec.ApplyTime)
		}
	}
}

// TestLiveWithdrawApplyIsReachableAndAuthorised verifies the withdraw endpoint
// without moving funds.
//
// The request uses a coin that cannot exist, so Binance rejects it during
// parameter validation. The point is which error comes back:
//
//   - a parameter-level rejection means the request was signed correctly, hit
//     the right route, and passed the API key's permission and IP checks —
//     everything this test can prove without a real withdrawal
//   - an auth error (-1022 bad signature, -2015 bad key/permissions/IP) means
//     the integration is genuinely broken
func TestLiveWithdrawApplyIsReachableAndAuthorised(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := liveContext(t)
	defer cancel()

	_, err := c.WithdrawApply(ctx, WithdrawRequest{
		// A coin symbol Binance cannot have listed.
		Coin:    "ZZZZZZNOTACOIN",
		Network: "ZZZZZZNOTANETWORK",
		Address: "0x0000000000000000000000000000000000000000",
		Amount:  "0.00000001",
	})

	require.Error(t, err, "Binance accepted a withdrawal for a nonexistent coin, which should be impossible")

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr), "expected a Binance APIError, got %T: %v", err, err)

	t.Logf("Binance rejected as expected: http=%d code=%d kind=%s msg=%s",
		apiErr.HTTPStatus, apiErr.Code, apiErr.Kind, apiErr.Msg)

	assert.NotEqual(t, -1022, apiErr.Code, "signature was rejected: the signing implementation is broken")
	assert.NotEqual(t, -2015, apiErr.Code,
		"API key, its withdrawal permission, or its IP allowlist was rejected")
	assert.NotEqual(t, -2014, apiErr.Code, "API key format was rejected")
	assert.NotEqual(t, ErrKindAuth, apiErr.Kind, "the failure was authentication, not parameter validation")

	assert.Equal(t, ErrKindRejected, apiErr.Kind,
		"expected a business-level rejection, which proves signing and permissions are correct")
}
