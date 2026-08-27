# CLAUDE.md

Guidance for working in this repository. Read this before changing code.

## What this service is

An internal HTTP service wrapping Binance's wallet capital APIs (deposit history,
crypto withdrawal, withdrawal history) and Binance's spot trading API (market
order placement and lookup). **It moves real money.** Treat changes to the
withdrawal path and the order placement path with corresponding care.

Design specs: `docs/superpowers/specs/2026-08-12-binance-trading-service-design.md`
(wallet capital) and
`docs/superpowers/specs/2026-08-25-binance-spot-market-order-design.md` (spot
market order)

## Non-negotiable rules

### 1. `POST /sapi/v1/capital/withdraw/apply` is never retried

Not once. A timeout does not tell you whether the request was delivered; retrying
is a duplicate withdrawal. The `noRetry` flag in
`internal/binance/capital_withdraw.go` enforces this, and
`TestWithdrawApplyIsNeverRetried` asserts it. **Do not "improve" this by adding
retry logic.**

Recovery from an unknown outcome is a *query*, not a retry: look the withdrawal up
by its `withdrawOrderId`.

### 1b. `POST /api/v3/order` is never retried

Same rule as the withdrawal endpoint, and for a sharper reason. `newClientOrderId`
looks like an idempotency key but is not one: Binance rejects a reused id only
while the previous order is still open, and a market order is never still open.
So a retry after a timeout places a **second order**. The `noRetry` flag in
`internal/binance/spot_order.go` enforces this and
`TestNewOrderIsNeverRetried` asserts it.

Recovery from an unknown outcome is a *query*: `GET /v1/orders/{client_order_id}`.

### 2. Money is never a `float64`

- Domain: `decimal.Decimal`
- JSON wire: decimal **strings**, both directions
- Database write: `pgtype.Numeric` built via `(*pgtype.Numeric).Scan(d.String())`
- Database read: `amount::text` in the SQL, then `decimal.NewFromString`

A `float64` amount anywhere is a bug. Do not add
`github.com/jackc/pgx-shopspring-decimal` to "simplify" this — it is untagged and
pins a pgx v5 alpha.

### 3. `pending` means "outcome unknown" — preserve it

`internal/wallet/service_withdraw.go` deliberately leaves a row in `pending` when
the Binance call fails with a network error or 5xx. `internal/trade/service_place.go`
does the same for order placement. That is not an oversight or an unfinished
branch. It is the durable record that we do not know whether the withdrawal or
order happened.

Only mark a row `failed` when Binance *answered and declined*.

### 4. An unrecognised Binance status code must never fail a request

Binance does not document every withdrawal status code, nor every order status
code. `internal/wallet/status.go` and `internal/trade/status.go` both map unknown
codes to `unknown` while preserving the raw value. Keep the fallback.

### 5. Layering

A handler never touches `internal/binance` or `internal/store` directly. Everything
goes through `internal/wallet` or `internal/trade`.

`internal/wallet/ports.go` and `internal/trade/ports.go` each declare the
interfaces their domain consumes. The compile-time assertions in
`internal/wallet/ports_assert_test.go` and `internal/trade/ports_assert_test.go`
catch drift.

`internal/trade` is a sibling of `internal/wallet`, not a dependent of it: neither
package imports the other. The trading domain is symbol/side/type/quantity, the
wallet domain is coin/network/address, and they share no types. The error
sentinels both packages report through (`ErrInvalidRequest`,
`ErrDuplicateClientOrderID`, `ErrNotFound`) live in `internal/domainerr`, so
`internal/httpapi` maps failures from either domain with one `errors.Is` chain
without either domain importing the other.

### 6. Live tests must never move real funds

Binance's spot testnet does not serve `/sapi/*`, so there is no sandbox for the
capital endpoints. The live withdraw test (`make test-live`) works by sending a
request Binance is *guaranteed* to reject and asserting which error comes back.
Never change it into a request that could succeed.

Spot trading is different: it does have a sandbox, and the testnet tests
(`internal/binance/testnet_test.go`, `make test-testnet`) place real orders there
against virtual funds that cannot be transferred in or out. That is not an
exception to this rule — testnet funds are not real funds — but keep the two
suites separate: `BINANCE_TESTNET_API_KEY`/`BINANCE_TESTNET_API_SECRET` are
distinct from the production `BINANCE_API_KEY`/`BINANCE_API_SECRET`, and the
testnet tests assert the base URL contains `testnet` before sending anything.

### 6b. Every Binance call is logged, but the signature never is

`internal/binance/client.go`'s `do` logs every request before it is sent and its
outcome after, including each retry attempt and the backoff between them. That is
the only place retries are visible: a caller in `internal/wallet` or
`internal/trade` sees one method call where `do` may have made three round trips.

What the transport logs: method, path, attempt number, HTTP status, latency,
Binance error code, error kind. What it must never log: the encoded parameters,
the request URL's query string, the request body, or the response body. For a
signed GET the query string carries `signature=`, which is authentication
material derived from the API secret. `logSafeError` exists for this reason — a
network failure's error text is net/http's and embeds that URL, so it is replaced
outright rather than logged. `TestDoNeverLogsTheSignatureOrTheRequestParameters`
and `TestDoDoesNotLeakASignedGETQueryStringOnFailure` assert it.

Business fields are the domain layer's job: it knows what they mean and holds the
identifiers (`client_order_id`) that correlate a call to a row. Every domain call
site logs before the call and after both outcomes.

### 7. Every new feature ships with tests

Follow the existing layering: fake-based tests for the domain, `httptest`-based
tests for the client and handlers, build-tagged tests for anything needing a real
database or the real Binance API. `go test ./...` must keep passing with no
credentials and no database.

### 8. `db/schema.sql` is the single source of truth, and must stay idempotent

No migrations. Use `CREATE TABLE IF NOT EXISTS` and
`CREATE INDEX IF NOT EXISTS` so the file can be applied repeatedly. Changing a
column type or dropping a column requires a documented manual step.

After editing the schema, run `sqlc generate` and rebuild.

### 9. Git commit messages in English

No `Co-Authored-By:` trailer. End the message directly.

## Adding a Binance endpoint

1. Add `internal/binance/capital_<name>.go`: a request struct, a response struct,
   and one method that builds `url.Values` and calls `c.do`.
   - Amounts stay `string`; times stay in Binance's own form.
   - Omit unset optional parameters entirely — never send a zero value. `status=0`
     and an empty `addressTag` are meaningful to Binance.
   - Set `noRetry: true` for anything not safe to repeat.
2. Add `internal/binance/capital_<name>_test.go` with an `httptest` fake server:
   cover parameter encoding, response decoding, omission of unset filters, and
   error classification.
3. Add the method to `wallet.CapitalClient` in `internal/wallet/ports.go`.
4. Extend the fake in `internal/wallet/fakes_test.go`.

Existing files should not need editing.

## Adding an outward-facing route

1. Add the domain method to `internal/wallet/` with fake-based tests.
2. Add the method to `httpapi.WalletService` in `internal/httpapi/router.go`.
3. Add a handler file in `internal/httpapi/`, plus DTOs in `dto.go` if the shape
   is new.
4. Register the route in `registerV1Routes` (`internal/httpapi/routes_v1.go`),
   which `NewRouter` calls.
5. Extend `fakeWalletService` in `internal/httpapi/withdraw_handler_test.go` and
   add handler tests.

## Adding a spot trading endpoint

1. Add `internal/binance/spot_<name>.go` plus its `httptest` test. Set
   `noRetry: true` for anything not safe to repeat.
2. Add the method to `trade.SpotClient` in `internal/trade/ports.go`.
3. Extend `fakeSpotClient` in `internal/trade/fakes_test.go`.
4. Add the domain method in `internal/trade/` with fake-based tests.
5. Add the method to `httpapi.TradeService` in `internal/httpapi/router.go`.
6. Register the route in `registerV1Routes`.
7. Extend `fakeTradeService` in `internal/httpapi/order_handler_test.go`.

### Conventions any new route must follow

- Times: RFC3339 UTC, in and out
- Amounts: decimal strings, never JSON numbers
- Collections: the `listResponse` envelope; empty means `[]`, never `null`
- Errors: `respondError` only — never write an ad-hoc error body
- Validation split: the handler rejects values that are *malformed* (not a number,
  not RFC3339); the domain enforces *rules* (ranges, window limits, required
  combinations)
- Status filters use domain strings, not Binance integers

## Commands

```bash
make test               # unit tests; the default gate
make test-integration   # needs TEST_DATABASE_URL
make test-testnet       # ⚠️ real orders on Binance's spot testnet (virtual funds)
make test-live          # ⚠️ real Binance API
make lint
make build
make sqlc               # regenerate after editing schema.sql or queries
make db-apply           # apply db/schema.sql
```

## Things that look like bugs but are not

| Looks wrong | Why it is right |
|---|---|
| A `pending` row is left behind after a failed call | That is the "outcome unknown" record. See rule 3. |
| `WithdrawApply` has no retry while GETs do | See rule 1. |
| A Binance auth failure is returned to the caller as `502` | A bad API key is an operator problem, not the caller's fault. `Classify` in `internal/binance/errors.go` treats `-1022`, `-2014`, `-2015`, `-2008`, `-1002`, `-1099`, and `-1021` as auth; each means Binance answered and declined before executing. |
| A withdrawal submission error carries `client_order_id` (and sometimes `binance_withdraw_id`) in the response body | `internal/wallet.SubmitFailure` wraps the underlying Binance/repo error with those handles; `httpapi` unwraps it in `statusForError`/`respondError` without needing to know about `internal/binance`. See item 1/2 of the final review. |
| A `409` on a duplicate `client_order_id` also returns a `withdrawal` key | `internal/wallet.DuplicateSubmission` fetches the original record; if that fetch fails, the `409` still comes back without the record rather than being masked. |
| Reads are split across `/v1/withdrawals` and `/v1/withdrawal-requests` | A timed-out submission has no Binance id, so it is invisible to the exchange view. Both id forms are 32-char hex, so one path cannot serve both. |
| Enrichment failures are swallowed | Enrichment is additive. During a Binance outage, our own records are exactly what a reconciliation caller needs. |
| `limit` defaults to 100 while Binance allows 1000 | A caller that forgets to paginate should not pull a thousand records. |
| `network` is required although Binance treats it as optional | Letting Binance pick a default chain can send funds down the wrong network. |
| An order's `status` is `null` while `submit_state` is `pending` | The outcome is unknown and the response says so rather than inventing a status. `status`, `status_raw`, and `status_source` are null together. |
| `orders.order_status` is never updated after placement | It is a snapshot taken at submission, labelled as such by `status_source`. A market order is terminal at submission; live status comes from a query. |
| `db/schema.sql` allows `order_type = 'LIMIT'` but the API returns 400 for it | The column, the domain type, and the validation branch all exist so limit orders need no schema change. The domain is the gate; the schema is a wide safety net. This file has no migrations, so a `CHECK` on `order_type` would make every new type a manual step. |
| `GET /v1/orders` never calls Binance while `GET /v1/orders/{id}` always does | N records would mean N Binance calls. The single-record read is the reconciliation path, so it is worth one call. |
| There is no exchange-view order resource, unlike withdrawals | `GET /api/v3/order` requires `symbol`, so Binance cannot answer "what did this service place today". Orders placed outside this service are not visible — a stated limitation. |
| A withdrawal's coin/network/amount/address, and an order's symbol/side/quantity, DO appear in the application log | Deliberate: an incident on either path is diagnosed from the log first, and withholding the parameters made the log useless for exactly the incident it exists to serve. The domain layers emit them as structured fields. The database copies (`withdrawals.request_payload`, `orders.request_payload`) remain the audit record of what was sent; the log is the operational trace of when. `loggingMiddleware` still logs no request bodies -- the fields are logged deliberately by name, not by dumping whatever a caller posted. |
| `TRADE_SYMBOL_ALLOWLIST` has no default and the service will not start without it | A market order fills immediately and cannot be recalled. A missing allowlist must not silently mean "any pair". |
| `internal/binance/client.go` returns a bare (non-`*APIError`) error when Binance answers 2xx with an undecodable body | `recordSubmitFailure` treats "not an `APIError`" as an unknown outcome and leaves the row `pending` (rule 3) — correct, because the order may well have been placed. If this were ever wrapped in an `APIError` instead, `Classify`'s `default` case would make it `ErrKindRejected` and a possibly-placed order would be wrongly marked `failed`. Do not "fix" `client.go` to always return an `*APIError`. |
