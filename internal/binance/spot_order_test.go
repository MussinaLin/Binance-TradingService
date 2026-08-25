package binance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

const fullMarketOrderResponse = `{
  "symbol": "BTCUSDT", "orderId": 28, "orderListId": -1,
  "clientOrderId": "6gCrw2kRUAF9CvJDGP16IP", "transactTime": 1507725176595,
  "price": "0.00000000", "origQty": "0.00231000", "executedQty": "0.00231000",
  "origQuoteOrderQty": "100.000000", "cummulativeQuoteQty": "99.98000000",
  "status": "FILLED", "timeInForce": "GTC", "type": "MARKET", "side": "BUY",
  "workingTime": 1507725176595, "selfTradePreventionMode": "NONE",
  "fills": [
    {"price": "43281.38000000", "qty": "0.00231000",
     "commission": "0.00009990", "commissionAsset": "BNB", "tradeId": 56}
  ]
}`

func TestNewOrderSendsParametersAndDecodesFullResponse(t *testing.T) {
	var gotPath string
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(fullMarketOrderResponse))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	resp, err := c.NewOrder(context.Background(), NewOrderRequest{
		Symbol:           "BTCUSDT",
		Side:             "BUY",
		Type:             "MARKET",
		QuoteOrderQty:    "100",
		NewClientOrderID: "6gCrw2kRUAF9CvJDGP16IP",
	})
	require.NoError(t, err)

	assert.Equal(t, "/api/v3/order", gotPath)
	assert.Equal(t, "BTCUSDT", gotForm.Get("symbol"))
	assert.Equal(t, "BUY", gotForm.Get("side"))
	assert.Equal(t, "MARKET", gotForm.Get("type"))
	assert.Equal(t, "100", gotForm.Get("quoteOrderQty"))
	assert.Equal(t, "6gCrw2kRUAF9CvJDGP16IP", gotForm.Get("newClientOrderId"))
	// Requested explicitly so a change to Binance's default cannot silently
	// remove the fills array.
	assert.Equal(t, "FULL", gotForm.Get("newOrderRespType"))
	assert.NotEmpty(t, gotForm.Get("signature"))

	assert.Equal(t, int64(28), resp.OrderID)
	assert.Equal(t, "FILLED", resp.Status)
	assert.Equal(t, "0.00231000", resp.ExecutedQty)
	// Binance's own misspelling. The struct tag must match it exactly.
	assert.Equal(t, "99.98000000", resp.CummulativeQuoteQty)
	assert.Equal(t, int64(1507725176595), resp.TransactTime)
	require.Len(t, resp.Fills, 1)
	assert.Equal(t, "43281.38000000", resp.Fills[0].Price)
	assert.Equal(t, "0.00009990", resp.Fills[0].Commission)
	assert.Equal(t, "BNB", resp.Fills[0].CommissionAsset)
	assert.Equal(t, int64(56), resp.Fills[0].TradeID)
}

func TestNewOrderOmitsUnsetOptionalParameters(t *testing.T) {
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(fullMarketOrderResponse))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.NewOrder(context.Background(), NewOrderRequest{
		Symbol:   "BTCUSDT",
		Side:     "SELL",
		Type:     "MARKET",
		Quantity: "0.001",
	})
	require.NoError(t, err)

	assert.Equal(t, "0.001", gotForm.Get("quantity"))
	// An empty quoteOrderQty, price, or timeInForce is not the same as an absent
	// one: Binance rejects a MARKET order that carries price or timeInForce.
	for _, absent := range []string{"quoteOrderQty", "price", "timeInForce", "newClientOrderId"} {
		_, present := gotForm[absent]
		assert.False(t, present, "%s must not be sent when unset", absent)
	}
}

func TestNewOrderSendsPriceAndTimeInForceWhenSet(t *testing.T) {
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(fullMarketOrderResponse))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	// Not reachable through the domain today -- trade rejects LIMIT -- but the
	// transport must already carry these so enabling limit orders is a
	// validation change only.
	_, err := c.NewOrder(context.Background(), NewOrderRequest{
		Symbol:      "BTCUSDT",
		Side:        "BUY",
		Type:        "LIMIT",
		Quantity:    "0.001",
		Price:       "40000.00",
		TimeInForce: "GTC",
	})
	require.NoError(t, err)

	assert.Equal(t, "40000.00", gotForm.Get("price"))
	assert.Equal(t, "GTC", gotForm.Get("timeInForce"))
}

func TestNewOrderIsNeverRetried(t *testing.T) {
	var calls atomic.Int32

	// A 500 is the most retryable failure there is: every other request in this
	// client would retry it. This one must not.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
		w.Write([]byte(`{"code":-1000,"msg":"An unknown error occurred"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.NewOrder(context.Background(), NewOrderRequest{
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", QuoteOrderQty: "100",
	})
	require.Error(t, err)

	// Exactly one. A retried order is a duplicate order, and newClientOrderId
	// does not protect against it: Binance rejects a reused id only while the
	// previous order is still open, and a market order is never still open.
	assert.Equal(t, int32(1), calls.Load(), "POST /api/v3/order must never be retried")
}

func TestNewOrderClassifiesRejection(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-2010,"msg":"Account has insufficient balance for requested action."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.NewOrder(context.Background(), NewOrderRequest{
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", QuoteOrderQty: "100",
	})

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, -2010, apiErr.Code)
	// Binance answered and declined, so the order definitively did not execute.
	assert.Equal(t, ErrKindRejected, apiErr.Kind)
}
