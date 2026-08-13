# Binance Trading Service

An internal HTTP service that wraps Binance's wallet capital APIs, so other
services can move crypto without holding Binance credentials or reimplementing
request signing.

Today it covers three capabilities:

1. **Query deposit status** — Binance `GET /sapi/v1/capital/deposit/hisrec`
2. **Withdraw crypto** — Binance `POST /sapi/v1/capital/withdraw/apply`
3. **Query withdraw status** — Binance `GET /sapi/v1/capital/withdraw/history`

> ⚠️ **This service can move real money and has no application-layer
> authentication.** It is protected by network isolation alone. Never expose its
> port outside the internal network. See [Security](#security).

## Quickstart

```bash
cp .env.example .env      # then fill in BINANCE_API_KEY and BINANCE_API_SECRET
docker compose up -d
curl -fsS localhost:8080/healthz
```

The Postgres container applies `db/schema.sql` on first start.

## Architecture

Four layers, dependencies pointing one way only:

```
cmd/server → internal/httpapi → internal/wallet → internal/binance
              (gin handlers)     (domain service) → internal/store
```

`internal/wallet` declares the interfaces it consumes (`internal/wallet/ports.go`),
and `internal/binance` and `internal/store` implement them. Domain tests therefore
need neither a Binance connection nor a database.

`internal/binance` is split into a transport layer (signing, retries, error
classification) and one small file per endpoint. **Adding a Binance endpoint means
adding a file, not editing transport logic.**

## Configuration

All configuration is environment variables, validated at startup. A missing
required value exits non-zero immediately rather than failing on the first
request.

| Variable | Default | Notes |
|---|---|---|
| `HTTP_PORT` | `8080` | Port number only |
| `BINANCE_API_KEY` | — | **Required** |
| `BINANCE_API_SECRET` | — | **Required** |
| `BINANCE_BASE_URL` | `https://api.binance.com` | |
| `BINANCE_RECV_WINDOW_MS` | `5000` | Binance's maximum is 60000 |
| `BINANCE_TIMEOUT` | `15s` | Per-request timeout |
| `BINANCE_TIME_SYNC` | `true` | Probe Binance server time at startup |
| `DATABASE_URL` | — | **Required** |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `SHUTDOWN_TIMEOUT` | `10s` | Grace period for draining requests |

The API key, secret, and database URL are never logged: `config.Config.String()`
redacts them unconditionally.

## API

Times are **RFC3339 UTC** in both directions. Amounts are **decimal strings** in
both directions — never JSON numbers, because a float cannot represent a crypto
amount exactly.

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/v1/withdrawals` | Initiate a withdrawal |
| `GET` | `/v1/withdrawals` | List withdrawals (exchange view) |
| `GET` | `/v1/withdrawals/{binance_id}` | One withdrawal by Binance's id |
| `GET` | `/v1/withdrawal-requests` | List our own submission records |
| `GET` | `/v1/withdrawal-requests/{client_order_id}` | One record, with live status merged |
| `GET` | `/v1/deposits` | List deposits |
| `GET` | `/healthz` | Liveness (never touches the database) |
| `GET` | `/readyz` | Readiness (pings the database) |

### Why reads are split into two resources

When a withdrawal submission times out, we never receive Binance's withdrawal id —
only our own `client_order_id` exists. Such a record is invisible from the exchange
view yet is precisely the record most in need of inspection. The two resources also
cannot be merged into one path, because both id forms are 32-character hex strings
and are indistinguishable.

### Submit a withdrawal

```bash
curl -fsS -X POST localhost:8080/v1/withdrawals \
  -H 'Content-Type: application/json' \
  -d '{
    "coin": "USDT",
    "network": "ETH",
    "address": "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
    "amount": "8.91"
  }'
```

`network` is **required**, even though Binance treats it as optional. Letting
Binance pick a default chain is a dangerous implicit behaviour for a money-moving
operation.

`client_order_id` is optional. When omitted the service generates one. **Supply it
if you want idempotency**: a retry without it creates a second, distinct
withdrawal, so duplicate protection rests with the caller.

Optional fields: `address_tag`, `client_order_id`, `name`, `wallet_type` (0 spot,
1 funding), `transaction_fee_flag`.

### Query withdrawals

```bash
# Exchange view, filtered
curl -fsS 'localhost:8080/v1/withdrawals?coin=USDT&status=completed&limit=20'

# By Binance's withdrawal id
curl -fsS localhost:8080/v1/withdrawals/b6ae22b3aa844210a7041aee7589627c

# Our own submission records; the reconciliation query
curl -fsS 'localhost:8080/v1/withdrawal-requests?submit_state=pending'

# One of our records, with live Binance status merged in
curl -fsS localhost:8080/v1/withdrawal-requests/3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d
```

### Query deposits

```bash
curl -fsS 'localhost:8080/v1/deposits?coin=USDT&status=success&limit=20'
```

### Query parameters

`GET /v1/withdrawals`: `coin`, `status`, `client_order_id`, `start_time`,
`end_time`, `offset`, `limit`

`GET /v1/withdrawal-requests`: `coin`, `submit_state`, `start_time`, `end_time`,
`offset`, `limit`

`GET /v1/deposits`: `coin`, `status`, `tx_id`, `start_time`, `end_time`, `offset`,
`limit`, `include_source`

Validation happens here rather than being deferred to Binance:

- Interval wider than **90 days** → `400`
- Interval wider than **7 days** when `client_order_id` is supplied → `400`
  (Binance's own tighter limit)
- `limit` above **1000** → `400`
- Only one of `start_time` / `end_time` supplied → `400`, because a
  half-specified window would silently combine with a Binance default
- `offset` defaults to `0`; `limit` defaults to **100**, deliberately below
  Binance's 1000 so a caller that forgets to paginate does not pull a thousand
  records

### Status values

`status` is the domain string, in both requests and responses — never Binance's
integer. The raw integer is still returned as `status_code`.

**Withdrawal:** `email_sent` (0), `cancelled` (1), `awaiting_approval` (2),
`rejected` (3), `processing` (4), `failure` (5), `completed` (6)

**Deposit:** `pending` (0), `success` (1), `rejected` (2),
`credited_cannot_withdraw` (6), `wrong_deposit` (7), `awaiting_user_confirm` (8)

Binance does not document every withdrawal status code. An unrecognised code comes
back as `"unknown"` with the raw integer preserved in `status_code`; it never
fails the request.

### `submit_state` vs `status`

`submit_state` is **ours**, and answers only: did our request reach Binance?

| `submit_state` | Meaning |
|---|---|
| `pending` | Written before the call. **The outcome is unknown** — the call may or may not have been delivered. |
| `submitted` | Binance accepted the request and returned an id. |
| `failed` | Binance answered and declined. `info` carries its message. |

`status` is **Binance's** withdrawal status, always fetched live. It is `null`
whenever there is no Binance id to look up — which is exactly the case for a
`pending` record.

### Errors

Every failure, including `404` and `405`, uses one envelope:

```json
{"error": {"code": "upstream_rejected", "message": "Insufficient balance.", "binance_code": -4026}}
```

| HTTP | `code` | Condition |
|---|---|---|
| 400 | `invalid_request` | Parameter validation failed |
| 404 | `not_found` | No such record or route |
| 405 | `method_not_allowed` | Wrong method for the path |
| 409 | `duplicate_client_order_id` | This `client_order_id` was already submitted |
| 422 | `upstream_rejected` | Binance declined on business grounds |
| 429 | `rate_limited` | Binance rate limit; `Retry-After` is propagated |
| 502 | `upstream_error` | Binance 5xx, or **our** API key / permission problem |
| 504 | `upstream_timeout` | Timed out — **withdrawal outcome unknown** |
| 500 | `submitted_but_unrecorded` | Binance accepted the withdrawal, but our own write failed — **the money moved** |
| 500 | `internal_error` | A fault in this service; detail is logged, not returned |

A Binance auth failure is intended to become `502`, not `401`: a misconfigured
API key is an operator problem, not the caller's fault.

#### Reconciliation fields on `POST /v1/withdrawals` failures

A failed submission carries whatever handle exists for reconciling it, inside
`error`:

- `client_order_id` is present on every failure of the submission call itself
  (`upstream_timeout`, `upstream_rejected`, `rate_limited`, `upstream_error`,
  `submitted_but_unrecorded`). It is present even when the service generated the
  id, which is the common case — otherwise it could never be recovered.
- `binance_withdraw_id` is present only for `submitted_but_unrecorded`: Binance
  answered with this id before our own bookkeeping write failed.

```json
{"error": {
  "code": "submitted_but_unrecorded",
  "message": "the withdrawal was submitted to binance as b6ae22b3aa844210a7041aee7589627c but recording it failed; reconcile using client_order_id 3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d",
  "client_order_id": "3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d",
  "binance_withdraw_id": "b6ae22b3aa844210a7041aee7589627c"
}}
```

#### `409 duplicate_client_order_id` returns the original record

The response body also carries a top-level `withdrawal` key holding the record
from the original submission, so a caller retrying for idempotency can learn
what happened the first time without a second request:

```json
{
  "error": {"code": "duplicate_client_order_id", "message": "duplicate client order id: 3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d"},
  "withdrawal": {"client_order_id": "3f8a1c2d4e5f6a7b8c9d0e1f2a3b4c5d", "submit_state": "submitted", "...": "..."}
}
```

`withdrawal` is omitted if the original record could not be fetched; the `409`
is still returned rather than masked by that secondary failure.

## Recovering from a timed-out withdrawal

This is the scenario the database exists for.

A `504 upstream_timeout` from `POST /v1/withdrawals` means **we do not know**
whether the withdrawal was submitted. The response carries the
`client_order_id`. To find out what actually happened:

```bash
curl -fsS 'localhost:8080/v1/withdrawals?client_order_id=<the-id>&limit=10'
```

That queries Binance by `withdrawOrderId` (valid for 7 days). A record means it
went through; no record means it did not.

To find every submission in an unknown state:

```bash
curl -fsS 'localhost:8080/v1/withdrawal-requests?submit_state=pending'
```

**Do not simply retry a timed-out withdrawal.** A timeout cannot be distinguished
from a delivered request, so retrying risks withdrawing twice. Determine the
outcome first.

## Database

One table, `withdrawals`, holding our own submission records. Deposits get no
table: a deposit is an externally originated event with no id of ours to correlate
against, so deposit status is always queried live.

`db/schema.sql` is the **single source of truth**. There are no migrations. The
file is idempotent, so it can be applied repeatedly:

```bash
make db-apply DATABASE_URL='postgres://...'
```

The docker-compose mount into `/docker-entrypoint-initdb.d/` runs on first start
against an empty volume only.

**Trade-off worth knowing:** without migrations, destructive changes — altering a
column type, dropping or renaming a column — are not handled and require manual
intervention against an existing database.

## Testing

```bash
make test               # unit tests; no credentials, no database, always run these
make test-integration   # needs TEST_DATABASE_URL
make test-live          # ⚠️ calls the real Binance API; needs credentials
make test-all           # all three
make lint               # go vet
```

`go test ./...` passes with no credentials and no database. Anything needing an
external resource sits behind a build tag (`live`, `integration`) and skips when
its environment variables are absent.

### Integration tests

```bash
docker compose up -d db
export TEST_DATABASE_URL='postgres://binance:binance@localhost:5432/binance_trading?sslmode=disable'
make test-integration
```

These run against a real Postgres because the behaviour under test *is* the
database's: unique constraints, the partial unique index, and `NUMERIC(38,18)`
precision.

### Live tests

⚠️ **Read this before running `make test-live`.**

Binance's spot testnet does **not** serve `/sapi/*` endpoints. There is no sandbox
for withdrawals — a valid withdrawal request moves real money.

The live tests are therefore built so that **none of them can move funds**:

- deposit history and withdraw history are called for real, which is safe
- the withdraw endpoint is called with a **coin that cannot exist**, so Binance
  rejects it during parameter validation. The test asserts *which* error came
  back: a parameter-level rejection proves signing, routing, and the key's
  permissions all work, while an auth error (-1022, -2014, -2015) means the
  integration is genuinely broken.

**Never modify `internal/binance/live_test.go` to send a withdrawal that could
succeed.**

If the live withdraw test fails on the auth-code assertions, the API key lacks the
withdrawal permission or the calling IP is not on its allowlist. That is a real
finding about the deployment, not a test defect.

## Security

- **No application-layer authentication.** Anyone who can reach the port can
  initiate a withdrawal. Deployment must guarantee network isolation. The
  middleware chain in `internal/httpapi/router.go` is where an API-key or mTLS
  layer would be inserted.
- Credentials are never logged. Internal error detail is logged but never
  returned, so a connection string cannot leak into a response.
- A GET's signature travels in the query string (`internal/binance/signer.go`),
  which means a raw transport error from Go's `net/http` can otherwise carry the
  full signed URL. `respondError` never returns that raw text: a network failure
  (`upstream_timeout`) always gets a fixed message, and any other upstream
  message is defensively truncated. The response body never contains
  `signature=` or the Binance host.
- POST parameters travel in a form body, not a query string, so a withdrawal's
  destination address and amount never reach a proxy or web-server access log.
- A withdrawal's full parameter set (coin, network, amount, address, and more) is
  recorded in the `withdrawals.request_payload` database column for audit, but is
  deliberately **not** written to the application's structured logs — see the
  comment on `loggingMiddleware` in `internal/httpapi/middleware.go`. The database
  is the audit trail; the log stream is not a second copy of it.

## Operational notes

- **Clock drift.** Binance rejects signed requests whose timestamp falls outside
  `recvWindow` (error -1021). The client probes Binance's server time once at
  startup and applies the offset. If sync fails, startup continues with a warning.
  Persistent -1021 errors mean the host clock has drifted since startup — restart
  the container or fix NTP.
- **Rate limits.** There is no proactive client-side limiter. The relevant weights
  (UID 900 for withdraw, UID 18000 for history) sit far above expected traffic.
  Binance's 429 (rate limit) and 418 (IP ban) both classify as the same
  `ErrKindRateLimit` in `internal/binance/errors.go` and surface identically as
  `429 rate_limited` with `Retry-After` propagated when Binance sends it — the
  service does **not** currently distinguish a ban from an ordinary rate limit.
  If you see sustained `429 rate_limited`, check the upstream logs or a direct
  Binance call to tell whether the real status was 418. A token bucket, and
  surfacing 418 distinctly, are documented future extension points.
- **Retries.** Read endpoints retry transient failures with exponential backoff.
  **The withdraw endpoint is never retried** — see below.

## Known extension points

- Client-side rate limiter in `internal/binance/client.go`
- Multi-account support: the `account_id` column and the credential seam already
  exist, so neither the schema nor the domain interfaces need changing
- Background status polling, if a caller ever needs push-style updates rather
  than polling this service
- API-key or mTLS authentication middleware
