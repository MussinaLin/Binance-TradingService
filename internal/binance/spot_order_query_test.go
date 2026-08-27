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

const queryOrderResponse = `{
  "symbol": "BTCUSDT", "orderId": 28, "orderListId": -1,
  "clientOrderId": "6gCrw2kRUAF9CvJDGP16IP",
  "price": "0.00000000", "origQty": "0.00231000", "executedQty": "0.00231000",
  "cummulativeQuoteQty": "99.98000000", "status": "FILLED", "timeInForce": "GTC",
  "type": "MARKET", "side": "BUY", "stopPrice": "0.00000000",
  "icebergQty": "0.00000000", "time": 1507725176595, "updateTime": 1507725176595,
  "isWorking": true, "workingTime": 1507725176595,
  "origQuoteOrderQty": "100.000000", "selfTradePreventionMode": "NONE"
}`

func TestQueryOrderByClientOrderID(t *testing.T) {
	var gotPath string
	var gotQuery url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotQuery = r.URL.Query()
		w.Write([]byte(queryOrderResponse))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	rec, err := c.QueryOrder(context.Background(), QueryOrderRequest{
		Symbol:            "BTCUSDT",
		OrigClientOrderID: "6gCrw2kRUAF9CvJDGP16IP",
	})
	require.NoError(t, err)

	assert.Equal(t, "/api/v3/order", gotPath)
	assert.Equal(t, "BTCUSDT", gotQuery.Get("symbol"))
	assert.Equal(t, "6gCrw2kRUAF9CvJDGP16IP", gotQuery.Get("origClientOrderId"))
	// Only one identifier may be sent.
	_, present := gotQuery["orderId"]
	assert.False(t, present, "orderId must not be sent when unset")
	assert.NotEmpty(t, gotQuery.Get("signature"))

	assert.Equal(t, int64(28), rec.OrderID)
	assert.Equal(t, "FILLED", rec.Status)
	assert.Equal(t, "0.00231000", rec.ExecutedQty)
	assert.Equal(t, "99.98000000", rec.CummulativeQuoteQty)
	assert.Equal(t, int64(1507725176595), rec.Time)
	assert.True(t, rec.IsWorking)
}

func TestQueryOrderByOrderID(t *testing.T) {
	var gotQuery url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(queryOrderResponse))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	id := int64(28)
	_, err := c.QueryOrder(context.Background(), QueryOrderRequest{Symbol: "BTCUSDT", OrderID: &id})
	require.NoError(t, err)

	assert.Equal(t, "28", gotQuery.Get("orderId"))
	_, present := gotQuery["origClientOrderId"]
	assert.False(t, present, "origClientOrderId must not be sent when unset")
}

func TestQueryOrderRetriesOnServerError(t *testing.T) {
	var calls atomic.Int32

	// The opposite of NewOrder: a read is safe to repeat, and this is the call
	// that resolves an unknown outcome, so it must survive a transient 500.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) == 1 {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"code":-1000,"msg":"An unknown error occurred"}`))
			return
		}
		w.Write([]byte(queryOrderResponse))
	}))
	defer srv.Close()

	c := New(srv.URL, "key", "secret", WithMaxRetries(3), WithBackoff(0), WithLogger(discardLogger()))

	rec, err := c.QueryOrder(context.Background(), QueryOrderRequest{
		Symbol: "BTCUSDT", OrigClientOrderID: "6gCrw2kRUAF9CvJDGP16IP",
	})
	require.NoError(t, err)

	assert.Equal(t, int32(2), calls.Load())
	assert.Equal(t, int64(28), rec.OrderID)
}

func TestQueryOrderClassifiesUnknownOrder(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-2013,"msg":"Order does not exist."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.QueryOrder(context.Background(), QueryOrderRequest{
		Symbol: "BTCUSDT", OrigClientOrderID: "nope",
	})

	var apiErr *APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, -2013, apiErr.Code)
	assert.Equal(t, ErrKindRejected, apiErr.Kind)
}
