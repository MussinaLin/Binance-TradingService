package binance

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func fixedClock(ms int64) func() time.Time {
	return func() time.Time { return time.UnixMilli(ms).UTC() }
}

// newTestClient wires a Client against a test server with retry backoff removed
// so retry tests do not sleep.
// discardLogger keeps the request/response tracing in do out of test output.
// The tracing itself is covered by TestDoLogsEveryAttemptAndOutcome, which
// installs its own capturing handler.
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func newTestClient(t *testing.T, srv *httptest.Server, opts ...Option) *Client {
	t.Helper()
	base := []Option{
		WithHTTPClient(srv.Client()),
		WithClock(fixedClock(1700000000000)),
		WithBackoff(0),
		WithLogger(discardLogger()),
	}
	return New(srv.URL, "test-key", "test-secret", append(base, opts...)...)
}

func TestDoSignsGETRequestsInQueryString(t *testing.T) {
	var gotQuery url.Values
	var gotAPIKey string
	var gotBody []byte

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		gotAPIKey = r.Header.Get("X-MBX-APIKEY")
		gotBody, _ = io.ReadAll(r.Body)
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithRecvWindow(5000))

	var out struct {
		OK bool `json:"ok"`
	}
	err := c.do(context.Background(), request{
		method: http.MethodGet,
		path:   "/sapi/v1/test",
		params: url.Values{"coin": {"USDT"}},
		signed: true,
	}, &out)
	require.NoError(t, err)
	assert.True(t, out.OK)

	assert.Equal(t, "test-key", gotAPIKey)
	assert.Empty(t, gotBody, "GET must not send a body")
	assert.Equal(t, "USDT", gotQuery.Get("coin"))
	assert.Equal(t, "5000", gotQuery.Get("recvWindow"))
	assert.Equal(t, "1700000000000", gotQuery.Get("timestamp"))

	// The signature must cover exactly the parameters sent, minus itself.
	signature := gotQuery.Get("signature")
	require.NotEmpty(t, signature)
	unsigned := url.Values{}
	for k, v := range gotQuery {
		if k != "signature" {
			unsigned[k] = v
		}
	}
	assert.Equal(t, Sign("test-secret", unsigned.Encode()), signature)
}

func TestDoSignsPOSTRequestsInFormBodyNotURL(t *testing.T) {
	var gotRawQuery string
	var gotForm url.Values
	var gotContentType string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotRawQuery = r.URL.RawQuery
		gotContentType = r.Header.Get("Content-Type")
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(`{"id":"abc"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithRecvWindow(5000))

	var out struct {
		ID string `json:"id"`
	}
	err := c.do(context.Background(), request{
		method: http.MethodPost,
		path:   "/sapi/v1/capital/withdraw/apply",
		params: url.Values{"address": {"0xdeadbeef"}, "amount": {"1.5"}},
		signed: true,
	}, &out)
	require.NoError(t, err)
	assert.Equal(t, "abc", out.ID)

	// The withdrawal address and amount must never appear in the URL, so they
	// cannot leak into a proxy or web-server access log.
	assert.Empty(t, gotRawQuery)
	assert.Equal(t, "application/x-www-form-urlencoded", gotContentType)
	assert.Equal(t, "0xdeadbeef", gotForm.Get("address"))
	assert.Equal(t, "1.5", gotForm.Get("amount"))

	signature := gotForm.Get("signature")
	require.NotEmpty(t, signature)
	unsigned := url.Values{}
	for k, v := range gotForm {
		if k != "signature" {
			unsigned[k] = v
		}
	}
	assert.Equal(t, Sign("test-secret", unsigned.Encode()), signature)
}

func TestDoOmitsRecvWindowAndTimestampWhenUnsigned(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	err := c.do(context.Background(), request{
		method: http.MethodGet,
		path:   "/api/v3/time",
	}, &struct{}{})
	require.NoError(t, err)

	assert.Empty(t, gotQuery.Get("signature"))
	assert.Empty(t, gotQuery.Get("timestamp"))
	assert.Empty(t, gotQuery.Get("recvWindow"))
}

func TestDoMapsBinanceErrorBodyToAPIError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-4026,"msg":"Insufficient balance."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	err := c.do(context.Background(), request{method: http.MethodPost, path: "/x", noRetry: true}, &struct{}{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusBadRequest, apiErr.HTTPStatus)
	assert.Equal(t, -4026, apiErr.Code)
	assert.Equal(t, "Insufficient balance.", apiErr.Msg)
	assert.Equal(t, ErrKindRejected, apiErr.Kind)
}

func TestDoReadsRetryAfterOnRateLimit(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Retry-After", "42")
		w.WriteHeader(http.StatusTooManyRequests)
		w.Write([]byte(`{"code":-1003,"msg":"Too many requests."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	err := c.do(context.Background(), request{method: http.MethodPost, path: "/x", noRetry: true}, &struct{}{})

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, ErrKindRateLimit, apiErr.Kind)
	assert.Equal(t, 42*time.Second, apiErr.RetryAfter)
}

func TestDoHandlesNonJSONErrorBody(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte(`<html>gateway down</html>`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(0))

	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &struct{}{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, http.StatusBadGateway, apiErr.HTTPStatus)
	assert.Equal(t, 0, apiErr.Code, "code stays zero when the body is not Binance JSON")
	assert.Equal(t, ErrKindServer, apiErr.Kind)
	assert.Contains(t, apiErr.Msg, "gateway down")
}

func TestDoRetriesGETOnServerError(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 3 {
			w.WriteHeader(http.StatusInternalServerError)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(3))

	var out struct {
		OK bool `json:"ok"`
	}
	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &out)
	require.NoError(t, err)

	assert.True(t, out.OK)
	assert.Equal(t, int32(3), atomic.LoadInt32(&calls))
}

func TestDoGivesUpAfterMaxRetries(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(3))

	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &struct{}{})
	require.Error(t, err)

	assert.Equal(t, int32(3), atomic.LoadInt32(&calls), "maxRetries is a total attempt budget")
}

// HTTP 418 is an active IP ban lasting minutes to days. Retrying into one draws
// more requests from the banned IP, which can extend it, so it must not be
// treated as transient even though it shares ErrKindRateLimit with 429.
func TestDoDoesNotRetryIPBan(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusTeapot)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(3))

	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &struct{}{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, ErrKindRateLimit, apiErr.Kind, "classification is unchanged; only retry behaviour differs")
	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "418 is an active IP ban; retrying can extend it")
}

// An ordinary rate limit (429) is still retried, unlike a 418 ban.
func TestDoStillRetriesOrdinaryRateLimit(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if atomic.AddInt32(&calls, 1) < 2 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Write([]byte(`{"ok":true}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(3))

	var out struct {
		OK bool `json:"ok"`
	}
	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &out)
	require.NoError(t, err)
	assert.True(t, out.OK)
	assert.Equal(t, int32(2), atomic.LoadInt32(&calls))
}

// A response body must never be read unbounded: a WAF or proxy error page (or
// something worse) must not land whole in memory and then whole inside
// APIError.Msg.
func TestDoLimitsResponseBodySize(t *testing.T) {
	huge := strings.Repeat("a", maxResponseBodyBytes+4096)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
		w.Write([]byte(huge))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(1))

	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &struct{}{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.LessOrEqual(t, len(apiErr.Msg), maxResponseBodyBytes)
}

func TestDoDoesNotRetryRejections(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-1013,"msg":"Invalid quantity."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(3))

	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x"}, &struct{}{})
	require.Error(t, err)

	assert.Equal(t, int32(1), atomic.LoadInt32(&calls), "a business rejection is not transient")
}

// This is the most important guarantee in the package: a request flagged
// noRetry is attempted exactly once even when the failure looks transient,
// because a timeout cannot be distinguished from a delivered withdrawal.
func TestDoNeverRetriesWhenNoRetryIsSet(t *testing.T) {
	for _, tc := range []struct {
		name    string
		handler http.HandlerFunc
	}{
		{"server error", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusInternalServerError)
		}},
		{"rate limit", func(w http.ResponseWriter, r *http.Request) {
			w.WriteHeader(http.StatusTooManyRequests)
			w.Write([]byte(`{"code":-1003,"msg":"Too many requests."}`))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var calls int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				atomic.AddInt32(&calls, 1)
				tc.handler(w, r)
			}))
			defer srv.Close()

			c := newTestClient(t, srv, WithMaxRetries(5))

			err := c.do(context.Background(), request{
				method:  http.MethodPost,
				path:    "/sapi/v1/capital/withdraw/apply",
				noRetry: true,
			}, &struct{}{})
			require.Error(t, err)

			assert.Equal(t, int32(1), atomic.LoadInt32(&calls))
		})
	}
}

func TestDoReturnsNetworkKindWhenTransportFails(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	deadURL := srv.URL // do not shadow the net/url import
	srv.Close()        // nothing is listening now

	c := New(deadURL, "k", "s", WithBackoff(0), WithMaxRetries(1), WithClock(fixedClock(1)), WithLogger(discardLogger()))

	err := c.do(context.Background(), request{method: http.MethodPost, path: "/x", noRetry: true}, &struct{}{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, ErrKindNetwork, apiErr.Kind)
}

func TestDoRespectsContextCancellation(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-r.Context().Done()
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(1))

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := c.do(ctx, request{method: http.MethodPost, path: "/x", noRetry: true}, &struct{}{})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, ErrKindNetwork, apiErr.Kind)
}

func TestSyncTimeAppliesServerOffsetToSignedRequests(t *testing.T) {
	const localMS = 1700000000000
	const serverMS = 1700000005000 // server is 5s ahead of our clock

	var gotTimestamp string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/v3/time" {
			w.Write([]byte(`{"serverTime":1700000005000}`))
			return
		}
		gotTimestamp = r.URL.Query().Get("timestamp")
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	require.NoError(t, c.SyncTime(context.Background()))

	err := c.do(context.Background(), request{method: http.MethodGet, path: "/x", signed: true}, &struct{}{})
	require.NoError(t, err)

	assert.Equal(t, "1700000005000", gotTimestamp)
	assert.Equal(t, int64(serverMS-localMS), c.TimeOffsetMS())
}
