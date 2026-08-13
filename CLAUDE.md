# CLAUDE.md

Guidance for working in this repository. Read this before changing code.

## What this service is

An internal HTTP service wrapping Binance's wallet capital APIs: deposit history,
crypto withdrawal, withdrawal history. **It moves real money.** Treat changes to
the withdrawal path with corresponding care.

Design spec: `docs/superpowers/specs/2026-08-12-binance-trading-service-design.md`

## Non-negotiable rules

### 1. `POST /sapi/v1/capital/withdraw/apply` is never retried

Not once. A timeout does not tell you whether the request was delivered; retrying
is a duplicate withdrawal. The `noRetry` flag in
`internal/binance/capital_withdraw.go` enforces this, and
`TestWithdrawApplyIsNeverRetried` asserts it. **Do not "improve" this by adding
retry logic.**

Recovery from an unknown outcome is a *query*, not a retry: look the withdrawal up
by its `withdrawOrderId`.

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
the Binance call fails with a network error or 5xx. That is not an oversight or an
unfinished branch. It is the durable record that we do not know whether the
withdrawal happened.

Only mark a row `failed` when Binance *answered and declined*.

### 4. An unrecognised Binance status code must never fail a request

Binance does not document every withdrawal status code. `internal/wallet/status.go`
maps unknown codes to `unknown` while preserving the raw integer. Keep the
fallback.

### 5. Layering

A handler never touches `internal/binance` or `internal/store` directly. Everything
goes through `internal/wallet`.

`internal/wallet/ports.go` declares the interfaces the domain consumes. The
compile-time assertions in `internal/wallet/ports_assert_test.go` catch drift.

### 6. Live tests must never move real funds

Binance's spot testnet does not serve `/sapi/*`, so there is no sandbox. The live
withdraw test works by sending a request Binance is *guaranteed* to reject and
asserting which error comes back. Never change it into a request that could
succeed.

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

## Known gap: `-2008` misclassifies as a business rejection, not auth

`internal/binance/errors.go`'s `Classify` treats only `-1022`, `-2014`, and
`-2015` as `ErrKindAuth`. Binance's `-2008` ("Invalid Api-Key ID") is also an
auth-layer failure but is not in that list, so it currently falls through to
`ErrKindRejected` and surfaces to callers as `422 upstream_rejected` instead of
the intended `502 upstream_error`. This was observed live: a request made with a
placeholder API key returned 422, not 502.

This is a real defect, not a design choice — do not treat the current behaviour
as correct when reasoning about what "should" happen for an auth failure. It is
tracked for a future fix; when addressing it, extend the `-2008` case (and audit
other Binance auth-family codes) in `Classify`, and update the corresponding test
table in `internal/binance/errors_test.go`.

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
| A Binance auth failure is returned to the caller as `502` | A bad API key is an operator problem, not the caller's fault. (Note the `-2008` gap above: this is the *intended* behaviour, not yet the actual behaviour for every auth code.) |
| Reads are split across `/v1/withdrawals` and `/v1/withdrawal-requests` | A timed-out submission has no Binance id, so it is invisible to the exchange view. Both id forms are 32-char hex, so one path cannot serve both. |
| Enrichment failures are swallowed | Enrichment is additive. During a Binance outage, our own records are exactly what a reconciliation caller needs. |
| `limit` defaults to 100 while Binance allows 1000 | A caller that forgets to paginate should not pull a thousand records. |
| `network` is required although Binance treats it as optional | Letting Binance pick a default chain can send funds down the wrong network. |
| A withdrawal's coin/network/amount/address never appear in the application log | They are audited in `withdrawals.request_payload` in the database instead, so the log never becomes a second copy of a money-moving request. See `loggingMiddleware` in `internal/httpapi/middleware.go`. |
