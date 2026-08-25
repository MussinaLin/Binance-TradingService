# Binance Spot Market Order — Design

Date: 2026-08-25
Status: Approved

Extends: `2026-08-12-binance-trading-service-design.md`

## 1. Purpose

Add spot order placement to this service, starting with market orders. Limit orders follow
later, so every interface, database column, and validation branch introduced here is shaped so
that adding `LIMIT` means filling in a branch, not changing a contract.

Scope — three outward-facing capabilities:

1. Place an order — `POST /api/v3/order`
2. Look one up, including recovery after an unknown outcome — `GET /api/v3/order`
3. List the orders this service has placed — from our own records

Cancellation is deliberately out of scope. A market order is terminal the moment it is
accepted, so there is nothing to cancel; cancellation arrives with limit orders.

## 2. Verified Binance API facts

Checked against `developers.binance.com/docs/binance-spot-api-docs/rest-api/trading-endpoints`
on 2026-08-25.

### 2.1 `POST /api/v3/order`

Mandatory: `symbol`, `side` (`BUY`/`SELL`), `type`, `timestamp`.

For `type=MARKET`, exactly one of:

- `quantity` — an amount of the base asset ("buy/sell 0.001 BTC")
- `quoteOrderQty` — an amount of the quote asset ("spend 100 USDT")

For `type=LIMIT` (future): `timeInForce`, `quantity`, `price`. **`quoteOrderQty` is not
accepted for LIMIT orders.** This asymmetry is why validation dispatches on `type` rather than
checking a single shared rule.

Relevant optional parameters: `newClientOrderId`, `newOrderRespType` (`ACK`/`RESULT`/`FULL`),
`recvWindow`, `selfTradePreventionMode`.

`FULL` response:

```json
{
  "symbol": "BTCUSDT", "orderId": 28, "orderListId": -1,
  "clientOrderId": "6gCrw2kRUAF9CvJDGP16IP", "transactTime": 1507725176595,
  "price": "0.00000000", "origQty": "10.00000000", "executedQty": "10.00000000",
  "origQuoteOrderQty": "0.000000", "cummulativeQuoteQty": "10.00000000",
  "status": "FILLED", "timeInForce": "GTC", "type": "MARKET", "side": "SELL",
  "workingTime": 1507725176595, "selfTradePreventionMode": "NONE",
  "fills": [
    { "price": "4000.00000000", "qty": "1.00000000",
      "commission": "4.00000000", "commissionAsset": "USDT", "tradeId": 56 }
  ]
}
```

Note the misspelling `cummulativeQuoteQty` — it is Binance's, and the struct tag must match it
exactly.

`newOrderRespType` defaults to `FULL` for MARKET and LIMIT, but this service sends `FULL`
explicitly so a future change to Binance's default cannot silently remove `fills`.

### 2.2 `newClientOrderId` is not an idempotency key

Binance's rule is: *"Orders with the same `newClientOrderID` can be accepted only when the
previous one is filled, otherwise the order will be rejected."*

That guarantees uniqueness only among **open** orders. A market order fills immediately, so
resending the same `newClientOrderId` after a timeout **places a second order**. This is a
weaker guarantee than it appears, and it is the reason for §5's non-negotiable rule.

### 2.3 `GET /api/v3/order`

Mandatory: `symbol`, `timestamp`, and exactly one of `orderId` or `origClientOrderId`.

`symbol` being mandatory has a structural consequence: **Binance has no account-wide order
history endpoint.** Every order read is scoped to one symbol. See §6.3.

### 2.4 Order status values

`NEW`, `PENDING_NEW`, `PARTIALLY_FILLED`, `FILLED`, `CANCELED`, `PENDING_CANCEL`, `REJECTED`,
`EXPIRED`, `EXPIRED_IN_MATCH`. Binance does not promise this list is closed, so §7.2 applies
the same unknown-value fallback the withdrawal statuses already use.

### 2.5 Testnet

Unlike `/sapi/*`, the spot testnet serves the **full `/api/v3` API**, including
`POST /api/v3/order`. Base URL `https://testnet.binance.vision`. Funds are virtual and cannot
be transferred in or out.

This is the opposite of the withdrawal situation and it changes the testing strategy: order
placement can be verified end to end against a real Binance server with zero financial risk.
See §9.

## 3. Decisions

| Decision | Choice | Rationale |
|---|---|---|
| Package | New `internal/trade`, parallel to `internal/wallet` | The trading domain is `symbol`/`side`/`type`/`quantity`; the wallet domain is `coin`/`network`/`address`. They share no types. `trade` does not import `wallet`. |
| Persistence | New `orders` table, same write-then-call flow as withdrawals | Without it, a submission whose `client_order_id` we generated and whose response timed out leaves nothing to query Binance with. |
| Execution detail | Stored as a snapshot taken at submission | A market order is terminal at submission, so the snapshot is almost always the final truth. Commission and fill prices are unrecoverable once Binance's retention window passes. |
| Request shape | One `POST /v1/orders` with a mandatory `type` | Adding `LIMIT` becomes "accept another `type` value", not a new endpoint or a changed body. |
| Quantity modes | Both `quantity` and `quote_order_qty`, exactly one required | "Spend 100 USDT" is only expressible with `quoteOrderQty`; "sell my 0.5 BTC" only with `quantity`. |
| Retry | `POST /api/v3/order` is never retried | §5. |
| Local guard | Mandatory trading-pair allowlist | A typo or a caller bug must not be able to place a market order on an unrelated pair. |
| Order parameter logging | Structured log line emitted by `internal/trade` | An order's symbol/side/quantity is not a secret the way a withdrawal address is. Emitting it from the domain layer keeps `loggingMiddleware` unchanged, so the withdrawal path is untouched. See §8. |
| Read model | Single `/v1/orders` resource backed by our records | Binance has no account-wide order history, so an exchange-view list would be forced to require `symbol`. §6.3. |
| Cancellation | Out of scope | A market order is terminal at submission. |

### 3.1 Accepted trade-offs

- **Orders placed outside this service are invisible.** `/v1/orders` reads our own records.
  There is no exchange-view resource, because Binance cannot list orders without a symbol.
- **The stored execution snapshot is not kept up to date.** It is labelled as a snapshot on the
  wire (`status_source`). Single-record reads overlay a live query; list reads do not.
- **The list endpoint does no enrichment.** N records would mean N Binance calls.
- **`TRADE_SYMBOL_ALLOWLIST` is mandatory, so existing deployments will not start until it is
  set.** Deliberate: a missing allowlist must not silently mean "anything goes".

## 4. Architecture

`internal/binance/client.go` is unchanged. It is already pure transport — signing, retry
policy, error classification — so new endpoints are new files.

```
internal/binance/
  spot_order.go              NewOrder    POST /api/v3/order   noRetry: true
  spot_order_test.go
  spot_order_query.go        QueryOrder  GET  /api/v3/order   retryable
  spot_order_query_test.go
  testnet_test.go            build tag: testnet

internal/trade/
  models.go                  Order, PlaceOrder, OrderQuery, Side, OrderType,
                             OrderStatus, SubmitState, Fill
  ports.go                   SpotClient, OrderRepository
  ports_assert_test.go
  status.go                  Binance order status -> domain, unknown fallback
  validate.go                per-type validation, symbol allowlist
  errors.go                  SubmitFailure, DuplicateSubmission
  service.go                 Service + options
  service_place.go           write-then-call
  service_query.go           GetOrder, ListOrders
  fakes_test.go + per-file tests

internal/domainerr/
  errors.go                  ErrInvalidRequest, ErrDuplicateClientOrderID,
                             ErrNotFound, ValidationError

internal/store/
  order_repository.go
  order_repository_test.go   build tag: integration
internal/store/postgres/queries/orders.sql

internal/httpapi/
  order_handler.go
  order_handler_test.go
  dto.go, routes_v1.go, router.go, errors.go   extended

db/schema.sql                orders table appended
```

`NewRouter` takes an additional `TradeService` interface. Layering rule 5 is unchanged: a
handler never touches `internal/binance` or `internal/store`; everything goes through
`internal/trade`.

### 4.1 Shared error sentinels

`httpapi/errors.go` currently switches on `wallet.ErrInvalidRequest`, `wallet.ErrNotFound`, and
`wallet.ErrDuplicateClientOrderID`. `internal/trade` must not import `internal/wallet` to reach
those, and `statusForError` must not grow two parallel `errors.Is` lists.

So these four move to a new `internal/domainerr`:

- `ErrInvalidRequest`
- `ErrDuplicateClientOrderID`
- `ErrNotFound`
- `ValidationError`, with an exported `domainerr.Invalid(field, message)` constructor. The
  existing constructor is the unexported `wallet.invalid`, so it cannot move as-is: `wallet`
  and `trade` each keep a one-line local `invalid` that delegates to `domainerr.Invalid`,
  which leaves every existing call site unchanged.

`internal/wallet` keeps same-named aliases:

```go
var (
    ErrInvalidRequest         = domainerr.ErrInvalidRequest
    ErrDuplicateClientOrderID = domainerr.ErrDuplicateClientOrderID
    ErrNotFound               = domainerr.ErrNotFound
)
type ValidationError = domainerr.ValidationError
```

so existing code and tests need no changes and `errors.Is` behaviour is byte-for-byte the same.

`SubmitFailure` and `DuplicateSubmission` are **not** shared. Their reconciliation handles
genuinely differ — `BinanceWithdrawID string` versus `BinanceOrderID int64` — so `trade`
declares its own and `httpapi` does one `errors.As` per domain.

## 5. Non-negotiable: `POST /api/v3/order` is never retried

The same rule as `POST /sapi/v1/capital/withdraw/apply`, for the same reason and with one extra
twist.

A timeout does not tell us whether the order was delivered. Retrying risks a duplicate order.
And unlike a genuine idempotency key, `newClientOrderId` will not save us: Binance rejects a
reused id only while the previous order is still open, and a market order is never still open
(§2.2). A retry after a timeout is a second market order.

`noRetry: true` in `internal/binance/spot_order.go` enforces this. A test asserts it.

Recovery from an unknown outcome is a **query**, not a retry: look the order up by its
`origClientOrderId` via `GET /v1/orders/{client_order_id}`.

## 6. HTTP API

### 6.1 `POST /v1/orders`

```json
{
  "symbol": "BTCUSDT",
  "side": "BUY",
  "type": "MARKET",
  "quote_order_qty": "100",
  "client_order_id": "optional"
}
```

| Field | Required | Notes |
|---|---|---|
| `symbol` | yes | Must appear in `TRADE_SYMBOL_ALLOWLIST`. Upper-cased before matching. |
| `side` | yes | `BUY` or `SELL`. |
| `type` | yes | Only `MARKET` is accepted today; any other value is a 400. |
| `quantity` | one of | Decimal string, base asset. Mutually exclusive with `quote_order_qty`. |
| `quote_order_qty` | one of | Decimal string, quote asset. |
| `client_order_id` | no | Generated if absent: a 32-character dash-free UUID. |
| `price` | no | Rejected with 400 while `type=MARKET`. Reserved for LIMIT. |
| `time_in_force` | no | Rejected with 400 while `type=MARKET`. Reserved for LIMIT. |

Giving both `quantity` and `quote_order_qty`, or neither, is a 400. `price` and
`time_in_force` are accepted by the DTO and rejected by validation rather than being unknown
fields, so the error message can say *"not accepted for a MARKET order"* instead of *"unknown
field"* — and so enabling LIMIT is a validation change only.

`binding.EnableDecoderDisallowUnknownFields` already applies, so a misspelt field is a 400
rather than a silently dropped value.

Responses: `201` on success, `400` malformed or rule violation, `409` duplicate
`client_order_id`, `422` Binance declined, `429` rate limited, `502` Binance auth failure or
5xx, `504` network failure with unknown outcome, `500` placed but unrecorded.

### 6.2 `GET /v1/orders/{client_order_id}`

Reads our record, then uses the `symbol` from that record to query Binance live and overlays
the result. A failed live query is swallowed and only our own record is returned — enrichment
is additive, exactly as for withdrawals.

This is the recovery path for §5. A `pending` row plus a live query is the truth about a
submission whose outcome we did not learn.

`client_order_id` is the path key rather than Binance's `orderId` because it is the handle that
always exists — the service generates one when the caller does not supply it, and it is present
even on rows where `binance_order_id` is `NULL`, which are precisely the rows that most need
looking up. Binance's `orderId` is reachable through the list filter below. The path never
guesses which kind of identifier it was given.

### 6.3 `GET /v1/orders`

Our own records, newest first. Filters: `symbol`, `side`, `type`, `status`, `submit_state`,
`binance_order_id`, `start_time`, `end_time`, `offset`, `limit` (default 100, max 1000).
Wrapped in the standard `listResponse` envelope; empty is `[]`, never `null`.

No live enrichment: N records would mean N Binance calls.

**Why there is no exchange-view resource.** Withdrawals split into `/v1/withdrawals` (Binance's
view) and `/v1/withdrawal-requests` (ours) because a timed-out submission has no Binance id and
is therefore invisible to the exchange view. Orders do not get that split for a different
reason: `GET /api/v3/order` and `GET /api/v3/allOrders` both require `symbol` (§2.3), so an
exchange-view list would have to make `symbol` mandatory and could never answer "what did this
service place today". Our records can. The cost is stated in §3.1: orders placed outside this
service are not visible here.

### 6.4 Order representation

```json
{
  "client_order_id": "9f2c1a...",
  "binance_order_id": 28,
  "submit_state": "submitted",

  "symbol": "BTCUSDT",
  "side": "BUY",
  "type": "MARKET",
  "quantity": null,
  "quote_order_qty": "100",
  "price": null,
  "time_in_force": null,

  "status": "filled",
  "status_raw": "FILLED",
  "status_source": "snapshot",
  "executed_qty": "0.00231000",
  "cumulative_quote_qty": "99.98",
  "average_price": "43281.38",
  "fills": [
    { "price": "43281.38", "qty": "0.00231000",
      "commission": "0.00009990", "commission_asset": "BNB", "trade_id": 56 }
  ],

  "transact_time": "2026-08-25T04:15:22Z",
  "created_at": "2026-08-25T04:15:22Z",
  "info": null
}
```

- `submit_state` — did our request reach Binance. Ours, not Binance's.
- `status` — Binance's order status in domain terms, lower-case. `null` on a `pending` row.
- `status_raw` — Binance's exact string, preserved even when `status` is `unknown` (§7.2).
- `status_source` — `snapshot` (as at submission), `live` (just queried and overlaid), or
  `null` when there is no status at all: a `pending` row whose live query also failed. Lets a
  caller know how fresh the status is instead of guessing. `status_source` and `status` are
  always both `null` or both non-`null`.
- `average_price` — derived as `cumulative_quote_qty / executed_qty`, `null` when
  `executed_qty` is zero. Derived rather than stored, because it is exactly recomputable.
- `info` — Binance's rejection message on a `failed` row.

Every amount is a decimal string. Every time is RFC3339 UTC. Nil marshals as `null` and it is
meaningful: a `null` status on a `pending` row means the outcome is unknown, not zero.

### 6.5 Error envelope

`errorBody` gains an `order` key, the counterpart of the existing `withdrawal` key: on a `409`
duplicate `client_order_id` it carries the original order record so a caller retrying for
idempotency learns what happened the first time. If that fetch fails the `409` is still
returned, with the key absent.

`errorDetail` gains `binance_order_id` alongside the existing `client_order_id`, and a new code
`order_placed_but_unrecorded` mirrors `submitted_but_unrecorded`: Binance accepted the order
and our bookkeeping write failed. Its message names the `orderId` and the `client_order_id` so
the caller can reconcile, and it must never be folded into `internal_error`.

## 7. Domain

### 7.1 States

Two independent axes, the same split withdrawals already use:

`SubmitState` — ours, whether the request reached Binance:

- `pending` — written before the call. Left here when the outcome is unknown.
- `submitted` — Binance accepted and returned an `orderId`.
- `failed` — Binance answered and declined.

`OrderStatus` — Binance's, what the order did: `new`, `pending_new`, `partially_filled`,
`filled`, `canceled`, `pending_cancel`, `rejected`, `expired`, `expired_in_match`, `unknown`.

### 7.2 Unknown status values

`internal/trade/status.go` maps an unrecognised Binance status string to `unknown` while
preserving the raw string in `status_raw`. An undocumented status must never fail a request.
This is rule 4 of `CLAUDE.md` applied to a string domain rather than an integer one.

### 7.3 Validation split

The handler rejects **malformed** values: a quantity that is not a decimal, a `side` that is
not `BUY`/`SELL`, an unknown JSON field.

The domain enforces **rules**: the allowlist, exactly-one-of the quantity modes, per-`type`
required and forbidden fields, quantities greater than zero, `client_order_id` length and
character set, paging and window bounds.

Binance's symbol filters — `LOT_SIZE`, `MIN_NOTIONAL`, price precision — are **not** checked
locally. Binance's rejection is explicit, arrives before anything executes, and maps cleanly to
`422`. Caching `exchangeInfo` would add a refresh cycle, an invalidation policy, and a startup
dependency for no correctness gain.

### 7.4 Place flow (write-then-call)

1. Validate. A bad request creates nothing.
2. Normalise `symbol`, `side`, `type` to upper case.
3. Resolve `client_order_id`: the caller's, or a generated 32-character dash-free UUID.
4. Insert a row in `pending`. The unique index on `(account_id, client_order_id)` enforces
   idempotency; a violation becomes `DuplicateSubmission`.
5. Emit the structured "placing order" log line (§8).
6. Call `NewOrder` **exactly once**, `noRetry`, with `newOrderRespType=FULL`.
7. On success, record `orderId`, the execution snapshot, and the raw response, on a context
   detached from the caller's with a 5s timeout — a caller who has already given up must not
   turn a placed order into an unrecorded one. Then emit the result log line.
8. On a Binance answer that declines — `ErrKindRejected`, `ErrKindAuth`, `ErrKindRateLimit` —
   mark the row `failed`. Best effort: losing this write is less bad than masking the Binance
   error, but it is logged at warn so a stuck `pending` row can be diagnosed.
9. On `ErrKindNetwork` or `ErrKindServer`, **leave the row `pending`** and log at warn that the
   outcome is unknown. Do not tidy this branch up.

Steps 6 and 9 are the whole reason the table exists. See §5.

If step 7's write fails, the return value is a `SubmitFailure` carrying both
`ClientOrderID` and `BinanceOrderID`, which `httpapi` renders as
`order_placed_but_unrecorded`.

## 8. Logging

`internal/trade` emits two structured `slog` lines per placement, with the fields written out
explicitly:

- before the call: `symbol`, `side`, `type`, `quantity`, `quote_order_qty`, `client_order_id`
- after: `client_order_id`, `binance_order_id`, `order_status`, `executed_qty`,
  `cumulative_quote_qty`, or the failure kind and Binance code

`loggingMiddleware` in `internal/httpapi/middleware.go` is **not** changed. It still does not
log request bodies, so a withdrawal's destination address still never reaches the application
log — the invariant recorded in `CLAUDE.md`. Adding a path allowlist for body logging was
rejected: once that switch exists, someone eventually adds `/v1/withdrawals` to it.

An order's symbol, side, and quantity are not a secret in the way a withdrawal address is, and
having them in the log is what makes a trading incident diagnosable. The full parameter set is
additionally audited in `orders.request_payload`.

## 9. Testing

| Layer | Kind | Gate |
|---|---|---|
| `internal/binance` | `httptest` fake server | `make test` |
| `internal/trade` | fakes, no DB and no network | `make test` |
| `internal/httpapi` | `httptest` | `make test` |
| `internal/store` | real Postgres, tag `integration` | `make test-integration` |
| `internal/binance` | real spot testnet, tag `testnet` | `make test-testnet` |

`go test ./...` must keep passing with no credentials and no database.

### 9.1 `internal/binance` unit tests

Parameter encoding; omission of unset optional parameters; `FULL` response decoding including
`fills` and the `cummulativeQuoteQty` spelling; error classification for `-1013`, `-2010`,
`-1121`; and `TestNewOrderIsNeverRetried`, the counterpart of
`TestWithdrawApplyIsNeverRetried`.

### 9.2 `internal/trade` service tests

Every branch of §7.4, in particular:

- Binance accepted the order and `MarkSubmitted` failed → `SubmitFailure` with
  `BinanceOrderID` set, never an error implying the order did not happen
- network error → row stays `pending`
- 5xx → row stays `pending`
- `-2010` rejection → row `failed`
- duplicate `client_order_id` → `DuplicateSubmission` carrying the original record
- symbol outside the allowlist → 400 with no Binance call at all
- both quantity modes, neither mode, `price` on a MARKET order → 400
- `type: "LIMIT"` → 400 today, and the test is written so enabling LIMIT flips one assertion

### 9.3 Testnet tests

`internal/binance/testnet_test.go`, build tag `testnet`, run by `make test-testnet`. It places a
`BUY MARKET` order on `BTCUSDT` using `quoteOrderQty` set just above the testnet's
`MIN_NOTIONAL`, with a generated `newClientOrderId`, then queries it back by
`origClientOrderId` and asserts that `orderId`, `status`, `cummulativeQuoteQty`, and `fills`
all decode. `quoteOrderQty` is used rather than `quantity` so the spend is bounded by a fixed
number regardless of the testnet's simulated price. This is the only way to verify that
signing, parameter encoding, and response decoding all actually work.

**Safety gate.** The test asserts its base URL contains `testnet` and calls `t.Fatal` otherwise.
It requires `BINANCE_TESTNET_API_KEY` and `BINANCE_TESTNET_API_SECRET`, distinct variables from
the production ones, and skips when they are unset. This is the counterpart of rule 6: this file
must never be able to reach the production API.

## 10. Database

Appended to `db/schema.sql`, which stays idempotent.

```sql
CREATE TABLE IF NOT EXISTS orders (
    id                   BIGSERIAL PRIMARY KEY,

    account_id           TEXT NOT NULL DEFAULT 'default',
    client_order_id      TEXT NOT NULL,
    -- NULL when the submission's outcome is unknown, which is exactly the case
    -- this table exists to make recoverable.
    binance_order_id     BIGINT,

    symbol               TEXT NOT NULL,
    side                 TEXT NOT NULL CHECK (side IN ('BUY','SELL')),
    -- Deliberately unconstrained: side is a closed set we own, order_type is
    -- Binance's open set. schema.sql has no migrations, so a CHECK here would
    -- make every new order type a documented manual step.
    order_type           TEXT NOT NULL,

    quantity             NUMERIC(38,18) CHECK (quantity IS NULL OR quantity > 0),
    quote_order_qty      NUMERIC(38,18) CHECK (quote_order_qty IS NULL OR quote_order_qty > 0),
    CONSTRAINT orders_qty_present CHECK (quantity IS NOT NULL OR quote_order_qty IS NOT NULL),

    -- LIMIT fields. Always NULL for MARKET. Present now so limit orders need no
    -- schema change.
    price                NUMERIC(38,18) CHECK (price IS NULL OR price > 0),
    time_in_force        TEXT,

    -- NOT Binance's order status. This answers one question: did our request
    -- reach Binance?
    submit_state         TEXT NOT NULL
                         CHECK (submit_state IN ('pending','submitted','failed')),

    -- Snapshot as at submission. NOT kept up to date; live status is queried.
    order_status         TEXT,
    executed_qty         NUMERIC(38,18),
    cumulative_quote_qty NUMERIC(38,18),
    transact_time        TIMESTAMPTZ,

    binance_error_code   INTEGER,
    binance_error_msg    TEXT,

    -- The exact parameter set sent, for audit, and a place for future Binance
    -- parameters to land without a schema change.
    request_payload      JSONB NOT NULL,
    -- The raw Binance response including fills: the audit source for commission
    -- and execution prices, which Binance discards after its retention window.
    response_payload     JSONB,

    created_at           TIMESTAMPTZ NOT NULL DEFAULT now(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS orders_account_client_order_id_key
    ON orders (account_id, client_order_id);

-- Binance's orderId is unique per symbol, not globally, so symbol is part of the
-- key. Partial, so the NULLs left by unknown-outcome submissions do not collide.
CREATE UNIQUE INDEX IF NOT EXISTS orders_binance_order_id_key
    ON orders (account_id, symbol, binance_order_id)
    WHERE binance_order_id IS NOT NULL;

CREATE INDEX IF NOT EXISTS orders_submit_state_created_at_idx
    ON orders (submit_state, created_at DESC);

CREATE INDEX IF NOT EXISTS orders_symbol_created_at_idx
    ON orders (symbol, created_at DESC);
```

Money never becomes a `float64`. Domain is `decimal.Decimal`; writes go through
`(*pgtype.Numeric).Scan(d.String())`; reads select `quantity::text` and friends and parse with
`decimal.NewFromString`. `sqlc generate` runs after the schema edit.

## 11. Configuration

One new variable, **mandatory**:

```
TRADE_SYMBOL_ALLOWLIST=BTCUSDT,ETHUSDT
```

`config.Load` upper-cases each entry, trims whitespace, deduplicates, and treats an empty entry
or an empty list as a configuration error naming the variable — the same treatment
`BINANCE_API_KEY` and `DATABASE_URL` get. It is not a secret, so `Config.String()` prints it:
an operator reading the startup log can see what this instance is permitted to trade.

Consequence: an existing deployment will not start until the variable is set. `.env.example`
and `docker-compose.yml` carry `BTCUSDT,ETHUSDT` so local development is unaffected.

Test-only variables, never read by `config.Load`:

```
BINANCE_TESTNET_API_KEY
BINANCE_TESTNET_API_SECRET
```

## 12. What limit orders will need

Recorded here so the compatibility claim is checkable rather than aspirational.

| Change | Where |
|---|---|
| Accept `type: "LIMIT"` | `internal/trade/validate.go` — one branch |
| Require `price` and `time_in_force`, forbid `quote_order_qty` | same branch |
| Send `price` and `timeInForce` | `internal/binance/spot_order.go` — two `setIfNotEmpty` calls |
| Cancellation | new `DELETE /v1/orders/{client_order_id}`, new `spot_order_cancel.go` |
| Keep a resting order's status current | polling or a user data stream — a genuinely new subsystem, its own spec |

No changes needed to: the database schema, the HTTP request or response shape, the domain
types, the repository interface, or the error mapping.
