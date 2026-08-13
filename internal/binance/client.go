package binance

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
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

func (c *Client) do(ctx context.Context, r request, out any) error {
	attempts := c.maxRetries
	if r.noRetry || attempts < 1 {
		attempts = 1
	}

	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		err := c.attempt(ctx, r, out)
		if err == nil {
			return nil
		}
		lastErr = err

		if r.noRetry || attempt == attempts || !isTransient(err) {
			return lastErr
		}
		if waitErr := sleepCtx(ctx, c.backoffFor(attempt)); waitErr != nil {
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
