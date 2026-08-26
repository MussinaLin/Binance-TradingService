# Spot Market Order Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add spot market order placement plus order lookup and listing to this service, shaped so that adding limit orders later requires no interface, schema, or contract change.

**Architecture:** A new `internal/trade` domain package parallel to `internal/wallet`, consuming a `SpotClient` port (new `NewOrder`/`QueryOrder` methods on the existing `binance.Client`) and an `OrderRepository` port (a new `orders` table). Order placement uses the same write-then-call flow as withdrawals: write a `pending` row, call Binance exactly once with no retry, then record the outcome — leaving the row `pending` when the outcome is genuinely unknown. Three routes are added under `/v1/orders`.

**Tech Stack:** Go 1.25, gin, pgx/v5, sqlc, shopspring/decimal, testify, PostgreSQL 17.

**Spec:** `docs/superpowers/specs/2026-08-25-binance-spot-market-order-design.md`

## Global Constraints

- **`POST /api/v3/order` is never retried.** `noRetry: true` in the request struct. A timeout leaves the outcome unknown; retrying is a duplicate order. `newClientOrderId` does not protect against this — Binance rejects a reused id only while the previous order is still open, and a market order is never still open.
- **Money is never a `float64`.** Domain: `decimal.Decimal`. JSON wire: decimal strings, both directions. Database write: `pgtype.Numeric` built via `(*pgtype.Numeric).Scan(d.String())`. Database read: `column::text` in the SQL, then `decimal.NewFromString`.
- **`pending` means "outcome unknown" — preserve it.** Only mark a row `failed` when Binance answered and declined.
- **An unrecognised Binance status value must never fail a request.** Map it to `unknown` and preserve the raw value.
- **Layering:** a handler never touches `internal/binance` or `internal/store` directly. Everything goes through `internal/trade`.
- **`db/schema.sql` is the single source of truth and must stay idempotent.** `CREATE TABLE IF NOT EXISTS`, `CREATE INDEX IF NOT EXISTS`. No migrations. Run `make sqlc` after editing it.
- **`go test ./...` must keep passing with no credentials and no database.**
- **Git commit messages in English. No `Co-Authored-By:` trailer.**
- **Times on the wire:** RFC3339 UTC, in and out. **Collections:** the `listResponse` envelope; empty is `[]`, never `null`. **Errors:** `respondError` only.
- **Validation split:** the handler rejects values that are *malformed* (not a decimal, not RFC3339, not a known enum string); the domain enforces *rules* (allowlist, exactly-one-of, ranges, per-type required and forbidden fields).

---

## File Structure

| File | Responsibility |
|---|---|
| `internal/domainerr/errors.go` | **new** — the error sentinels and `ValidationError` shared by `wallet` and `trade` |
| `internal/wallet/errors.go` | modified — sentinels become aliases of `domainerr`; behaviour unchanged |
| `internal/config/config.go` | modified — `TRADE_SYMBOL_ALLOWLIST`, mandatory |
| `internal/binance/spot_order.go` | **new** — `NewOrder`, `POST /api/v3/order`, `noRetry` |
| `internal/binance/spot_order_query.go` | **new** — `QueryOrder`, `GET /api/v3/order`, retryable |
| `internal/binance/testnet_test.go` | **new** — build tag `testnet`, real order against the spot testnet |
| `db/schema.sql` | modified — `orders` table appended |
| `internal/store/postgres/queries/orders.sql` | **new** — sqlc source for the order queries |
| `internal/store/order_repository.go` | **new** — pgx/sqlc adapter; no pgx type escapes it |
| `internal/trade/models.go` | **new** — domain types |
| `internal/trade/status.go` | **new** — Binance order status ⇄ domain, `unknown` fallback |
| `internal/trade/errors.go` | **new** — `SubmitFailure`, `DuplicateSubmission` |
| `internal/trade/ports.go` | **new** — `SpotClient`, `OrderRepository` |
| `internal/trade/validate.go` | **new** — per-type validation and the symbol allowlist |
| `internal/trade/service.go` | **new** — `Service` and its options |
| `internal/trade/service_place.go` | **new** — the write-then-call placement flow |
| `internal/trade/service_query.go` | **new** — `GetOrder` with live overlay, `ListOrders` |
| `internal/httpapi/dto.go` | modified — order request and response DTOs |
| `internal/httpapi/errors.go` | modified — order handles in the error envelope |
| `internal/httpapi/order_handler.go` | **new** — the three handlers |
| `internal/httpapi/router.go` | modified — `TradeService` port, `NewRouter` signature |
| `internal/httpapi/routes_v1.go` | modified — route registration |
| `cmd/server/main.go` | modified — wiring |
| `Makefile` | modified — `test-testnet` |
| `.env.example`, `docker-compose.yml` | modified — the new variable |
| `README.md`, `CLAUDE.md` | modified — documentation |

---

### Task 1: Extract shared error sentinels into `internal/domainerr`

`internal/httpapi/errors.go` switches on `wallet.ErrInvalidRequest`, `wallet.ErrNotFound`, and `wallet.ErrDuplicateClientOrderID`. `internal/trade` must not import `internal/wallet` to reach those, and `statusForError` must not grow two parallel `errors.Is` lists. This task moves them with zero behaviour change; nothing else in the plan depends on `wallet`.

**Files:**
- Create: `internal/domainerr/errors.go`
- Create: `internal/domainerr/errors_test.go`
- Modify: `internal/wallet/errors.go:1-36`

**Interfaces:**
- Consumes: nothing.
- Produces: `domainerr.ErrInvalidRequest`, `domainerr.ErrDuplicateClientOrderID`, `domainerr.ErrNotFound` (all `error`); `domainerr.ValidationError{Field, Message string}` with `Error() string` and `Unwrap() error`; `domainerr.Invalid(field, message string) error`. `wallet.ErrInvalidRequest`, `wallet.ErrDuplicateClientOrderID`, `wallet.ErrNotFound`, and `wallet.ValidationError` continue to exist with identical behaviour.

- [ ] **Step 1: Write the failing test**

Create `internal/domainerr/errors_test.go`:

```go
package domainerr_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/infquant/binance-trading-service/internal/domainerr"
)

func TestValidationErrorUnwrapsToErrInvalidRequest(t *testing.T) {
	err := domainerr.Invalid("symbol", "is required")

	assert.ErrorIs(t, err, domainerr.ErrInvalidRequest)
	assert.Equal(t, "symbol: is required", err.Error())

	var validation domainerr.ValidationError
	assert.True(t, errors.As(err, &validation))
	assert.Equal(t, "symbol", validation.Field)
	assert.Equal(t, "is required", validation.Message)
}

func TestSentinelsAreDistinct(t *testing.T) {
	assert.NotErrorIs(t, domainerr.ErrNotFound, domainerr.ErrInvalidRequest)
	assert.NotErrorIs(t, domainerr.ErrDuplicateClientOrderID, domainerr.ErrNotFound)
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/domainerr/...`
Expected: FAIL — the package does not exist.

- [ ] **Step 3: Create the package**

Create `internal/domainerr/errors.go`:

```go
// Package domainerr holds the error sentinels and the validation error type
// shared by this service's domain packages. It exists so internal/wallet and
// internal/trade can report the same error classes without importing each
// other, and so internal/httpapi maps the whole set with one errors.Is chain.
package domainerr

import (
	"errors"
	"fmt"
)

var (
	// ErrInvalidRequest marks a caller mistake. Every ValidationError unwraps to
	// it, so the HTTP layer can map the whole class with one errors.Is check.
	ErrInvalidRequest = errors.New("invalid request")
	// ErrDuplicateClientOrderID means this client order id was already submitted.
	ErrDuplicateClientOrderID = errors.New("duplicate client order id")
	// ErrNotFound means no such record exists.
	ErrNotFound = errors.New("record not found")
)

// ValidationError names the offending field so the caller can fix its request
// without guessing.
type ValidationError struct {
	Field   string
	Message string
}

func (e ValidationError) Error() string {
	return fmt.Sprintf("%s: %s", e.Field, e.Message)
}

// Unwrap ties every validation failure to ErrInvalidRequest.
func (e ValidationError) Unwrap() error { return ErrInvalidRequest }

// Invalid builds a ValidationError. Domain packages wrap it in their own
// unexported invalid() so their call sites stay short.
func Invalid(field, message string) error {
	return ValidationError{Field: field, Message: message}
}
```

- [ ] **Step 4: Run the test to verify it passes**

Run: `go test ./internal/domainerr/...`
Expected: PASS

- [ ] **Step 5: Point `internal/wallet` at the new package**

Replace the top of `internal/wallet/errors.go` — everything from `import (` down to and including the `invalid` function — with this. `SubmitFailure` and `DuplicateSubmission` below it stay exactly as they are.

```go
import (
	"fmt"

	"github.com/infquant/binance-trading-service/internal/domainerr"
)

// These are aliases of the shared sentinels in internal/domainerr, not new
// values: errors.Is behaviour is identical, and every existing call site and
// test is unaffected. internal/trade reports the same classes without importing
// this package.
var (
	ErrInvalidRequest         = domainerr.ErrInvalidRequest
	ErrDuplicateClientOrderID = domainerr.ErrDuplicateClientOrderID
	ErrNotFound               = domainerr.ErrNotFound
)

// ValidationError names the offending field so the caller can fix its request
// without guessing.
type ValidationError = domainerr.ValidationError

func invalid(field, message string) error {
	return domainerr.Invalid(field, message)
}
```

`errors` is no longer imported here; `fmt` is still needed by `DuplicateSubmission.Error`.

- [ ] **Step 6: Run the whole suite to prove nothing changed**

Run: `go test ./... && go vet ./...`
Expected: PASS. No test file is edited in this task — that is the point.

- [ ] **Step 7: Commit**

```bash
git add internal/domainerr internal/wallet/errors.go
git commit -m "Extract shared error sentinels into internal/domainerr"
```

---

### Task 2: Mandatory `TRADE_SYMBOL_ALLOWLIST` configuration

**Files:**
- Modify: `internal/config/config.go:12-23` (the struct), `:29-49` (loading and required checks), `:87-95` (`String`)
- Modify: `internal/config/config_test.go`
- Modify: `.env.example`
- Modify: `docker-compose.yml`

**Interfaces:**
- Consumes: nothing.
- Produces: `config.Config.TradeSymbolAllowlist []string` — upper-cased, trimmed, deduplicated, order-preserving, never empty when `Load` returns nil.

- [ ] **Step 1: Write the failing test**

Add to `internal/config/config_test.go`. Match the existing file's helper for setting environment variables; if it sets them with `t.Setenv` inline, do the same.

```go
func TestLoadRequiresTradeSymbolAllowlist(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "")

	_, err := config.Load()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "TRADE_SYMBOL_ALLOWLIST")
}

func TestLoadNormalisesTradeSymbolAllowlist(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", " btcusdt , ETHUSDT ,btcusdt ")

	cfg, err := config.Load()

	require.NoError(t, err)
	assert.Equal(t, []string{"BTCUSDT", "ETHUSDT"}, cfg.TradeSymbolAllowlist)
}

func TestLoadRejectsEmptyEntryInTradeSymbolAllowlist(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "BTCUSDT,,ETHUSDT")

	_, err := config.Load()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "TRADE_SYMBOL_ALLOWLIST")
}

func TestStringShowsTradeSymbolAllowlist(t *testing.T) {
	setRequiredEnv(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "BTCUSDT")

	cfg, err := config.Load()
	require.NoError(t, err)

	// Not a secret: an operator reading the startup log must be able to see
	// what this instance is permitted to trade.
	assert.Contains(t, cfg.String(), "BTCUSDT")
}
```

`setRequiredEnv(t)` is a helper this task adds if the file has no equivalent. It sets every variable `Load` requires so each test varies only one thing:

```go
// setRequiredEnv sets every mandatory variable so a test can vary exactly one.
func setRequiredEnv(t *testing.T) {
	t.Helper()
	t.Setenv("BINANCE_API_KEY", "key")
	t.Setenv("BINANCE_API_SECRET", "secret")
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/test")
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "BTCUSDT,ETHUSDT")
}
```

If `internal/config/config_test.go` already sets the required variables through its own helper, reuse that helper and add `TRADE_SYMBOL_ALLOWLIST` to it instead of adding a second one. Every existing test in the file needs the new variable set, or it will start failing — that is expected and is what this step must fix.

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/config/...`
Expected: FAIL — `cfg.TradeSymbolAllowlist` is not a field.

- [ ] **Step 3: Add the field and load it**

In `internal/config/config.go`, add to the `Config` struct after `BinanceTimeSync`:

```go
	// TradeSymbolAllowlist is the set of trading pairs this instance may place
	// orders on. Mandatory: a missing allowlist must not silently mean "any
	// pair". Upper-cased and deduplicated by Load.
	TradeSymbolAllowlist []string
```

In `Load`, after the `BinanceTimeSync` block and before `return cfg, nil`:

```go
	if cfg.TradeSymbolAllowlist, err = envSymbolList("TRADE_SYMBOL_ALLOWLIST"); err != nil {
		return Config{}, err
	}
```

Add the parser at the bottom of the file next to the other `envX` helpers:

```go
// envSymbolList reads a comma-separated trading-pair allowlist. It upper-cases
// and deduplicates while preserving order, and treats an empty list or an empty
// entry as a configuration error: this is the guard that stops an order reaching
// an unintended pair, so a silent default of "everything" is not acceptable.
func envSymbolList(name string) ([]string, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil, fmt.Errorf("%s is required and must list at least one trading pair, for example BTCUSDT,ETHUSDT", name)
	}

	seen := map[string]bool{}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		symbol := strings.ToUpper(strings.TrimSpace(part))
		if symbol == "" {
			return nil, fmt.Errorf("%s contains an empty entry; check for a stray comma", name)
		}
		if seen[symbol] {
			continue
		}
		seen[symbol] = true
		out = append(out, symbol)
	}
	return out, nil
}
```

Add `"strings"` to the import block.

In `String`, add the allowlist to the format string and arguments — it is not a secret:

```go
func (c Config) String() string {
	return fmt.Sprintf(
		"Config{HTTPPort:%s BinanceAPIKey:[REDACTED] BinanceAPISecret:[REDACTED] "+
			"BinanceBaseURL:%s BinanceRecvWindowMS:%d BinanceTimeout:%s BinanceTimeSync:%t "+
			"DatabaseURL:[REDACTED] LogLevel:%s ShutdownTimeout:%s TradeSymbolAllowlist:%v}",
		c.HTTPPort, c.BinanceBaseURL, c.BinanceRecvWindowMS, c.BinanceTimeout,
		c.BinanceTimeSync, c.LogLevel, c.ShutdownTimeout, c.TradeSymbolAllowlist,
	)
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/config/... && go vet ./...`
Expected: PASS

- [ ] **Step 5: Document the variable in `.env.example`**

Append to the `--- Service settings ---` section of `.env.example`:

```
# --- Trading (required) ------------------------------------------------------
# The trading pairs this instance may place orders on. There is no default: a
# missing allowlist must not silently mean "any pair". A market order fills
# immediately and cannot be recalled, so this is the guard that stops a caller
# typo or a bug from placing an order on an unintended pair.
TRADE_SYMBOL_ALLOWLIST=BTCUSDT,ETHUSDT
```

- [ ] **Step 6: Pass it through docker-compose**

In `docker-compose.yml`, under the `app` service's `environment:` block, after `SHUTDOWN_TIMEOUT`:

```yaml
      # No default: the service refuses to start without an explicit allowlist.
      TRADE_SYMBOL_ALLOWLIST: ${TRADE_SYMBOL_ALLOWLIST:?TRADE_SYMBOL_ALLOWLIST must be set, for example BTCUSDT,ETHUSDT}
```

- [ ] **Step 7: Commit**

```bash
git add internal/config .env.example docker-compose.yml
git commit -m "Require TRADE_SYMBOL_ALLOWLIST configuration"
```

---

### Task 3: `binance.NewOrder` — `POST /api/v3/order`, never retried

**Files:**
- Create: `internal/binance/spot_order.go`
- Create: `internal/binance/spot_order_test.go`

**Interfaces:**
- Consumes: the unexported `request` struct and `c.do` from `internal/binance/client.go`; `setIfNotEmpty` from `capital_withdraw.go`; `newTestClient(t, srv)` from the existing tests.
- Produces:
  - `binance.NewOrderRequest{Symbol, Side, Type, Quantity, QuoteOrderQty, Price, TimeInForce, NewClientOrderID string}`
  - `binance.OrderFill{Price, Qty, Commission, CommissionAsset string; TradeID int64}`
  - `binance.NewOrderResponse{Symbol string; OrderID, OrderListID, TransactTime, WorkingTime int64; ClientOrderID, Price, OrigQty, ExecutedQty, OrigQuoteOrderQty, CummulativeQuoteQty, Status, TimeInForce, Type, Side, SelfTradePreventionMode string; Fills []OrderFill}`
  - `func (c *Client) NewOrder(ctx context.Context, req NewOrderRequest) (NewOrderResponse, error)`

- [ ] **Step 1: Write the failing tests**

Create `internal/binance/spot_order_test.go`:

```go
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
```

If `newTestClient` in the existing tests does not already configure `WithMaxRetries` above 1 and `WithBackoff(0)`, read it before writing this test: `TestNewOrderIsNeverRetried` is only meaningful when the client would otherwise retry. If the helper uses a single attempt, build the client inline in that one test with `WithMaxRetries(3)` and `WithBackoff(0)`.

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/binance/ -run TestNewOrder -v`
Expected: FAIL — `c.NewOrder` undefined.

- [ ] **Step 3: Write the implementation**

Create `internal/binance/spot_order.go`:

```go
package binance

import (
	"context"
	"net/http"
	"net/url"
)

// NewOrderRequest is the parameter set for POST /api/v3/order. Every amount is a
// decimal string so no precision is lost in transit. Empty optional fields are
// omitted from the request entirely: Binance rejects a MARKET order that carries
// price or timeInForce, so sending them empty is not the same as not sending them.
//
// Price and TimeInForce are unused by market orders and are present so that
// enabling limit orders is a validation change in internal/trade, not a
// transport change here.
type NewOrderRequest struct {
	Symbol string
	Side   string // BUY or SELL
	Type   string // MARKET; LIMIT once the domain accepts it

	// Exactly one of these two for a MARKET order. Quantity is an amount of the
	// base asset; QuoteOrderQty is an amount of the quote asset to spend or
	// receive. Binance does not accept QuoteOrderQty for a LIMIT order.
	Quantity      string
	QuoteOrderQty string

	Price       string
	TimeInForce string

	NewClientOrderID string
}

// OrderFill is one execution within an order's fills array.
type OrderFill struct {
	Price           string `json:"price"`
	Qty             string `json:"qty"`
	Commission      string `json:"commission"`
	CommissionAsset string `json:"commissionAsset"`
	TradeID         int64  `json:"tradeId"`
}

// NewOrderResponse is Binance's FULL acknowledgement of a new order.
//
// CummulativeQuoteQty reproduces Binance's own misspelling of "cumulative". The
// struct tag has to match the wire exactly, so the typo is preserved here and
// corrected at the domain boundary.
type NewOrderResponse struct {
	Symbol                  string      `json:"symbol"`
	OrderID                 int64       `json:"orderId"`
	OrderListID             int64       `json:"orderListId"`
	ClientOrderID           string      `json:"clientOrderId"`
	TransactTime            int64       `json:"transactTime"`
	Price                   string      `json:"price"`
	OrigQty                 string      `json:"origQty"`
	ExecutedQty             string      `json:"executedQty"`
	OrigQuoteOrderQty       string      `json:"origQuoteOrderQty"`
	CummulativeQuoteQty     string      `json:"cummulativeQuoteQty"`
	Status                  string      `json:"status"`
	TimeInForce             string      `json:"timeInForce"`
	Type                    string      `json:"type"`
	Side                    string      `json:"side"`
	WorkingTime             int64       `json:"workingTime"`
	SelfTradePreventionMode string      `json:"selfTradePreventionMode"`
	Fills                   []OrderFill `json:"fills"`
}

// NewOrder places an order.
//
// This request is NEVER retried. Binance's response is the only evidence that
// the order was or was not accepted; a timeout leaves the outcome unknown, and
// repeating the call would place a second order. newClientOrderId does not make
// this safe: Binance rejects a reused id only while the previous order is still
// open, and a market order is never still open. Callers recover from an unknown
// outcome by querying the order with QueryOrder using OrigClientOrderID.
func (c *Client) NewOrder(ctx context.Context, req NewOrderRequest) (NewOrderResponse, error) {
	params := url.Values{}
	params.Set("symbol", req.Symbol)
	params.Set("side", req.Side)
	params.Set("type", req.Type)
	// Requested explicitly rather than relying on Binance's per-type default, so
	// a change to that default cannot silently remove the fills array that the
	// stored execution snapshot depends on.
	params.Set("newOrderRespType", "FULL")
	setIfNotEmpty(params, "quantity", req.Quantity)
	setIfNotEmpty(params, "quoteOrderQty", req.QuoteOrderQty)
	setIfNotEmpty(params, "price", req.Price)
	setIfNotEmpty(params, "timeInForce", req.TimeInForce)
	setIfNotEmpty(params, "newClientOrderId", req.NewClientOrderID)

	var out NewOrderResponse
	err := c.do(ctx, request{
		method:  http.MethodPost,
		path:    "/api/v3/order",
		params:  params,
		signed:  true,
		noRetry: true, // see the doc comment above; do not change this
	}, &out)
	return out, err
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/binance/... && go vet ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/binance/spot_order.go internal/binance/spot_order_test.go
git commit -m "Add Binance spot new-order endpoint"
```

---

### Task 4: `binance.QueryOrder` — `GET /api/v3/order`

This is the recovery path for an order whose submission outcome is unknown, so it is a plain retryable GET.

**Files:**
- Create: `internal/binance/spot_order_query.go`
- Create: `internal/binance/spot_order_query_test.go`

**Interfaces:**
- Consumes: `request`, `c.do`, `setIfNotEmpty`, `newTestClient`.
- Produces:
  - `binance.QueryOrderRequest{Symbol string; OrderID *int64; OrigClientOrderID string}`
  - `binance.OrderStatusRecord{Symbol, ClientOrderID, Price, OrigQty, ExecutedQty, CummulativeQuoteQty, OrigQuoteOrderQty, Status, TimeInForce, Type, Side, SelfTradePreventionMode string; OrderID, OrderListID, Time, UpdateTime, WorkingTime int64; IsWorking bool}`
  - `func (c *Client) QueryOrder(ctx context.Context, req QueryOrderRequest) (OrderStatusRecord, error)`

Note: `GET /api/v3/order` returns **no** `fills` array. Execution detail is only ever available from the placement response, which is why the domain stores it.

- [ ] **Step 1: Write the failing tests**

Create `internal/binance/spot_order_query_test.go`:

```go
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

	c := New(srv.URL, "key", "secret", WithMaxRetries(3), WithBackoff(0))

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
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/binance/ -run TestQueryOrder -v`
Expected: FAIL — `c.QueryOrder` undefined.

- [ ] **Step 3: Write the implementation**

Create `internal/binance/spot_order_query.go`:

```go
package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// QueryOrderRequest is the parameter set for GET /api/v3/order. Symbol is
// mandatory -- Binance has no account-wide order lookup -- and exactly one of
// OrderID or OrigClientOrderID must be supplied.
type QueryOrderRequest struct {
	Symbol            string
	OrderID           *int64
	OrigClientOrderID string
}

// OrderStatusRecord is one order as Binance reports it on a query.
//
// There is no fills array here: Binance returns execution detail only in the
// placement response, which is why internal/trade stores that response rather
// than relying on being able to fetch it again.
type OrderStatusRecord struct {
	Symbol                  string `json:"symbol"`
	OrderID                 int64  `json:"orderId"`
	OrderListID             int64  `json:"orderListId"`
	ClientOrderID           string `json:"clientOrderId"`
	Price                   string `json:"price"`
	OrigQty                 string `json:"origQty"`
	ExecutedQty             string `json:"executedQty"`
	CummulativeQuoteQty     string `json:"cummulativeQuoteQty"`
	OrigQuoteOrderQty       string `json:"origQuoteOrderQty"`
	Status                  string `json:"status"`
	TimeInForce             string `json:"timeInForce"`
	Type                    string `json:"type"`
	Side                    string `json:"side"`
	Time                    int64  `json:"time"`
	UpdateTime              int64  `json:"updateTime"`
	IsWorking               bool   `json:"isWorking"`
	WorkingTime             int64  `json:"workingTime"`
	SelfTradePreventionMode string `json:"selfTradePreventionMode"`
}

// QueryOrder looks one order up. Unlike NewOrder this is safe to repeat, and it
// is the call that resolves an order whose submission outcome is unknown, so it
// uses the client's normal retry policy.
func (c *Client) QueryOrder(ctx context.Context, req QueryOrderRequest) (OrderStatusRecord, error) {
	params := url.Values{}
	params.Set("symbol", req.Symbol)
	if req.OrderID != nil {
		params.Set("orderId", strconv.FormatInt(*req.OrderID, 10))
	}
	setIfNotEmpty(params, "origClientOrderId", req.OrigClientOrderID)

	var out OrderStatusRecord
	err := c.do(ctx, request{
		method: http.MethodGet,
		path:   "/api/v3/order",
		params: params,
		signed: true,
	}, &out)
	return out, err
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/binance/... && go vet ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/binance/spot_order_query.go internal/binance/spot_order_query_test.go
git commit -m "Add Binance spot order query endpoint"
```

---

### Task 5: `orders` table, sqlc queries, and the store repository

**Files:**
- Modify: `db/schema.sql` (append)
- Create: `internal/store/postgres/queries/orders.sql`
- Create: `internal/store/order_repository.go`
- Create: `internal/store/order_repository_test.go` (build tag `integration`)
- Regenerated: `internal/store/postgres/gen/orders.sql.go`, `internal/store/postgres/gen/models.go`

**Interfaces:**
- Consumes: `toNumeric`, `parseAmount`, `toTimestamptz`, `fromTimestamptz`, `toIntPtr32`, `isUniqueViolation`, `ErrDuplicateClientOrderID`, `ErrNotFound` from `internal/store/withdraw_repository.go`.
- Produces:
  - `store.OrderRecord{ID int64; AccountID, ClientOrderID, Symbol, Side, OrderType, SubmitState string; BinanceOrderID *int64; Quantity, QuoteOrderQty, Price, ExecutedQty, CumulativeQuoteQty *decimal.Decimal; TimeInForce, OrderStatus, BinanceErrorMsg *string; BinanceErrorCode *int; TransactTime *time.Time; ResponsePayload []byte; CreatedAt, UpdatedAt time.Time}`
  - `store.CreateOrderParams{AccountID, ClientOrderID, Symbol, Side, OrderType string; Quantity, QuoteOrderQty, Price *decimal.Decimal; TimeInForce *string; RequestPayload []byte}`
  - `store.MarkOrderSubmittedParams{ClientOrderID string; BinanceOrderID int64; OrderStatus string; ExecutedQty, CumulativeQuoteQty decimal.Decimal; TransactTime time.Time; ResponsePayload []byte}`
  - `store.OrderListFilter{Symbol, Side, OrderType, OrderStatus, SubmitState *string; BinanceOrderID *int64; StartTime, EndTime *time.Time; Offset, Limit int}`
  - `store.NewOrderRepository(pool *pgxpool.Pool) *store.OrderRepository` with methods `Create`, `MarkSubmitted`, `MarkFailed`, `GetByClientOrderID`, `List` — signatures listed in Task 6's `OrderRepository` port.

- [ ] **Step 1: Append the table to `db/schema.sql`**

Append at the end of the file:

```sql
-- Orders placed through this service.
--
-- Two independent axes live here. submit_state answers "did our request reach
-- Binance?" and is ours. order_status is Binance's own order status, stored only
-- as a snapshot taken when the order was placed -- see the comment on it below.
CREATE TABLE IF NOT EXISTS orders (
    id                   BIGSERIAL PRIMARY KEY,

    -- Reserved for multi-account support; always 'default' today.
    account_id           TEXT           NOT NULL DEFAULT 'default',

    -- Our idempotency key, also sent to Binance as newClientOrderId. Note that
    -- Binance's own guarantee on that field is weak: it rejects a reused id only
    -- while the previous order is still open, and a market order is never still
    -- open. This unique index, not Binance, is what stops a repeat submission.
    client_order_id      TEXT           NOT NULL,

    -- Binance's order id. NULL when the submission's outcome is unknown, which
    -- is exactly the case this table exists to make recoverable.
    binance_order_id     BIGINT,

    symbol               TEXT           NOT NULL,
    side                 TEXT           NOT NULL CHECK (side IN ('BUY', 'SELL')),

    -- Deliberately unconstrained. side is a closed set we own; order_type is
    -- Binance's open set. This file has no migrations, so a CHECK here would
    -- turn every future order type into a documented manual step. The domain
    -- validates it instead.
    order_type           TEXT           NOT NULL,

    -- Exactly one of these is set for a MARKET order: quantity is an amount of
    -- the base asset, quote_order_qty an amount of the quote asset. A LIMIT
    -- order will always use quantity -- Binance does not accept quoteOrderQty
    -- for one -- so the constraint below stays correct either way.
    quantity             NUMERIC(38,18) CHECK (quantity IS NULL OR quantity > 0),
    quote_order_qty      NUMERIC(38,18) CHECK (quote_order_qty IS NULL OR quote_order_qty > 0),
    CONSTRAINT orders_qty_present
        CHECK (quantity IS NOT NULL OR quote_order_qty IS NOT NULL),

    -- Unused by market orders. Present now so that adding limit orders needs no
    -- schema change, which this file cannot make cheaply.
    price                NUMERIC(38,18) CHECK (price IS NULL OR price > 0),
    time_in_force        TEXT,

    -- NOT Binance's order status. This answers one question: did our request
    -- reach Binance?
    --   pending   -- written before the call; outcome unknown if it stays here
    --   submitted -- Binance accepted and returned an order id
    --   failed    -- Binance answered and declined
    submit_state         TEXT           NOT NULL
                         CHECK (submit_state IN ('pending', 'submitted', 'failed')),

    -- Binance's order status and execution figures AS AT SUBMISSION. These are
    -- deliberately NOT kept up to date; live status is queried from Binance. A
    -- market order is terminal the moment it is accepted, so for one of those
    -- this snapshot is the final truth -- and it is the only durable record of
    -- the commission and fill prices, which Binance discards after its own
    -- retention window.
    order_status         TEXT,
    executed_qty         NUMERIC(38,18),
    cumulative_quote_qty NUMERIC(38,18),
    transact_time        TIMESTAMPTZ,

    binance_error_code   INTEGER,
    binance_error_msg    TEXT,

    -- The exact parameter set sent, for audit, and a place for future Binance
    -- parameters to land without a schema change.
    request_payload      JSONB          NOT NULL,
    -- The raw Binance response including its fills array: the audit source for
    -- commission and execution prices.
    response_payload     JSONB,

    created_at           TIMESTAMPTZ    NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ    NOT NULL DEFAULT now()
);

-- Enforces order idempotency per account.
CREATE UNIQUE INDEX IF NOT EXISTS orders_account_client_order_id_key
    ON orders (account_id, client_order_id);

-- Binance's order id is unique per symbol, not globally, so symbol is part of
-- the key. Partial, so the NULLs left by unknown-outcome submissions do not
-- collide.
CREATE UNIQUE INDEX IF NOT EXISTS orders_binance_order_id_key
    ON orders (account_id, symbol, binance_order_id)
    WHERE binance_order_id IS NOT NULL;

-- Serves the reconciliation query: pending submissions, newest first.
CREATE INDEX IF NOT EXISTS orders_submit_state_created_at_idx
    ON orders (submit_state, created_at DESC);

CREATE INDEX IF NOT EXISTS orders_symbol_created_at_idx
    ON orders (symbol, created_at DESC);
```

- [ ] **Step 2: Write the sqlc queries**

Create `internal/store/postgres/queries/orders.sql`:

```sql
-- Every SELECT reads the NUMERIC columns with ::text so they arrive in Go as
-- strings and are parsed with decimal.NewFromString. Writes bind pgtype.Numeric
-- built from a decimal string. Neither path involves a float.

-- name: CreateOrder :one
INSERT INTO orders (
    account_id, client_order_id, symbol, side, order_type,
    quantity, quote_order_qty, price, time_in_force,
    submit_state, request_payload
) VALUES (
    @account_id, @client_order_id, @symbol, @side, @order_type,
    @quantity, @quote_order_qty, @price, @time_in_force,
    'pending', @request_payload
)
RETURNING id, account_id, client_order_id, binance_order_id, symbol, side,
          order_type, quantity::text AS quantity,
          quote_order_qty::text AS quote_order_qty, price::text AS price,
          time_in_force, submit_state, order_status,
          executed_qty::text AS executed_qty,
          cumulative_quote_qty::text AS cumulative_quote_qty, transact_time,
          binance_error_code, binance_error_msg, response_payload,
          created_at, updated_at;

-- name: MarkOrderSubmitted :execrows
UPDATE orders
SET binance_order_id     = @binance_order_id,
    submit_state         = 'submitted',
    order_status         = @order_status,
    executed_qty         = @executed_qty,
    cumulative_quote_qty = @cumulative_quote_qty,
    transact_time        = @transact_time,
    response_payload     = @response_payload,
    updated_at           = now()
WHERE client_order_id = @client_order_id;

-- name: MarkOrderFailed :execrows
UPDATE orders
SET submit_state       = 'failed',
    binance_error_code = @binance_error_code,
    binance_error_msg  = @binance_error_msg,
    updated_at         = now()
WHERE client_order_id = @client_order_id;

-- name: GetOrderByClientOrderID :one
SELECT id, account_id, client_order_id, binance_order_id, symbol, side,
       order_type, quantity::text AS quantity,
       quote_order_qty::text AS quote_order_qty, price::text AS price,
       time_in_force, submit_state, order_status,
       executed_qty::text AS executed_qty,
       cumulative_quote_qty::text AS cumulative_quote_qty, transact_time,
       binance_error_code, binance_error_msg, response_payload,
       created_at, updated_at
FROM orders
WHERE client_order_id = @client_order_id;

-- name: ListOrders :many
SELECT id, account_id, client_order_id, binance_order_id, symbol, side,
       order_type, quantity::text AS quantity,
       quote_order_qty::text AS quote_order_qty, price::text AS price,
       time_in_force, submit_state, order_status,
       executed_qty::text AS executed_qty,
       cumulative_quote_qty::text AS cumulative_quote_qty, transact_time,
       binance_error_code, binance_error_msg, response_payload,
       created_at, updated_at
FROM orders
WHERE (sqlc.narg('symbol')::text IS NULL OR symbol = sqlc.narg('symbol')::text)
  AND (sqlc.narg('side')::text IS NULL OR side = sqlc.narg('side')::text)
  AND (sqlc.narg('order_type')::text IS NULL OR order_type = sqlc.narg('order_type')::text)
  AND (sqlc.narg('order_status')::text IS NULL OR order_status = sqlc.narg('order_status')::text)
  AND (sqlc.narg('submit_state')::text IS NULL OR submit_state = sqlc.narg('submit_state')::text)
  AND (sqlc.narg('binance_order_id')::bigint IS NULL OR binance_order_id = sqlc.narg('binance_order_id')::bigint)
  AND (sqlc.narg('start_time')::timestamptz IS NULL OR created_at >= sqlc.narg('start_time')::timestamptz)
  AND (sqlc.narg('end_time')::timestamptz IS NULL OR created_at <= sqlc.narg('end_time')::timestamptz)
ORDER BY created_at DESC, id DESC
LIMIT @row_limit OFFSET @row_offset;
```

- [ ] **Step 3: Generate and inspect the generated types**

Run: `make sqlc && go build ./...`

Then read the generated row struct:

Run: `grep -n 'type CreateOrderRow' -A 24 internal/store/postgres/gen/orders.sql.go`

Expected: the nullable NUMERIC columns cast with `::text` come back as `*string` — `Quantity *string`, `QuoteOrderQty *string`, `Price *string`, `ExecutedQty *string`, `CumulativeQuoteQty *string` — because `emit_pointers_for_null_types` is on and the underlying columns are nullable. `TransactTime` is `pgtype.Timestamptz`, `BinanceOrderID` is `*int64`, `TimeInForce` and `OrderStatus` are `*string`, `ResponsePayload` is `[]byte`.

If any of those five amount fields is generated as a non-pointer `string`, stop and report it: the repository code in Step 5 assumes pointers, and a non-pointer would panic on a NULL scan rather than fail visibly.

- [ ] **Step 4: Write the failing integration test**

Create `internal/store/order_repository_test.go`. Open `internal/store/withdraw_repository_test.go` first and reuse its build tag line, its database-connection helper, and its unique-value generator verbatim — the names below assume a helper `testPool(t)` returning `*pgxpool.Pool` and a `uniqueSuffix()`; substitute whatever that file actually provides.

```go
//go:build integration

package store_test

import (
	"context"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/store"
)

func decPtr(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func TestCreateOrderWritesPendingAndPreservesPrecision(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)
	ctx := context.Background()

	clientOrderID := "cid-" + uniqueSuffix()

	rec, err := repo.Create(ctx, store.CreateOrderParams{
		AccountID:      "default",
		ClientOrderID:  clientOrderID,
		Symbol:         "BTCUSDT",
		Side:           "BUY",
		OrderType:      "MARKET",
		QuoteOrderQty:  decPtr("100.123456789012345678"),
		RequestPayload: []byte(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)

	assert.Equal(t, "pending", rec.SubmitState)
	assert.Nil(t, rec.BinanceOrderID)
	assert.Nil(t, rec.Quantity)
	require.NotNil(t, rec.QuoteOrderQty)
	// The full 18 decimal places must survive the round trip. A float64 would
	// have lost digits here.
	assert.Equal(t, "100.123456789012345678", rec.QuoteOrderQty.String())
}

func TestCreateOrderRejectsDuplicateClientOrderID(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)
	ctx := context.Background()

	params := store.CreateOrderParams{
		AccountID:      "default",
		ClientOrderID:  "cid-" + uniqueSuffix(),
		Symbol:         "BTCUSDT",
		Side:           "BUY",
		OrderType:      "MARKET",
		QuoteOrderQty:  decPtr("100"),
		RequestPayload: []byte(`{}`),
	}

	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	_, err = repo.Create(ctx, params)
	assert.ErrorIs(t, err, store.ErrDuplicateClientOrderID)
}

func TestMarkOrderSubmittedRecordsSnapshot(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)
	ctx := context.Background()

	clientOrderID := "cid-" + uniqueSuffix()
	_, err := repo.Create(ctx, store.CreateOrderParams{
		AccountID: "default", ClientOrderID: clientOrderID,
		Symbol: "BTCUSDT", Side: "BUY", OrderType: "MARKET",
		QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
	})
	require.NoError(t, err)

	transactTime := time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC)
	require.NoError(t, repo.MarkSubmitted(ctx, store.MarkOrderSubmittedParams{
		ClientOrderID:      clientOrderID,
		BinanceOrderID:     28,
		OrderStatus:        "FILLED",
		ExecutedQty:        decimal.RequireFromString("0.00231"),
		CumulativeQuoteQty: decimal.RequireFromString("99.98"),
		TransactTime:       transactTime,
		ResponsePayload:    []byte(`{"orderId":28,"fills":[]}`),
	}))

	rec, err := repo.GetByClientOrderID(ctx, clientOrderID)
	require.NoError(t, err)

	assert.Equal(t, "submitted", rec.SubmitState)
	require.NotNil(t, rec.BinanceOrderID)
	assert.Equal(t, int64(28), *rec.BinanceOrderID)
	require.NotNil(t, rec.OrderStatus)
	assert.Equal(t, "FILLED", *rec.OrderStatus)
	require.NotNil(t, rec.ExecutedQty)
	assert.Equal(t, "0.00231", rec.ExecutedQty.String())
	require.NotNil(t, rec.CumulativeQuoteQty)
	assert.Equal(t, "99.98", rec.CumulativeQuoteQty.String())
	require.NotNil(t, rec.TransactTime)
	assert.True(t, transactTime.Equal(*rec.TransactTime))
	assert.JSONEq(t, `{"orderId":28,"fills":[]}`, string(rec.ResponsePayload))
}

func TestMarkOrderFailedRecordsBinanceRejection(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)
	ctx := context.Background()

	clientOrderID := "cid-" + uniqueSuffix()
	_, err := repo.Create(ctx, store.CreateOrderParams{
		AccountID: "default", ClientOrderID: clientOrderID,
		Symbol: "BTCUSDT", Side: "BUY", OrderType: "MARKET",
		QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
	})
	require.NoError(t, err)

	require.NoError(t, repo.MarkFailed(ctx, clientOrderID, -2010, "insufficient balance"))

	rec, err := repo.GetByClientOrderID(ctx, clientOrderID)
	require.NoError(t, err)
	assert.Equal(t, "failed", rec.SubmitState)
	require.NotNil(t, rec.BinanceErrorCode)
	assert.Equal(t, -2010, *rec.BinanceErrorCode)
	require.NotNil(t, rec.BinanceErrorMsg)
	assert.Equal(t, "insufficient balance", *rec.BinanceErrorMsg)
}

func TestMarkOrderSubmittedOnMissingRowReportsNotFound(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)

	err := repo.MarkSubmitted(context.Background(), store.MarkOrderSubmittedParams{
		ClientOrderID:      "does-not-exist-" + uniqueSuffix(),
		BinanceOrderID:     1,
		OrderStatus:        "FILLED",
		ExecutedQty:        decimal.Zero,
		CumulativeQuoteQty: decimal.Zero,
		TransactTime:       time.Now().UTC(),
		ResponsePayload:    []byte(`{}`),
	})
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestGetOrderByClientOrderIDReportsNotFound(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)

	_, err := repo.GetByClientOrderID(context.Background(), "missing-"+uniqueSuffix())
	assert.ErrorIs(t, err, store.ErrNotFound)
}

func TestListOrdersFiltersAndOrdersNewestFirst(t *testing.T) {
	pool := testPool(t)
	repo := store.NewOrderRepository(pool)
	ctx := context.Background()

	// A symbol unique to this run, so the assertions are unaffected by rows any
	// other test left behind.
	symbol := "AAA" + uniqueSuffix()

	first := "cid-a-" + uniqueSuffix()
	second := "cid-b-" + uniqueSuffix()
	for _, id := range []string{first, second} {
		_, err := repo.Create(ctx, store.CreateOrderParams{
			AccountID: "default", ClientOrderID: id,
			Symbol: symbol, Side: "BUY", OrderType: "MARKET",
			QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
		})
		require.NoError(t, err)
	}
	require.NoError(t, repo.MarkFailed(ctx, first, -2010, "declined"))

	sym := symbol
	all, err := repo.List(ctx, store.OrderListFilter{Symbol: &sym, Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, second, all[0].ClientOrderID, "newest first")

	state := "failed"
	failed, err := repo.List(ctx, store.OrderListFilter{Symbol: &sym, SubmitState: &state, Limit: 10})
	require.NoError(t, err)
	require.Len(t, failed, 1)
	assert.Equal(t, first, failed[0].ClientOrderID)

	empty, err := repo.List(ctx, store.OrderListFilter{Symbol: &sym, Offset: 99, Limit: 10})
	require.NoError(t, err)
	// Never nil: the HTTP layer must be able to render [] rather than null.
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}
```

- [ ] **Step 5: Run the integration test to verify it fails**

Run: `make test-integration`
Expected: FAIL — `store.NewOrderRepository` undefined. If `TEST_DATABASE_URL` is unset the suite skips instead; export it and apply the schema with `make db-apply` first.

- [ ] **Step 6: Write the repository**

Create `internal/store/order_repository.go`:

```go
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/store/postgres/gen"
)

// OrderRecord is an order row. Every amount is a decimal; no pgx or sqlc type
// leaves this package.
type OrderRecord struct {
	ID             int64
	AccountID      string
	ClientOrderID  string
	BinanceOrderID *int64

	Symbol    string
	Side      string
	OrderType string

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal
	Price         *decimal.Decimal
	TimeInForce   *string

	SubmitState string

	// The snapshot taken at submission. Not kept up to date.
	OrderStatus        *string
	ExecutedQty        *decimal.Decimal
	CumulativeQuoteQty *decimal.Decimal
	TransactTime       *time.Time

	BinanceErrorCode *int
	BinanceErrorMsg  *string

	ResponsePayload []byte

	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateOrderParams is the input for a new order row. SubmitState is not a field
// because Create always writes 'pending'.
type CreateOrderParams struct {
	AccountID     string
	ClientOrderID string
	Symbol        string
	Side          string
	OrderType     string

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal
	Price         *decimal.Decimal
	TimeInForce   *string

	RequestPayload []byte
}

// MarkOrderSubmittedParams records Binance's acceptance together with the
// execution snapshot from the same response. They are written in one statement
// because they come from one answer.
type MarkOrderSubmittedParams struct {
	ClientOrderID      string
	BinanceOrderID     int64
	OrderStatus        string
	ExecutedQty        decimal.Decimal
	CumulativeQuoteQty decimal.Decimal
	TransactTime       time.Time
	ResponsePayload    []byte
}

// OrderListFilter selects order rows. Nil pointers mean "do not filter".
type OrderListFilter struct {
	Symbol         *string
	Side           *string
	OrderType      *string
	OrderStatus    *string
	SubmitState    *string
	BinanceOrderID *int64
	StartTime      *time.Time
	EndTime        *time.Time
	Offset         int
	Limit          int
}

// OrderRepository reads and writes order rows.
type OrderRepository struct {
	q *gen.Queries
}

// NewOrderRepository builds a repository over a pgx pool.
func NewOrderRepository(pool *pgxpool.Pool) *OrderRepository {
	return &OrderRepository{q: gen.New(pool)}
}

// Create inserts an order row in 'pending' state. It returns
// ErrDuplicateClientOrderID when the client order id is already taken.
func (r *OrderRepository) Create(ctx context.Context, p CreateOrderParams) (OrderRecord, error) {
	quantity, err := toOptionalNumeric(p.Quantity)
	if err != nil {
		return OrderRecord{}, err
	}
	quoteOrderQty, err := toOptionalNumeric(p.QuoteOrderQty)
	if err != nil {
		return OrderRecord{}, err
	}
	price, err := toOptionalNumeric(p.Price)
	if err != nil {
		return OrderRecord{}, err
	}

	row, err := r.q.CreateOrder(ctx, gen.CreateOrderParams{
		AccountID:      p.AccountID,
		ClientOrderID:  p.ClientOrderID,
		Symbol:         p.Symbol,
		Side:           p.Side,
		OrderType:      p.OrderType,
		Quantity:       quantity,
		QuoteOrderQty:  quoteOrderQty,
		Price:          price,
		TimeInForce:    p.TimeInForce,
		RequestPayload: p.RequestPayload,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return OrderRecord{}, fmt.Errorf("%w: %s", ErrDuplicateClientOrderID, p.ClientOrderID)
		}
		return OrderRecord{}, fmt.Errorf("create order: %w", err)
	}

	return orderRecordFromCreateRow(row)
}

// MarkSubmitted records Binance's order id and the execution snapshot, and moves
// the row to 'submitted'.
func (r *OrderRepository) MarkSubmitted(ctx context.Context, p MarkOrderSubmittedParams) error {
	executedQty, err := toNumeric(p.ExecutedQty)
	if err != nil {
		return err
	}
	cumulativeQuoteQty, err := toNumeric(p.CumulativeQuoteQty)
	if err != nil {
		return err
	}

	binanceOrderID := p.BinanceOrderID
	orderStatus := p.OrderStatus

	affected, err := r.q.MarkOrderSubmitted(ctx, gen.MarkOrderSubmittedParams{
		BinanceOrderID:     &binanceOrderID,
		OrderStatus:        &orderStatus,
		ExecutedQty:        executedQty,
		CumulativeQuoteQty: cumulativeQuoteQty,
		TransactTime:       pgtype.Timestamptz{Time: p.TransactTime, Valid: true},
		ResponsePayload:    p.ResponsePayload,
		ClientOrderID:      p.ClientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark order submitted: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, p.ClientOrderID)
	}
	return nil
}

// MarkFailed records Binance's rejection and moves the row to 'failed'.
func (r *OrderRepository) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
	code32 := int32(code)
	affected, err := r.q.MarkOrderFailed(ctx, gen.MarkOrderFailedParams{
		BinanceErrorCode: &code32,
		BinanceErrorMsg:  &msg,
		ClientOrderID:    clientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark order failed: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
	}
	return nil
}

// GetByClientOrderID fetches one order row, returning ErrNotFound when there is
// none.
func (r *OrderRepository) GetByClientOrderID(ctx context.Context, clientOrderID string) (OrderRecord, error) {
	row, err := r.q.GetOrderByClientOrderID(ctx, clientOrderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderRecord{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return OrderRecord{}, fmt.Errorf("get order: %w", err)
	}
	return orderRecordFromCreateRow(gen.CreateOrderRow(row))
}

// List selects order rows newest-first.
func (r *OrderRepository) List(ctx context.Context, f OrderListFilter) ([]OrderRecord, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}

	rows, err := r.q.ListOrders(ctx, gen.ListOrdersParams{
		Symbol:         f.Symbol,
		Side:           f.Side,
		OrderType:      f.OrderType,
		OrderStatus:    f.OrderStatus,
		SubmitState:    f.SubmitState,
		BinanceOrderID: f.BinanceOrderID,
		StartTime:      toTimestamptz(f.StartTime),
		EndTime:        toTimestamptz(f.EndTime),
		RowLimit:       int32(limit),
		RowOffset:      int32(f.Offset),
	})
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}

	records := make([]OrderRecord, 0, len(rows))
	for _, row := range rows {
		rec, err := orderRecordFromCreateRow(gen.CreateOrderRow(row))
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

// toOptionalNumeric converts an optional decimal, leaving the value SQL NULL
// when the pointer is nil.
func toOptionalNumeric(d *decimal.Decimal) (pgtype.Numeric, error) {
	if d == nil {
		return pgtype.Numeric{}, nil
	}
	return toNumeric(*d)
}

// parseOptionalAmount converts the text form returned by `column::text` back to
// a decimal, keeping SQL NULL as nil.
func parseOptionalAmount(s *string) (*decimal.Decimal, error) {
	if s == nil {
		return nil, nil
	}
	d, err := parseAmount(*s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func optionalTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	utc := t.Time.UTC()
	return &utc
}

func orderRecordFromCreateRow(row gen.CreateOrderRow) (OrderRecord, error) {
	quantity, err := parseOptionalAmount(row.Quantity)
	if err != nil {
		return OrderRecord{}, err
	}
	quoteOrderQty, err := parseOptionalAmount(row.QuoteOrderQty)
	if err != nil {
		return OrderRecord{}, err
	}
	price, err := parseOptionalAmount(row.Price)
	if err != nil {
		return OrderRecord{}, err
	}
	executedQty, err := parseOptionalAmount(row.ExecutedQty)
	if err != nil {
		return OrderRecord{}, err
	}
	cumulativeQuoteQty, err := parseOptionalAmount(row.CumulativeQuoteQty)
	if err != nil {
		return OrderRecord{}, err
	}

	return OrderRecord{
		ID:                 row.ID,
		AccountID:          row.AccountID,
		ClientOrderID:      row.ClientOrderID,
		BinanceOrderID:     row.BinanceOrderID,
		Symbol:             row.Symbol,
		Side:               row.Side,
		OrderType:          row.OrderType,
		Quantity:           quantity,
		QuoteOrderQty:      quoteOrderQty,
		Price:              price,
		TimeInForce:        row.TimeInForce,
		SubmitState:        row.SubmitState,
		OrderStatus:        row.OrderStatus,
		ExecutedQty:        executedQty,
		CumulativeQuoteQty: cumulativeQuoteQty,
		TransactTime:       optionalTime(row.TransactTime),
		BinanceErrorCode:   toIntPtr32(row.BinanceErrorCode),
		BinanceErrorMsg:    row.BinanceErrorMsg,
		ResponsePayload:    row.ResponsePayload,
		CreatedAt:          fromTimestamptz(row.CreatedAt),
		UpdatedAt:          fromTimestamptz(row.UpdatedAt),
	}, nil
}
```

The `gen.CreateOrderRow(row)` conversions assume the generated row structs for `GetOrderByClientOrderID` and `ListOrders` have identical field sets to `CreateOrderRow` — they do, because all three SELECT the same column list in the same order. This mirrors what `withdraw_repository.go` already does. If the build rejects a conversion, the column lists have drifted; align them rather than writing a second mapper.

- [ ] **Step 7: Run the integration test to verify it passes**

Run: `make test-integration`
Expected: PASS

- [ ] **Step 8: Confirm the unit suite still runs without a database**

Run: `go test ./... && go vet ./...`
Expected: PASS

- [ ] **Step 9: Commit**

```bash
git add db/schema.sql internal/store/postgres/queries/orders.sql internal/store/postgres/gen internal/store/order_repository.go internal/store/order_repository_test.go
git commit -m "Add orders schema and repository"
```

---

### Task 6: `internal/trade` domain types, status mapping, errors, and ports

**Files:**
- Create: `internal/trade/models.go`
- Create: `internal/trade/status.go`
- Create: `internal/trade/status_test.go`
- Create: `internal/trade/errors.go`
- Create: `internal/trade/ports.go`
- Create: `internal/trade/ports_assert_test.go`

**Interfaces:**
- Consumes: `binance.NewOrderRequest`, `binance.NewOrderResponse`, `binance.QueryOrderRequest`, `binance.OrderStatusRecord` (Tasks 3–4); `store.CreateOrderParams`, `store.MarkOrderSubmittedParams`, `store.OrderRecord`, `store.OrderListFilter` (Task 5); `domainerr` (Task 1).
- Produces: the types listed in the code below. Later tasks rely in particular on `trade.PlaceOrder`, `trade.Order`, `trade.OrderQuery`, `trade.Order.AveragePrice()`, `trade.OrderStatusFromBinance`, `trade.OrderStatusToBinance`, `trade.SubmitFailure`, `trade.DuplicateSubmission`, `trade.SpotClient`, `trade.OrderRepository`.

- [ ] **Step 1: Write the failing status-mapping test**

Create `internal/trade/status_test.go`:

```go
package trade_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/infquant/binance-trading-service/internal/trade"
)

func TestOrderStatusFromBinanceMapsDocumentedValues(t *testing.T) {
	cases := map[string]trade.OrderStatus{
		"NEW":              trade.OrderStatusNew,
		"PENDING_NEW":      trade.OrderStatusPendingNew,
		"PARTIALLY_FILLED": trade.OrderStatusPartiallyFilled,
		"FILLED":           trade.OrderStatusFilled,
		"CANCELED":         trade.OrderStatusCanceled,
		"PENDING_CANCEL":   trade.OrderStatusPendingCancel,
		"REJECTED":         trade.OrderStatusRejected,
		"EXPIRED":          trade.OrderStatusExpired,
		"EXPIRED_IN_MATCH": trade.OrderStatusExpiredInMatch,
	}
	for raw, want := range cases {
		assert.Equal(t, want, trade.OrderStatusFromBinance(raw), raw)
	}
}

func TestOrderStatusFromBinanceFallsBackToUnknown(t *testing.T) {
	// Binance does not promise its status list is closed. An undocumented value
	// must degrade, never fail a request. The raw string is preserved by the
	// caller, not discarded here.
	assert.Equal(t, trade.OrderStatusUnknown, trade.OrderStatusFromBinance("SOMETHING_NEW"))
	assert.Equal(t, trade.OrderStatusUnknown, trade.OrderStatusFromBinance(""))
}

func TestOrderStatusToBinanceRejectsUnknown(t *testing.T) {
	raw, ok := trade.OrderStatusToBinance(trade.OrderStatusFilled)
	assert.True(t, ok)
	assert.Equal(t, "FILLED", raw)

	// unknown has no Binance value, so it cannot be used as a query filter.
	_, ok = trade.OrderStatusToBinance(trade.OrderStatusUnknown)
	assert.False(t, ok)

	_, ok = trade.OrderStatusToBinance(trade.OrderStatus("nonsense"))
	assert.False(t, ok)
}

func TestAveragePrice(t *testing.T) {
	order := trade.Order{
		ExecutedQty:        decPtrT("0.00231"),
		CumulativeQuoteQty: decPtrT("99.98"),
	}
	avg := order.AveragePrice()
	if assert.NotNil(t, avg) {
		// 99.98 / 0.00231, to the fixed scale AveragePrice documents.
		assert.Equal(t, "43281.385281385281385281", avg.String())
	}

	// No execution means no average price -- not zero, which would read as a
	// price of zero.
	assert.Nil(t, trade.Order{ExecutedQty: decPtrT("0"), CumulativeQuoteQty: decPtrT("0")}.AveragePrice())
	assert.Nil(t, trade.Order{}.AveragePrice())
}
```

Add the shared helper in a new `internal/trade/helpers_test.go` (it is used by later tasks' tests too):

```go
package trade_test

import "github.com/shopspring/decimal"

func decPtrT(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}
```

- [ ] **Step 2: Run the test to verify it fails**

Run: `go test ./internal/trade/...`
Expected: FAIL — the package does not exist.

- [ ] **Step 3: Write `models.go`**

Create `internal/trade/models.go`:

```go
// Package trade holds this service's spot-trading domain logic. It declares the
// interfaces it consumes (see ports.go), so its tests run against fakes with no
// Binance connection and no database.
//
// It is deliberately separate from internal/wallet: the trading domain is
// symbol/side/type/quantity, the wallet domain is coin/network/address, and they
// share no types. Neither package imports the other.
package trade

import (
	"time"

	"github.com/shopspring/decimal"
)

// averagePriceScale bounds the derived average price. Binance reports no such
// figure, so this service computes it, and a division needs an explicit scale.
// 18 matches the NUMERIC(38,18) columns the amounts themselves are stored in.
const averagePriceScale = 18

// Side is an order's direction.
type Side string

const (
	SideBuy  Side = "BUY"
	SideSell Side = "SELL"
)

// OrderType is an order's type. Only OrderTypeMarket is accepted today;
// OrderTypeLimit exists so the value, the database column, and the validation
// switch are already in place when limit orders are enabled.
type OrderType string

const (
	OrderTypeMarket OrderType = "MARKET"
	OrderTypeLimit  OrderType = "LIMIT"
)

// TimeInForce applies to limit orders only. Unused by market orders.
type TimeInForce string

const (
	TimeInForceGTC TimeInForce = "GTC"
	TimeInForceIOC TimeInForce = "IOC"
	TimeInForceFOK TimeInForce = "FOK"
)

// SubmitState records whether our order request reached Binance. It is NOT
// Binance's order status.
type SubmitState string

const (
	// SubmitStatePending is written before the Binance call. A row left here
	// means the outcome is unknown -- the call may or may not have been
	// delivered -- and must be resolved by querying the order.
	SubmitStatePending SubmitState = "pending"
	// SubmitStateSubmitted means Binance accepted the order and returned an id.
	SubmitStateSubmitted SubmitState = "submitted"
	// SubmitStateFailed means Binance answered and declined.
	SubmitStateFailed SubmitState = "failed"
)

// OrderStatus is Binance's order status in domain terms.
type OrderStatus string

const (
	OrderStatusNew             OrderStatus = "new"
	OrderStatusPendingNew      OrderStatus = "pending_new"
	OrderStatusPartiallyFilled OrderStatus = "partially_filled"
	OrderStatusFilled          OrderStatus = "filled"
	OrderStatusCanceled        OrderStatus = "canceled"
	OrderStatusPendingCancel   OrderStatus = "pending_cancel"
	OrderStatusRejected        OrderStatus = "rejected"
	OrderStatusExpired         OrderStatus = "expired"
	OrderStatusExpiredInMatch  OrderStatus = "expired_in_match"
	// OrderStatusUnknown covers any status Binance has not documented. Binance
	// does not promise its list is closed, so a new value must degrade to this
	// rather than fail a request. The raw string is kept alongside it.
	OrderStatusUnknown OrderStatus = "unknown"
)

// StatusSource says how fresh an order's status is, so a caller does not have to
// guess.
type StatusSource string

const (
	// StatusSourceSnapshot means the status is the one recorded when the order
	// was placed. For a market order that is normally the final truth.
	StatusSourceSnapshot StatusSource = "snapshot"
	// StatusSourceLive means the status was just queried from Binance.
	StatusSourceLive StatusSource = "live"
)

// Fill is one execution within an order.
type Fill struct {
	Price           decimal.Decimal
	Qty             decimal.Decimal
	Commission      decimal.Decimal
	CommissionAsset string
	TradeID         int64
}

// PlaceOrder is a request to place an order.
//
// Exactly one of Quantity and QuoteOrderQty must be set for a market order:
// Quantity is an amount of the base asset ("sell 0.001 BTC"), QuoteOrderQty an
// amount of the quote asset ("spend 100 USDT"). Price and TimeInForce are
// rejected while Type is MARKET; they are here so enabling limit orders is a
// change to validate.go alone.
type PlaceOrder struct {
	Symbol string
	Side   Side
	Type   OrderType

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal

	Price       *decimal.Decimal
	TimeInForce *TimeInForce

	ClientOrderID string
}

// Order is the view of an order this service returns. Which of the Binance-
// sourced fields are populated depends on whether the submission reached
// Binance and on whether a live query succeeded; see service_query.go.
type Order struct {
	// From our own records. ClientOrderID is always set.
	ClientOrderID string
	SubmitState   SubmitState
	CreatedAt     time.Time

	Symbol string
	Side   Side
	Type   OrderType

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal
	Price         *decimal.Decimal
	TimeInForce   *TimeInForce

	// BinanceOrderID is nil when the submission's outcome is unknown.
	BinanceOrderID *int64

	// Status, StatusRaw, and StatusSource are always all nil or all non-nil.
	Status       *OrderStatus
	StatusRaw    *string
	StatusSource *StatusSource

	ExecutedQty        *decimal.Decimal
	CumulativeQuoteQty *decimal.Decimal
	TransactTime       *time.Time

	// Fills come only from the placement response; Binance's order query does
	// not return them. Empty for an order this service did not place, or one
	// whose submission outcome is unknown.
	Fills []Fill

	// Info carries Binance's rejection message on a failed order.
	Info *string
}

// AveragePrice derives the volume-weighted average execution price. It is nil
// when nothing executed: zero would read as a price of zero rather than as an
// absent one. Derived rather than stored, because it is exactly recomputable
// from the two figures it divides.
func (o Order) AveragePrice() *decimal.Decimal {
	if o.ExecutedQty == nil || o.CumulativeQuoteQty == nil || o.ExecutedQty.IsZero() {
		return nil
	}
	avg := o.CumulativeQuoteQty.DivRound(*o.ExecutedQty, averagePriceScale)
	return &avg
}

// OrderQuery filters the order list. Nil pointers mean "do not filter".
type OrderQuery struct {
	Symbol         string
	Side           *Side
	Type           *OrderType
	Status         *OrderStatus
	SubmitState    *SubmitState
	BinanceOrderID *int64
	StartTime      *time.Time
	EndTime        *time.Time
	Offset         int
	Limit          *int
}
```

- [ ] **Step 4: Write `status.go`**

Create `internal/trade/status.go`:

```go
package trade

// Status tables from Binance's spot API documentation. The reverse map is
// derived from the forward one so the two can never drift apart.
//
// Binance does not promise this list is closed, which is why
// OrderStatusFromBinance falls back to OrderStatusUnknown while callers keep the
// raw string.
var (
	orderStatusByBinance = map[string]OrderStatus{
		"NEW":              OrderStatusNew,
		"PENDING_NEW":      OrderStatusPendingNew,
		"PARTIALLY_FILLED": OrderStatusPartiallyFilled,
		"FILLED":           OrderStatusFilled,
		"CANCELED":         OrderStatusCanceled,
		"PENDING_CANCEL":   OrderStatusPendingCancel,
		"REJECTED":         OrderStatusRejected,
		"EXPIRED":          OrderStatusExpired,
		"EXPIRED_IN_MATCH": OrderStatusExpiredInMatch,
	}
	binanceByOrderStatus = invertOrderStatus(orderStatusByBinance)
)

// OrderStatusFromBinance maps a Binance order status string to its domain value,
// returning OrderStatusUnknown for anything undocumented.
func OrderStatusFromBinance(raw string) OrderStatus {
	if status, ok := orderStatusByBinance[raw]; ok {
		return status
	}
	return OrderStatusUnknown
}

// OrderStatusToBinance maps a domain value back to Binance's string. The boolean
// is false for values with no Binance equivalent, including OrderStatusUnknown,
// which therefore cannot be used as a query filter.
func OrderStatusToBinance(s OrderStatus) (string, bool) {
	raw, ok := binanceByOrderStatus[s]
	return raw, ok
}

func invertOrderStatus(m map[string]OrderStatus) map[OrderStatus]string {
	out := make(map[OrderStatus]string, len(m))
	for raw, status := range m {
		out[status] = raw
	}
	return out
}
```

- [ ] **Step 5: Write `errors.go`**

Create `internal/trade/errors.go`:

```go
package trade

import (
	"fmt"

	"github.com/infquant/binance-trading-service/internal/domainerr"
)

// These are aliases of the shared sentinels in internal/domainerr, so
// internal/httpapi maps wallet and trade failures through one errors.Is chain.
var (
	ErrInvalidRequest         = domainerr.ErrInvalidRequest
	ErrDuplicateClientOrderID = domainerr.ErrDuplicateClientOrderID
	ErrNotFound               = domainerr.ErrNotFound
)

// ValidationError names the offending field so the caller can fix its request
// without guessing.
type ValidationError = domainerr.ValidationError

func invalid(field, message string) error {
	return domainerr.Invalid(field, message)
}

// SubmitFailure carries the handles a caller needs to reconcile an order whose
// outcome this service could not record. It wraps the underlying cause so
// errors.Is/As still reach it, and so existing status mapping is unchanged.
//
// It is separate from wallet.SubmitFailure rather than shared with it: the
// handles genuinely differ, and a Binance order id is an int64 while a
// withdrawal id is a string.
type SubmitFailure struct {
	// ClientOrderID is always set. It is the only handle that exists when the
	// submission timed out before Binance answered.
	ClientOrderID string
	// BinanceOrderID is set only when Binance accepted the order and our own
	// bookkeeping write then failed. Its presence means the order was placed.
	BinanceOrderID *int64
	Err            error
}

func (e *SubmitFailure) Error() string { return e.Err.Error() }

func (e *SubmitFailure) Unwrap() error { return e.Err }

// DuplicateSubmission wraps ErrDuplicateClientOrderID with the record from the
// original submission, so a caller retrying for idempotency can learn what
// happened the first time. Existing is nil when that record could not be
// fetched -- the 409 must still be returned rather than masked by that failure.
type DuplicateSubmission struct {
	ClientOrderID string
	Existing      *Order
}

func (e *DuplicateSubmission) Error() string {
	return fmt.Sprintf("duplicate client order id: %s", e.ClientOrderID)
}

func (e *DuplicateSubmission) Unwrap() error { return ErrDuplicateClientOrderID }
```

- [ ] **Step 6: Write `ports.go` and the compile-time assertion**

Create `internal/trade/ports.go`:

```go
package trade

import (
	"context"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// SpotClient is the slice of Binance's spot trading API this service uses.
// Adding a capability means adding a method here and implementing it in the
// binance package.
type SpotClient interface {
	NewOrder(ctx context.Context, req binance.NewOrderRequest) (binance.NewOrderResponse, error)
	QueryOrder(ctx context.Context, req binance.QueryOrderRequest) (binance.OrderStatusRecord, error)
}

// OrderRepository persists orders. *store.OrderRepository satisfies it.
type OrderRepository interface {
	Create(ctx context.Context, p store.CreateOrderParams) (store.OrderRecord, error)
	MarkSubmitted(ctx context.Context, p store.MarkOrderSubmittedParams) error
	MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error
	GetByClientOrderID(ctx context.Context, clientOrderID string) (store.OrderRecord, error)
	List(ctx context.Context, f store.OrderListFilter) ([]store.OrderRecord, error)
}
```

Create `internal/trade/ports_assert_test.go`:

```go
package trade_test

import (
	"testing"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
	"github.com/infquant/binance-trading-service/internal/trade"
)

// Compile-time proof that the real implementations satisfy the domain's ports.
// If either drifts, this fails at build time rather than at wiring time in main.
func TestRealImplementationsSatisfyPorts(t *testing.T) {
	var _ trade.SpotClient = (*binance.Client)(nil)
	var _ trade.OrderRepository = (*store.OrderRepository)(nil)
}
```

- [ ] **Step 7: Run the tests to verify they pass**

Run: `go test ./internal/trade/... && go vet ./...`
Expected: PASS. If `TestAveragePrice` fails on the exact string, print the actual value and reconcile it with `averagePriceScale` — do not change the assertion to whatever came out without understanding why.

- [ ] **Step 8: Commit**

```bash
git add internal/trade
git commit -m "Add trade domain types, status mapping, errors, and ports"
```

---

### Task 7: `internal/trade` validation and the symbol allowlist

**Files:**
- Create: `internal/trade/validate.go`
- Create: `internal/trade/validate_test.go`

**Interfaces:**
- Consumes: `PlaceOrder`, `OrderQuery`, `Side`, `OrderType`, `TimeInForce`, `invalid` (Task 6).
- Produces:
  - `trade.MaxLimit = 1000`, `trade.DefaultLimit = 100`, `trade.MaxWindowDays = 90`
  - `func validatePlaceOrder(in PlaceOrder, allowed map[string]bool) error`
  - `func validateWindow(start, end *time.Time, maxDays int) error`
  - `func validatePaging(offset int, limit *int) (int, error)`
  - `func isSafeClientOrderID(s string) bool`

- [ ] **Step 1: Write the failing tests**

Create `internal/trade/validate_test.go`. It is an in-package test (`package trade`) because the functions under test are unexported.

```go
package trade

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decP(s string) *decimal.Decimal {
	d := dec(s)
	return &d
}

func allowlist(symbols ...string) map[string]bool {
	out := map[string]bool{}
	for _, s := range symbols {
		out[s] = true
	}
	return out
}

// marketOrder returns a valid market order, so each test can invalidate exactly
// one thing.
func marketOrder() PlaceOrder {
	return PlaceOrder{
		Symbol:        "BTCUSDT",
		Side:          SideBuy,
		Type:          OrderTypeMarket,
		QuoteOrderQty: decP("100"),
	}
}

func TestValidatePlaceOrderAcceptsBothQuantityModes(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	byQuote := marketOrder()
	require.NoError(t, validatePlaceOrder(byQuote, allowed))

	byQuantity := marketOrder()
	byQuantity.QuoteOrderQty = nil
	byQuantity.Quantity = decP("0.001")
	require.NoError(t, validatePlaceOrder(byQuantity, allowed))
}

func TestValidatePlaceOrderRequiresExactlyOneQuantityMode(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	both := marketOrder()
	both.Quantity = decP("0.001")
	err := validatePlaceOrder(both, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "quantity")

	neither := marketOrder()
	neither.QuoteOrderQty = nil
	err = validatePlaceOrder(neither, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "quantity")
}

func TestValidatePlaceOrderRejectsNonPositiveAmounts(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	zero := marketOrder()
	zero.QuoteOrderQty = decP("0")
	assert.ErrorIs(t, validatePlaceOrder(zero, allowed), ErrInvalidRequest)

	negative := marketOrder()
	negative.QuoteOrderQty = nil
	negative.Quantity = decP("-1")
	assert.ErrorIs(t, validatePlaceOrder(negative, allowed), ErrInvalidRequest)
}

func TestValidatePlaceOrderEnforcesSymbolAllowlist(t *testing.T) {
	order := marketOrder()
	order.Symbol = "DOGEUSDT"

	err := validatePlaceOrder(order, allowlist("BTCUSDT", "ETHUSDT"))

	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "symbol")
	// The message names what is permitted, so an operator can see the guard
	// worked rather than suspecting a Binance problem.
	assert.Contains(t, err.Error(), "BTCUSDT")
}

func TestValidatePlaceOrderMatchesAllowlistCaseInsensitively(t *testing.T) {
	order := marketOrder()
	order.Symbol = "btcusdt"

	assert.NoError(t, validatePlaceOrder(order, allowlist("BTCUSDT")))
}

func TestValidatePlaceOrderRejectsUnknownSideAndType(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	badSide := marketOrder()
	badSide.Side = Side("SIDEWAYS")
	err := validatePlaceOrder(badSide, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "side")

	badType := marketOrder()
	badType.Type = OrderType("STOP_LOSS")
	err = validatePlaceOrder(badType, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "type")
}

// Enabling limit orders means changing this test's expectation and the branch it
// covers -- nothing else in the codebase.
func TestValidatePlaceOrderRejectsLimitForNow(t *testing.T) {
	order := marketOrder()
	order.Type = OrderTypeLimit
	order.QuoteOrderQty = nil
	order.Quantity = decP("0.001")
	order.Price = decP("40000")
	tif := TimeInForceGTC
	order.TimeInForce = &tif

	err := validatePlaceOrder(order, allowlist("BTCUSDT"))

	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "type")
}

func TestValidatePlaceOrderRejectsLimitFieldsOnMarketOrder(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	withPrice := marketOrder()
	withPrice.Price = decP("40000")
	err := validatePlaceOrder(withPrice, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "price")

	withTIF := marketOrder()
	tif := TimeInForceGTC
	withTIF.TimeInForce = &tif
	err = validatePlaceOrder(withTIF, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "time_in_force")
}

func TestValidatePlaceOrderChecksClientOrderID(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	tooLong := marketOrder()
	tooLong.ClientOrderID = strings.Repeat("a", maxClientOrderIDLen+1)
	assert.ErrorIs(t, validatePlaceOrder(tooLong, allowed), ErrInvalidRequest)

	unsafe := marketOrder()
	unsafe.ClientOrderID = "has space"
	assert.ErrorIs(t, validatePlaceOrder(unsafe, allowed), ErrInvalidRequest)

	fine := marketOrder()
	fine.ClientOrderID = "order_1-ABC"
	assert.NoError(t, validatePlaceOrder(fine, allowed))
}

func TestValidateWindowRequiresBothBounds(t *testing.T) {
	now := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)

	assert.NoError(t, validateWindow(nil, nil, MaxWindowDays))
	assert.NoError(t, validateWindow(&now, &later, MaxWindowDays))
	assert.ErrorIs(t, validateWindow(&now, nil, MaxWindowDays), ErrInvalidRequest)
	assert.ErrorIs(t, validateWindow(nil, &later, MaxWindowDays), ErrInvalidRequest)
	assert.ErrorIs(t, validateWindow(&later, &now, MaxWindowDays), ErrInvalidRequest)

	tooWide := now.AddDate(0, 0, MaxWindowDays+1)
	assert.ErrorIs(t, validateWindow(&now, &tooWide, MaxWindowDays), ErrInvalidRequest)
}

func TestValidatePaging(t *testing.T) {
	limit, err := validatePaging(0, nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultLimit, limit)

	twenty := 20
	limit, err = validatePaging(5, &twenty)
	require.NoError(t, err)
	assert.Equal(t, 20, limit)

	zero := 0
	_, err = validatePaging(0, &zero)
	assert.ErrorIs(t, err, ErrInvalidRequest)

	tooBig := MaxLimit + 1
	_, err = validatePaging(0, &tooBig)
	assert.ErrorIs(t, err, ErrInvalidRequest)

	_, err = validatePaging(-1, nil)
	assert.ErrorIs(t, err, ErrInvalidRequest)
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/trade/ -run 'TestValidate' -v`
Expected: FAIL — `validatePlaceOrder` undefined.

- [ ] **Step 3: Write the implementation**

Create `internal/trade/validate.go`:

```go
package trade

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

const (
	// MaxLimit is Binance's cap on the limit parameter.
	MaxLimit = 1000
	// DefaultLimit is this service's default page size, deliberately well below
	// MaxLimit so a caller that forgets to paginate does not pull a thousand
	// records.
	DefaultLimit = 100
	// MaxWindowDays bounds a history query's interval.
	MaxWindowDays = 90
	// maxClientOrderIDLen bounds the client order id. Binance documents no limit
	// for newClientOrderId, so this is our own conservative ceiling.
	maxClientOrderIDLen = 64
)

// decimalZero avoids reallocating a zero decimal on every comparison.
var decimalZero = decimal.Zero

// validatePlaceOrder enforces the rules. Malformed values -- a quantity that is
// not a decimal at all, a side that is not a string -- are the handler's problem
// and have already been rejected by the time this runs.
//
// The switch on Type is the extension point for limit orders: each type states
// its own required and forbidden fields, so enabling LIMIT touches one case.
func validatePlaceOrder(in PlaceOrder, allowed map[string]bool) error {
	symbol := strings.ToUpper(strings.TrimSpace(in.Symbol))
	if symbol == "" {
		return invalid("symbol", "is required")
	}
	if !allowed[symbol] {
		// Naming the permitted set makes it obvious this is our guard rather
		// than a Binance rejection.
		return invalid("symbol", fmt.Sprintf(
			"%q is not in this service's trading allowlist; permitted symbols are %s",
			symbol, strings.Join(sortedKeys(allowed), ", ")))
	}

	switch in.Side {
	case SideBuy, SideSell:
	default:
		return invalid("side", "must be BUY or SELL")
	}

	if in.ClientOrderID != "" {
		if len(in.ClientOrderID) > maxClientOrderIDLen {
			return invalid("client_order_id",
				fmt.Sprintf("must be at most %d characters", maxClientOrderIDLen))
		}
		if !isSafeClientOrderID(in.ClientOrderID) {
			// Whitespace round-trips unreliably through form encoding, and a
			// comma would break any comma-separated Binance parameter.
			return invalid("client_order_id",
				"may contain only letters, digits, hyphens, and underscores")
		}
	}

	switch in.Type {
	case OrderTypeMarket:
		return validateMarketFields(in)
	case OrderTypeLimit:
		// The type, the database column, and this branch all exist already.
		// Enabling limit orders means replacing this line with a
		// validateLimitFields(in) that requires price and time_in_force and
		// forbids quote_order_qty -- Binance does not accept it for a LIMIT
		// order. Nothing outside this switch has to change.
		return invalid("type", "LIMIT orders are not supported yet; only MARKET is accepted")
	default:
		return invalid("type", "must be MARKET")
	}
}

// validateMarketFields enforces the market-order rules: exactly one quantity
// mode, and none of the limit-only fields.
func validateMarketFields(in PlaceOrder) error {
	switch {
	case in.Quantity != nil && in.QuoteOrderQty != nil:
		return invalid("quantity",
			"give either quantity or quote_order_qty, not both")
	case in.Quantity == nil && in.QuoteOrderQty == nil:
		return invalid("quantity",
			"one of quantity or quote_order_qty is required: quantity is an amount of the base asset, quote_order_qty an amount of the quote asset")
	}

	if in.Quantity != nil && in.Quantity.LessThanOrEqual(decimalZero) {
		return invalid("quantity", "must be greater than zero")
	}
	if in.QuoteOrderQty != nil && in.QuoteOrderQty.LessThanOrEqual(decimalZero) {
		return invalid("quote_order_qty", "must be greater than zero")
	}

	// Binance rejects a MARKET order that carries either of these, so refusing
	// them here gives the caller a message that says why.
	if in.Price != nil {
		return invalid("price", "is not accepted for a MARKET order")
	}
	if in.TimeInForce != nil {
		return invalid("time_in_force", "is not accepted for a MARKET order")
	}
	return nil
}

// validateWindow enforces the interval rules. Both bounds must be given
// together: a half-specified window would combine with a default and produce a
// range the caller did not ask for.
func validateWindow(start, end *time.Time, maxDays int) error {
	if start == nil && end == nil {
		return nil
	}
	if start == nil {
		return invalid("start_time", "must be supplied together with end_time")
	}
	if end == nil {
		return invalid("end_time", "must be supplied together with start_time")
	}
	if end.Before(*start) {
		return invalid("end_time", "must not be earlier than start_time")
	}
	if end.Sub(*start) > time.Duration(maxDays)*24*time.Hour {
		return invalid("start_time",
			fmt.Sprintf("the interval must be at most %d days", maxDays))
	}
	return nil
}

// validatePaging checks offset and limit and resolves the effective limit.
func validatePaging(offset int, limit *int) (int, error) {
	if offset < 0 {
		return 0, invalid("offset", "must not be negative")
	}
	if limit == nil {
		return DefaultLimit, nil
	}
	if *limit < 1 {
		return 0, invalid("limit", "must be at least 1")
	}
	if *limit > MaxLimit {
		return 0, invalid("limit", fmt.Sprintf("must be at most %d", MaxLimit))
	}
	return *limit, nil
}

func isSafeClientOrderID(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// sortedKeys renders the allowlist deterministically, so the error message a
// caller sees does not change between requests.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/trade/... && go vet ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/trade/validate.go internal/trade/validate_test.go
git commit -m "Add trade order validation and symbol allowlist"
```

---

### Task 8: `internal/trade` order placement (write-then-call)

This is the money-moving path. Every branch of it is covered by a test.

**Files:**
- Create: `internal/trade/service.go`
- Create: `internal/trade/service_place.go`
- Create: `internal/trade/fakes_test.go`
- Create: `internal/trade/service_place_test.go`

**Interfaces:**
- Consumes: everything from Tasks 3–7.
- Produces:
  - `func trade.NewService(client SpotClient, repo OrderRepository, allowedSymbols []string, opts ...ServiceOption) *Service`
  - `trade.WithAccountID(id string) ServiceOption`, `trade.WithIDGenerator(f func() string) ServiceOption`, `trade.WithLogger(l *slog.Logger) ServiceOption`
  - `func (s *Service) PlaceOrder(ctx context.Context, in PlaceOrder) (Order, error)`
  - `func orderFromRecord(rec store.OrderRecord) Order` — used by Task 9 as well

- [ ] **Step 1: Write the fakes**

Create `internal/trade/fakes_test.go`:

```go
package trade

import (
	"context"
	"sync"
	"time"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// fakeSpotClient records every call and returns scripted results. Call counts
// matter as much as return values here: the tests assert that an order is
// attempted exactly once, and that a rejected request never reaches Binance.
type fakeSpotClient struct {
	mu sync.Mutex

	newOrderCalls   []binance.NewOrderRequest
	queryOrderCalls []binance.QueryOrderRequest

	newOrderResp binance.NewOrderResponse
	newOrderErr  error

	queryOrderResp binance.OrderStatusRecord
	queryOrderErr  error
}

func (f *fakeSpotClient) NewOrder(_ context.Context, req binance.NewOrderRequest) (binance.NewOrderResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newOrderCalls = append(f.newOrderCalls, req)
	return f.newOrderResp, f.newOrderErr
}

func (f *fakeSpotClient) QueryOrder(_ context.Context, req binance.QueryOrderRequest) (binance.OrderStatusRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queryOrderCalls = append(f.queryOrderCalls, req)
	return f.queryOrderResp, f.queryOrderErr
}

func (f *fakeSpotClient) newOrderCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.newOrderCalls)
}

func (f *fakeSpotClient) lastNewOrder() binance.NewOrderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.newOrderCalls[len(f.newOrderCalls)-1]
}

func (f *fakeSpotClient) lastQueryOrder() binance.QueryOrderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queryOrderCalls[len(f.queryOrderCalls)-1]
}

func (f *fakeSpotClient) queryOrderCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queryOrderCalls)
}

// fakeOrderRepo is an in-memory OrderRepository. It reproduces the behaviours
// the domain depends on -- the duplicate-client-order-id error and not-found --
// and nothing else; the real constraints are covered by the store integration
// tests.
type fakeOrderRepo struct {
	mu sync.Mutex

	records map[string]*store.OrderRecord // keyed by client order id
	order   []string                      // insertion order, for List
	nextID  int64
	now     time.Time

	createErr        error
	markSubmittedErr error
	markFailedErr    error
	getErr           error
	listErr          error
}

func newFakeOrderRepo() *fakeOrderRepo {
	return &fakeOrderRepo{
		records: map[string]*store.OrderRecord{},
		nextID:  1,
		now:     time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
	}
}

func (f *fakeOrderRepo) Create(_ context.Context, p store.CreateOrderParams) (store.OrderRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.createErr != nil {
		return store.OrderRecord{}, f.createErr
	}
	if _, exists := f.records[p.ClientOrderID]; exists {
		return store.OrderRecord{}, store.ErrDuplicateClientOrderID
	}

	rec := store.OrderRecord{
		ID:            f.nextID,
		AccountID:     p.AccountID,
		ClientOrderID: p.ClientOrderID,
		Symbol:        p.Symbol,
		Side:          p.Side,
		OrderType:     p.OrderType,
		Quantity:      p.Quantity,
		QuoteOrderQty: p.QuoteOrderQty,
		Price:         p.Price,
		TimeInForce:   p.TimeInForce,
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     f.now,
		UpdatedAt:     f.now,
	}
	f.nextID++
	f.records[p.ClientOrderID] = &rec
	f.order = append(f.order, p.ClientOrderID)

	return rec, nil
}

func (f *fakeOrderRepo) MarkSubmitted(ctx context.Context, p store.MarkOrderSubmittedParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if f.markSubmittedErr != nil {
		return f.markSubmittedErr
	}
	rec, ok := f.records[p.ClientOrderID]
	if !ok {
		return store.ErrNotFound
	}

	orderID := p.BinanceOrderID
	status := p.OrderStatus
	executed := p.ExecutedQty
	cumulative := p.CumulativeQuoteQty
	transactTime := p.TransactTime

	rec.SubmitState = string(SubmitStateSubmitted)
	rec.BinanceOrderID = &orderID
	rec.OrderStatus = &status
	rec.ExecutedQty = &executed
	rec.CumulativeQuoteQty = &cumulative
	rec.TransactTime = &transactTime
	rec.ResponsePayload = p.ResponsePayload
	return nil
}

func (f *fakeOrderRepo) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if f.markFailedErr != nil {
		return f.markFailedErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.ErrNotFound
	}
	rec.SubmitState = string(SubmitStateFailed)
	rec.BinanceErrorCode = &code
	rec.BinanceErrorMsg = &msg
	return nil
}

func (f *fakeOrderRepo) GetByClientOrderID(_ context.Context, clientOrderID string) (store.OrderRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.getErr != nil {
		return store.OrderRecord{}, f.getErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.OrderRecord{}, store.ErrNotFound
	}
	return *rec, nil
}

func (f *fakeOrderRepo) List(_ context.Context, filter store.OrderListFilter) ([]store.OrderRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.listErr != nil {
		return nil, f.listErr
	}

	matched := []store.OrderRecord{}
	for i := len(f.order) - 1; i >= 0; i-- { // newest first
		rec := f.records[f.order[i]]
		if filter.Symbol != nil && rec.Symbol != *filter.Symbol {
			continue
		}
		if filter.SubmitState != nil && rec.SubmitState != *filter.SubmitState {
			continue
		}
		if filter.Side != nil && rec.Side != *filter.Side {
			continue
		}
		matched = append(matched, *rec)
	}

	if filter.Offset >= len(matched) {
		return []store.OrderRecord{}, nil
	}
	matched = matched[filter.Offset:]
	if filter.Limit > 0 && len(matched) > filter.Limit {
		matched = matched[:filter.Limit]
	}
	return matched, nil
}

// state reads a record's submit_state, for assertions.
func (f *fakeOrderRepo) state(clientOrderID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.records[clientOrderID]
	if !ok {
		return ""
	}
	return rec.SubmitState
}

func (f *fakeOrderRepo) get(clientOrderID string) store.OrderRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.records[clientOrderID]
}

// seed inserts a record directly, bypassing Create, for read-flow tests.
func (f *fakeOrderRepo) seed(rec store.OrderRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := rec
	f.records[rec.ClientOrderID] = &copied
	f.order = append(f.order, rec.ClientOrderID)
}

// testService builds a Service whose client order ids are deterministic.
func testService(client SpotClient, repo OrderRepository) *Service {
	return NewService(client, repo, []string{"BTCUSDT", "ETHUSDT"},
		WithIDGenerator(func() string { return "generated-id" }),
		WithLogger(discardLogger()),
	)
}
```

`fakes_test.go` is `package trade` while `helpers_test.go` from Task 6 is `package trade_test`, so they cannot share helpers. Put `discardLogger` in `fakes_test.go`, and add `"io"` and `"log/slog"` to that file's imports:

```go
func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
```

- [ ] **Step 2: Write the failing placement tests**

Create `internal/trade/service_place_test.go` (in-package, `package trade`):

```go
package trade

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

func filledResponse() binance.NewOrderResponse {
	return binance.NewOrderResponse{
		Symbol:              "BTCUSDT",
		OrderID:             28,
		ClientOrderID:       "generated-id",
		TransactTime:        1507725176595,
		OrigQty:             "0.00231000",
		ExecutedQty:         "0.00231000",
		CummulativeQuoteQty: "99.98000000",
		Status:              "FILLED",
		Type:                "MARKET",
		Side:                "BUY",
		Fills: []binance.OrderFill{{
			Price: "43281.38000000", Qty: "0.00231000",
			Commission: "0.00009990", CommissionAsset: "BNB", TradeID: 56,
		}},
	}
}

func TestPlaceOrderSubmitsOnceAndRecordsSnapshot(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	order, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.NoError(t, err)

	// Exactly one attempt, always.
	assert.Equal(t, 1, client.newOrderCallCount())

	sent := client.lastNewOrder()
	assert.Equal(t, "BTCUSDT", sent.Symbol)
	assert.Equal(t, "BUY", sent.Side)
	assert.Equal(t, "MARKET", sent.Type)
	assert.Equal(t, "100", sent.QuoteOrderQty)
	assert.Empty(t, sent.Quantity)
	assert.Equal(t, "generated-id", sent.NewClientOrderID)

	assert.Equal(t, "generated-id", order.ClientOrderID)
	assert.Equal(t, SubmitStateSubmitted, order.SubmitState)
	require.NotNil(t, order.BinanceOrderID)
	assert.Equal(t, int64(28), *order.BinanceOrderID)
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusFilled, *order.Status)
	require.NotNil(t, order.StatusRaw)
	assert.Equal(t, "FILLED", *order.StatusRaw)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceSnapshot, *order.StatusSource)
	require.NotNil(t, order.ExecutedQty)
	assert.Equal(t, "0.00231", order.ExecutedQty.String())
	require.NotNil(t, order.CumulativeQuoteQty)
	assert.Equal(t, "99.98", order.CumulativeQuoteQty.String())
	require.NotNil(t, order.TransactTime)
	assert.Equal(t, int64(1507725176595), order.TransactTime.UnixMilli())

	require.Len(t, order.Fills, 1)
	assert.Equal(t, "43281.38", order.Fills[0].Price.String())
	assert.Equal(t, "0.0000999", order.Fills[0].Commission.String())
	assert.Equal(t, "BNB", order.Fills[0].CommissionAsset)
	assert.Equal(t, int64(56), order.Fills[0].TradeID)

	assert.Equal(t, "submitted", repo.state("generated-id"))
	assert.NotEmpty(t, repo.get("generated-id").ResponsePayload,
		"the raw response is the only durable record of commission and fill prices")
}

func TestPlaceOrderUsesCallerClientOrderID(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	in := marketOrder()
	in.ClientOrderID = "caller-supplied"

	order, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)

	assert.Equal(t, "caller-supplied", order.ClientOrderID)
	assert.Equal(t, "caller-supplied", client.lastNewOrder().NewClientOrderID)
}

func TestPlaceOrderSendsQuantityWhenGiven(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	svc := testService(client, newFakeOrderRepo())

	in := marketOrder()
	in.QuoteOrderQty = nil
	in.Quantity = decP("0.001")

	_, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)

	sent := client.lastNewOrder()
	assert.Equal(t, "0.001", sent.Quantity)
	assert.Empty(t, sent.QuoteOrderQty)
}

func TestPlaceOrderNormalisesSymbolAndSide(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	svc := testService(client, newFakeOrderRepo())

	in := marketOrder()
	in.Symbol = " btcusdt "

	_, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)

	assert.Equal(t, "BTCUSDT", client.lastNewOrder().Symbol)
}

func TestPlaceOrderRejectsDisallowedSymbolWithoutCallingBinance(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	in := marketOrder()
	in.Symbol = "DOGEUSDT"

	_, err := svc.PlaceOrder(context.Background(), in)

	require.ErrorIs(t, err, ErrInvalidRequest)
	// A rejected request must create nothing and reach nothing.
	assert.Equal(t, 0, client.newOrderCallCount())
	assert.Equal(t, "", repo.state("generated-id"))
}

func TestPlaceOrderMarksFailedWhenBinanceDeclines(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusBadRequest,
		Code:       -2010,
		Msg:        "Account has insufficient balance for requested action.",
		Kind:       binance.ErrKindRejected,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())

	require.Error(t, err)

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	// Binance never accepted it, so there is no order id to reconcile against.
	assert.Nil(t, submitFailure.BinanceOrderID)

	// Binance answered and declined, so the order definitively did not execute.
	assert.Equal(t, "failed", repo.state("generated-id"))

	var apiErr *binance.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, -2010, apiErr.Code)
}

func TestPlaceOrderMarksFailedOnAuthFailure(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusUnauthorized, Code: -2015, Kind: binance.ErrKindAuth,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// An auth failure means Binance answered and declined before executing
	// anything, so the row is not left in doubt.
	assert.Equal(t, "failed", repo.state("generated-id"))
}

func TestPlaceOrderLeavesRowPendingOnNetworkFailure(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded",
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// THE POINT OF THE TABLE. A timeout does not tell us whether the order was
	// delivered, and 'pending' is the durable record of that uncertainty. Do not
	// "fix" this to 'failed'.
	assert.Equal(t, "pending", repo.state("generated-id"))

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	assert.Nil(t, submitFailure.BinanceOrderID)
}

func TestPlaceOrderLeavesRowPendingOnServerError(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusInternalServerError, Kind: binance.ErrKindServer,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// Binance may or may not have executed it. Unknown, so pending.
	assert.Equal(t, "pending", repo.state("generated-id"))
}

func TestPlaceOrderReportsOrderIDWhenBookkeepingFails(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	repo.markSubmittedErr = errors.New("connection reset")
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	// The worst state this service can reach: the order IS placed and only our
	// bookkeeping failed. The order id must be reported so it can be reconciled,
	// and the error must never imply the order did not happen.
	require.NotNil(t, submitFailure.BinanceOrderID)
	assert.Equal(t, int64(28), *submitFailure.BinanceOrderID)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	assert.Contains(t, err.Error(), "28")
	assert.Contains(t, err.Error(), "reconcil")
}

func TestPlaceOrderSurvivesCallerCancellationAfterBinanceAnswers(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	// The caller gives up while the request is in flight. Binance has already
	// answered, so the bookkeeping write must not inherit the dead context: a
	// client-side timeout must not turn a placed order into an unrecorded one.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	order, err := svc.PlaceOrder(ctx, marketOrder())
	require.NoError(t, err)
	assert.Equal(t, SubmitStateSubmitted, order.SubmitState)
	assert.Equal(t, "submitted", repo.state("generated-id"))
}

func TestPlaceOrderReportsDuplicateWithOriginalRecord(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	in := marketOrder()
	in.ClientOrderID = "repeat"

	_, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 1, client.newOrderCallCount())

	_, err = svc.PlaceOrder(context.Background(), in)
	require.Error(t, err)

	// A repeat must not reach Binance at all.
	assert.Equal(t, 1, client.newOrderCallCount())

	require.ErrorIs(t, err, ErrDuplicateClientOrderID)
	var dup *DuplicateSubmission
	require.ErrorAs(t, err, &dup)
	assert.Equal(t, "repeat", dup.ClientOrderID)
	require.NotNil(t, dup.Existing)
	assert.Equal(t, SubmitStateSubmitted, dup.Existing.SubmitState)
}

func TestPlaceOrderStillReports409WhenOriginalCannotBeFetched(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	repo.createErr = store.ErrDuplicateClientOrderID
	repo.getErr = errors.New("connection reset")
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())

	// The conflict must survive even when the enrichment fetch fails; only the
	// record is lost, never the 409.
	require.ErrorIs(t, err, ErrDuplicateClientOrderID)
	var dup *DuplicateSubmission
	require.ErrorAs(t, err, &dup)
	assert.Nil(t, dup.Existing)
}

func TestPlaceOrderRecordsUnknownBinanceStatus(t *testing.T) {
	resp := filledResponse()
	resp.Status = "SOMETHING_BINANCE_INVENTED"
	client := &fakeSpotClient{newOrderResp: resp}
	svc := testService(client, newFakeOrderRepo())

	order, err := svc.PlaceOrder(context.Background(), marketOrder())

	// An undocumented status must never fail the request, and the raw value must
	// survive so it can be diagnosed.
	require.NoError(t, err)
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusUnknown, *order.Status)
	require.NotNil(t, order.StatusRaw)
	assert.Equal(t, "SOMETHING_BINANCE_INVENTED", *order.StatusRaw)
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `go test ./internal/trade/ -run TestPlaceOrder -v`
Expected: FAIL — `NewService` and `PlaceOrder` undefined.

- [ ] **Step 4: Write `service.go`**

Create `internal/trade/service.go`:

```go
package trade

import (
	"log/slog"
	"strings"

	"github.com/google/uuid"
)

// defaultAccountID is the single account this service manages today. The field
// exists so multi-account support needs no schema or interface change.
const defaultAccountID = "default"

// Service is the trading domain service. It owns order placement and the order
// read flows.
type Service struct {
	client         SpotClient
	repo           OrderRepository
	accountID      string
	allowedSymbols map[string]bool
	newID          func() string
	logger         *slog.Logger
}

// ServiceOption customises a Service.
type ServiceOption func(*Service)

// WithAccountID sets the account these orders belong to.
func WithAccountID(id string) ServiceOption {
	return func(s *Service) { s.accountID = id }
}

// WithIDGenerator replaces the client order id generator, which makes placements
// deterministic in tests.
func WithIDGenerator(f func() string) ServiceOption {
	return func(s *Service) { s.newID = f }
}

// WithLogger sets the logger. Order placement logs its parameters and its
// outcome: an order's symbol, side, and quantity are not secrets the way a
// withdrawal address is, and having them in the log is what makes a trading
// incident diagnosable.
func WithLogger(logger *slog.Logger) ServiceOption {
	return func(s *Service) { s.logger = logger }
}

// NewService builds a Service. allowedSymbols is required, not optional: it is
// the guard that stops an order reaching an unintended trading pair, so there is
// no constructor that omits it.
func NewService(client SpotClient, repo OrderRepository, allowedSymbols []string, opts ...ServiceOption) *Service {
	allowed := make(map[string]bool, len(allowedSymbols))
	for _, symbol := range allowedSymbols {
		allowed[strings.ToUpper(strings.TrimSpace(symbol))] = true
	}

	s := &Service{
		client:         client,
		repo:           repo,
		accountID:      defaultAccountID,
		allowedSymbols: allowed,
		newID:          newClientOrderID,
		logger:         slog.Default(),
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// newClientOrderID returns a dash-free UUID. Dashes are stripped so the value
// passes this package's own client order id validation and is safe inside any
// comma- or dash-sensitive Binance parameter.
func newClientOrderID() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}
```

- [ ] **Step 5: Write `service_place.go`**

Create `internal/trade/service_place.go`:

```go
package trade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// bookkeepingWriteTimeout bounds the post-answer writes (MarkSubmitted,
// MarkFailed). They run on a context detached from the caller's, so this is the
// only thing that can still bound them.
const bookkeepingWriteTimeout = 5 * time.Second

// PlaceOrder places an order on Binance using a write-then-call flow.
//
//  1. validate, so a bad request creates nothing and reaches nothing
//  2. write a row in 'pending' state, which also enforces idempotency
//  3. call Binance exactly once, never retried
//  4. on success, record the order id and the execution snapshot
//  5. on an answer from Binance declining the request, move to 'failed'
//  6. on a network failure or a 5xx, LEAVE THE ROW PENDING
//
// Step 6 is the reason this table exists. A timeout does not tell us whether the
// order was delivered, and 'pending' is the durable record of that uncertainty.
// Binance's newClientOrderId does not rescue us here: it rejects a reused id only
// while the previous order is still open, and a market order is never still open,
// so a retry would place a second order. Resolve an unknown outcome by querying
// the order, which GetOrder does.
func (s *Service) PlaceOrder(ctx context.Context, in PlaceOrder) (Order, error) {
	if err := validatePlaceOrder(in, s.allowedSymbols); err != nil {
		return Order{}, err
	}

	// Binance expects upper-case symbols and sides.
	in.Symbol = strings.ToUpper(strings.TrimSpace(in.Symbol))
	in.Side = Side(strings.ToUpper(strings.TrimSpace(string(in.Side))))
	in.Type = OrderType(strings.ToUpper(strings.TrimSpace(string(in.Type))))

	clientOrderID := in.ClientOrderID
	if clientOrderID == "" {
		clientOrderID = s.newID()
	}

	// Amounts cross every boundary as exact decimal strings.
	quantity := amountString(in.Quantity)
	quoteOrderQty := amountString(in.QuoteOrderQty)
	price := amountString(in.Price)
	timeInForce := timeInForceString(in.TimeInForce)

	payload, err := auditPayload(in, clientOrderID, quantity, quoteOrderQty, price, timeInForce)
	if err != nil {
		return Order{}, err
	}

	rec, err := s.repo.Create(ctx, store.CreateOrderParams{
		AccountID:      s.accountID,
		ClientOrderID:  clientOrderID,
		Symbol:         in.Symbol,
		Side:           string(in.Side),
		OrderType:      string(in.Type),
		Quantity:       in.Quantity,
		QuoteOrderQty:  in.QuoteOrderQty,
		Price:          in.Price,
		TimeInForce:    optionalString(timeInForce),
		RequestPayload: payload,
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicateClientOrderID) {
			return Order{}, s.duplicateSubmissionError(ctx, clientOrderID)
		}
		return Order{}, fmt.Errorf("record order: %w", err)
	}

	s.logger.Info("placing order",
		slog.String("client_order_id", clientOrderID),
		slog.String("symbol", in.Symbol),
		slog.String("side", string(in.Side)),
		slog.String("type", string(in.Type)),
		slog.String("quantity", quantity),
		slog.String("quote_order_qty", quoteOrderQty))

	// Exactly one attempt. NewOrder is marked noRetry inside the client.
	resp, submitErr := s.client.NewOrder(ctx, binance.NewOrderRequest{
		Symbol:           in.Symbol,
		Side:             string(in.Side),
		Type:             string(in.Type),
		Quantity:         quantity,
		QuoteOrderQty:    quoteOrderQty,
		Price:            price,
		TimeInForce:      timeInForce,
		NewClientOrderID: clientOrderID,
	})
	if submitErr != nil {
		s.recordSubmitFailure(ctx, clientOrderID, submitErr)
		return Order{}, &SubmitFailure{ClientOrderID: clientOrderID, Err: submitErr}
	}

	snapshot, err := snapshotFromResponse(resp)
	if err != nil {
		// Binance accepted the order; we cannot parse its own figures back. The
		// order exists, so this must be reported as such, never as a failure to
		// place it.
		return Order{}, &SubmitFailure{
			ClientOrderID:  clientOrderID,
			BinanceOrderID: &resp.OrderID,
			Err: fmt.Errorf("order was placed on binance as %d but its response could not be parsed, "+
				"client order id %s needs reconciliation: %w", resp.OrderID, clientOrderID, err),
		}
	}

	rawResponse, err := json.Marshal(resp)
	if err != nil {
		return Order{}, &SubmitFailure{
			ClientOrderID:  clientOrderID,
			BinanceOrderID: &resp.OrderID,
			Err: fmt.Errorf("order was placed on binance as %d but encoding its response failed, "+
				"client order id %s needs reconciliation: %w", resp.OrderID, clientOrderID, err),
		}
	}

	// From here on Binance has already answered, so this write must not be at the
	// mercy of a caller who has already given up: a client-side timeout must not
	// turn a placed order into an unrecorded one.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingWriteTimeout)
	defer cancel()
	if err := s.repo.MarkSubmitted(writeCtx, store.MarkOrderSubmittedParams{
		ClientOrderID:      clientOrderID,
		BinanceOrderID:     resp.OrderID,
		OrderStatus:        resp.Status,
		ExecutedQty:        snapshot.executedQty,
		CumulativeQuoteQty: snapshot.cumulativeQuoteQty,
		TransactTime:       snapshot.transactTime,
		ResponsePayload:    rawResponse,
	}); err != nil {
		// The order IS placed; only our bookkeeping failed. Report the error so
		// the caller knows the record may be stale, but never imply the order did
		// not happen.
		return Order{}, &SubmitFailure{
			ClientOrderID:  clientOrderID,
			BinanceOrderID: &resp.OrderID,
			Err: fmt.Errorf(
				"order was placed on binance as %d but recording it failed, "+
					"client order id %s needs reconciliation: %w", resp.OrderID, clientOrderID, err),
		}
	}

	s.logger.Info("order placed",
		slog.String("client_order_id", clientOrderID),
		slog.Int64("binance_order_id", resp.OrderID),
		slog.String("order_status", resp.Status),
		slog.String("executed_qty", snapshot.executedQty.String()),
		slog.String("cumulative_quote_qty", snapshot.cumulativeQuoteQty.String()))

	order := orderFromRecord(rec)
	order.SubmitState = SubmitStateSubmitted
	order.BinanceOrderID = &resp.OrderID
	applySnapshot(&order, resp.Status, snapshot)
	order.Fills = snapshot.fills

	return order, nil
}

// recordSubmitFailure decides what a failed Binance call means for the row.
//
// If Binance answered and declined -- a business rejection, an auth failure, or a
// rate limit -- the order definitively did not execute, so the row is 'failed'.
// If the call never got a well-formed answer, or Binance returned 5xx, the
// outcome is unknown and the row stays 'pending'.
func (s *Service) recordSubmitFailure(ctx context.Context, clientOrderID string, submitErr error) {
	var apiErr *binance.APIError
	if !errors.As(submitErr, &apiErr) {
		s.logger.Warn("order submission failed with an unrecognised error; row left pending",
			slog.String("client_order_id", clientOrderID),
			slog.String("error", submitErr.Error()))
		return // unknown shape; treat as unknown outcome
	}

	switch apiErr.Kind {
	case binance.ErrKindRejected, binance.ErrKindAuth, binance.ErrKindRateLimit:
		s.logger.Info("order declined by binance",
			slog.String("client_order_id", clientOrderID),
			slog.Int("binance_code", apiErr.Code),
			slog.String("kind", apiErr.Kind.String()))

		// Best effort: the caller already has the real error, and losing this
		// bookkeeping update is less bad than masking the Binance failure. It
		// must not be silent, though, so a stuck-pending row can still be
		// diagnosed. This write runs after Binance has already answered, so it
		// must not inherit a caller context that may already be cancelled.
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingWriteTimeout)
		defer cancel()
		if err := s.repo.MarkFailed(writeCtx, clientOrderID, apiErr.Code, apiErr.Msg); err != nil {
			s.logger.Warn("failed to record order failure; row may be left pending",
				slog.String("client_order_id", clientOrderID),
				slog.Int("binance_code", apiErr.Code),
				slog.String("error", err.Error()))
		}
	case binance.ErrKindNetwork, binance.ErrKindServer:
		// Deliberately leave the row pending: we do not know whether the order
		// was placed. Do not "tidy up" this branch.
		s.logger.Warn("order outcome unknown; row left pending for reconciliation",
			slog.String("client_order_id", clientOrderID),
			slog.String("kind", apiErr.Kind.String()),
			slog.Int("http_status", apiErr.HTTPStatus))
	}
}

// duplicateSubmissionError builds the error returned for a repeat
// client_order_id, fetching the original record so the caller can learn what
// happened the first time. If the fetch fails, the conflict is still returned
// rather than masked -- only the enrichment is lost.
func (s *Service) duplicateSubmissionError(ctx context.Context, clientOrderID string) error {
	dup := &DuplicateSubmission{ClientOrderID: clientOrderID}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		return dup
	}
	order := orderFromRecord(rec)
	dup.Existing = &order
	return dup
}

// executionSnapshot is the parsed execution detail from a placement response.
type executionSnapshot struct {
	executedQty        decimal.Decimal
	cumulativeQuoteQty decimal.Decimal
	transactTime       time.Time
	fills              []Fill
}

// snapshotFromResponse parses Binance's own figures. Binance sends every amount
// as a string precisely so no precision is lost; it is parsed here, never
// through a float.
func snapshotFromResponse(resp binance.NewOrderResponse) (executionSnapshot, error) {
	executedQty, err := parseBinanceAmount("executedQty", resp.ExecutedQty)
	if err != nil {
		return executionSnapshot{}, err
	}
	cumulativeQuoteQty, err := parseBinanceAmount("cummulativeQuoteQty", resp.CummulativeQuoteQty)
	if err != nil {
		return executionSnapshot{}, err
	}

	fills := make([]Fill, 0, len(resp.Fills))
	for i, raw := range resp.Fills {
		price, err := parseBinanceAmount(fmt.Sprintf("fills[%d].price", i), raw.Price)
		if err != nil {
			return executionSnapshot{}, err
		}
		qty, err := parseBinanceAmount(fmt.Sprintf("fills[%d].qty", i), raw.Qty)
		if err != nil {
			return executionSnapshot{}, err
		}
		commission, err := parseBinanceAmount(fmt.Sprintf("fills[%d].commission", i), raw.Commission)
		if err != nil {
			return executionSnapshot{}, err
		}
		fills = append(fills, Fill{
			Price:           price,
			Qty:             qty,
			Commission:      commission,
			CommissionAsset: raw.CommissionAsset,
			TradeID:         raw.TradeID,
		})
	}

	return executionSnapshot{
		executedQty:        executedQty,
		cumulativeQuoteQty: cumulativeQuoteQty,
		transactTime:       time.UnixMilli(resp.TransactTime).UTC(),
		fills:              fills,
	}, nil
}

// applySnapshot fills in an Order's status trio and execution figures. Status,
// StatusRaw, and StatusSource are set together so they can never disagree.
func applySnapshot(order *Order, rawStatus string, snapshot executionSnapshot) {
	status := OrderStatusFromBinance(rawStatus)
	raw := rawStatus
	source := StatusSourceSnapshot

	order.Status = &status
	order.StatusRaw = &raw
	order.StatusSource = &source

	executedQty := snapshot.executedQty
	cumulativeQuoteQty := snapshot.cumulativeQuoteQty
	transactTime := snapshot.transactTime

	order.ExecutedQty = &executedQty
	order.CumulativeQuoteQty = &cumulativeQuoteQty
	order.TransactTime = &transactTime
}

// auditPayload records exactly what was sent, for audit, and gives future Binance
// parameters somewhere to land without a schema change. It must never contain
// credentials.
func auditPayload(in PlaceOrder, clientOrderID, quantity, quoteOrderQty, price, timeInForce string) ([]byte, error) {
	payload := map[string]any{
		"symbol":          in.Symbol,
		"side":            string(in.Side),
		"type":            string(in.Type),
		"client_order_id": clientOrderID,
	}
	for key, value := range map[string]string{
		"quantity":        quantity,
		"quote_order_qty": quoteOrderQty,
		"price":           price,
		"time_in_force":   timeInForce,
	} {
		if value != "" {
			payload[key] = value
		}
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode audit payload: %w", err)
	}
	return encoded, nil
}

// orderFromRecord converts a stored row into the domain view. The status trio is
// populated only when the row carries a snapshot.
func orderFromRecord(rec store.OrderRecord) Order {
	out := Order{
		ClientOrderID:      rec.ClientOrderID,
		SubmitState:        SubmitState(rec.SubmitState),
		CreatedAt:          rec.CreatedAt,
		Symbol:             rec.Symbol,
		Side:               Side(rec.Side),
		Type:               OrderType(rec.OrderType),
		Quantity:           rec.Quantity,
		QuoteOrderQty:      rec.QuoteOrderQty,
		Price:              rec.Price,
		BinanceOrderID:     rec.BinanceOrderID,
		ExecutedQty:        rec.ExecutedQty,
		CumulativeQuoteQty: rec.CumulativeQuoteQty,
		TransactTime:       rec.TransactTime,
		Fills:              []Fill{},
		Info:               rec.BinanceErrorMsg,
	}

	if rec.TimeInForce != nil {
		tif := TimeInForce(*rec.TimeInForce)
		out.TimeInForce = &tif
	}

	if rec.OrderStatus != nil {
		status := OrderStatusFromBinance(*rec.OrderStatus)
		raw := *rec.OrderStatus
		source := StatusSourceSnapshot
		out.Status = &status
		out.StatusRaw = &raw
		out.StatusSource = &source
	}

	return out
}

// parseBinanceAmount converts one of Binance's string amounts to a decimal,
// treating an absent value as zero. Binance omits some figures entirely on an
// unfilled order rather than sending "0".
func parseBinanceAmount(field, raw string) (decimal.Decimal, error) {
	if strings.TrimSpace(raw) == "" {
		return decimal.Zero, nil
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("parse binance %s %q: %w", field, raw, err)
	}
	return d, nil
}

func amountString(d *decimal.Decimal) string {
	if d == nil {
		return ""
	}
	return d.String()
}

func timeInForceString(t *TimeInForce) string {
	if t == nil {
		return ""
	}
	return string(*t)
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
```

- [ ] **Step 6: Run the tests to verify they pass**

Run: `go test ./internal/trade/... && go vet ./...`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/trade
git commit -m "Add order placement with write-then-call flow"
```

---

### Task 9: `internal/trade` order read flows

**Files:**
- Create: `internal/trade/service_query.go`
- Create: `internal/trade/service_query_test.go`

**Interfaces:**
- Consumes: `orderFromRecord`, `applySnapshot`, `parseBinanceAmount` (Task 8); `OrderQuery`, `Order` (Task 6).
- Produces:
  - `func (s *Service) GetOrder(ctx context.Context, clientOrderID string) (Order, error)`
  - `func (s *Service) ListOrders(ctx context.Context, q OrderQuery) ([]Order, error)`

- [ ] **Step 1: Write the failing tests**

Create `internal/trade/service_query_test.go` (in-package, `package trade`):

```go
package trade

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

func strP(s string) *string { return &s }
func i64P(v int64) *int64   { return &v }

// pendingRecord is a row whose submission outcome is unknown: no order id, no
// snapshot. This is the row GetOrder exists to resolve.
func pendingRecord(clientOrderID string) store.OrderRecord {
	return store.OrderRecord{
		ID:            1,
		AccountID:     "default",
		ClientOrderID: clientOrderID,
		Symbol:        "BTCUSDT",
		Side:          "BUY",
		OrderType:     "MARKET",
		QuoteOrderQty: decP("100"),
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
	}
}

func submittedRecord(clientOrderID string) store.OrderRecord {
	rec := pendingRecord(clientOrderID)
	rec.SubmitState = string(SubmitStateSubmitted)
	rec.BinanceOrderID = i64P(28)
	rec.OrderStatus = strP("FILLED")
	rec.ExecutedQty = decP("0.00231")
	rec.CumulativeQuoteQty = decP("99.98")
	return rec
}

func TestGetOrderOverlaysLiveStatus(t *testing.T) {
	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{
		Symbol:              "BTCUSDT",
		OrderID:             28,
		Status:              "PARTIALLY_FILLED",
		ExecutedQty:         "0.00100000",
		CummulativeQuoteQty: "43.28000000",
		UpdateTime:          1507725176595,
	}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	// The query is scoped by the symbol from our own record and keyed by our own
	// client order id -- the handle that exists even on a pending row.
	sent := client.lastQueryOrder()
	assert.Equal(t, "BTCUSDT", sent.Symbol)
	assert.Equal(t, "cid-1", sent.OrigClientOrderID)
	assert.Nil(t, sent.OrderID)

	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusPartiallyFilled, *order.Status)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceLive, *order.StatusSource)
	require.NotNil(t, order.ExecutedQty)
	assert.Equal(t, "0.001", order.ExecutedQty.String())
	require.NotNil(t, order.CumulativeQuoteQty)
	assert.Equal(t, "43.28", order.CumulativeQuoteQty.String())
}

func TestGetOrderResolvesPendingRow(t *testing.T) {
	// The recovery path: the submission timed out, so our row has no order id,
	// but Binance did receive it.
	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{
		Symbol: "BTCUSDT", OrderID: 28, Status: "FILLED",
		ExecutedQty: "0.00231000", CummulativeQuoteQty: "99.98000000",
	}}
	repo := newFakeOrderRepo()
	repo.seed(pendingRecord("cid-timeout"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-timeout")
	require.NoError(t, err)

	// submit_state stays pending: it records what OUR request did, and that is
	// still unresolved in our own bookkeeping. The live status is what tells the
	// caller the order actually exists.
	assert.Equal(t, SubmitStatePending, order.SubmitState)
	require.NotNil(t, order.BinanceOrderID)
	assert.Equal(t, int64(28), *order.BinanceOrderID)
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusFilled, *order.Status)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceLive, *order.StatusSource)
}

func TestGetOrderSwallowsEnrichmentFailure(t *testing.T) {
	client := &fakeSpotClient{queryOrderErr: &binance.APIError{Kind: binance.ErrKindServer}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")

	// Enrichment is additive. During a Binance outage our own record is exactly
	// what a reconciliation caller needs, so the failure must not mask it.
	require.NoError(t, err)
	assert.Equal(t, "cid-1", order.ClientOrderID)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceSnapshot, *order.StatusSource, "falls back to the stored snapshot")
}

func TestGetOrderLeavesStatusUnsetWhenPendingAndBinanceUnreachable(t *testing.T) {
	client := &fakeSpotClient{queryOrderErr: &binance.APIError{Kind: binance.ErrKindNetwork}}
	repo := newFakeOrderRepo()
	repo.seed(pendingRecord("cid-timeout"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-timeout")
	require.NoError(t, err)

	// Nothing is known about the order's fate, and the response must say so
	// rather than inventing a status. The trio stays all-nil together.
	assert.Nil(t, order.Status)
	assert.Nil(t, order.StatusRaw)
	assert.Nil(t, order.StatusSource)
}

func TestGetOrderRequiresClientOrderID(t *testing.T) {
	svc := testService(&fakeSpotClient{}, newFakeOrderRepo())

	_, err := svc.GetOrder(context.Background(), "  ")
	assert.ErrorIs(t, err, ErrInvalidRequest)
}

func TestGetOrderReportsNotFound(t *testing.T) {
	repo := newFakeOrderRepo()
	svc := testService(&fakeSpotClient{}, repo)

	_, err := svc.GetOrder(context.Background(), "nope")

	assert.ErrorIs(t, err, ErrNotFound)
}

func TestListOrdersReadsOwnRecordsWithoutCallingBinance(t *testing.T) {
	client := &fakeSpotClient{}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	repo.seed(pendingRecord("cid-2"))
	svc := testService(client, repo)

	orders, err := svc.ListOrders(context.Background(), OrderQuery{})
	require.NoError(t, err)

	require.Len(t, orders, 2)
	// N records would mean N Binance calls, so the list deliberately does not
	// enrich.
	assert.Equal(t, 0, client.queryOrderCallCount())
	assert.Equal(t, "cid-2", orders[0].ClientOrderID, "newest first")
	// Empty, never nil: the HTTP layer renders [] rather than null.
	assert.NotNil(t, orders[1].Fills)
}

func TestListOrdersPassesFiltersThrough(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(&fakeSpotClient{}, repo)

	state := SubmitStateSubmitted
	side := SideBuy
	orders, err := svc.ListOrders(context.Background(), OrderQuery{
		Symbol:      " btcusdt ",
		Side:        &side,
		SubmitState: &state,
	})
	require.NoError(t, err)
	assert.Len(t, orders, 1)
}

func TestListOrdersRejectsUnfilterableStatus(t *testing.T) {
	svc := testService(&fakeSpotClient{}, newFakeOrderRepo())

	status := OrderStatusUnknown
	_, err := svc.ListOrders(context.Background(), OrderQuery{Status: &status})

	// unknown has no Binance equivalent, so it cannot select rows.
	assert.ErrorIs(t, err, ErrInvalidRequest)
}

func TestListOrdersValidatesWindowAndPaging(t *testing.T) {
	svc := testService(&fakeSpotClient{}, newFakeOrderRepo())
	start := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)

	_, err := svc.ListOrders(context.Background(), OrderQuery{StartTime: &start})
	assert.ErrorIs(t, err, ErrInvalidRequest)

	tooBig := MaxLimit + 1
	_, err = svc.ListOrders(context.Background(), OrderQuery{Limit: &tooBig})
	assert.ErrorIs(t, err, ErrInvalidRequest)
}

func TestListOrdersPropagatesRepositoryError(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.listErr = errors.New("connection reset")
	svc := testService(&fakeSpotClient{}, repo)

	_, err := svc.ListOrders(context.Background(), OrderQuery{})
	assert.Error(t, err)
}
```

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/trade/ -run 'TestGetOrder|TestListOrders' -v`
Expected: FAIL — `GetOrder` and `ListOrders` undefined.

- [ ] **Step 3: Write the implementation**

Create `internal/trade/service_query.go`:

```go
package trade

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// GetOrder fetches one order by the client order id, then overlays Binance's
// live status.
//
// The client order id is the key rather than Binance's order id because it is
// the handle that always exists: the service generates one when the caller does
// not supply it, and it is present even on a row whose submission outcome is
// unknown -- precisely the row that most needs looking up. It also gives us the
// symbol, which Binance requires on every order query.
//
// This is the recovery path for a placement whose outcome we never learned. A
// failed live query is swallowed: enrichment is additive, and during a Binance
// outage our own record is exactly what a reconciliation caller needs.
func (s *Service) GetOrder(ctx context.Context, clientOrderID string) (Order, error) {
	clientOrderID = strings.TrimSpace(clientOrderID)
	if clientOrderID == "" {
		return Order{}, invalid("client_order_id", "is required")
	}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		return Order{}, err
	}

	order := orderFromRecord(rec)
	s.overlayLiveStatus(ctx, &order)
	return order, nil
}

// overlayLiveStatus replaces the stored snapshot with Binance's current view.
// Any failure leaves the order exactly as our records have it.
func (s *Service) overlayLiveStatus(ctx context.Context, order *Order) {
	live, err := s.client.QueryOrder(ctx, binance.QueryOrderRequest{
		Symbol:            order.Symbol,
		OrigClientOrderID: order.ClientOrderID,
	})
	if err != nil {
		s.logger.Warn("live order status unavailable; returning our own record only",
			slog.String("client_order_id", order.ClientOrderID),
			slog.String("error", err.Error()))
		return
	}

	executedQty, err := parseBinanceAmount("executedQty", live.ExecutedQty)
	if err != nil {
		s.logger.Warn("live order status could not be parsed; returning our own record only",
			slog.String("client_order_id", order.ClientOrderID),
			slog.String("error", err.Error()))
		return
	}
	cumulativeQuoteQty, err := parseBinanceAmount("cummulativeQuoteQty", live.CummulativeQuoteQty)
	if err != nil {
		s.logger.Warn("live order status could not be parsed; returning our own record only",
			slog.String("client_order_id", order.ClientOrderID),
			slog.String("error", err.Error()))
		return
	}

	// A pending row has no order id of its own; Binance's answer is the first
	// evidence the order exists at all.
	if order.BinanceOrderID == nil && live.OrderID != 0 {
		orderID := live.OrderID
		order.BinanceOrderID = &orderID
	}

	applySnapshot(order, live.Status, executionSnapshot{
		executedQty:        executedQty,
		cumulativeQuoteQty: cumulativeQuoteQty,
		transactTime:       liveTransactTime(live),
		// Binance's order query returns no fills array, so whatever we recorded
		// at placement is left untouched.
		fills: order.Fills,
	})

	source := StatusSourceLive
	order.StatusSource = &source
}

// liveTransactTime prefers the order's own creation time and falls back to the
// last update, which is all Binance offers on some responses.
func liveTransactTime(live binance.OrderStatusRecord) time.Time {
	switch {
	case live.Time != 0:
		return time.UnixMilli(live.Time).UTC()
	case live.UpdateTime != 0:
		return time.UnixMilli(live.UpdateTime).UTC()
	default:
		return time.Time{}
	}
}

// ListOrders reads our own order records, newest first.
//
// It deliberately does not enrich from Binance: N records would mean N Binance
// calls. It also has no exchange-view counterpart, because Binance requires a
// symbol on every order query and so cannot answer "what did this service place
// today". Orders placed outside this service are therefore not visible here.
func (s *Service) ListOrders(ctx context.Context, q OrderQuery) ([]Order, error) {
	if err := validateWindow(q.StartTime, q.EndTime, MaxWindowDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	filter := store.OrderListFilter{
		BinanceOrderID: q.BinanceOrderID,
		StartTime:      q.StartTime,
		EndTime:        q.EndTime,
		Offset:         q.Offset,
		Limit:          limit,
	}

	if symbol := strings.ToUpper(strings.TrimSpace(q.Symbol)); symbol != "" {
		filter.Symbol = &symbol
	}
	if q.Side != nil {
		side := strings.ToUpper(string(*q.Side))
		filter.Side = &side
	}
	if q.Type != nil {
		orderType := strings.ToUpper(string(*q.Type))
		filter.OrderType = &orderType
	}
	if q.SubmitState != nil {
		state := string(*q.SubmitState)
		filter.SubmitState = &state
	}
	if q.Status != nil {
		raw, ok := OrderStatusToBinance(*q.Status)
		if !ok {
			return nil, invalid("status", fmt.Sprintf(
				"%q is not an order status that can be filtered on", *q.Status))
		}
		// The column stores Binance's own string, so the filter uses it too.
		filter.OrderStatus = &raw
	}

	records, err := s.repo.List(ctx, filter)
	if err != nil {
		return nil, err
	}

	out := make([]Order, 0, len(records))
	for _, rec := range records {
		out = append(out, orderFromRecord(rec))
	}
	return out, nil
}
```

- [ ] **Step 4: Run the tests to verify they pass**

Run: `go test ./internal/trade/... && go vet ./...`
Expected: PASS

- [ ] **Step 5: Commit**

```bash
git add internal/trade/service_query.go internal/trade/service_query_test.go
git commit -m "Add order read flows with live status overlay"
```

---

### Task 10: HTTP wire types and the order error envelope

**Files:**
- Modify: `internal/httpapi/dto.go` (append)
- Modify: `internal/httpapi/errors.go:33-45` (`errorBody`), `:47-63` (`errorDetail`), `statusForError`, `respondError`
- Create: `internal/httpapi/order_dto_test.go`

**Interfaces:**
- Consumes: `trade.Order`, `trade.Fill`, `trade.SubmitFailure`, `trade.DuplicateSubmission`, `trade.ErrInvalidRequest` etc. (Tasks 6–9).
- Produces:
  - `placeOrderRequest` with fields `Symbol, Side, Type, Quantity, QuoteOrderQty, Price, TimeInForce, ClientOrderID`
  - `orderResponse`, `fillResponse`
  - `func toOrderResponse(o trade.Order) orderResponse`
  - `func parseOptionalAmount(field, raw string) (*decimal.Decimal, error)`
  - `codeOrderPlacedButUnrecorded = "order_placed_but_unrecorded"`

- [ ] **Step 1: Write the failing tests**

Create `internal/httpapi/order_dto_test.go`:

```go
package httpapi

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/trade"
)

func TestToOrderResponseRendersDecimalStringsAndDerivedAverage(t *testing.T) {
	status := trade.OrderStatusFilled
	raw := "FILLED"
	source := trade.StatusSourceSnapshot
	orderID := int64(28)
	transactTime := time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC)

	resp := toOrderResponse(trade.Order{
		ClientOrderID:      "cid-1",
		SubmitState:        trade.SubmitStateSubmitted,
		CreatedAt:          transactTime,
		Symbol:             "BTCUSDT",
		Side:               trade.SideBuy,
		Type:               trade.OrderTypeMarket,
		QuoteOrderQty:      decPtrH("100"),
		BinanceOrderID:     &orderID,
		Status:             &status,
		StatusRaw:          &raw,
		StatusSource:       &source,
		ExecutedQty:        decPtrH("0.00231"),
		CumulativeQuoteQty: decPtrH("99.98"),
		TransactTime:       &transactTime,
		Fills: []trade.Fill{{
			Price:           mustDec("43281.38"),
			Qty:             mustDec("0.00231"),
			Commission:      mustDec("0.0000999"),
			CommissionAsset: "BNB",
			TradeID:         56,
		}},
	})

	assert.Equal(t, "cid-1", resp.ClientOrderID)
	assert.Equal(t, "submitted", resp.SubmitState)
	require.NotNil(t, resp.BinanceOrderID)
	assert.Equal(t, int64(28), *resp.BinanceOrderID)
	assert.Equal(t, "BTCUSDT", resp.Symbol)
	assert.Equal(t, "BUY", resp.Side)
	assert.Equal(t, "MARKET", resp.Type)

	// Amounts are strings, never JSON numbers.
	assert.Nil(t, resp.Quantity)
	require.NotNil(t, resp.QuoteOrderQty)
	assert.Equal(t, "100", *resp.QuoteOrderQty)
	assert.Nil(t, resp.Price)
	assert.Nil(t, resp.TimeInForce)

	require.NotNil(t, resp.Status)
	assert.Equal(t, "filled", *resp.Status)
	require.NotNil(t, resp.StatusRaw)
	assert.Equal(t, "FILLED", *resp.StatusRaw)
	require.NotNil(t, resp.StatusSource)
	assert.Equal(t, "snapshot", *resp.StatusSource)

	require.NotNil(t, resp.AveragePrice)
	assert.Equal(t, "43281.385281385281385281", *resp.AveragePrice)

	require.NotNil(t, resp.TransactTime)
	assert.Equal(t, "2026-08-25T04:15:22Z", *resp.TransactTime)

	require.Len(t, resp.Fills, 1)
	assert.Equal(t, "43281.38", resp.Fills[0].Price)
	assert.Equal(t, "BNB", resp.Fills[0].CommissionAsset)
	assert.Equal(t, int64(56), resp.Fills[0].TradeID)
}

func TestToOrderResponseOnPendingOrder(t *testing.T) {
	resp := toOrderResponse(trade.Order{
		ClientOrderID: "cid-timeout",
		SubmitState:   trade.SubmitStatePending,
		CreatedAt:     time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
		Symbol:        "BTCUSDT",
		Side:          trade.SideBuy,
		Type:          trade.OrderTypeMarket,
		QuoteOrderQty: decPtrH("100"),
	})

	// A null status on a pending order means the outcome is unknown, not zero.
	// The trio is null together, and so is the derived average.
	assert.Nil(t, resp.Status)
	assert.Nil(t, resp.StatusRaw)
	assert.Nil(t, resp.StatusSource)
	assert.Nil(t, resp.AveragePrice)
	assert.Nil(t, resp.BinanceOrderID)
	// Never null: an empty collection is [].
	assert.NotNil(t, resp.Fills)
	assert.Empty(t, resp.Fills)
}

func TestStatusForErrorMapsTradeErrors(t *testing.T) {
	status, code := statusForError(trade.ValidationError{Field: "symbol", Message: "nope"})
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_request", code)

	status, code = statusForError(&trade.DuplicateSubmission{ClientOrderID: "cid-1"})
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "duplicate_client_order_id", code)

	status, code = statusForError(trade.ErrNotFound)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", code)
}

func TestStatusForErrorFlagsPlacedButUnrecordedOrder(t *testing.T) {
	orderID := int64(28)
	err := &trade.SubmitFailure{
		ClientOrderID:  "cid-1",
		BinanceOrderID: &orderID,
		Err:            errors.New("connection reset"),
	}

	status, code := statusForError(err)

	// The worst state this service can reach must not fold into internal_error:
	// the caller has to be able to tell "your order was placed, our bookkeeping
	// was not" apart from an ordinary bug.
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, codeOrderPlacedButUnrecorded, code)
}

func TestStatusForErrorOnUnknownOrderOutcome(t *testing.T) {
	err := &trade.SubmitFailure{
		ClientOrderID: "cid-1",
		Err:           &binance.APIError{Kind: binance.ErrKindNetwork},
	}

	status, code := statusForError(err)

	// No order id, so the outcome is genuinely unknown: a gateway timeout, not a
	// bookkeeping failure.
	assert.Equal(t, http.StatusGatewayTimeout, status)
	assert.Equal(t, "upstream_timeout", code)
}

func TestParseOptionalAmount(t *testing.T) {
	empty, err := parseOptionalAmount("quantity", "")
	require.NoError(t, err)
	assert.Nil(t, empty, "an absent amount is nil, not zero")

	parsed, err := parseOptionalAmount("quantity", "0.001")
	require.NoError(t, err)
	require.NotNil(t, parsed)
	assert.Equal(t, "0.001", parsed.String())

	_, err = parseOptionalAmount("quantity", "not-a-number")
	require.ErrorIs(t, err, trade.ErrInvalidRequest)
	assert.Contains(t, err.Error(), "quantity")
}
```

Add the helpers to the same file:

```go
func mustDec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decPtrH(s string) *decimal.Decimal {
	d := mustDec(s)
	return &d
}
```

with `"github.com/shopspring/decimal"` imported. If `internal/httpapi`'s existing tests already define an identically-named helper, reuse theirs rather than redeclaring.

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/httpapi/ -run 'TestToOrderResponse|TestStatusForErrorMapsTrade|TestStatusForErrorFlags|TestStatusForErrorOnUnknown|TestParseOptionalAmount' -v`
Expected: FAIL — `toOrderResponse` undefined.

- [ ] **Step 3: Append the DTOs**

Append to `internal/httpapi/dto.go`:

```go
// placeOrderRequest is the POST /v1/orders body.
//
// Every amount is a string because a JSON number cannot represent a crypto
// amount exactly. Type is mandatory even though only MARKET is accepted today:
// an implicit default on a money-moving endpoint is the wrong default, and
// requiring it now means enabling LIMIT changes no caller.
//
// Price and TimeInForce are declared here rather than left as unknown fields so
// a MARKET order that carries them gets "not accepted for a MARKET order"
// instead of "unknown field".
type placeOrderRequest struct {
	Symbol string `json:"symbol" binding:"required"`
	Side   string `json:"side" binding:"required"`
	Type   string `json:"type" binding:"required"`

	Quantity      string `json:"quantity"`
	QuoteOrderQty string `json:"quote_order_qty"`

	Price       string `json:"price"`
	TimeInForce string `json:"time_in_force"`

	ClientOrderID string `json:"client_order_id"`
}

// fillResponse is one execution within an order.
type fillResponse struct {
	Price           string `json:"price"`
	Qty             string `json:"qty"`
	Commission      string `json:"commission"`
	CommissionAsset string `json:"commission_asset"`
	TradeID         int64  `json:"trade_id"`
}

// orderResponse is the wire form of an order. Nil pointers marshal as null, which
// is meaningful here: a null status on a pending order means the outcome is
// unknown, not that the status is zero.
type orderResponse struct {
	ClientOrderID  string  `json:"client_order_id"`
	BinanceOrderID *int64  `json:"binance_order_id"`
	SubmitState    string  `json:"submit_state"`

	Symbol string `json:"symbol"`
	Side   string `json:"side"`
	Type   string `json:"type"`

	Quantity      *string `json:"quantity"`
	QuoteOrderQty *string `json:"quote_order_qty"`
	Price         *string `json:"price"`
	TimeInForce   *string `json:"time_in_force"`

	// Status is the domain value, StatusRaw is Binance's exact string -- kept
	// even when Status is "unknown" -- and StatusSource says how fresh it is.
	// All three are null together or set together.
	Status       *string `json:"status"`
	StatusRaw    *string `json:"status_raw"`
	StatusSource *string `json:"status_source"`

	ExecutedQty        *string `json:"executed_qty"`
	CumulativeQuoteQty *string `json:"cumulative_quote_qty"`
	// AveragePrice is derived from the two figures above. Null when nothing
	// executed: zero would read as a price of zero.
	AveragePrice *string `json:"average_price"`

	Fills []fillResponse `json:"fills"`

	TransactTime *string `json:"transact_time"`
	CreatedAt    *string `json:"created_at"`
	Info         *string `json:"info"`
}

func toOrderResponse(o trade.Order) orderResponse {
	out := orderResponse{
		ClientOrderID:      o.ClientOrderID,
		BinanceOrderID:     o.BinanceOrderID,
		SubmitState:        string(o.SubmitState),
		Symbol:             o.Symbol,
		Side:               string(o.Side),
		Type:               string(o.Type),
		Quantity:           amountPtr(o.Quantity),
		QuoteOrderQty:      amountPtr(o.QuoteOrderQty),
		Price:              amountPtr(o.Price),
		StatusRaw:          o.StatusRaw,
		ExecutedQty:        amountPtr(o.ExecutedQty),
		CumulativeQuoteQty: amountPtr(o.CumulativeQuoteQty),
		AveragePrice:       amountPtr(o.AveragePrice()),
		TransactTime:       formatTimePtr(o.TransactTime),
		Info:               o.Info,
	}

	if !o.CreatedAt.IsZero() {
		out.CreatedAt = formatTimePtr(&o.CreatedAt)
	}
	if o.TimeInForce != nil {
		tif := string(*o.TimeInForce)
		out.TimeInForce = &tif
	}
	if o.Status != nil {
		status := string(*o.Status)
		out.Status = &status
	}
	if o.StatusSource != nil {
		source := string(*o.StatusSource)
		out.StatusSource = &source
	}

	// Built with a non-nil backing array so an order with no recorded fills
	// marshals as [] and not null.
	out.Fills = make([]fillResponse, 0, len(o.Fills))
	for _, fill := range o.Fills {
		out.Fills = append(out.Fills, fillResponse{
			Price:           fill.Price.String(),
			Qty:             fill.Qty.String(),
			Commission:      fill.Commission.String(),
			CommissionAsset: fill.CommissionAsset,
			TradeID:         fill.TradeID,
		})
	}

	return out
}

// amountPtr renders an optional decimal as an optional string, keeping absent
// distinct from zero.
func amountPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// parseOptionalAmount converts an optional wire amount into an exact decimal. An
// empty string means the field was not supplied, which the domain distinguishes
// from zero.
func parseOptionalAmount(field, raw string) (*decimal.Decimal, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return nil, trade.ValidationError{
			Field:   field,
			Message: "must be a decimal string such as \"0.001\"",
		}
	}
	return &d, nil
}
```

Add `"strings"` and `"github.com/infquant/binance-trading-service/internal/trade"` to `dto.go`'s imports.

- [ ] **Step 4: Extend the error envelope**

In `internal/httpapi/errors.go`:

Add the constant next to `codeSubmittedButUnrecorded`:

```go
// codeOrderPlacedButUnrecorded is the order counterpart of
// codeSubmittedButUnrecorded: Binance accepted the order and our own bookkeeping
// write failed. It exists so a caller can tell that apart from an ordinary bug.
const codeOrderPlacedButUnrecorded = "order_placed_but_unrecorded"
```

Add the `Order` key to `errorBody`:

```go
	// Order carries the record from the original submission on a duplicate
	// client_order_id conflict (409), the counterpart of Withdrawal above.
	// Present only for that one condition, and only when the record could be
	// fetched.
	Order *orderResponse `json:"order,omitempty"`
```

Add the order handle to `errorDetail`:

```go
	// BinanceOrderID is set only when Binance accepted the order and our own
	// bookkeeping write then failed. Its presence means the order was placed.
	BinanceOrderID *int64 `json:"binance_order_id,omitempty"`
```

In `statusForError`, change the first switch to use `domainerr` so one chain covers both domains, and add the trade branch after the existing `wallet.SubmitFailure` check:

```go
	switch {
	case errors.Is(err, domainerr.ErrInvalidRequest):
		return http.StatusBadRequest, "invalid_request"
	case errors.Is(err, domainerr.ErrDuplicateClientOrderID):
		return http.StatusConflict, "duplicate_client_order_id"
	case errors.Is(err, domainerr.ErrNotFound):
		return http.StatusNotFound, "not_found"
	}
```

and, immediately after the `wallet.SubmitFailure` block:

```go
	var orderFailure *trade.SubmitFailure
	if errors.As(err, &orderFailure) && orderFailure.BinanceOrderID != nil {
		return http.StatusInternalServerError, codeOrderPlacedButUnrecorded
	}
```

Note the ordering: both `SubmitFailure` checks come **after** the `binance.APIError` switch, so an order whose outcome is unknown still maps to `504 upstream_timeout` rather than to a bookkeeping failure. The `BinanceOrderID != nil` guard is what separates the two.

In `respondError`, add the trade equivalents. After the existing `wallet.SubmitFailure` block:

```go
	var orderFailure *trade.SubmitFailure
	if errors.As(err, &orderFailure) {
		body.Error.ClientOrderID = orderFailure.ClientOrderID
		body.Error.BinanceOrderID = orderFailure.BinanceOrderID
	}
```

After the existing `wallet.DuplicateSubmission` block:

```go
	var orderDup *trade.DuplicateSubmission
	if errors.As(err, &orderDup) && orderDup.Existing != nil {
		resp := toOrderResponse(*orderDup.Existing)
		body.Order = &resp
	}
```

And in the message switch, add a case before `status == http.StatusInternalServerError`:

```go
	case code == codeOrderPlacedButUnrecorded:
		// The same deliberate exception to "never leak detail" as its withdrawal
		// counterpart: this message is manufactured here so the caller does not
		// mistake a bookkeeping failure for an order that never happened.
		body.Error.Message = fmt.Sprintf(
			"the order was placed on binance as %d but recording it failed; "+
				"reconcile using client_order_id %s",
			*orderFailure.BinanceOrderID, orderFailure.ClientOrderID)
```

Add `"github.com/infquant/binance-trading-service/internal/domainerr"` and `"github.com/infquant/binance-trading-service/internal/trade"` to the imports. `wallet` is still imported for `wallet.SubmitFailure` and `wallet.DuplicateSubmission`.

- [ ] **Step 5: Run the tests to verify they pass**

Run: `go test ./... && go vet ./...`
Expected: PASS. The existing `errors_test.go` must still pass untouched — the `domainerr` switch is the same set of sentinels the `wallet` aliases point at.

- [ ] **Step 6: Commit**

```bash
git add internal/httpapi/dto.go internal/httpapi/errors.go internal/httpapi/order_dto_test.go
git commit -m "Add order wire types and error envelope handles"
```

---

### Task 11: Order handlers and routes

**Files:**
- Create: `internal/httpapi/order_handler.go`
- Create: `internal/httpapi/order_handler_test.go`
- Modify: `internal/httpapi/router.go:17-24` (`WalletService`, add `TradeService`), `:32` (`NewRouter` signature), `:65` (the `registerV1Routes` call)
- Modify: `internal/httpapi/routes_v1.go`
- Modify: `internal/httpapi/health_handler_test.go:28`

**Interfaces:**
- Consumes: `placeOrderRequest`, `toOrderResponse`, `parseOptionalAmount`, `parsePaging`, `parseWindow`, `respondError`, `respondList` (Task 10 and existing code).
- Produces:
  - `httpapi.TradeService` interface with `PlaceOrder`, `GetOrder`, `ListOrders`
  - `func NewRouter(svc WalletService, tradeSvc TradeService, pinger Pinger, logger *slog.Logger) *gin.Engine`
  - routes `POST /v1/orders`, `GET /v1/orders`, `GET /v1/orders/:client_order_id`

- [ ] **Step 1: Write the failing tests**

Create `internal/httpapi/order_handler_test.go`:

```go
package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/trade"
)

// fakeTradeService records what the handlers asked for and returns scripted
// results, so the tests cover translation and malformed-input rejection only.
type fakeTradeService struct {
	placeCalls []trade.PlaceOrder
	placeResp  trade.Order
	placeErr   error

	getIDs  []string
	getResp trade.Order
	getErr  error

	listCalls []trade.OrderQuery
	listResp  []trade.Order
	listErr   error
}

func (f *fakeTradeService) PlaceOrder(_ context.Context, in trade.PlaceOrder) (trade.Order, error) {
	f.placeCalls = append(f.placeCalls, in)
	return f.placeResp, f.placeErr
}

func (f *fakeTradeService) GetOrder(_ context.Context, id string) (trade.Order, error) {
	f.getIDs = append(f.getIDs, id)
	return f.getResp, f.getErr
}

func (f *fakeTradeService) ListOrders(_ context.Context, q trade.OrderQuery) ([]trade.Order, error) {
	f.listCalls = append(f.listCalls, q)
	return f.listResp, f.listErr
}

// newOrderTestRouter builds a router whose wallet side is inert.
func newOrderTestRouter(tradeSvc TradeService) *gin.Engine {
	return NewRouter(&fakeWalletService{}, tradeSvc, &fakePinger{}, discardLogger())
}

func placedOrder() trade.Order {
	status := trade.OrderStatusFilled
	raw := "FILLED"
	source := trade.StatusSourceSnapshot
	orderID := int64(28)
	return trade.Order{
		ClientOrderID:      "cid-1",
		SubmitState:        trade.SubmitStateSubmitted,
		CreatedAt:          time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
		Symbol:             "BTCUSDT",
		Side:               trade.SideBuy,
		Type:               trade.OrderTypeMarket,
		QuoteOrderQty:      decPtrH("100"),
		BinanceOrderID:     &orderID,
		Status:             &status,
		StatusRaw:          &raw,
		StatusSource:       &source,
		ExecutedQty:        decPtrH("0.00231"),
		CumulativeQuoteQty: decPtrH("99.98"),
	}
}

func TestPlaceOrderHandlerTranslatesRequest(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"100","client_order_id":"cid-1"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code)

	require.Len(t, svc.placeCalls, 1)
	in := svc.placeCalls[0]
	assert.Equal(t, "BTCUSDT", in.Symbol)
	assert.Equal(t, trade.SideBuy, in.Side)
	assert.Equal(t, trade.OrderTypeMarket, in.Type)
	require.NotNil(t, in.QuoteOrderQty)
	assert.Equal(t, "100", in.QuoteOrderQty.String())
	assert.Nil(t, in.Quantity)
	assert.Nil(t, in.Price)
	assert.Nil(t, in.TimeInForce)
	assert.Equal(t, "cid-1", in.ClientOrderID)

	var body orderResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "cid-1", body.ClientOrderID)
	assert.Equal(t, "submitted", body.SubmitState)
}

func TestPlaceOrderHandlerRejectsMalformedAmount(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"lots"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	// Malformed input is the handler's business; it must not reach the domain.
	assert.Empty(t, svc.placeCalls)
	assert.Contains(t, rec.Body.String(), "quote_order_qty")
}

func TestPlaceOrderHandlerRejectsUnknownField(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	// "quoteOrderQty" is Binance's spelling, not ours. Accepting it silently
	// would place an order with no quantity at all.
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quoteOrderQty":"100"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.placeCalls)
}

func TestPlaceOrderHandlerRequiresTypeAndSide(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	for _, body := range []string{
		`{"symbol":"BTCUSDT","side":"BUY","quote_order_qty":"100"}`,
		`{"symbol":"BTCUSDT","type":"MARKET","quote_order_qty":"100"}`,
		`{"side":"BUY","type":"MARKET","quote_order_qty":"100"}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
	assert.Empty(t, svc.placeCalls)
}

func TestPlaceOrderHandlerUpperCasesSideAndType(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"btcusdt","side":"buy","type":"market","quantity":"0.001"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code)
	require.Len(t, svc.placeCalls, 1)
	assert.Equal(t, trade.SideBuy, svc.placeCalls[0].Side)
	assert.Equal(t, trade.OrderTypeMarket, svc.placeCalls[0].Type)
}

func TestPlaceOrderHandlerReportsDuplicateWithOriginalOrder(t *testing.T) {
	existing := placedOrder()
	svc := &fakeTradeService{placeErr: &trade.DuplicateSubmission{
		ClientOrderID: "cid-1", Existing: &existing,
	}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"100","client_order_id":"cid-1"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusConflict, rec.Code)

	var body struct {
		Error struct{ Code string } `json:"error"`
		Order *orderResponse        `json:"order"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "duplicate_client_order_id", body.Error.Code)
	require.NotNil(t, body.Order, "the caller must learn what happened the first time")
	assert.Equal(t, "cid-1", body.Order.ClientOrderID)
}

func TestPlaceOrderHandlerSurfacesReconciliationHandles(t *testing.T) {
	orderID := int64(28)
	svc := &fakeTradeService{placeErr: &trade.SubmitFailure{
		ClientOrderID:  "cid-1",
		BinanceOrderID: &orderID,
		Err:            errors.New("connection reset"),
	}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"100"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)

	var body struct {
		Error struct {
			Code           string `json:"code"`
			Message        string `json:"message"`
			ClientOrderID  string `json:"client_order_id"`
			BinanceOrderID *int64 `json:"binance_order_id"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "order_placed_but_unrecorded", body.Error.Code)
	assert.Equal(t, "cid-1", body.Error.ClientOrderID)
	require.NotNil(t, body.Error.BinanceOrderID)
	assert.Equal(t, int64(28), *body.Error.BinanceOrderID)
	// The message must not let the caller think the order never happened.
	assert.Contains(t, body.Error.Message, "was placed")
}

func TestGetOrderHandlerUsesClientOrderIDFromPath(t *testing.T) {
	svc := &fakeTradeService{getResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders/cid-1", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"cid-1"}, svc.getIDs)
}

func TestGetOrderHandlerReportsNotFound(t *testing.T) {
	svc := &fakeTradeService{getErr: trade.ErrNotFound}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders/nope", nil))

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestListOrdersHandlerParsesFilters(t *testing.T) {
	svc := &fakeTradeService{listResp: []trade.Order{placedOrder()}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/v1/orders?symbol=BTCUSDT&side=BUY&type=MARKET&status=filled&submit_state=submitted"+
			"&binance_order_id=28&start_time=2026-08-20T00:00:00Z&end_time=2026-08-25T00:00:00Z"+
			"&offset=5&limit=20", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, svc.listCalls, 1)

	q := svc.listCalls[0]
	assert.Equal(t, "BTCUSDT", q.Symbol)
	require.NotNil(t, q.Side)
	assert.Equal(t, trade.SideBuy, *q.Side)
	require.NotNil(t, q.Type)
	assert.Equal(t, trade.OrderTypeMarket, *q.Type)
	require.NotNil(t, q.Status)
	assert.Equal(t, trade.OrderStatusFilled, *q.Status)
	require.NotNil(t, q.SubmitState)
	assert.Equal(t, trade.SubmitStateSubmitted, *q.SubmitState)
	require.NotNil(t, q.BinanceOrderID)
	assert.Equal(t, int64(28), *q.BinanceOrderID)
	require.NotNil(t, q.StartTime)
	require.NotNil(t, q.EndTime)
	assert.Equal(t, 5, q.Offset)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 20, *q.Limit)
}

func TestListOrdersHandlerRejectsMalformedFilters(t *testing.T) {
	svc := &fakeTradeService{}
	router := newOrderTestRouter(svc)

	for _, query := range []string{
		"?status=not_a_status",
		"?submit_state=weird",
		"?side=sideways",
		"?type=STOP_LOSS",
		"?binance_order_id=abc",
		"?limit=many",
		"?start_time=yesterday",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders"+query, nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
	}
	assert.Empty(t, svc.listCalls)
}

func TestListOrdersHandlerRendersEmptyCollectionAsArray(t *testing.T) {
	svc := &fakeTradeService{listResp: []trade.Order{}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"items":[]`)
	assert.NotContains(t, rec.Body.String(), `"items":null`)
}
```

Add `"errors"` and `"github.com/gin-gonic/gin"` to the imports. `fakePinger` and `discardLogger` come from the existing `internal/httpapi` tests — read `health_handler_test.go` for their real names and use those; if the pinger fake is named differently, substitute it.

- [ ] **Step 2: Run the tests to verify they fail**

Run: `go test ./internal/httpapi/ -run 'Order' -v`
Expected: FAIL — `TradeService` undefined and `NewRouter` takes three arguments.

- [ ] **Step 3: Add the `TradeService` port and widen `NewRouter`**

In `internal/httpapi/router.go`, add after the `WalletService` interface:

```go
// TradeService is the slice of the trading domain the HTTP layer uses. Declaring
// it here lets handler tests run against a fake without a database or Binance.
type TradeService interface {
	PlaceOrder(ctx context.Context, in trade.PlaceOrder) (trade.Order, error)
	GetOrder(ctx context.Context, clientOrderID string) (trade.Order, error)
	ListOrders(ctx context.Context, q trade.OrderQuery) ([]trade.Order, error)
}
```

Change the signature and the registration call:

```go
func NewRouter(svc WalletService, tradeSvc TradeService, pinger Pinger, logger *slog.Logger) *gin.Engine {
```

```go
	registerV1Routes(engine, svc, tradeSvc)
```

Extend the existing comment above `binding.EnableDecoderDisallowUnknownFields` so it covers orders too:

```go
	// A caller sending addressTag or memo instead of address_tag must not get a
	// silent 201 with the field dropped: on XRP, XLM, EOS, ATOM and BNB-BEP2 a
	// missing destination tag is routinely unrecoverable fund loss. The same
	// applies to an order: quoteOrderQty instead of quote_order_qty would place
	// an order with no quantity at all. gin's default JSON decoder silently
	// ignores fields it does not recognise; this rejects them with a 400 instead.
	binding.EnableDecoderDisallowUnknownFields = true
```

Add `"github.com/infquant/binance-trading-service/internal/trade"` to the imports.

- [ ] **Step 4: Register the routes**

Replace `internal/httpapi/routes_v1.go`:

```go
package httpapi

import "github.com/gin-gonic/gin"

// registerV1Routes mounts the /v1 API onto the engine.
func registerV1Routes(engine *gin.Engine, svc WalletService, tradeSvc TradeService) {
	withdrawals := withdrawHandler{svc: svc}
	deposits := depositHandler{svc: svc}
	orders := orderHandler{svc: tradeSvc}

	v1 := engine.Group("/v1")
	{
		v1.POST("/withdrawals", withdrawals.submit)
		v1.GET("/withdrawals", withdrawals.list)
		v1.GET("/withdrawals/:id", withdrawals.get)
		v1.GET("/withdrawal-requests", withdrawals.listRequests)
		v1.GET("/withdrawal-requests/:client_order_id", withdrawals.getRequest)
		v1.GET("/deposits", deposits.list)

		// Orders get one resource, not the two withdrawals need. Binance
		// requires a symbol on every order query, so an exchange-view list could
		// never answer "what did this service place today"; our own records can.
		v1.POST("/orders", orders.place)
		v1.GET("/orders", orders.list)
		v1.GET("/orders/:client_order_id", orders.get)
	}
}
```

Update the one existing call site in `internal/httpapi/health_handler_test.go:28` to pass a trade fake:

```go
	return NewRouter(svc, &fakeTradeService{}, pinger, discardLogger())
```

- [ ] **Step 5: Write the handlers**

Create `internal/httpapi/order_handler.go`:

```go
package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/trade"
)

type orderHandler struct{ svc TradeService }

// place handles POST /v1/orders.
func (h orderHandler) place(c *gin.Context) {
	var req placeOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, trade.ValidationError{Field: "body", Message: err.Error()})
		return
	}

	// A JSON number here would already have lost precision, so amounts arrive as
	// strings and are parsed exactly. Absent stays distinct from zero.
	quantity, err := parseOptionalAmount("quantity", req.Quantity)
	if err != nil {
		respondError(c, err)
		return
	}
	quoteOrderQty, err := parseOptionalAmount("quote_order_qty", req.QuoteOrderQty)
	if err != nil {
		respondError(c, err)
		return
	}
	price, err := parseOptionalAmount("price", req.Price)
	if err != nil {
		respondError(c, err)
		return
	}

	var timeInForce *trade.TimeInForce
	if raw := strings.TrimSpace(req.TimeInForce); raw != "" {
		parsed := trade.TimeInForce(strings.ToUpper(raw))
		switch parsed {
		case trade.TimeInForceGTC, trade.TimeInForceIOC, trade.TimeInForceFOK:
			timeInForce = &parsed
		default:
			respondError(c, trade.ValidationError{
				Field:   "time_in_force",
				Message: "must be GTC, IOC, or FOK",
			})
			return
		}
	}

	result, err := h.svc.PlaceOrder(c.Request.Context(), trade.PlaceOrder{
		Symbol: req.Symbol,
		// Upper-cased here so the domain's enum comparison is not case
		// sensitivity dressed up as a rule.
		Side:          trade.Side(strings.ToUpper(strings.TrimSpace(req.Side))),
		Type:          trade.OrderType(strings.ToUpper(strings.TrimSpace(req.Type))),
		Quantity:      quantity,
		QuoteOrderQty: quoteOrderQty,
		Price:         price,
		TimeInForce:   timeInForce,
		ClientOrderID: req.ClientOrderID,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	c.JSON(http.StatusCreated, toOrderResponse(result))
}

// get handles GET /v1/orders/:client_order_id.
//
// The path key is our own client order id, not Binance's order id: it is the
// handle that always exists, including on a row whose submission outcome is
// unknown -- which is the row this endpoint most needs to serve. Binance's order
// id is reachable through the list filter.
func (h orderHandler) get(c *gin.Context) {
	result, err := h.svc.GetOrder(c.Request.Context(), c.Param("client_order_id"))
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, toOrderResponse(result))
}

// list handles GET /v1/orders.
func (h orderHandler) list(c *gin.Context) {
	offset, limit, err := parsePaging(c)
	if err != nil {
		respondError(c, err)
		return
	}
	start, end, err := parseWindow(c)
	if err != nil {
		respondError(c, err)
		return
	}

	var side *trade.Side
	if raw := c.Query("side"); raw != "" {
		parsed := trade.Side(strings.ToUpper(raw))
		switch parsed {
		case trade.SideBuy, trade.SideSell:
			side = &parsed
		default:
			respondError(c, trade.ValidationError{Field: "side", Message: "must be BUY or SELL"})
			return
		}
	}

	var orderType *trade.OrderType
	if raw := c.Query("type"); raw != "" {
		parsed := trade.OrderType(strings.ToUpper(raw))
		switch parsed {
		case trade.OrderTypeMarket, trade.OrderTypeLimit:
			orderType = &parsed
		default:
			respondError(c, trade.ValidationError{Field: "type", Message: "must be MARKET or LIMIT"})
			return
		}
	}

	var status *trade.OrderStatus
	if raw := c.Query("status"); raw != "" {
		parsed := trade.OrderStatus(raw)
		if _, ok := trade.OrderStatusToBinance(parsed); !ok {
			respondError(c, trade.ValidationError{
				Field:   "status",
				Message: "must be one of new, pending_new, partially_filled, filled, canceled, pending_cancel, rejected, expired, expired_in_match",
			})
			return
		}
		status = &parsed
	}

	var submitState *trade.SubmitState
	if raw := c.Query("submit_state"); raw != "" {
		parsed := trade.SubmitState(raw)
		switch parsed {
		case trade.SubmitStatePending, trade.SubmitStateSubmitted, trade.SubmitStateFailed:
			submitState = &parsed
		default:
			respondError(c, trade.ValidationError{
				Field:   "submit_state",
				Message: "must be pending, submitted, or failed",
			})
			return
		}
	}

	var binanceOrderID *int64
	if raw := c.Query("binance_order_id"); raw != "" {
		parsed, convErr := strconv.ParseInt(raw, 10, 64)
		if convErr != nil {
			respondError(c, trade.ValidationError{
				Field:   "binance_order_id",
				Message: "must be an integer",
			})
			return
		}
		binanceOrderID = &parsed
	}

	results, err := h.svc.ListOrders(c.Request.Context(), trade.OrderQuery{
		Symbol:         c.Query("symbol"),
		Side:           side,
		Type:           orderType,
		Status:         status,
		SubmitState:    submitState,
		BinanceOrderID: binanceOrderID,
		StartTime:      start,
		EndTime:        end,
		Offset:         offset,
		Limit:          limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toOrderResponse, offset, limit)
}
```

`respondList` resolves an absent limit to `wallet.DefaultLimit`. That is 100 and `trade.DefaultLimit` is also 100, so the rendered envelope is correct; leave `respondList` alone rather than parameterising it.

- [ ] **Step 6: Run the tests to verify they pass**

Run: `go test ./... && go vet ./...`
Expected: PASS

- [ ] **Step 7: Commit**

```bash
git add internal/httpapi
git commit -m "Add order HTTP handlers and routes"
```

---

### Task 12: Wire the trade service into the server

**Files:**
- Modify: `cmd/server/main.go:101-107`

**Interfaces:**
- Consumes: `config.Config.TradeSymbolAllowlist` (Task 2), `store.NewOrderRepository` (Task 5), `trade.NewService` (Task 8), `httpapi.NewRouter` (Task 11).
- Produces: nothing new.

- [ ] **Step 1: Wire it**

In `cmd/server/main.go`, replace the block that builds the repository, service, and router:

```go
	repo := store.NewWithdrawRepository(pool)
	svc := wallet.NewService(binanceClient, repo, wallet.WithLogger(logger))

	orderRepo := store.NewOrderRepository(pool)
	// The allowlist is mandatory configuration, so it is passed positionally
	// rather than as an option: there is no valid way to build this service
	// without one.
	tradeSvc := trade.NewService(binanceClient, orderRepo, cfg.TradeSymbolAllowlist,
		trade.WithLogger(logger))

	gin.SetMode(gin.ReleaseMode)
	router := httpapi.NewRouter(svc, tradeSvc, pool, logger)
```

Add `"github.com/infquant/binance-trading-service/internal/trade"` to the imports.

- [ ] **Step 2: Build and run the whole suite**

Run: `make build && go test ./... && go vet ./...`
Expected: PASS

- [ ] **Step 3: Verify the service refuses to start without an allowlist**

Run:

```bash
env -u TRADE_SYMBOL_ALLOWLIST BINANCE_API_KEY=x BINANCE_API_SECRET=y \
  DATABASE_URL=postgres://localhost:5432/nope go run ./cmd/server
```

Expected: exits non-zero with a message naming `TRADE_SYMBOL_ALLOWLIST`, before it ever tries to reach Postgres.

- [ ] **Step 4: Commit**

```bash
git add cmd/server/main.go
git commit -m "Wire the trade service into the server"
```

---

### Task 13: Testnet verification

Unlike `/sapi/*`, the spot testnet serves the full `/api/v3` API. This is the only way to prove that signing, parameter encoding, and response decoding all actually work — and it costs nothing, because testnet funds are virtual.

**Files:**
- Create: `internal/binance/testnet_test.go`
- Modify: `Makefile`
- Modify: `.env.example`

**Interfaces:**
- Consumes: `binance.New`, `NewOrder`, `QueryOrder`, `SyncTime`.
- Produces: the `make test-testnet` target.

- [ ] **Step 1: Write the testnet test**

Create `internal/binance/testnet_test.go`:

```go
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
	// with execution figures already populated.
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
	// what resolves a placement whose response we never received.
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

	clientOrderID := strings.ReplaceAll(uuid.NewString(), "-", "")

	resp, err := c.NewOrder(ctx, NewOrderRequest{
		Symbol:           testnetSymbol,
		Side:             "SELL",
		Type:             "MARKET",
		QuoteOrderQty:    testnetQuoteOrderQty,
		NewClientOrderID: clientOrderID,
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
```

- [ ] **Step 2: Add the Makefile target**

In `Makefile`, add `test-testnet` to `.PHONY`, add the target, and include it in `test-all`:

```make
.PHONY: test test-live test-integration test-testnet test-all lint build run sqlc db-apply
```

```make
test-testnet:
	go test -tags=testnet -count=1 -v ./internal/binance/...

test-all: test test-integration test-testnet test-live
```

- [ ] **Step 3: Document the credentials**

Append to `.env.example`:

```
# --- Spot testnet credentials (tests only) -----------------------------------
# Used only by `make test-testnet`, never read by the service itself. Create a
# key at https://testnet.binance.vision -- funds there are virtual and cannot be
# transferred in or out, so these tests place real orders at zero financial risk.
# Deliberately separate variables from the production ones above: the testnet
# test asserts its base URL is a testnet URL and refuses to run otherwise.
# BINANCE_TESTNET_API_KEY=
# BINANCE_TESTNET_API_SECRET=
```

- [ ] **Step 4: Verify the build tag isolates the file**

Run: `go test ./... && go vet ./...`
Expected: PASS, and the testnet file is not compiled. Confirm with:

Run: `go test -tags=testnet -run TestTestnet -count=1 ./internal/binance/...`
Expected: SKIP without credentials, PASS with them. Run it with real testnet credentials before considering this task done — a skipped test proves nothing.

- [ ] **Step 5: Commit**

```bash
git add internal/binance/testnet_test.go Makefile .env.example
git commit -m "Add spot testnet verification tests"
```

---

### Task 14: Documentation

**Files:**
- Modify: `README.md`
- Modify: `CLAUDE.md`

**Interfaces:**
- Consumes: everything above.
- Produces: nothing.

- [ ] **Step 1: Update `README.md`**

The README is in Traditional Chinese. Match that. Add:

1. To the capability list near the top, a fourth item:
   `4. **下市價單** — Binance \`POST /api/v3/order\``
   plus mentions of order lookup and listing.
2. A new endpoint section documenting `POST /v1/orders`, `GET /v1/orders/{client_order_id}`, and `GET /v1/orders`, with a worked `curl` example for each and the full response shape from §6.4 of the spec.
3. `TRADE_SYMBOL_ALLOWLIST` in the configuration table, marked required, with the note that the service will not start without it.
4. `make test-testnet` in the commands section, with the note that it needs `BINANCE_TESTNET_API_KEY` and `BINANCE_TESTNET_API_SECRET`.
5. A warning next to the existing one about the service moving real money: `POST /v1/orders` places real orders that cannot be recalled, and the trading-pair allowlist is the only local guard.

- [ ] **Step 2: Update `CLAUDE.md`**

Add these, matching the existing voice:

Under **Non-negotiable rules**, a new rule after rule 1:

```markdown
### 1b. `POST /api/v3/order` is never retried

Same rule as the withdrawal endpoint, and for a sharper reason. `newClientOrderId`
looks like an idempotency key but is not one: Binance rejects a reused id only
while the previous order is still open, and a market order is never still open.
So a retry after a timeout places a **second order**. The `noRetry` flag in
`internal/binance/spot_order.go` enforces this and
`TestNewOrderIsNeverRetried` asserts it.

Recovery from an unknown outcome is a *query*: `GET /v1/orders/{client_order_id}`.
```

Extend rule 3 (`pending` means "outcome unknown") to name `internal/trade/service_place.go` alongside the withdrawal service, and rule 4 to name `internal/trade/status.go`.

Under **Layering**, note that `internal/trade` is a sibling of `internal/wallet`, that neither imports the other, and that the shared error sentinels live in `internal/domainerr`.

A new section, **Adding a spot trading endpoint**, mirroring the existing "Adding a Binance endpoint":

```markdown
1. Add `internal/binance/spot_<name>.go` plus its `httptest` test. Set
   `noRetry: true` for anything not safe to repeat.
2. Add the method to `trade.SpotClient` in `internal/trade/ports.go`.
3. Extend `fakeSpotClient` in `internal/trade/fakes_test.go`.
4. Add the domain method in `internal/trade/` with fake-based tests.
5. Add the method to `httpapi.TradeService` in `internal/httpapi/router.go`.
6. Register the route in `registerV1Routes`.
7. Extend `fakeTradeService` in `internal/httpapi/order_handler_test.go`.
```

Add rows to **Things that look like bugs but are not**:

| Looks wrong | Why it is right |
|---|---|
| An order's `status` is `null` while `submit_state` is `pending` | The outcome is unknown and the response says so rather than inventing a status. `status`, `status_raw`, and `status_source` are null together. |
| `orders.order_status` is never updated after placement | It is a snapshot taken at submission, labelled as such by `status_source`. A market order is terminal at submission; live status comes from a query. |
| `db/schema.sql` allows `order_type = 'LIMIT'` but the API returns 400 for it | The column, the domain type, and the validation branch all exist so limit orders need no schema change. The domain is the gate; the schema is a wide safety net. This file has no migrations, so a `CHECK` on `order_type` would make every new type a manual step. |
| `GET /v1/orders` never calls Binance while `GET /v1/orders/{id}` always does | N records would mean N Binance calls. The single-record read is the reconciliation path, so it is worth one call. |
| There is no exchange-view order resource, unlike withdrawals | `GET /api/v3/order` requires `symbol`, so Binance cannot answer "what did this service place today". Orders placed outside this service are not visible — a stated limitation. |
| An order's symbol, side, and quantity DO appear in the application log | Unlike a withdrawal address, they are not a secret, and they are what makes a trading incident diagnosable. `internal/trade` emits them as structured fields; `loggingMiddleware` still logs no request bodies, so the withdrawal path is unchanged. |
| `TRADE_SYMBOL_ALLOWLIST` has no default and the service will not start without it | A market order fills immediately and cannot be recalled. A missing allowlist must not silently mean "any pair". |

Add `make test-testnet` to the **Commands** block:

```make
make test-testnet       # ⚠️ real orders on Binance's spot testnet (virtual funds)
```

- [ ] **Step 3: Verify the docs match the code**

Run: `go test ./... && go vet ./... && make build`
Expected: PASS

Then re-read the two documents against the actual route handlers and DTO field names. Every field name, endpoint, and environment variable mentioned must exist in the code.

- [ ] **Step 4: Commit**

```bash
git add README.md CLAUDE.md
git commit -m "Document spot market order endpoints"
```

---

## Verification

After Task 14, the whole feature is in place. Confirm:

- [ ] `make test` passes with no credentials and no database
- [ ] `make lint` passes
- [ ] `make build` succeeds
- [ ] `make test-integration` passes against a real Postgres with the schema applied
- [ ] `make test-testnet` passes against the spot testnet with real testnet credentials
- [ ] `make test-live` still passes (the capital endpoints are untouched)
- [ ] The service refuses to start without `TRADE_SYMBOL_ALLOWLIST`
- [ ] `grep -rn 'internal/wallet' internal/trade/` returns nothing, and `grep -rn 'internal/trade' internal/wallet/` returns nothing
