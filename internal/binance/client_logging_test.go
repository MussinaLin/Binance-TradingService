package binance

import (
	"bytes"
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// captureLogger returns a logger writing to a buffer, so a test can assert on
// what was traced.
func captureLogger() (*slog.Logger, *bytes.Buffer) {
	var buf bytes.Buffer
	return slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug})), &buf
}

func TestDoLogsRequestAndResponseAroundEverySuccessfulCall(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	logger, buf := captureLogger()
	c := newTestClient(t, srv, WithLogger(logger))

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin: "USDT", Network: "ETH", Address: "0xdeadbeef", Amount: "8.91",
	})
	require.NoError(t, err)

	out := buf.String()
	assert.Contains(t, out, "binance request", "a call must be logged before it is sent")
	assert.Contains(t, out, "binance response", "a call must be logged after it returns")
	assert.Contains(t, out, "path=/sapi/v1/capital/withdraw/apply")
	assert.Contains(t, out, "method=POST")
	assert.Contains(t, out, "attempt=1")
	assert.Contains(t, out, "ok=true")
}

func TestDoLogsEveryAttemptAndTheBackoffBetweenThem(t *testing.T) {
	var calls atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if calls.Add(1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			w.Write([]byte(`{"code":-1000,"msg":"boom"}`))
			return
		}
		w.Write([]byte(`{"serverTime":1}`))
	}))
	defer srv.Close()

	logger, buf := captureLogger()
	c := New(srv.URL, "k", "s", WithHTTPClient(srv.Client()), WithBackoff(0),
		WithMaxRetries(3), WithClock(fixedClock(1)), WithLogger(logger))

	require.NoError(t, c.SyncTime(context.Background()))

	out := buf.String()
	// The retries are the whole reason this logging lives in the transport: a
	// caller sees one method call where three round trips happened.
	assert.Equal(t, 3, strings.Count(out, `msg="binance request"`), "every attempt must be logged")
	assert.Equal(t, 2, strings.Count(out, `msg="binance call failed"`))
	assert.Equal(t, 2, strings.Count(out, `msg="binance retry scheduled"`))
	assert.Contains(t, out, "attempt=3")
	assert.Contains(t, out, "http_status=500")
	assert.Contains(t, out, "binance_code=-1000")
	assert.Contains(t, out, "kind=server")
	assert.Contains(t, out, "transient=true")
}

func TestDoLogsAFailureWithBinanceCodeAndKind(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-2010,"msg":"insufficient balance"}`))
	}))
	defer srv.Close()

	logger, buf := captureLogger()
	c := newTestClient(t, srv, WithLogger(logger))

	_, err := c.NewOrder(context.Background(), NewOrderRequest{
		Symbol: "BTCUSDT", Side: "BUY", Type: "MARKET", QuoteOrderQty: "100",
	})
	require.Error(t, err)

	out := buf.String()
	assert.Contains(t, out, "binance call failed")
	assert.Contains(t, out, "binance_code=-2010")
	assert.Contains(t, out, "kind=rejected")
	assert.Contains(t, out, "transient=false")
	// A rejected order is not retried, so there must be no retry line.
	assert.NotContains(t, out, "binance retry scheduled")
}

// The transport must never put credentials or money-moving parameters into the
// log. Business fields are the domain layer's job; the signature is nobody's.
func TestDoNeverLogsTheSignatureOrTheRequestParameters(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	logger, buf := captureLogger()
	c := newTestClient(t, srv, WithLogger(logger))

	const address = "0x94df8b352de7f46f64b01d3666bf6e936e44ce60"
	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin: "USDT", Network: "ETH", Address: address, Amount: "8.91", WithdrawOrderID: "cid-1",
	})
	require.NoError(t, err)

	out := buf.String()
	assert.NotContains(t, out, "signature", "the HMAC signature is authentication material and must never be logged")
	assert.NotContains(t, out, address, "the transport must not log request parameters; the domain logs business fields")
	assert.NotContains(t, out, "8.91")
	assert.NotContains(t, out, "recvWindow")
}

// A signed GET carries its parameters -- signature included -- in the URL query
// string. That must not reach the log even on the failure path, where an error's
// own text embeds the request URL.
func TestDoDoesNotLeakASignedGETQueryStringOnFailure(t *testing.T) {
	logger, buf := captureLogger()
	// An unroutable address, so net/http produces a transport error whose text
	// wraps the full request URL.
	c := New("http://127.0.0.1:1", "k", "supersecret",
		WithBackoff(0), WithMaxRetries(1), WithClock(fixedClock(1)), WithLogger(logger))

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{Coin: "BTC"})
	require.Error(t, err)

	out := buf.String()
	assert.Contains(t, out, "binance call failed")
	assert.NotContains(t, out, "signature=", "a transport error's text embeds the signed query string; it must be kept out of the log")
}
