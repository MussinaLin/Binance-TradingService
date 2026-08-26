//go:build testnet

// These tests place real orders against Binance's spot testnet, where funds are
// virtual and cannot be transferred in or out. They exist to answer one
// question: does our signing, parameter encoding, and response decoding actually
// work against a real Binance server?
//
// Run with: make test-testnet
//
// SAFETY: this file must never be able to reach the production API. Unlike the
// capital endpoints -- Binance's testnet does not serve /sapi/*, which is why
// live_test.go can only send requests guaranteed to be rejected -- spot trading
// does have a sandbox, and this file requires it. The base URL is asserted to be
// a testnet URL before anything is sent, and the credentials come from
// BINANCE_TESTNET_* variables that are distinct from the production ones. Do not
// relax either guard.
package binance

import (
	"context"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// testnetQuoteOrderQty is the amount of quote asset each test order spends. It
// sits above the testnet's MIN_NOTIONAL for BTCUSDT with room to spare.
// quoteOrderQty is used rather than quantity so the spend is bounded by a fixed
// number no matter what price the testnet is simulating.
const testnetQuoteOrderQty = "200"

// testnetSellQuoteOrderQty is deliberately smaller than testnetQuoteOrderQty.
// A BUY spending X quote receives slightly less than X worth of base once the
// commission is taken, so selling back the full X can fail with -2010 on an
// otherwise clean run. Selling less than was bought keeps the test independent
// of the fee schedule.
const testnetSellQuoteOrderQty = "100"

const testnetSymbol = "BTCUSDT"

func testnetClient(t *testing.T) *Client {
	t.Helper()

	key := os.Getenv("BINANCE_TESTNET_API_KEY")
	secret := os.Getenv("BINANCE_TESTNET_API_SECRET")
	if key == "" || secret == "" {
		t.Skip("BINANCE_TESTNET_API_KEY and BINANCE_TESTNET_API_SECRET are not set; skipping testnet test")
	}

	baseURL := os.Getenv("BINANCE_TESTNET_BASE_URL")
	if baseURL == "" {
		baseURL = "https://testnet.binance.vision"
	}

	// The safety gate. This file places orders that succeed, so it must be
	// impossible to point it at production by setting one environment variable.
	if !strings.Contains(baseURL, "testnet") {
		t.Fatalf("refusing to run: %q is not a testnet URL, and this test places real orders", baseURL)
	}

	c := New(baseURL, key, secret,
		WithHTTPClient(&http.Client{Timeout: 20 * time.Second}),
		WithRecvWindow(10000), // a generous window; a test runner's clock may drift
	)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, c.SyncTime(ctx), "clock sync against the testnet failed")

	return c
}

func testnetContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func TestTestnetMarketBuyAndQueryBack(t *testing.T) {
	c := testnetClient(t)
	ctx, cancel := testnetContext(t)
	defer cancel()

	clientOrderID := strings.ReplaceAll(uuid.NewString(), "-", "")

	resp, err := c.NewOrder(ctx, NewOrderRequest{
		Symbol:           testnetSymbol,
		Side:             "BUY",
		Type:             "MARKET",
		QuoteOrderQty:    testnetQuoteOrderQty,
		NewClientOrderID: clientOrderID,
	})
	require.NoError(t, err, "placing a market order on the testnet failed")

	assert.Equal(t, testnetSymbol, resp.Symbol)
	assert.NotZero(t, resp.OrderID)
	assert.Equal(t, clientOrderID, resp.ClientOrderID)
	assert.Equal(t, "MARKET", resp.Type)
	assert.Equal(t, "BUY", resp.Side)
	assert.NotZero(t, resp.TransactTime)

	// A market order is terminal at submission, so it must come back filled and
	// with execution figures already populated. A momentarily thin simulated book
	// could theoretically leave it PARTIALLY_FILLED; if that ever happens, check
	// the book depth rather than suspecting our client.
	assert.Equal(t, "FILLED", resp.Status)
	assert.NotEmpty(t, resp.ExecutedQty)
	assert.NotEmpty(t, resp.CummulativeQuoteQty)

	// The whole reason newOrderRespType=FULL is sent explicitly: this array is
	// the only durable source of commission and execution prices.
	require.NotEmpty(t, resp.Fills, "FULL response must carry fills")
	assert.NotEmpty(t, resp.Fills[0].Price)
	assert.NotEmpty(t, resp.Fills[0].Qty)
	assert.NotEmpty(t, resp.Fills[0].CommissionAsset)
	assert.NotZero(t, resp.Fills[0].TradeID)

	// The recovery path: look the order up by our own client order id, which is
	// what resolves a placement whose response we never received. If this query
	// ever proves flaky, query-path lag right after placement is the first thing
	// to check, before suspecting the client.
	queried, err := c.QueryOrder(ctx, QueryOrderRequest{
		Symbol:            testnetSymbol,
		OrigClientOrderID: clientOrderID,
	})
	require.NoError(t, err)

	assert.Equal(t, resp.OrderID, queried.OrderID)
	assert.Equal(t, clientOrderID, queried.ClientOrderID)
	assert.Equal(t, "FILLED", queried.Status)
	assert.Equal(t, resp.ExecutedQty, queried.ExecutedQty)
	assert.Equal(t, resp.CummulativeQuoteQty, queried.CummulativeQuoteQty)
}

func TestTestnetQueryOrderByOrderID(t *testing.T) {
	c := testnetClient(t)
	ctx, cancel := testnetContext(t)
	defer cancel()

	// This test funds itself deliberately so it can run independently, under
	// -run, or under -shuffle without depending on another test having run first.
	buyClientOrderID := strings.ReplaceAll(uuid.NewString(), "-", "")
	_, err := c.NewOrder(ctx, NewOrderRequest{
		Symbol:           testnetSymbol,
		Side:             "BUY",
		Type:             "MARKET",
		QuoteOrderQty:    testnetQuoteOrderQty,
		NewClientOrderID: buyClientOrderID,
	})
	require.NoError(t, err, "funding buy order failed")

	sellClientOrderID := strings.ReplaceAll(uuid.NewString(), "-", "")
	resp, err := c.NewOrder(ctx, NewOrderRequest{
		Symbol:           testnetSymbol,
		Side:             "SELL",
		Type:             "MARKET",
		QuoteOrderQty:    testnetSellQuoteOrderQty,
		NewClientOrderID: sellClientOrderID,
	})
	require.NoError(t, err)

	queried, err := c.QueryOrder(ctx, QueryOrderRequest{
		Symbol:  testnetSymbol,
		OrderID: &resp.OrderID,
	})
	require.NoError(t, err)

	assert.Equal(t, resp.OrderID, queried.OrderID)
	assert.Equal(t, "SELL", queried.Side)
}

func TestTestnetRejectsUnknownOrder(t *testing.T) {
	c := testnetClient(t)
	ctx, cancel := testnetContext(t)
	defer cancel()

	_, err := c.QueryOrder(ctx, QueryOrderRequest{
		Symbol:            testnetSymbol,
		OrigClientOrderID: "definitely-not-a-real-order-" + strings.ReplaceAll(uuid.NewString(), "-", ""),
	})

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	// -2013 "Order does not exist." Binance answered and declined, so this must
	// classify as a rejection rather than an outage.
	assert.Equal(t, -2013, apiErr.Code)
	assert.Equal(t, ErrKindRejected, apiErr.Kind)
}
