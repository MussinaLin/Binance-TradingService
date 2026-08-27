package binance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math/rand/v2"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// maxResponseBodyBytes bounds how much of an HTTP response body is read. It
// guards against an oversized body -- a WAF or proxy HTML error page, or
// something worse -- landing whole in memory and then whole inside an
// APIError.Msg. Binance's own JSON responses are always far smaller than this.
const maxResponseBodyBytes = 5 * 1024 * 1024 // 5 MiB

// Client is a Binance REST transport. It owns signing, timeouts, the retry
// policy, and error classification. Endpoint methods live in sibling files and
// do nothing but build parameters and decode a response.
type Client struct {
	baseURL    string
	apiKey     string
	apiSecret  string
	httpClient *http.Client
	recvWindow int64
	maxRetries int
	backoff    time.Duration
	now        func() time.Time
	timeOffset int64 // serverTime - localTime, in milliseconds
	logger     *slog.Logger
}

// Option customises a Client.
type Option func(*Client)

// WithHTTPClient replaces the underlying HTTP client, which is how the caller
// sets a per-request timeout.
func WithHTTPClient(h *http.Client) Option { return func(c *Client) { c.httpClient = h } }

// WithRecvWindow sets the recvWindow parameter sent with signed requests.
func WithRecvWindow(ms int64) Option { return func(c *Client) { c.recvWindow = ms } }

// WithMaxRetries sets the total attempt budget for retryable requests. A value
// of 1 means a single attempt with no retry.
func WithMaxRetries(n int) Option { return func(c *Client) { c.maxRetries = n } }

// WithBackoff sets the base backoff between retry attempts. Tests set 0.
func WithBackoff(d time.Duration) Option { return func(c *Client) { c.backoff = d } }

// WithClock replaces the time source, which makes signed requests deterministic
// in tests.
func WithClock(f func() time.Time) Option { return func(c *Client) { c.now = f } }

// WithLogger sets the logger used to trace every Binance request and its
// outcome. See the logging note on do for what is deliberately never logged.
func WithLogger(l *slog.Logger) Option { return func(c *Client) { c.logger = l } }

// New builds a Client. baseURL is the API root, for example
// https://api.binance.com.
func New(baseURL, apiKey, apiSecret string, opts ...Option) *Client {
	c := &Client{
		baseURL:    strings.TrimRight(baseURL, "/"),
		apiKey:     apiKey,
		apiSecret:  apiSecret,
		httpClient: &http.Client{Timeout: 15 * time.Second},
		recvWindow: 5000,
		maxRetries: 3,
		backoff:    200 * time.Millisecond,
		now:        time.Now,
		logger:     slog.Default(),
	}
	for _, opt := range opts {
		opt(c)
	}
	return c
}

// TimeOffsetMS reports the offset applied to signed request timestamps.
func (c *Client) TimeOffsetMS() int64 { return c.timeOffset }

// SyncTime probes Binance's server time once and records the offset from the
// local clock. Every subsequent signed request adds this offset to its
// timestamp, which prevents -1021 "Timestamp for this request is outside of the
// recvWindow" when a container's clock has drifted.
func (c *Client) SyncTime(ctx context.Context) error {
	var resp struct {
		ServerTime int64 `json:"serverTime"`
	}
	if err := c.do(ctx, request{method: http.MethodGet, path: "/api/v3/time"}, &resp); err != nil {
		return fmt.Errorf("sync binance server time: %w", err)
	}
	c.timeOffset = resp.ServerTime - c.now().UnixMilli()
	return nil
}

// request describes one call. Endpoint files construct it; only do executes it.
type request struct {
	method string
	path   string
	params url.Values
	// signed adds recvWindow, timestamp, and signature.
	signed bool
	// noRetry forbids all retries regardless of how transient the failure looks.
	// Set it for any request that is not safe to repeat.
	noRetry bool
}

// do executes a request, retrying when the policy allows, and logs every
// attempt and its outcome.
//
// This is the one place that can trace a Binance call honestly, because retries
// live here: a caller in internal/wallet or internal/trade sees a single method
// call where do may have made three HTTP round trips. So the attempt number,
// the HTTP status, and the latency are only observable from here.
//
// What is deliberately NOT logged, on any path: the encoded parameters, the
// request URL's query string, the request body, and the response body. For a
// signed GET the query string carries `signature=`, which is authentication
// material derived from the API secret; logging it would put credentials in the
// log stream, which is a different and worse thing than logging business data.
// The same reasoning is why attempt puts POST parameters in the body rather than
// the URL, and why httpapi's upstreamMessage scrubs a transport error's text
// before it reaches a caller. Business fields -- a withdrawal's coin, amount and
// address, an order's symbol and quantity -- are logged by the domain layer,
// which knows what they mean and has the identifiers to correlate them.
func (c *Client) do(ctx context.Context, r request, out any) error {
	attempts := c.maxRetries
	if r.noRetry || attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		c.logger.Info("binance request",
			slog.String("method", r.method),
			slog.String("path", r.path),
			slog.Int("attempt", attempt),
			slog.Int("max_attempts", attempts),
			slog.Bool("signed", r.signed),
			slog.Bool("no_retry", r.noRetry))

		// Deliberately time.Now, not c.now: c.now is the signing clock, which
		// tests freeze for deterministic signatures. Latency is a real-world
		// measurement and is not part of the signed payload, so borrowing the
		// frozen clock here would report every call as 0s.
		started := time.Now()
		err := c.attempt(ctx, r, out)
		elapsed := time.Since(started)

		if err == nil {
			c.logger.Info("binance response",
				slog.String("method", r.method),
				slog.String("path", r.path),
				slog.Int("attempt", attempt),
				slog.Duration("elapsed", elapsed),
				slog.Bool("ok", true))
			return nil
		}
		lastErr = err

		// The failure is logged with whatever structure it has. An APIError
		// carries Binance's own status, code, and kind; anything else -- a
		// decode failure on a 2xx body, for instance -- has only its text.
		outcome := []any{
			slog.String("method", r.method),
			slog.String("path", r.path),
			slog.Int("attempt", attempt),
			slog.Int("max_attempts", attempts),
			slog.Duration("elapsed", elapsed),
			slog.Bool("ok", false),
			slog.String("error", logSafeError(err)),
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			outcome = append(outcome,
				slog.Int("http_status", apiErr.HTTPStatus),
				slog.Int("binance_code", apiErr.Code),
				slog.String("kind", apiErr.Kind.String()),
				slog.Bool("transient", isTransient(err)))
		}
		c.logger.Warn("binance call failed", outcome...)

		if r.noRetry || attempt == attempts || !isTransient(err) {
			return lastErr
		}
		backoff := c.backoffFor(attempt)
		c.logger.Info("binance retry scheduled",
			slog.String("method", r.method),
			slog.String("path", r.path),
			slog.Int("next_attempt", attempt+1),
			slog.Int("max_attempts", attempts),
			slog.Duration("backoff", backoff))
		if waitErr := sleepCtx(ctx, backoff); waitErr != nil {
			return lastErr
		}
	}
	return lastErr
}

func (c *Client) attempt(ctx context.Context, r request, out any) error {
	params := url.Values{}
	for k, v := range r.params {
		params[k] = v
	}
	if r.signed {
		params.Set("recvWindow", strconv.FormatInt(c.recvWindow, 10))
		params.Set("timestamp", strconv.FormatInt(c.now().UnixMilli()+c.timeOffset, 10))
	}

	// url.Values.Encode sorts keys, so the signed payload and the transmitted
	// payload are byte-identical by construction.
	payload := params.Encode()
	if r.signed {
		signature := Sign(c.apiSecret, payload)
		if payload == "" {
			payload = "signature=" + signature
		} else {
			payload += "&signature=" + signature
		}
	}

	var (
		req *http.Request
		err error
	)
	if r.method == http.MethodGet || r.method == http.MethodDelete {
		target := c.baseURL + r.path
		if payload != "" {
			target += "?" + payload
		}
		req, err = http.NewRequestWithContext(ctx, r.method, target, nil)
	} else {
		// Parameters go in the body so a withdrawal's address and amount never
		// appear in a URL, and so cannot reach a proxy access log.
		req, err = http.NewRequestWithContext(ctx, r.method, c.baseURL+r.path, strings.NewReader(payload))
		if err == nil {
			req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		}
	}
	if err != nil {
		return &APIError{Kind: ErrKindNetwork, Msg: err.Error()}
	}
	req.Header.Set("X-MBX-APIKEY", c.apiKey)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return &APIError{Kind: ErrKindNetwork, Msg: err.Error()}
	}
	defer resp.Body.Close()

	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseBodyBytes))
	if err != nil {
		return &APIError{HTTPStatus: resp.StatusCode, Kind: ErrKindNetwork, Msg: err.Error()}
	}

	if resp.StatusCode >= 400 {
		return newAPIError(resp, body)
	}

	if out == nil {
		return nil
	}
	if err := json.Unmarshal(body, out); err != nil {
		return fmt.Errorf("binance: decode %s response: %w", r.path, err)
	}
	return nil
}

func newAPIError(resp *http.Response, body []byte) *APIError {
	apiErr := &APIError{HTTPStatus: resp.StatusCode, Msg: strings.TrimSpace(string(body))}

	var parsed struct {
		Code int    `json:"code"`
		Msg  string `json:"msg"`
	}
	if err := json.Unmarshal(body, &parsed); err == nil && parsed.Code != 0 {
		apiErr.Code = parsed.Code
		apiErr.Msg = parsed.Msg
	}

	apiErr.Kind = Classify(resp.StatusCode, apiErr.Code)
	if secs, err := strconv.Atoi(resp.Header.Get("Retry-After")); err == nil && secs > 0 {
		apiErr.RetryAfter = time.Duration(secs) * time.Second
	}
	return apiErr
}

// isTransient reports whether retrying could plausibly succeed. A rejection is
// not transient; a network fault, a 5xx, or a rate limit is -- except HTTP 418,
// which is an active IP ban lasting minutes to days. Retrying into one draws
// more requests from a banned IP, which can extend it, so 418 is excluded even
// though it shares ErrKindRateLimit with 429.
func isTransient(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
		return false
	}
	if apiErr.HTTPStatus == http.StatusTeapot { // 418, Binance's IP-ban status
		return false
	}
	switch apiErr.Kind {
	case ErrKindNetwork, ErrKindServer, ErrKindRateLimit:
		return true
	default:
		return false
	}
}

// logSafeError renders an error for the log. A network failure's text comes
// from net/http and wraps the request URL, which for a signed GET carries the
// full query string -- `signature=` included. That is authentication material
// and must not reach the log, so the text is replaced outright and the
// structured http_status/binance_code/kind fields carry the diagnosis instead.
// httpapi's upstreamMessage scrubs the same text for the same reason before it
// reaches a caller; this is the log-side counterpart.
//
// Every other error's text is safe: Binance's own short JSON `msg`, or our own
// decode error, which names the path and the JSON fault but never the body.
func logSafeError(err error) string {
	var apiErr *APIError
	if errors.As(err, &apiErr) && apiErr.Kind == ErrKindNetwork {
		return "the request did not complete (transport error; text withheld because it embeds the signed URL)"
	}
	return err.Error()
}

func (c *Client) backoffFor(attempt int) time.Duration {
	if c.backoff <= 0 {
		return 0
	}
	base := c.backoff << (attempt - 1)
	jitter := time.Duration(rand.Int64N(int64(base) + 1))
	return base + jitter
}

func sleepCtx(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-t.C:
		return nil
	}
}
