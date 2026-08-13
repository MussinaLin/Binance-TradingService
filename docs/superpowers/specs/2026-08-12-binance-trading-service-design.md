# Binance Trading Service — Design

Date: 2026-08-12
Status: Approved

## 1. Purpose

An internal HTTP service that wraps Binance's wallet capital APIs so other services in the
platform can move crypto without each holding Binance credentials or reimplementing request
signing.

Initial scope — three capabilities:

1. Query deposit status — `GET /sapi/v1/capital/deposit/hisrec`
2. Withdraw crypto — `POST /sapi/v1/capital/withdraw/apply`
3. Query withdraw status — `GET /sapi/v1/capital/withdraw/history`

More Binance capabilities will be added over time, so the design's primary non-functional goal
is that adding an endpoint means adding files, not editing logic.

## 2. Decisions

| Decision | Choice | Rationale |
|---|---|---|
| Statefulness | Stateful, no polling | A local DB records every withdrawal submission for audit and reconciliation. Deposit and withdraw status queries always hit Binance live — no background sync worker. |
| Accounts | Single account, extensible interface | Credentials come from environment variables. Internally accessed through an interface, and the DB carries an `account_id` column, so multi-account support needs no schema change. |
| Database | PostgreSQL 17 | `NUMERIC` for exact money amounts; partial unique indexes for the idempotency constraints. |
| Withdrawal ID | Service-generated, caller override optional | The service generates a UUID as Binance's `withdrawOrderId`. Callers may supply `client_order_id` instead, in which case it is used for deduplication. |
| API authentication | None — network isolation | No application-layer auth. The middleware chain is pluggable so an API-key or mTLS layer can be added later. **The service port must not be exposed outside the internal network.** |
| Query interface | Both list and single-record lookups | List endpoints for browsing, single-record endpoints for tracking a specific withdrawal. |
| Stack | gin + sqlc | gin's binding tags cover this project's validation needs; sqlc keeps money columns explicitly typed rather than letting an ORM infer them. |
| Live tests | Reads real, withdraw via expected-failure | Read endpoints are called for real. The withdraw endpoint is exercised with a request Binance is guaranteed to reject, which verifies signing and permissions without moving funds. |

### 2.1 Accepted trade-offs

- **No polling** means a withdrawal's status is only as fresh as the caller's last query. Callers
  that need to react to status changes must poll this service.
- **Service-generated withdrawal IDs** mean a caller that retries `POST /v1/withdrawals` without
  supplying `client_order_id` produces a second, distinct withdrawal. Duplicate-withdrawal
  protection therefore rests with the caller. The optional `client_order_id` field exists so a
  caller that wants end-to-end idempotency can have it.
- **No application-layer auth** means anyone who can reach the service's port can initiate a
  withdrawal. Deployment must guarantee network isolation.
- **No schema migrations** means destructive changes (dropping a column, changing a type) require
  manual intervention.

## 3. Verified Binance API facts

Confirmed against `developers.binance.com` on 2026-08-12. All three endpoints are HMAC SHA256
signed and require the `X-MBX-APIKEY` header.

### 3.1 `POST /sapi/v1/capital/withdraw/apply`

Weight: UID 900.

| Parameter | Type | Required | Notes |
|---|---|---|---|
| `coin` | string | yes | |
| `address` | string | yes | |
| `amount` | decimal | yes | |
| `timestamp` | int64 | yes | Unix milliseconds |
| `network` | string | no | Defaults to the coin's default network |
| `addressTag` | string | no | Secondary identifier (XRP, XMR, …) |
| `withdrawOrderId` | string | no | Client-side ID; queryable via withdraw history |
| `transactionFeeFlag` | boolean | no | Default `false` |
| `name` | string | no | Address label |
| `walletType` | int | no | 0 = spot, 1 = funding |
| `recvWindow` | int64 | no | Max 60000 |

Response: `{"id": "7213fea8e94b4a5593d507237e5a555b"}`

### 3.2 `GET /sapi/v1/capital/deposit/hisrec`

Weight: IP 1.

Parameters: `coin`, `status`, `startTime` (default 90 days ago), `endTime` (default now),
`offset` (default 0), `limit` (default 1000, max 1000), `includeSource` (default false), `txId`,
`timestamp` (required), `recvWindow`.

Constraint: the interval between `startTime` and `endTime` must be ≤ 90 days.

Response: array of records with `id`, `amount`, `coin`, `network`, `status`, `address`,
`addressTag`, `txId`, `insertTime` (unix ms), `transferType`, `confirmTimes`, `unlockConfirm`,
`walletType`.

### 3.3 `GET /sapi/v1/capital/withdraw/history`

Weight: UID 18000 (≈10 requests/second).

Parameters: `coin`, `status`, `withdrawOrderId`, `offset`, `limit` (default 1000, max 1000),
`idList` (comma-separated, max 45), `startTime` (default 90 days ago), `endTime` (default now),
`timestamp` (required), `recvWindow`.

Constraints:
- Interval between `startTime` and `endTime` must be ≤ 90 days.
- When `withdrawOrderId` is supplied, the window must be ≤ 7 days; with no dates supplied it
  defaults to the last 7 days.
- `idList` accepts at most 45 IDs.

Response: array of records with `id`, `amount`, `transactionFee`, `coin`, `status`, `address`,
`txId`, `applyTime` (string, `"2019-10-12 11:12:02"`, UTC), `network`, `transferType`,
`withdrawOrderId`, `info`, `confirmNo`, `walletType`, `txKey`, `completeTime` (same string form).

Note: `network` may be absent on older withdrawal records.

### 3.4 Status codes

Deposit `status`:

| Code | Domain value |
|---|---|
| 0 | `pending` |
| 1 | `success` |
| 2 | `rejected` |
| 6 | `credited_cannot_withdraw` |
| 7 | `wrong_deposit` |
| 8 | `awaiting_user_confirm` |

Withdraw `status`:

| Code | Domain value |
|---|---|
| 0 | `email_sent` |
| 1 | `cancelled` |
| 2 | `awaiting_approval` |
| 3 | `rejected` |
| 4 | `processing` |
| 5 | `failure` |
| 6 | `completed` |

Binance's documentation does not enumerate every withdraw status code, so the lookup **must**
have a fallback: an unrecognised code maps to the domain value `unknown` while the raw integer is
preserved in the response's `status_code` field. An unrecognised code must never cause a request
to fail.

### 3.5 Testnet

Binance's spot testnet does not serve `/sapi/*` endpoints. There is no sandbox for withdrawals —
a real call to `withdraw/apply` moves real funds. This constrains the live-test strategy in §8.2.

## 4. Architecture

Four layers with a single downward dependency direction. The domain layer declares the interfaces
it needs; the `binance` and `store` packages implement them. Domain tests therefore need neither
a real Binance connection nor a real database.

```
cmd/server ──▶ internal/httpapi ──▶ internal/wallet ──▶ internal/binance
                (gin handlers)       (domain service)  ──▶ internal/store
```

```
Binance-TradingService/
├── cmd/server/main.go              # wire dependencies, start, graceful shutdown
├── internal/
│   ├── config/                     # env loading + startup validation (fail fast)
│   ├── httpapi/
│   │   ├── router.go               # gin engine + route registration
│   │   ├── middleware.go           # request id, slog structured logging, recovery
│   │   ├── errors.go               # domain error -> HTTP status + error envelope
│   │   ├── withdraw_handler.go
│   │   ├── deposit_handler.go
│   │   └── health_handler.go
│   ├── wallet/
│   │   ├── ports.go                # CapitalClient, WithdrawRepository interfaces
│   │   ├── service.go              # business flows incl. write-then-call withdrawal
│   │   ├── models.go               # domain types
│   │   ├── status.go               # Binance status code -> domain status, with fallback
│   │   └── errors.go               # domain sentinel errors
│   ├── binance/
│   │   ├── client.go               # transport: base URL, signing, timeout, retry policy
│   │   ├── signer.go               # HMAC-SHA256
│   │   ├── errors.go               # APIError{HTTPStatus, Code, Msg} + classification
│   │   ├── capital_withdraw.go            # one small file per endpoint
│   │   ├── capital_deposit_history.go
│   │   └── capital_withdraw_history.go
│   └── store/
│       ├── postgres/db.go          # pgxpool setup
│       ├── postgres/queries/*.sql  # sqlc source
│       ├── postgres/gen/           # sqlc generated, never hand-edited
│       └── withdraw_repository.go  # adapter implementing wallet.WithdrawRepository
├── db/schema.sql                   # single latest schema, idempotent, no migrations
├── sqlc.yaml
├── Dockerfile
├── docker-compose.yml
├── .env.example
├── Makefile
├── CLAUDE.md
└── README.md
```

### 4.1 Extension points

Adding a Binance endpoint: create one file in `internal/binance/` (request struct, response
struct, one method) and add one method to the `wallet.CapitalClient` interface.

Adding an outward-facing API: create one handler file in `internal/httpapi/` and register one
route. No existing file changes.

## 5. HTTP API

Time values are RFC3339 UTC on both input and output; the service converts to and from Binance's
unix-millisecond form internally. Monetary amounts are decimal strings in both directions — no
JSON floats anywhere.

| Method | Path | Purpose |
|---|---|---|
| `POST` | `/v1/withdrawals` | Initiate a withdrawal |
| `GET` | `/v1/withdrawals` | List withdrawals (exchange view) |
| `GET` | `/v1/withdrawals/{binance_id}` | Single withdrawal, resolved via Binance's `idList` |
| `GET` | `/v1/withdrawal-requests` | List our own submission records (reconciliation) |
| `GET` | `/v1/withdrawal-requests/{client_order_id}` | Our record, merged with live Binance status |
| `GET` | `/v1/deposits` | List deposits |
| `GET` | `/healthz` | Liveness |
| `GET` | `/readyz` | Readiness — pings the database |

### 5.1 Why reads split into two resources

When a withdrawal submission times out, the service never receives Binance's withdrawal ID — only
its own `client_order_id` exists. Such a record is invisible from the exchange view yet is
precisely the record most in need of inspection. The two resources have genuinely different
semantics, and they cannot be collapsed into one path because both ID forms are 32-character hex
strings and are therefore indistinguishable.

### 5.2 `POST /v1/withdrawals`

Request body:

| Field | Type | Required | Notes |
|---|---|---|---|
| `coin` | string | yes | |
| `network` | string | yes | Required by this service even though Binance treats it as optional — letting Binance pick a default network is a dangerous implicit behaviour for a money-moving operation |
| `address` | string | yes | |
| `amount` | decimal string | yes | Must be > 0 |
| `address_tag` | string | no | |
| `wallet_type` | int | no | 0 = spot, 1 = funding |
| `client_order_id` | string | no | Generated as a UUID when omitted |
| `name` | string | no | Address label |
| `transaction_fee_flag` | bool | no | |

Response `201`: the withdrawal-request representation (see §5.4).

### 5.3 Query parameters

`GET /v1/withdrawals`: `coin`, `status`, `client_order_id`, `start_time`, `end_time`, `offset`,
`limit`.

`GET /v1/withdrawal-requests`: `submit_state`, `coin`, `start_time`, `end_time`, `offset`,
`limit`.

`GET /v1/deposits`: `coin`, `status`, `tx_id`, `start_time`, `end_time`, `offset`, `limit`,
`include_source`.

`status` is supplied as the **domain string value** from §3.4 — `completed`, `pending`,
`processing`, and so on — not as Binance's integer. The service maps it to the integer before
calling Binance, and rejects a value outside the known set with `400`. This keeps the parameter
symmetric with the `status` field in responses. `submit_state` likewise accepts only `pending`,
`submitted`, or `failed`.

Defaults when a parameter is omitted: `offset` = 0, `limit` = 100 (this service's default, lower
than Binance's 1000, so a caller that forgets to paginate does not pull a thousand records).
`start_time` and `end_time` omitted → the service sends neither, letting Binance apply its own
defaults: the last 90 days, or the last 7 days when `client_order_id` is supplied. Supplying only
one of the two is rejected with `400`, because a half-specified window would silently combine with
a Binance default and produce a range the caller did not intend.

Validation happens in this service rather than being deferred to Binance:

- Interval wider than 90 days → `400`
- Interval wider than 7 days when `client_order_id` is supplied → `400`
- `limit` greater than 1000 → `400`
- `end_time` earlier than `start_time` → `400`

List responses are enveloped as `{"items": [...], "offset": n, "limit": n}`. Binance provides no
total count, so none is reported.

### 5.4 Withdrawal representation

```json
{
  "client_order_id": "3f8a…",
  "binance_withdraw_id": "b6ae22b3aa844210a7041aee7589627c",
  "submit_state": "submitted",
  "status": "completed",
  "status_code": 6,
  "coin": "USDT",
  "network": "ETH",
  "address": "0x94df…",
  "address_tag": null,
  "amount": "8.91000000",
  "transaction_fee": "0.004",
  "tx_id": "0xb5ef…",
  "apply_time": "2019-10-12T11:12:02Z",
  "complete_time": "2023-03-23T16:52:41Z",
  "info": null,
  "created_at": "2026-08-12T09:14:00Z"
}
```

Field provenance matters here, because the two resources assemble this same shape from different
directions:

- `GET /v1/withdrawals` and `GET /v1/withdrawals/{binance_id}` start from Binance's records.
  `client_order_id` is read from Binance's `withdrawOrderId` field, which for our own submissions
  equals the value we generated. `submit_state` and `created_at` are then filled in by looking up
  the local row for that `binance_withdraw_id`; a withdrawal made outside this service has no local
  row, so both stay null.
- `GET /v1/withdrawal-requests` and `GET /v1/withdrawal-requests/{client_order_id}` start from the
  local rows. For rows in `submitted` state the service additionally queries Binance by
  `binance_withdraw_id` (batched via `idList`, at most 45 per call) to fill in `status`,
  `status_code`, `transaction_fee`, `tx_id`, `apply_time`, `complete_time`, and `info`. Rows in
  `pending` or `failed` state have no Binance ID, so those fields stay null; `failed` rows instead
  carry Binance's rejection in `info`.

A `pending` record therefore reads as `submit_state: "pending"` with a null `status` — the explicit
"outcome unknown" signal described in §7.1.

### 5.5 Error envelope

```json
{"error": {"code": "upstream_rejected", "message": "…", "binance_code": -1013}}
```

| HTTP | `code` | Condition |
|---|---|---|
| 400 | `invalid_request` | Parameter validation failed |
| 409 | `duplicate_client_order_id` | The same `client_order_id` was submitted before |
| 422 | `upstream_rejected` | Binance rejected on business grounds (insufficient balance, address not whitelisted, …) |
| 429 | `rate_limited` | Binance returned 429 or 418; `Retry-After` is propagated |
| 502 | `upstream_error` | Binance 5xx or connection failure |
| 504 | `upstream_timeout` | Timed out — **withdrawal outcome unknown**; the response carries `client_order_id` for reconciliation |
| 500 | `internal_error` | A fault in this service |

## 6. Binance client

### 6.1 Signing

Parameters are encoded into a query string, `timestamp` and `recvWindow` are appended, the result
is signed with HMAC-SHA256 using the API secret, and `signature` is appended last. The API key
travels in the `X-MBX-APIKEY` header.

GET requests carry parameters in the query string. POST requests carry them in an
`application/x-www-form-urlencoded` body, with the signature computed over the body string. The
POST choice is deliberate: a withdrawal's destination address and amount never appear in a URL and
therefore never reach a proxy or web-server access log.

### 6.2 Retry policy

This is the client's most important rule.

- **GET** (both history endpoints): retry on connection error, 5xx, or 429 with exponential
  backoff plus jitter, up to 3 attempts.
- **`POST /capital/withdraw/apply`: never retried, not even once.** A timeout does not mean the
  request was not delivered; retrying is a duplicate withdrawal. This rule is recorded in
  `CLAUDE.md` and annotated at the call site.

### 6.3 Clock skew

At startup the client calls `GET /api/v3/time` once and computes an offset, which is applied to
the `timestamp` of every subsequent signed request. This prevents `-1021 Timestamp for this
request is outside of the recvWindow`, the most common failure mode when a container's clock
drifts. Probed once at startup only; no periodic refresh. Controlled by `BINANCE_TIME_SYNC`.

### 6.4 Error classification

Binance returns `{"code": -1022, "msg": "…"}` with a 4xx status. The client wraps this in
`binance.APIError{HTTPStatus, Code, Msg}` and classifies it:

| Kind | Trigger |
|---|---|
| `ErrKindAuth` | -1022 (bad signature), -2015 (invalid key, permissions, or IP) |
| `ErrKindRateLimit` | -1003, HTTP 429, HTTP 418 |
| `ErrKindRejected` | Other business-level 4xx |
| `ErrKindServer` | 5xx |
| `ErrKindNetwork` | Transport failure or timeout |

The domain layer maps kinds to HTTP statuses and never needs to know individual Binance error
codes.

### 6.5 Rate limiting

No proactive token bucket. The relevant weights (UID 900 for withdraw, UID 18000 for history) are
far above expected traffic. The client handles the limits correctly when they are hit: 429 reads
`Retry-After`, and both 429 and 418 classify as `ErrKindRateLimit`, surfacing as `429 rate_limited`.

Note that this means an IP ban (418) is **not** distinguished from an ordinary rate limit, even
though the two are operationally very different — a ban lasts minutes to days. An earlier draft of
this section claimed 418 was surfaced distinctly; that was never true of the implementation, and
the table in §6.4 has always said otherwise. Distinguishing them, and a client-side limiter, are
both documented future extension points.

## 7. Database

One table. Deposits get no table — a deposit is an externally originated event with no ID of ours
to correlate against, so live queries to Binance suffice.

```sql
CREATE TABLE IF NOT EXISTS withdrawals (
    id                  BIGSERIAL PRIMARY KEY,
    account_id          TEXT           NOT NULL DEFAULT 'default',
    client_order_id     TEXT           NOT NULL,
    binance_withdraw_id TEXT,
    coin                TEXT           NOT NULL,
    network             TEXT           NOT NULL,
    address             TEXT           NOT NULL,
    address_tag         TEXT,
    amount              NUMERIC(38,18) NOT NULL CHECK (amount > 0),
    wallet_type         SMALLINT,
    submit_state        TEXT           NOT NULL,
    binance_error_code  INTEGER,
    binance_error_msg   TEXT,
    request_payload     JSONB          NOT NULL,
    created_at          TIMESTAMPTZ    NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ    NOT NULL DEFAULT now()
);

CREATE UNIQUE INDEX IF NOT EXISTS withdrawals_account_client_order_id_key
    ON withdrawals (account_id, client_order_id);
CREATE UNIQUE INDEX IF NOT EXISTS withdrawals_binance_withdraw_id_key
    ON withdrawals (binance_withdraw_id) WHERE binance_withdraw_id IS NOT NULL;
CREATE INDEX IF NOT EXISTS withdrawals_submit_state_created_at_idx
    ON withdrawals (submit_state, created_at DESC);
CREATE INDEX IF NOT EXISTS withdrawals_coin_created_at_idx
    ON withdrawals (coin, created_at DESC);
```

Column notes:

- `account_id` — reserved for multi-account support; always `'default'` today.
- `client_order_id` — also sent to Binance as `withdrawOrderId`.
- `binance_withdraw_id` — null when the submission timed out.
- `network` — `NOT NULL` because this service requires it on every submission.
- `submit_state` — **not** Binance's withdrawal status, which is always queried live. It answers
  one question: did our request reach Binance? Values: `pending`, `submitted`, `failed`.
- `request_payload` — the exact parameter set sent, for audit, and a place for future Binance
  parameters to land without a schema change.

### 7.1 Withdrawal flow (write-then-call)

1. Validate the request.
2. Generate `client_order_id` if the caller omitted it (32-character hex UUID, no dashes).
3. `INSERT` with `submit_state = 'pending'`. A unique-constraint violation returns `409` along
   with the existing record.
4. `POST` to Binance — **no retry**.
5. Success → `UPDATE binance_withdraw_id, submit_state = 'submitted'`.
6. Business rejection → `UPDATE submit_state = 'failed'`, store code and message, return `422`.
7. **Connection error or timeout → the record stays `pending`**; return `504`/`502` with the
   `client_order_id`.

Step 7 is the whole reason the database exists: `pending` unambiguously means "we do not know
whether this was submitted". Reconciliation queries
`GET /v1/withdrawals?client_order_id=…` — Binance's `withdrawOrderId` lookup, valid for 7 days —
to determine the actual outcome.

### 7.2 Schema management

`db/schema.sql` is the single source of truth and is written idempotently (`IF NOT EXISTS`) so it
can be applied repeatedly. docker-compose mounts it into the Postgres container's
`/docker-entrypoint-initdb.d/`, creating the table on first start. Later changes are applied with
`make db-apply`, which runs `psql -f db/schema.sql`.

There are no migrations, and the trade-off must be stated plainly: destructive changes — altering
a column type, dropping a column — require manual intervention. The init-directory mount only
runs against an empty volume.

## 8. Testing

Five layers. `go test ./...` must pass with no credentials and no database; anything needing an
external resource is isolated behind a build tag and skips when its environment variables are
absent.

### 8.1 `internal/binance` unit tests

Backed by an `httptest` fake server, no external dependencies.

- Signature correctness: fixed key, secret, and parameters produce a known HMAC hex string.
- Parameter encoding: GET into the query string, POST into the form body, with the signature
  computed over the correct string in each case.
- Error classification: assorted `{"code", "msg"}` bodies and HTTP statuses map to the right
  `ErrKind`.
- **Retry policy**: a GET against a 5xx retries N times; `WithdrawApply` against a timeout is
  invoked exactly once — asserted with a handler-side call counter.
- An unrecognised status code does not break response parsing.

### 8.2 `internal/binance` live tests

Build tag `live`; skipped when credentials are absent.

- `DepositHistory` called for real → no error, response parses.
- `WithdrawHistory` called for real → no error, response parses.
- `WithdrawApply` sent a request Binance is guaranteed to reject (a nonexistent coin) → assert the
  result is `ErrKindRejected` and that the error code is **neither** -1022 (bad signature) **nor**
  -2015 (bad key, permissions, or IP). Drawing a parameter-level rejection rather than an
  authentication error proves signing, routing, and permissions all work, while moving no funds.

Live tests must never move real funds.

### 8.3 `internal/wallet` service tests

Fake client and fake repository. The heaviest-covered layer.

- Successful withdrawal → record becomes `submitted` with the Binance ID stored.
- Duplicate `client_order_id` → `409`, and **Binance is not called** (asserted via the fake
  client's call count being zero).
- Binance rejection → record becomes `failed` with code and message persisted.
- Timeout → record **stays `pending`**, a timeout error is returned, and the client was invoked
  exactly once.
- 90-day and 7-day interval validation; `limit` ceiling validation.
- Status code mapping, including unrecognised codes.
- `client_order_id` is generated and unique when not supplied.

### 8.4 `internal/httpapi` handler tests

`httptest` plus gin, with a fake service.

- Missing fields and malformed values → `400` with the correct error body.
- Full coverage of the domain-error-to-HTTP-status table.
- JSON field shapes and amount stringification.
- RFC3339 parsing of time parameters, and rejection of malformed values.

### 8.5 `internal/store` integration tests

Build tag `integration`; skipped when `TEST_DATABASE_URL` is unset.

- Actual behaviour of the unique constraints, including the partial unique index.
- `NUMERIC(38,18)` round-trips without precision loss.
- `submit_state` filtered queries.

### 8.6 Make targets

`make test` (unit, the default), `make test-live`, `make test-integration`, `make test-all`,
`make lint`.

## 9. Deployment and configuration

**Dockerfile** — multi-stage: `golang:1.25-alpine` builds with `CGO_ENABLED=0`, and
`gcr.io/distroless/static:nonroot` runs it. Non-root, no shell, small image.

**docker-compose.yml** — two services:

- `db`: `postgres:17-alpine`, named volume, `pg_isready` healthcheck, with `db/schema.sql` mounted
  into `/docker-entrypoint-initdb.d/`.
- `app`: `depends_on: db: condition: service_healthy`, environment read from `.env`.

**Configuration** — all environment variables, validated at startup, missing required values fail
fast:

| Variable | Default | Notes |
|---|---|---|
| `HTTP_PORT` | `8080` | Port number only; the service forms the listen address itself |
| `BINANCE_API_KEY` | — | **Required** |
| `BINANCE_API_SECRET` | — | **Required** |
| `BINANCE_BASE_URL` | `https://api.binance.com` | Pointed at a fake server in tests |
| `BINANCE_RECV_WINDOW_MS` | `5000` | Max 60000 |
| `BINANCE_TIMEOUT` | `15s` | Per-request timeout |
| `BINANCE_TIME_SYNC` | `true` | Probe server time at startup |
| `DATABASE_URL` | — | **Required** |
| `LOG_LEVEL` | `info` | |
| `SHUTDOWN_TIMEOUT` | `10s` | Graceful shutdown grace period |

**Logging** — `log/slog` with a JSON handler; every request carries a request ID. **The API key
and secret are never logged** — the config type's `String()` redacts them unconditionally. A
withdrawal's coin, network, amount, and address are logged: this is an internal service, and the
audit value outweighs the concealment.

**Graceful shutdown** — on SIGTERM or SIGINT, `server.Shutdown` drains in-flight requests, then
the pgx pool closes. A withdrawal request killed midway is the worst outcome this service can
produce, so this must be correct.

## 10. Documentation

**README.md** — what the service is; `docker compose up` quickstart; environment variable table;
API reference with `curl` examples; status code tables; how to run each test layer, including the
live-test safety warning; schema management and its trade-off; known extension points (rate
limiter, multi-account, status polling).

**CLAUDE.md** — rules for whoever works in this repository next:

- Layering: a handler never touches `binance` or `store` directly; everything goes through
  `wallet`.
- **`POST /capital/withdraw/apply` is never retried**, with the reason stated.
- Money is always a decimal string or `decimal.Decimal`; a `float64` amount must not appear
  anywhere in the codebase.
- Checklist for adding a Binance endpoint.
- Checklist for adding an outward-facing API route.
- `db/schema.sql` is the single source of truth for schema and must stay idempotent.
- Live tests must never move real funds.
- Every new feature ships with tests.
- Git commit messages in English, with no `Co-Authored-By:` trailer.
