# Binance Trading Service Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Build a Go HTTP service that wraps Binance's wallet capital APIs so other internal services can query deposit status, submit crypto withdrawals, and query withdrawal status.

**Architecture:** Four layers with a single downward dependency direction — `cmd/server` → `internal/httpapi` (gin handlers) → `internal/wallet` (domain service) → `internal/binance` + `internal/store`. The domain layer declares the interfaces it consumes, so its tests run against fakes with no Binance connection and no database. Withdrawal submissions follow a write-then-call flow: a local Postgres row is written before the Binance call so a timeout leaves a durable `pending` record for reconciliation.

**Tech Stack:** Go 1.25, gin v1.12.0, pgx/v5 v5.10.0, sqlc v1.30.0, shopspring/decimal v1.4.0, google/uuid v1.6.0, stretchr/testify v1.11.1, PostgreSQL 17.

**Spec:** `docs/superpowers/specs/2026-08-12-binance-trading-service-design.md`

## Global Constraints

Every task's requirements implicitly include this section.

- **Module path:** `github.com/infquant/binance-trading-service`
- **Go version:** `go 1.25` in `go.mod`.
- **Dependencies are limited to:** gin, pgx/v5, sqlc-generated code, shopspring/decimal, google/uuid, stretchr/testify. Do not add others without changing this plan. In particular do **not** add `github.com/jackc/pgx-shopspring-decimal` — it is untagged and pins a pgx v5 alpha.
- **`POST /sapi/v1/capital/withdraw/apply` is never retried, not even once.** A timeout cannot be distinguished from a delivered request; retrying is a duplicate withdrawal.
- **Money is never a `float64`.** Use `decimal.Decimal` in the domain, decimal strings on the JSON wire, and `pgtype.Numeric` built via `(*pgtype.Numeric).Scan(string)` on the database write path. Read amounts back with `amount::text` so they arrive as Go `string`.
- **Time on the wire is RFC3339 UTC** in both directions. Binance's unix-millisecond and `"2006-01-02 15:04:05"` forms are converted at the `internal/binance` boundary.
- **The API key and secret are never logged.** `config.Config`'s `String()` redacts them unconditionally.
- **`go test ./...` must pass with no credentials and no database.** Anything needing an external resource sits behind a build tag (`live`, `integration`) and skips when its environment variables are absent.
- **Unrecognised Binance status codes must never fail a request** — they map to the domain value `unknown` with the raw integer preserved.
- **Git commit messages in English, with no `Co-Authored-By:` trailer.**
- **`db/schema.sql` is the single source of truth for schema** and must stay idempotent (`IF NOT EXISTS`). There are no migrations.

## File Structure

| File | Responsibility | Task |
|---|---|---|
| `go.mod`, `.gitignore`, `Makefile`, `.env.example` | Module, tooling, developer entry points | 1 |
| `internal/config/config.go` | Environment loading, validation, redacted `String()` | 1 |
| `internal/binance/signer.go` | HMAC-SHA256 over a payload string | 2 |
| `internal/binance/errors.go` | `APIError`, `ErrKind`, classification | 2 |
| `internal/binance/client.go` | Transport: base URL, signing, timeout, retry policy, clock offset | 2 |
| `internal/binance/timeparse.go` | Binance's `"2006-01-02 15:04:05"` and unix-ms conversions | 2 |
| `internal/binance/capital_withdraw.go` | `WithdrawApply` | 3 |
| `internal/binance/capital_deposit_history.go` | `DepositHistory` | 3 |
| `internal/binance/capital_withdraw_history.go` | `WithdrawHistory` | 3 |
| `internal/binance/live_test.go` | Real-API verification, build tag `live` | 4 |
| `db/schema.sql` | The one schema file | 5 |
| `sqlc.yaml`, `internal/store/postgres/queries/withdrawals.sql` | sqlc source | 5 |
| `internal/store/postgres/gen/` | sqlc generated, never hand-edited | 5 |
| `internal/store/postgres/db.go` | pgxpool construction | 5 |
| `internal/store/withdraw_repository.go` | Adapter implementing `wallet.WithdrawRepository`, decimal conversion | 5 |
| `internal/wallet/models.go` | Domain types | 6 |
| `internal/wallet/status.go` | Status code mapping with `unknown` fallback | 6 |
| `internal/wallet/errors.go` | Sentinel errors, `ValidationError` | 6 |
| `internal/wallet/ports.go` | `CapitalClient`, `WithdrawRepository` interfaces | 6 |
| `internal/wallet/validate.go` | Request and window validation | 6 |
| `internal/wallet/service_withdraw.go` | Write-then-call withdrawal submission | 7 |
| `internal/wallet/service_query.go` | Deposit and withdrawal read flows, enrichment, `idList` batching | 8 |
| `internal/httpapi/errors.go` | Domain error → HTTP status + error envelope | 9 |
| `internal/httpapi/middleware.go` | Request ID, slog logging, recovery | 9 |
| `internal/httpapi/router.go` | gin engine, middleware chain, consumed service interface | 9 |
| `internal/httpapi/routes_v1.go` | `/v1` route registration — empty seam in Task 9, filled in Task 10 | 9, 10 |
| `internal/httpapi/health_handler.go` | `/healthz`, `/readyz` | 9 |
| `internal/httpapi/dto.go` | Wire structs with string amounts and RFC3339 times | 10 |
| `internal/httpapi/withdraw_handler.go` | Withdrawal routes | 10 |
| `internal/httpapi/deposit_handler.go` | Deposit route | 10 |
| `cmd/server/main.go` | Wiring, slog setup, graceful shutdown | 11 |
| `Dockerfile`, `docker-compose.yml` | Container build and local stack | 12 |
| `README.md`, `CLAUDE.md` | Documentation | 13 |

---

### Task 1: Project scaffolding and configuration

**Files:**
- Create: `go.mod`, `.gitignore`, `Makefile`, `.env.example`
- Create: `internal/config/config.go`
- Test: `internal/config/config_test.go`

**Interfaces:**
- Consumes: nothing.
- Produces: `config.Config` struct with fields `HTTPPort string`, `BinanceAPIKey string`, `BinanceAPISecret string`, `BinanceBaseURL string`, `BinanceRecvWindowMS int64`, `BinanceTimeout time.Duration`, `BinanceTimeSync bool`, `DatabaseURL string`, `LogLevel string`, `ShutdownTimeout time.Duration`; `func Load() (Config, error)`; `func (c Config) ListenAddr() string`; `func (c Config) String() string`.

- [ ] **Step 1: Initialise the module and tooling files**

```bash
go mod init github.com/infquant/binance-trading-service
go get github.com/stretchr/testify@v1.11.1
```

`.gitignore`:

```
/bin/
.env
*.test
coverage.out

# Scratch workspace for plan-execution artifacts; never committed.
/.superpowers/
```

`.env.example`:

```
HTTP_PORT=8080
BINANCE_API_KEY=
BINANCE_API_SECRET=
BINANCE_BASE_URL=https://api.binance.com
BINANCE_RECV_WINDOW_MS=5000
BINANCE_TIMEOUT=15s
BINANCE_TIME_SYNC=true
DATABASE_URL=postgres://binance:binance@localhost:5432/binance_trading?sslmode=disable
LOG_LEVEL=info
SHUTDOWN_TIMEOUT=10s
```

`Makefile` (tabs, not spaces, for recipe lines):

```make
.PHONY: test test-live test-integration test-all lint build run sqlc db-apply

test:
	go test ./...

test-live:
	go test -tags=live -count=1 -v ./internal/binance/...

test-integration:
	go test -tags=integration -count=1 ./internal/store/...

test-all: test test-integration test-live

lint:
	go vet ./...

build:
	go build -o bin/server ./cmd/server

run:
	go run ./cmd/server

sqlc:
	sqlc generate

db-apply:
	psql "$(DATABASE_URL)" -v ON_ERROR_STOP=1 -f db/schema.sql
```

- [ ] **Step 2: Write the failing test**

`internal/config/config_test.go`:

```go
package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setRequired(t *testing.T) {
	t.Setenv("BINANCE_API_KEY", "test-key")
	t.Setenv("BINANCE_API_SECRET", "test-secret")
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/db")
}

func TestLoadAppliesDefaults(t *testing.T) {
	setRequired(t)

	cfg, err := Load()
	require.NoError(t, err)

	assert.Equal(t, "8080", cfg.HTTPPort)
	assert.Equal(t, ":8080", cfg.ListenAddr())
	assert.Equal(t, "https://api.binance.com", cfg.BinanceBaseURL)
	assert.Equal(t, int64(5000), cfg.BinanceRecvWindowMS)
	assert.Equal(t, 15*time.Second, cfg.BinanceTimeout)
	assert.True(t, cfg.BinanceTimeSync)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, 10*time.Second, cfg.ShutdownTimeout)
}

func TestLoadReadsOverrides(t *testing.T) {
	setRequired(t)
	t.Setenv("HTTP_PORT", "9000")
	t.Setenv("BINANCE_BASE_URL", "http://127.0.0.1:1234")
	t.Setenv("BINANCE_RECV_WINDOW_MS", "60000")
	t.Setenv("BINANCE_TIMEOUT", "3s")
	t.Setenv("BINANCE_TIME_SYNC", "false")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("SHUTDOWN_TIMEOUT", "30s")

	cfg, err := Load()
	require.NoError(t, err)

	assert.Equal(t, ":9000", cfg.ListenAddr())
	assert.Equal(t, "http://127.0.0.1:1234", cfg.BinanceBaseURL)
	assert.Equal(t, int64(60000), cfg.BinanceRecvWindowMS)
	assert.Equal(t, 3*time.Second, cfg.BinanceTimeout)
	assert.False(t, cfg.BinanceTimeSync)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, 30*time.Second, cfg.ShutdownTimeout)
}

func TestLoadRejectsMissingAndInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "missing api key",
			env:     map[string]string{"BINANCE_API_KEY": ""},
			wantErr: "BINANCE_API_KEY",
		},
		{
			name:    "missing api secret",
			env:     map[string]string{"BINANCE_API_SECRET": ""},
			wantErr: "BINANCE_API_SECRET",
		},
		{
			name:    "missing database url",
			env:     map[string]string{"DATABASE_URL": ""},
			wantErr: "DATABASE_URL",
		},
		{
			name:    "recv window above binance maximum",
			env:     map[string]string{"BINANCE_RECV_WINDOW_MS": "60001"},
			wantErr: "BINANCE_RECV_WINDOW_MS",
		},
		{
			name:    "recv window not positive",
			env:     map[string]string{"BINANCE_RECV_WINDOW_MS": "0"},
			wantErr: "BINANCE_RECV_WINDOW_MS",
		},
		{
			name:    "port not a number",
			env:     map[string]string{"HTTP_PORT": "http"},
			wantErr: "HTTP_PORT",
		},
		{
			name:    "port out of range",
			env:     map[string]string{"HTTP_PORT": "70000"},
			wantErr: "HTTP_PORT",
		},
		{
			name:    "timeout not a duration",
			env:     map[string]string{"BINANCE_TIMEOUT": "soon"},
			wantErr: "BINANCE_TIMEOUT",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setRequired(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			_, err := Load()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestStringRedactsCredentials(t *testing.T) {
	setRequired(t)
	t.Setenv("BINANCE_API_KEY", "super-secret-key")
	t.Setenv("BINANCE_API_SECRET", "super-secret-secret")

	cfg, err := Load()
	require.NoError(t, err)

	rendered := cfg.String()
	assert.NotContains(t, rendered, "super-secret-key")
	assert.NotContains(t, rendered, "super-secret-secret")
	assert.Contains(t, rendered, "[REDACTED]")
	assert.Contains(t, rendered, "8080")
}
```

- [ ] **Step 3: Run the tests to verify they fail**

Run: `go test ./internal/config/ -v`
Expected: FAIL — `undefined: Load`.

- [ ] **Step 4: Write the implementation**

`internal/config/config.go`:

```go
// Package config loads and validates the service's environment-based configuration.
package config

import (
	"fmt"
	"os"
	"strconv"
	"time"
)

// Config holds every runtime setting. Values are read once at startup by Load.
type Config struct {
	HTTPPort            string
	BinanceAPIKey       string
	BinanceAPISecret    string
	BinanceBaseURL      string
	BinanceRecvWindowMS int64
	BinanceTimeout      time.Duration
	BinanceTimeSync     bool
	DatabaseURL         string
	LogLevel            string
	ShutdownTimeout     time.Duration
}

// Load reads configuration from the environment, applies defaults, and validates
// the result. It returns an error naming the offending variable so a misconfigured
// deployment fails fast with an actionable message.
func Load() (Config, error) {
	cfg := Config{
		HTTPPort:         envOr("HTTP_PORT", "8080"),
		BinanceAPIKey:    os.Getenv("BINANCE_API_KEY"),
		BinanceAPISecret: os.Getenv("BINANCE_API_SECRET"),
		BinanceBaseURL:   envOr("BINANCE_BASE_URL", "https://api.binance.com"),
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		LogLevel:         envOr("LOG_LEVEL", "info"),
	}

	for _, required := range []struct {
		name  string
		value string
	}{
		{"BINANCE_API_KEY", cfg.BinanceAPIKey},
		{"BINANCE_API_SECRET", cfg.BinanceAPISecret},
		{"DATABASE_URL", cfg.DatabaseURL},
	} {
		if required.value == "" {
			return Config{}, fmt.Errorf("%s is required", required.name)
		}
	}

	port, err := strconv.Atoi(cfg.HTTPPort)
	if err != nil {
		return Config{}, fmt.Errorf("HTTP_PORT must be a number: %w", err)
	}
	if port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("HTTP_PORT must be between 1 and 65535, got %d", port)
	}

	recvWindow, err := envInt64("BINANCE_RECV_WINDOW_MS", 5000)
	if err != nil {
		return Config{}, err
	}
	// Binance rejects a recvWindow above 60000.
	if recvWindow < 1 || recvWindow > 60000 {
		return Config{}, fmt.Errorf("BINANCE_RECV_WINDOW_MS must be between 1 and 60000, got %d", recvWindow)
	}
	cfg.BinanceRecvWindowMS = recvWindow

	if cfg.BinanceTimeout, err = envDuration("BINANCE_TIMEOUT", 15*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = envDuration("SHUTDOWN_TIMEOUT", 10*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.BinanceTimeSync, err = envBool("BINANCE_TIME_SYNC", true); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// ListenAddr renders the address for http.Server from the configured port.
func (c Config) ListenAddr() string { return ":" + c.HTTPPort }

// String renders the configuration for logging with credentials redacted. Every
// log site must use this rather than formatting the struct directly.
func (c Config) String() string {
	return fmt.Sprintf(
		"Config{HTTPPort:%s BinanceAPIKey:[REDACTED] BinanceAPISecret:[REDACTED] "+
			"BinanceBaseURL:%s BinanceRecvWindowMS:%d BinanceTimeout:%s BinanceTimeSync:%t "+
			"DatabaseURL:[REDACTED] LogLevel:%s ShutdownTimeout:%s}",
		c.HTTPPort, c.BinanceBaseURL, c.BinanceRecvWindowMS, c.BinanceTimeout,
		c.BinanceTimeSync, c.LogLevel, c.ShutdownTimeout,
	)
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func envInt64(name string, fallback int64) (int64, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", name, err)
	}
	return v, nil
}

func envDuration(name string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 15s: %w", name, err)
	}
	return v, nil
}

func envBool(name string, fallback bool) (bool, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false: %w", name, err)
	}
	return v, nil
}
```

Note the `DatabaseURL` is redacted too — a Postgres URL carries a password.

- [ ] **Step 5: Run the tests to verify they pass**

Run: `go test ./internal/config/ -v`
Expected: PASS, all subtests included.

- [ ] **Step 6: Commit**

```bash
git add go.mod go.sum .gitignore Makefile .env.example internal/config/
git commit -m "Add module scaffolding and configuration loading

Environment-based config with defaults, fail-fast validation naming the
offending variable, and a String() method that redacts the API key,
secret, and database URL so no log site can leak them."
```

---

### Task 2: Binance transport — signing, errors, client core

**Files:**
- Create: `internal/binance/signer.go`
- Create: `internal/binance/errors.go`
- Create: `internal/binance/timeparse.go`
- Create: `internal/binance/client.go`
- Test: `internal/binance/signer_test.go`, `internal/binance/errors_test.go`, `internal/binance/timeparse_test.go`, `internal/binance/client_test.go`

**Interfaces:**
- Consumes: nothing from earlier tasks.
- Produces:
  - `func Sign(secret, payload string) string`
  - `type ErrKind int` with constants `ErrKindNetwork`, `ErrKindAuth`, `ErrKindRateLimit`, `ErrKindRejected`, `ErrKindServer`
  - `type APIError struct { HTTPStatus int; Code int; Msg string; Kind ErrKind; RetryAfter time.Duration }` with `Error() string`
  - `func ParseTime(s string) (time.Time, error)` and `func FromUnixMillis(ms int64) time.Time`
  - `type Client struct{...}`; `func New(baseURL, apiKey, apiSecret string, opts ...Option) *Client`
  - Options: `func WithHTTPClient(*http.Client) Option`, `func WithRecvWindow(int64) Option`, `func WithMaxRetries(int) Option`, `func WithClock(func() time.Time) Option`, `func WithBackoff(time.Duration) Option`
  - `func (c *Client) SyncTime(ctx context.Context) error`
  - `type request struct { method, path string; params url.Values; signed, noRetry bool }` and `func (c *Client) do(ctx context.Context, r request, out any) error` — unexported, used by Task 3's endpoint files in the same package.

- [ ] **Step 1: Write the failing signer test**

`internal/binance/signer_test.go`:

```go
package binance

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The key, payload, and expected signature are Binance's own documented
// SIGNED-endpoint example, so this test pins our HMAC against the vendor's
// reference rather than against our own implementation.
func TestSignMatchesBinanceDocumentedVector(t *testing.T) {
	const (
		secret  = "NhqPtmdSJYdKjVHjA7PZj4Mge3R5YNiP1e3UZjInClVN65XAbvqqM6A7H5fATj0j"
		payload = "symbol=LTCBTC&side=BUY&type=LIMIT&timeInForce=GTC&quantity=1&price=0.1&recvWindow=5000&timestamp=1499827319559"
		want    = "c8db56825ae71d6d79447849e617115f4a920fa2acdcab2b053c4b2838bd6b71"
	)

	assert.Equal(t, want, Sign(secret, payload))
}

func TestSignIsDeterministicAndKeyDependent(t *testing.T) {
	a := Sign("secret-one", "a=1&b=2")
	b := Sign("secret-one", "a=1&b=2")
	c := Sign("secret-two", "a=1&b=2")

	assert.Equal(t, a, b)
	assert.NotEqual(t, a, c)
	assert.Len(t, a, 64) // hex-encoded SHA-256
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./internal/binance/ -run TestSign -v`
Expected: FAIL — `undefined: Sign`.

- [ ] **Step 3: Implement the signer**

`internal/binance/signer.go`:

```go
// Package binance is a client for the Binance REST API. It is split into a
// transport layer (this file, errors.go, client.go) and one small file per
// endpoint, so adding an endpoint does not touch transport logic.
package binance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// Sign returns the hex-encoded HMAC-SHA256 of payload keyed by secret, which is
// what Binance's SIGNED endpoints expect in the `signature` parameter.
func Sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}
```

- [ ] **Step 4: Run it to verify it passes**

Run: `go test ./internal/binance/ -run TestSign -v`
Expected: PASS.

- [ ] **Step 5: Write the failing error-classification test**

`internal/binance/errors_test.go`:

```go
package binance

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
)

func TestClassify(t *testing.T) {
	tests := []struct {
		name       string
		httpStatus int
		code       int
		want       ErrKind
	}{
		{"bad signature is auth", 401, -1022, ErrKindAuth},
		{"invalid api key is auth", 401, -2015, ErrKindAuth},
		{"invalid listen key is auth", 400, -2014, ErrKindAuth},
		{"too many requests code is rate limit", 400, -1003, ErrKindRateLimit},
		{"http 429 is rate limit", 429, -1000, ErrKindRateLimit},
		{"http 418 is rate limit", 418, 0, ErrKindRateLimit},
		{"business rejection is rejected", 400, -1013, ErrKindRejected},
		{"insufficient balance is rejected", 400, -4026, ErrKindRejected},
		{"server error is server", 500, 0, ErrKindServer},
		{"bad gateway is server", 502, 0, ErrKindServer},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, Classify(tc.httpStatus, tc.code))
		})
	}
}

func TestAPIErrorMessageCarriesCodeAndMsg(t *testing.T) {
	err := &APIError{HTTPStatus: 400, Code: -1013, Msg: "Invalid quantity.", Kind: ErrKindRejected}

	assert.Contains(t, err.Error(), "-1013")
	assert.Contains(t, err.Error(), "Invalid quantity.")
	assert.Contains(t, err.Error(), "400")
}

func TestAPIErrorRetryAfterIsCarried(t *testing.T) {
	err := &APIError{HTTPStatus: 429, Kind: ErrKindRateLimit, RetryAfter: 30 * time.Second}

	assert.Equal(t, 30*time.Second, err.RetryAfter)
}
```

- [ ] **Step 6: Run it to verify it fails**

Run: `go test ./internal/binance/ -run 'TestClassify|TestAPIError' -v`
Expected: FAIL — `undefined: ErrKind`.

- [ ] **Step 7: Implement errors**

`internal/binance/errors.go`:

```go
package binance

import (
	"fmt"
	"time"
)

// ErrKind classifies a Binance failure so the domain layer can decide on an
// HTTP status without knowing individual Binance error codes.
type ErrKind int

const (
	// ErrKindNetwork means the request never got a well-formed response:
	// a transport failure or a timeout. The outcome is unknown.
	ErrKindNetwork ErrKind = iota
	// ErrKindAuth means the API key, its permissions, its IP allowlist, or the
	// signature was rejected. The request was not executed.
	ErrKindAuth
	// ErrKindRateLimit means a request or weight limit was hit, or the IP is
	// banned (HTTP 418). The request was not executed.
	ErrKindRateLimit
	// ErrKindRejected means Binance understood the request and declined it on
	// business grounds. The request was not executed.
	ErrKindRejected
	// ErrKindServer means Binance returned 5xx. The request may or may not have
	// been executed.
	ErrKindServer
)

func (k ErrKind) String() string {
	switch k {
	case ErrKindNetwork:
		return "network"
	case ErrKindAuth:
		return "auth"
	case ErrKindRateLimit:
		return "rate_limit"
	case ErrKindRejected:
		return "rejected"
	case ErrKindServer:
		return "server"
	default:
		return "unknown"
	}
}

// APIError is a Binance error response. Code and Msg come from Binance's
// {"code":-1022,"msg":"..."} body; Code is 0 when the body was not in that form.
type APIError struct {
	HTTPStatus int
	Code       int
	Msg        string
	Kind       ErrKind
	RetryAfter time.Duration
}

func (e *APIError) Error() string {
	return fmt.Sprintf("binance: http %d, code %d, kind %s: %s",
		e.HTTPStatus, e.Code, e.Kind, e.Msg)
}

// Classify maps an HTTP status and Binance error code onto an ErrKind.
func Classify(httpStatus, code int) ErrKind {
	switch code {
	case -1022, -2014, -2015:
		return ErrKindAuth
	case -1003:
		return ErrKindRateLimit
	}

	switch {
	case httpStatus == 418 || httpStatus == 429:
		return ErrKindRateLimit
	case httpStatus >= 500:
		return ErrKindServer
	default:
		return ErrKindRejected
	}
}
```

- [ ] **Step 8: Run it to verify it passes**

Run: `go test ./internal/binance/ -run 'TestClassify|TestAPIError' -v`
Expected: PASS.

- [ ] **Step 9: Write the failing time-conversion test**

`internal/binance/timeparse_test.go`:

```go
package binance

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Withdraw history returns applyTime and completeTime as "2006-01-02 15:04:05"
// with no zone. Binance documents these as UTC.
func TestParseTimeTreatsBinanceStringAsUTC(t *testing.T) {
	got, err := ParseTime("2019-10-12 11:12:02")
	require.NoError(t, err)

	assert.Equal(t, time.Date(2019, 10, 12, 11, 12, 2, 0, time.UTC), got)
	assert.Equal(t, time.UTC, got.Location())
}

func TestParseTimeRejectsOtherFormats(t *testing.T) {
	_, err := ParseTime("2019-10-12T11:12:02Z")
	assert.Error(t, err)
}

func TestParseTimeRejectsEmptyString(t *testing.T) {
	_, err := ParseTime("")
	assert.Error(t, err)
}

func TestFromUnixMillis(t *testing.T) {
	got := FromUnixMillis(1661493146000)

	assert.Equal(t, time.Date(2022, 8, 26, 5, 52, 26, 0, time.UTC), got)
	assert.Equal(t, time.UTC, got.Location())
}
```

- [ ] **Step 10: Run it to verify it fails**

Run: `go test ./internal/binance/ -run 'TestParseTime|TestFromUnixMillis' -v`
Expected: FAIL — `undefined: ParseTime`.

- [ ] **Step 11: Implement time conversion**

`internal/binance/timeparse.go`:

```go
package binance

import "time"

// binanceTimeLayout is the format withdraw history uses for applyTime and
// completeTime. Binance documents these values as UTC.
const binanceTimeLayout = "2006-01-02 15:04:05"

// ParseTime converts Binance's zone-less timestamp string into a UTC time.
func ParseTime(s string) (time.Time, error) {
	return time.ParseInLocation(binanceTimeLayout, s, time.UTC)
}

// FromUnixMillis converts Binance's unix-millisecond timestamps into a UTC time.
func FromUnixMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}
```

- [ ] **Step 12: Run it to verify it passes**

Run: `go test ./internal/binance/ -run 'TestParseTime|TestFromUnixMillis' -v`
Expected: PASS.

- [ ] **Step 13: Write the failing client test**

`internal/binance/client_test.go`:

```go
package binance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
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
func newTestClient(t *testing.T, srv *httptest.Server, opts ...Option) *Client {
	t.Helper()
	base := []Option{
		WithHTTPClient(srv.Client()),
		WithClock(fixedClock(1700000000000)),
		WithBackoff(0),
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

	var out struct{ OK bool `json:"ok"` }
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

	var out struct{ ID string `json:"id"` }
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

	var out struct{ OK bool `json:"ok"` }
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

	c := New(deadURL, "k", "s", WithBackoff(0), WithMaxRetries(1), WithClock(fixedClock(1)))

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
```

Add `"io"` to the import block — `TestDoSignsGETRequestsInQueryString` reads the request body.

- [ ] **Step 14: Run it to verify it fails**

Run: `go test ./internal/binance/ -run 'TestDo|TestSyncTime' -v`
Expected: FAIL — `undefined: New`, `undefined: request`.

- [ ] **Step 15: Implement the client**

`internal/binance/client.go`:

```go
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

	body, err := io.ReadAll(resp.Body)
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
// not transient; a network fault, a 5xx, or a rate limit is.
func isTransient(err error) bool {
	var apiErr *APIError
	if !errors.As(err, &apiErr) {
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
```

- [ ] **Step 16: Run the whole package to verify it passes**

Run: `go test ./internal/binance/ -v`
Expected: PASS. If `TestDoRespectsContextCancellation` is flaky, the cause is a real bug in cancellation handling, not the test — fix `attempt`, do not raise the timeout.

- [ ] **Step 17: Commit**

```bash
git add internal/binance/
git commit -m "Add Binance transport layer

HMAC-SHA256 signing pinned against Binance's documented test vector, error
classification into auth/rate-limit/rejected/server/network kinds, and a
retry policy where GET retries transient failures while any request marked
noRetry is attempted exactly once. POST parameters travel in a form body so
withdrawal addresses and amounts never reach a URL. Server time is probed
once at startup to absorb container clock drift."
```

---

### Task 3: Binance capital endpoints

**Files:**
- Create: `internal/binance/capital_withdraw.go`
- Create: `internal/binance/capital_deposit_history.go`
- Create: `internal/binance/capital_withdraw_history.go`
- Test: `internal/binance/capital_withdraw_test.go`, `internal/binance/capital_deposit_history_test.go`, `internal/binance/capital_withdraw_history_test.go`

**Interfaces:**
- Consumes: `request`, `(*Client).do`, `Sign`, `APIError`, `ErrKind*` from Task 2.
- Produces:
  - `type WithdrawRequest struct { Coin, Network, Address, AddressTag, WithdrawOrderID, Name string; Amount string; WalletType *int; TransactionFeeFlag *bool }`
  - `type WithdrawResponse struct { ID string }`
  - `func (c *Client) WithdrawApply(ctx context.Context, req WithdrawRequest) (WithdrawResponse, error)`
  - `type DepositHistoryQuery struct { Coin, TxID string; Status *int; StartTimeMS, EndTimeMS *int64; Offset, Limit *int; IncludeSource *bool }`
  - `type DepositRecord struct { ID, Amount, Coin, Network, Address, AddressTag, TxID, ConfirmTimes string; Status, TransferType, UnlockConfirm, WalletType int; InsertTime int64 }`
  - `func (c *Client) DepositHistory(ctx context.Context, q DepositHistoryQuery) ([]DepositRecord, error)`
  - `type WithdrawHistoryQuery struct { Coin, WithdrawOrderID string; Status *int; Offset, Limit *int; IDList []string; StartTimeMS, EndTimeMS *int64 }`
  - `type WithdrawRecord struct { ID, Amount, TransactionFee, Coin, Address, TxID, ApplyTime, Network, WithdrawOrderID, Info, TxKey, CompleteTime string; Status, TransferType, ConfirmNo, WalletType int }`
  - `func (c *Client) WithdrawHistory(ctx context.Context, q WithdrawHistoryQuery) ([]WithdrawRecord, error)`
  - `const MaxIDListSize = 45`

Field types are deliberately Binance-shaped: amounts stay strings so no precision is lost before the domain layer parses them, and times stay in Binance's own forms so `ParseTime`/`FromUnixMillis` are applied exactly once, at the domain boundary.

- [ ] **Step 1: Write the failing withdraw test**

`internal/binance/capital_withdraw_test.go`:

```go
package binance

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func intPtr(v int) *int    { return &v }
func boolPtr(v bool) *bool { return &v }

func TestWithdrawApplySendsAllParameters(t *testing.T) {
	var gotPath string
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(`{"id":"7213fea8e94b4a5593d507237e5a555b"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	resp, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin:               "USDT",
		Network:            "ETH",
		Address:            "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		AddressTag:         "101764890",
		Amount:             "8.91000000",
		WithdrawOrderID:    "abc123",
		Name:               "treasury wallet",
		WalletType:         intPtr(1),
		TransactionFeeFlag: boolPtr(true),
	})
	require.NoError(t, err)

	assert.Equal(t, "7213fea8e94b4a5593d507237e5a555b", resp.ID)
	assert.Equal(t, "/sapi/v1/capital/withdraw/apply", gotPath)
	assert.Equal(t, "USDT", gotForm.Get("coin"))
	assert.Equal(t, "ETH", gotForm.Get("network"))
	assert.Equal(t, "0x94df8b352de7f46f64b01d3666bf6e936e44ce60", gotForm.Get("address"))
	assert.Equal(t, "101764890", gotForm.Get("addressTag"))
	assert.Equal(t, "8.91000000", gotForm.Get("amount"))
	assert.Equal(t, "abc123", gotForm.Get("withdrawOrderId"))
	assert.Equal(t, "treasury wallet", gotForm.Get("name"))
	assert.Equal(t, "1", gotForm.Get("walletType"))
	assert.Equal(t, "true", gotForm.Get("transactionFeeFlag"))
	assert.NotEmpty(t, gotForm.Get("signature"))
}

func TestWithdrawApplyOmitsEmptyOptionalParameters(t *testing.T) {
	var gotForm url.Values

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.NoError(t, r.ParseForm())
		gotForm = r.PostForm
		w.Write([]byte(`{"id":"x"}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin:    "BTC",
		Network: "BTC",
		Address: "bc1qexample",
		Amount:  "0.01",
	})
	require.NoError(t, err)

	// Sending an empty addressTag or a zero walletType would change Binance's
	// behaviour, so absent optional fields must not be transmitted at all.
	for _, key := range []string{"addressTag", "withdrawOrderId", "name", "walletType", "transactionFeeFlag"} {
		_, present := gotForm[key]
		assert.False(t, present, "expected %s to be absent", key)
	}
}

// The single most important behavioural guarantee in the service.
func TestWithdrawApplyIsNeverRetried(t *testing.T) {
	var calls int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		atomic.AddInt32(&calls, 1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	c := newTestClient(t, srv, WithMaxRetries(5))

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin: "USDT", Network: "ETH", Address: "0xabc", Amount: "1",
	})
	require.Error(t, err)

	assert.Equal(t, int32(1), atomic.LoadInt32(&calls),
		"a withdrawal timeout cannot be distinguished from a delivered request")
}

func TestWithdrawApplyReturnsClassifiedError(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusBadRequest)
		w.Write([]byte(`{"code":-4026,"msg":"Insufficient balance."}`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawApply(context.Background(), WithdrawRequest{
		Coin: "USDT", Network: "ETH", Address: "0xabc", Amount: "1",
	})
	require.Error(t, err)

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, ErrKindRejected, apiErr.Kind)
	assert.Equal(t, -4026, apiErr.Code)
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./internal/binance/ -run TestWithdrawApply -v`
Expected: FAIL — `undefined: WithdrawRequest`.

- [ ] **Step 3: Implement the withdraw endpoint**

`internal/binance/capital_withdraw.go`:

```go
package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// WithdrawRequest is the parameter set for POST /sapi/v1/capital/withdraw/apply.
// Amount is a decimal string so no precision is lost in transit; pointer fields
// are omitted from the request when nil.
type WithdrawRequest struct {
	Coin            string
	Network         string
	Address         string
	AddressTag      string
	Amount          string
	WithdrawOrderID string
	Name            string

	WalletType         *int
	TransactionFeeFlag *bool
}

// WithdrawResponse is Binance's acknowledgement, carrying the withdrawal id.
type WithdrawResponse struct {
	ID string `json:"id"`
}

// WithdrawApply submits a withdrawal.
//
// This request is NEVER retried. Binance's response is the only evidence that
// the withdrawal was or was not accepted; a timeout leaves the outcome unknown,
// and repeating the call would risk withdrawing twice. Callers recover from an
// unknown outcome by querying withdraw history for the WithdrawOrderID.
func (c *Client) WithdrawApply(ctx context.Context, req WithdrawRequest) (WithdrawResponse, error) {
	params := url.Values{}
	params.Set("coin", req.Coin)
	params.Set("network", req.Network)
	params.Set("address", req.Address)
	params.Set("amount", req.Amount)
	setIfNotEmpty(params, "addressTag", req.AddressTag)
	setIfNotEmpty(params, "withdrawOrderId", req.WithdrawOrderID)
	setIfNotEmpty(params, "name", req.Name)
	if req.WalletType != nil {
		params.Set("walletType", strconv.Itoa(*req.WalletType))
	}
	if req.TransactionFeeFlag != nil {
		params.Set("transactionFeeFlag", strconv.FormatBool(*req.TransactionFeeFlag))
	}

	var out WithdrawResponse
	err := c.do(ctx, request{
		method:  http.MethodPost,
		path:    "/sapi/v1/capital/withdraw/apply",
		params:  params,
		signed:  true,
		noRetry: true, // see the doc comment above; do not change this
	}, &out)
	return out, err
}

func setIfNotEmpty(params url.Values, key, value string) {
	if value != "" {
		params.Set(key, value)
	}
}
```

- [ ] **Step 4: Run it to verify it passes**

Run: `go test ./internal/binance/ -run TestWithdrawApply -v`
Expected: PASS.

- [ ] **Step 5: Write the failing deposit-history test**

`internal/binance/capital_deposit_history_test.go`:

```go
package binance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func int64Ptr(v int64) *int64 { return &v }

func TestDepositHistoryDecodesRecords(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write([]byte(`[
		  {
		    "id": "769800519366885376",
		    "amount": "0.00100000",
		    "coin": "BNB",
		    "network": "BNB",
		    "status": 1,
		    "address": "bnb136ns6lfw4zs5hg4n85vdthaad7hq5m4gtkgf23",
		    "addressTag": "101764890",
		    "txId": "98A3EA560C6B3336D348B6C83F0F95ECE4F1F5919E94BD006E5BF3BF264FACFC",
		    "insertTime": 1661493146000,
		    "transferType": 0,
		    "confirmTimes": "1/1",
		    "unlockConfirm": 0,
		    "walletType": 0
		  }
		]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.DepositHistory(context.Background(), DepositHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)

	assert.Equal(t, "/sapi/v1/capital/deposit/hisrec", gotPath)
	rec := records[0]
	assert.Equal(t, "769800519366885376", rec.ID)
	assert.Equal(t, "0.00100000", rec.Amount, "amount stays a string so precision survives")
	assert.Equal(t, "BNB", rec.Coin)
	assert.Equal(t, "BNB", rec.Network)
	assert.Equal(t, 1, rec.Status)
	assert.Equal(t, "101764890", rec.AddressTag)
	assert.Equal(t, int64(1661493146000), rec.InsertTime)
	assert.Equal(t, "1/1", rec.ConfirmTimes)
}

func TestDepositHistorySendsFilters(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.DepositHistory(context.Background(), DepositHistoryQuery{
		Coin:          "USDT",
		Status:        intPtr(1),
		TxID:          "0xdeadbeef",
		StartTimeMS:   int64Ptr(1700000000000),
		EndTimeMS:     int64Ptr(1700086400000),
		Offset:        intPtr(20),
		Limit:         intPtr(100),
		IncludeSource: boolPtr(true),
	})
	require.NoError(t, err)

	assert.Equal(t, "USDT", gotQuery.Get("coin"))
	assert.Equal(t, "1", gotQuery.Get("status"))
	assert.Equal(t, "0xdeadbeef", gotQuery.Get("txId"))
	assert.Equal(t, "1700000000000", gotQuery.Get("startTime"))
	assert.Equal(t, "1700086400000", gotQuery.Get("endTime"))
	assert.Equal(t, "20", gotQuery.Get("offset"))
	assert.Equal(t, "100", gotQuery.Get("limit"))
	assert.Equal(t, "true", gotQuery.Get("includeSource"))
}

func TestDepositHistoryOmitsUnsetFilters(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.DepositHistory(context.Background(), DepositHistoryQuery{})
	require.NoError(t, err)

	// Sending status=0 would filter to pending deposits only, so an unset
	// status must be absent rather than zero.
	for _, key := range []string{"coin", "status", "txId", "startTime", "endTime", "offset", "limit", "includeSource"} {
		_, present := gotQuery[key]
		assert.False(t, present, "expected %s to be absent", key)
	}
}

func TestDepositHistoryReturnsEmptySliceNotNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.DepositHistory(context.Background(), DepositHistoryQuery{})
	require.NoError(t, err)
	assert.NotNil(t, records)
	assert.Empty(t, records)
}
```

- [ ] **Step 6: Run it to verify it fails**

Run: `go test ./internal/binance/ -run TestDepositHistory -v`
Expected: FAIL — `undefined: DepositHistoryQuery`.

- [ ] **Step 7: Implement the deposit-history endpoint**

`internal/binance/capital_deposit_history.go`:

```go
package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// DepositHistoryQuery filters GET /sapi/v1/capital/deposit/hisrec. Pointer
// fields are omitted when nil, which matters because status=0 is a real filter
// value meaning "pending".
type DepositHistoryQuery struct {
	Coin string
	TxID string

	Status        *int
	StartTimeMS   *int64
	EndTimeMS     *int64
	Offset        *int
	Limit         *int
	IncludeSource *bool
}

// DepositRecord is one entry from deposit history. Amount stays a string and
// InsertTime stays unix milliseconds; conversion happens at the domain boundary.
type DepositRecord struct {
	ID            string `json:"id"`
	Amount        string `json:"amount"`
	Coin          string `json:"coin"`
	Network       string `json:"network"`
	Status        int    `json:"status"`
	Address       string `json:"address"`
	AddressTag    string `json:"addressTag"`
	TxID          string `json:"txId"`
	InsertTime    int64  `json:"insertTime"`
	TransferType  int    `json:"transferType"`
	ConfirmTimes  string `json:"confirmTimes"`
	UnlockConfirm int    `json:"unlockConfirm"`
	WalletType    int    `json:"walletType"`
}

// DepositHistory lists deposits. Binance defaults the window to the last 90 days
// when startTime and endTime are omitted, and caps the interval at 90 days.
func (c *Client) DepositHistory(ctx context.Context, q DepositHistoryQuery) ([]DepositRecord, error) {
	params := url.Values{}
	setIfNotEmpty(params, "coin", q.Coin)
	setIfNotEmpty(params, "txId", q.TxID)
	setIntPtr(params, "status", q.Status)
	setInt64Ptr(params, "startTime", q.StartTimeMS)
	setInt64Ptr(params, "endTime", q.EndTimeMS)
	setIntPtr(params, "offset", q.Offset)
	setIntPtr(params, "limit", q.Limit)
	if q.IncludeSource != nil {
		params.Set("includeSource", strconv.FormatBool(*q.IncludeSource))
	}

	records := []DepositRecord{}
	if err := c.do(ctx, request{
		method: http.MethodGet,
		path:   "/sapi/v1/capital/deposit/hisrec",
		params: params,
		signed: true,
	}, &records); err != nil {
		return nil, err
	}
	return records, nil
}

func setIntPtr(params url.Values, key string, v *int) {
	if v != nil {
		params.Set(key, strconv.Itoa(*v))
	}
}

func setInt64Ptr(params url.Values, key string, v *int64) {
	if v != nil {
		params.Set(key, strconv.FormatInt(*v, 10))
	}
}
```

- [ ] **Step 8: Run it to verify it passes**

Run: `go test ./internal/binance/ -run TestDepositHistory -v`
Expected: PASS.

- [ ] **Step 9: Write the failing withdraw-history test**

`internal/binance/capital_withdraw_history_test.go`:

```go
package binance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithdrawHistoryDecodesRecords(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write([]byte(`[
		  {
		    "id": "b6ae22b3aa844210a7041aee7589627c",
		    "amount": "8.91000000",
		    "transactionFee": "0.004",
		    "coin": "USDT",
		    "status": 6,
		    "address": "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		    "txId": "0xb5ef8c13b968a406cc62a93a8bd80f9e9a906ef1b3fcf20a2e48573c17659268",
		    "applyTime": "2019-10-12 11:12:02",
		    "network": "ETH",
		    "transferType": 0,
		    "withdrawOrderId": "WITHDRAWtest123",
		    "info": "",
		    "confirmNo": 3,
		    "walletType": 1,
		    "txKey": "",
		    "completeTime": "2023-03-23 16:52:41"
		  }
		]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)

	assert.Equal(t, "/sapi/v1/capital/withdraw/history", gotPath)
	rec := records[0]
	assert.Equal(t, "b6ae22b3aa844210a7041aee7589627c", rec.ID)
	assert.Equal(t, "8.91000000", rec.Amount)
	assert.Equal(t, "0.004", rec.TransactionFee)
	assert.Equal(t, 6, rec.Status)
	assert.Equal(t, "2019-10-12 11:12:02", rec.ApplyTime)
	assert.Equal(t, "2023-03-23 16:52:41", rec.CompleteTime)
	assert.Equal(t, "WITHDRAWtest123", rec.WithdrawOrderID)
	assert.Equal(t, 3, rec.ConfirmNo)
}

// Binance omits `network` on older withdrawal records; decoding must not fail.
func TestWithdrawHistoryToleratesMissingFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"abc","amount":"1.0","coin":"BTC","status":6,"applyTime":"2019-10-12 11:12:02"}]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)

	assert.Empty(t, records[0].Network)
	assert.Empty(t, records[0].CompleteTime)
}

// An unrecognised status code must decode cleanly. Binance does not document
// every code, so a new one must never break a request.
func TestWithdrawHistoryAcceptsUnknownStatusCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"abc","amount":"1.0","coin":"BTC","status":99}]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, 99, records[0].Status)
}

func TestWithdrawHistorySendsFiltersAndJoinsIDList(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{
		Coin:            "USDT",
		Status:          intPtr(6),
		WithdrawOrderID: "abc123",
		Offset:          intPtr(10),
		Limit:           intPtr(50),
		IDList:          []string{"id-a", "id-b", "id-c"},
		StartTimeMS:     int64Ptr(1700000000000),
		EndTimeMS:       int64Ptr(1700086400000),
	})
	require.NoError(t, err)

	assert.Equal(t, "USDT", gotQuery.Get("coin"))
	assert.Equal(t, "6", gotQuery.Get("status"))
	assert.Equal(t, "abc123", gotQuery.Get("withdrawOrderId"))
	assert.Equal(t, "10", gotQuery.Get("offset"))
	assert.Equal(t, "50", gotQuery.Get("limit"))
	assert.Equal(t, "id-a,id-b,id-c", gotQuery.Get("idList"))
	assert.Equal(t, "1700000000000", gotQuery.Get("startTime"))
	assert.Equal(t, "1700086400000", gotQuery.Get("endTime"))
}

func TestWithdrawHistoryRejectsOversizedIDList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("must not reach Binance with an oversized idList")
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	ids := make([]string, MaxIDListSize+1)
	for i := range ids {
		ids[i] = "id"
	}

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{IDList: ids})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "45")
}

func TestWithdrawHistoryOmitsUnsetFilters(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)

	for _, key := range []string{"coin", "status", "withdrawOrderId", "offset", "limit", "idList", "startTime", "endTime"} {
		_, present := gotQuery[key]
		assert.False(t, present, "expected %s to be absent", key)
	}
}
```

- [ ] **Step 10: Run it to verify it fails**

Run: `go test ./internal/binance/ -run TestWithdrawHistory -v`
Expected: FAIL — `undefined: WithdrawHistoryQuery`.

- [ ] **Step 11: Implement the withdraw-history endpoint**

`internal/binance/capital_withdraw_history.go`:

```go
package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// MaxIDListSize is Binance's documented cap on the idList parameter.
const MaxIDListSize = 45

// WithdrawHistoryQuery filters GET /sapi/v1/capital/withdraw/history.
//
// Binance's window constraints, which callers must respect:
//   - the interval between StartTimeMS and EndTimeMS must be at most 90 days
//   - when WithdrawOrderID is set the interval must be at most 7 days, and with
//     no dates supplied Binance defaults to the last 7 days
type WithdrawHistoryQuery struct {
	Coin            string
	WithdrawOrderID string

	Status      *int
	Offset      *int
	Limit       *int
	IDList      []string
	StartTimeMS *int64
	EndTimeMS   *int64
}

// WithdrawRecord is one entry from withdraw history. Amount and TransactionFee
// stay strings, and ApplyTime and CompleteTime stay in Binance's
// "2006-01-02 15:04:05" UTC form; use ParseTime to convert them.
type WithdrawRecord struct {
	ID              string `json:"id"`
	Amount          string `json:"amount"`
	TransactionFee  string `json:"transactionFee"`
	Coin            string `json:"coin"`
	Status          int    `json:"status"`
	Address         string `json:"address"`
	TxID            string `json:"txId"`
	ApplyTime       string `json:"applyTime"`
	Network         string `json:"network"`
	TransferType    int    `json:"transferType"`
	WithdrawOrderID string `json:"withdrawOrderId"`
	Info            string `json:"info"`
	ConfirmNo       int    `json:"confirmNo"`
	WalletType      int    `json:"walletType"`
	TxKey           string `json:"txKey"`
	CompleteTime    string `json:"completeTime"`
}

// WithdrawHistory lists withdrawals.
func (c *Client) WithdrawHistory(ctx context.Context, q WithdrawHistoryQuery) ([]WithdrawRecord, error) {
	if len(q.IDList) > MaxIDListSize {
		return nil, fmt.Errorf("binance: idList holds %d ids, Binance accepts at most %d",
			len(q.IDList), MaxIDListSize)
	}

	params := url.Values{}
	setIfNotEmpty(params, "coin", q.Coin)
	setIfNotEmpty(params, "withdrawOrderId", q.WithdrawOrderID)
	setIntPtr(params, "status", q.Status)
	setIntPtr(params, "offset", q.Offset)
	setIntPtr(params, "limit", q.Limit)
	setInt64Ptr(params, "startTime", q.StartTimeMS)
	setInt64Ptr(params, "endTime", q.EndTimeMS)
	if len(q.IDList) > 0 {
		params.Set("idList", strings.Join(q.IDList, ","))
	}

	records := []WithdrawRecord{}
	if err := c.do(ctx, request{
		method: http.MethodGet,
		path:   "/sapi/v1/capital/withdraw/history",
		params: params,
		signed: true,
	}, &records); err != nil {
		return nil, err
	}
	return records, nil
}
```

- [ ] **Step 12: Run the whole package to verify it passes**

Run: `go test ./internal/binance/ -v`
Expected: PASS, every test in the package.

- [ ] **Step 13: Commit**

```bash
git add internal/binance/
git commit -m "Add Binance capital endpoints

Withdraw apply, deposit history, and withdraw history. Amounts stay strings
and timestamps stay in Binance's own forms so conversion happens exactly
once at the domain boundary. Unset optional filters are omitted rather than
sent as zero values, since status=0 and an empty addressTag are meaningful
to Binance. WithdrawApply is marked noRetry, and a test asserts it is
attempted exactly once against a 500."
```

---

### Task 4: Binance live verification tests

**Files:**
- Create: `internal/binance/live_test.go`

**Interfaces:**
- Consumes: `New`, `WithHTTPClient`, `WithRecvWindow`, `SyncTime`, `DepositHistory`, `WithdrawHistory`, `WithdrawApply`, `APIError`, `ErrKind*` from Tasks 2 and 3.
- Produces: nothing consumed by later tasks.

These tests run only under `-tags=live` and only when `BINANCE_API_KEY` and `BINANCE_API_SECRET` are set, so `go test ./...` stays green on a machine with no credentials.

- [ ] **Step 1: Write the live tests**

`internal/binance/live_test.go`:

```go
//go:build live

// These tests call the real Binance API. They exist to answer one question:
// does our signing, routing, and API-key permission set actually work?
//
// Run with: make test-live
//
// SAFETY: no test here may move funds. The read endpoints are safe by nature.
// The withdraw endpoint is exercised only with a request Binance is guaranteed
// to reject before it does anything, and the assertion is about WHICH error
// comes back. Never change this file to send a withdrawal that could succeed:
// Binance's spot testnet does not serve /sapi/* endpoints, so there is no
// sandbox — a valid withdrawal request here moves real money.
package binance

import (
	"context"
	"errors"
	"net/http"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func liveClient(t *testing.T) *Client {
	t.Helper()

	key := os.Getenv("BINANCE_API_KEY")
	secret := os.Getenv("BINANCE_API_SECRET")
	if key == "" || secret == "" {
		t.Skip("BINANCE_API_KEY and BINANCE_API_SECRET are not set; skipping live test")
	}

	baseURL := os.Getenv("BINANCE_BASE_URL")
	if baseURL == "" {
		baseURL = "https://api.binance.com"
	}

	c := New(baseURL, key, secret,
		WithHTTPClient(&http.Client{Timeout: 20 * time.Second}),
		WithRecvWindow(10000), // a generous window; a live runner's clock may drift
	)

	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	require.NoError(t, c.SyncTime(ctx), "clock sync against Binance failed")

	return c
}

func liveContext(t *testing.T) (context.Context, context.CancelFunc) {
	t.Helper()
	return context.WithTimeout(context.Background(), 30*time.Second)
}

func TestLiveDepositHistory(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := liveContext(t)
	defer cancel()

	records, err := c.DepositHistory(ctx, DepositHistoryQuery{Limit: intPtr(10)})
	require.NoError(t, err, "deposit history call failed")

	// An account with no deposits in the last 90 days legitimately returns an
	// empty list, so the assertion is about reachability and decoding, not count.
	assert.NotNil(t, records)
	t.Logf("deposit history returned %d record(s)", len(records))

	for _, rec := range records {
		assert.NotEmpty(t, rec.Coin)
		assert.NotEmpty(t, rec.Amount)
		if rec.InsertTime > 0 {
			assert.False(t, FromUnixMillis(rec.InsertTime).IsZero())
		}
	}
}

func TestLiveWithdrawHistory(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := liveContext(t)
	defer cancel()

	records, err := c.WithdrawHistory(ctx, WithdrawHistoryQuery{Limit: intPtr(10)})
	require.NoError(t, err, "withdraw history call failed")

	assert.NotNil(t, records)
	t.Logf("withdraw history returned %d record(s)", len(records))

	for _, rec := range records {
		assert.NotEmpty(t, rec.Coin)
		assert.NotEmpty(t, rec.Amount)
		if rec.ApplyTime != "" {
			_, err := ParseTime(rec.ApplyTime)
			assert.NoError(t, err, "applyTime %q did not parse", rec.ApplyTime)
		}
	}
}

// TestLiveWithdrawApplyIsReachableAndAuthorised verifies the withdraw endpoint
// without moving funds.
//
// The request uses a coin that cannot exist, so Binance rejects it during
// parameter validation. The point is which error comes back:
//
//   - a parameter-level rejection means the request was signed correctly, hit
//     the right route, and passed the API key's permission and IP checks —
//     everything this test can prove without a real withdrawal
//   - an auth error (-1022 bad signature, -2015 bad key/permissions/IP) means
//     the integration is genuinely broken
func TestLiveWithdrawApplyIsReachableAndAuthorised(t *testing.T) {
	c := liveClient(t)
	ctx, cancel := liveContext(t)
	defer cancel()

	_, err := c.WithdrawApply(ctx, WithdrawRequest{
		// A coin symbol Binance cannot have listed.
		Coin:    "ZZZZZZNOTACOIN",
		Network: "ZZZZZZNOTANETWORK",
		Address: "0x0000000000000000000000000000000000000000",
		Amount:  "0.00000001",
	})

	require.Error(t, err, "Binance accepted a withdrawal for a nonexistent coin, which should be impossible")

	var apiErr *APIError
	require.True(t, errors.As(err, &apiErr), "expected a Binance APIError, got %T: %v", err, err)

	t.Logf("Binance rejected as expected: http=%d code=%d kind=%s msg=%s",
		apiErr.HTTPStatus, apiErr.Code, apiErr.Kind, apiErr.Msg)

	assert.NotEqual(t, -1022, apiErr.Code, "signature was rejected: the signing implementation is broken")
	assert.NotEqual(t, -2015, apiErr.Code,
		"API key, its withdrawal permission, or its IP allowlist was rejected")
	assert.NotEqual(t, -2014, apiErr.Code, "API key format was rejected")
	assert.NotEqual(t, ErrKindAuth, apiErr.Kind, "the failure was authentication, not parameter validation")

	assert.Equal(t, ErrKindRejected, apiErr.Kind,
		"expected a business-level rejection, which proves signing and permissions are correct")
}
```

- [ ] **Step 2: Verify the tests are excluded from the default build**

Run: `go test ./internal/binance/ -v 2>&1 | grep -c TestLive`
Expected: `0` — the `live` build tag keeps them out.

- [ ] **Step 3: Verify they skip cleanly without credentials**

Run: `env -u BINANCE_API_KEY -u BINANCE_API_SECRET go test -tags=live ./internal/binance/ -run TestLive -v`
Expected: PASS with three `SKIP` results and no failures.

- [ ] **Step 4: Run them against the real API**

Run: `make test-live` with `BINANCE_API_KEY` and `BINANCE_API_SECRET` exported.
Expected: all three PASS.

If `TestLiveWithdrawApplyIsReachableAndAuthorised` fails on the `-2015` assertion, the API key lacks the withdrawal permission or the calling IP is not on its allowlist. That is a real finding about the deployment, not a test defect — report it rather than weakening the assertion.

- [ ] **Step 5: Commit**

```bash
git add internal/binance/live_test.go
git commit -m "Add live Binance API verification tests

Guarded by the live build tag and skipped without credentials, so the
default test run needs no secrets. Read endpoints are called for real. The
withdraw endpoint is verified by sending a request Binance must reject and
asserting the rejection is parameter-level rather than authentication,
which proves signing and permissions work while moving no funds."
```

---

### Task 5: Schema, sqlc queries, and the withdrawal repository

**Files:**
- Create: `db/schema.sql`
- Create: `sqlc.yaml`
- Create: `internal/store/postgres/queries/withdrawals.sql`
- Create: `internal/store/postgres/gen/` (generated by `sqlc generate` — never hand-edited)
- Create: `internal/store/postgres/db.go`
- Create: `internal/store/withdraw_repository.go`
- Test: `internal/store/withdraw_repository_test.go`

**Interfaces:**
- Consumes: nothing from earlier tasks.
- Produces:
  - `func postgres.NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error)`
  - `type store.WithdrawRepository struct{...}`; `func store.NewWithdrawRepository(pool *pgxpool.Pool) *WithdrawRepository`
  - `type store.CreateParams struct { AccountID, ClientOrderID, Coin, Network, Address string; AddressTag *string; Amount decimal.Decimal; WalletType *int; RequestPayload []byte }`
  - `type store.Record struct { ID int64; AccountID, ClientOrderID string; BinanceWithdrawID *string; Coin, Network, Address string; AddressTag *string; Amount decimal.Decimal; WalletType *int; SubmitState string; BinanceErrorCode *int; BinanceErrorMsg *string; CreatedAt, UpdatedAt time.Time }`
  - `type store.ListFilter struct { SubmitState, Coin *string; StartTime, EndTime *time.Time; Offset, Limit int }`
  - Methods: `Create(ctx, CreateParams) (Record, error)`, `MarkSubmitted(ctx, clientOrderID, binanceWithdrawID string) error`, `MarkFailed(ctx, clientOrderID string, code int, msg string) error`, `GetByClientOrderID(ctx, clientOrderID string) (Record, error)`, `List(ctx, ListFilter) ([]Record, error)`, `GetByBinanceIDs(ctx, ids []string) ([]Record, error)`
  - Sentinels: `var store.ErrDuplicateClientOrderID`, `var store.ErrNotFound`

Task 6 defines `wallet.WithdrawRepository` as an interface these methods satisfy. The repository deliberately exposes `decimal.Decimal` and `time.Time`, keeping every pgx and sqlc type inside this package.

- [ ] **Step 1: Write the schema file**

`db/schema.sql`:

```sql
-- Single source of truth for this service's database schema.
--
-- There are no migrations. This file is idempotent, so applying it repeatedly is
-- safe: `make db-apply`. docker-compose mounts it into the Postgres container's
-- /docker-entrypoint-initdb.d/, which runs it on first start against an empty
-- volume only.
--
-- Consequence to be aware of: destructive changes -- altering a column type,
-- dropping a column, renaming -- are NOT handled here and require manual
-- intervention against an existing database.

-- Withdrawal submissions made through this service.
--
-- Deposits get no table: a deposit is an externally originated event with no ID
-- of ours to correlate against, so deposit status is always queried live from
-- Binance.
CREATE TABLE IF NOT EXISTS withdrawals (
    id                  BIGSERIAL PRIMARY KEY,

    -- Reserved for multi-account support; always 'default' today.
    account_id          TEXT           NOT NULL DEFAULT 'default',

    -- Our idempotency key, also sent to Binance as withdrawOrderId.
    client_order_id     TEXT           NOT NULL,

    -- Binance's withdrawal id. NULL when the submission timed out, which is
    -- exactly the case this table exists to make recoverable.
    binance_withdraw_id TEXT,

    coin                TEXT           NOT NULL,
    -- NOT NULL because this service requires an explicit network on every
    -- submission; letting Binance pick a default chain is too dangerous.
    network             TEXT           NOT NULL,
    address             TEXT           NOT NULL,
    address_tag         TEXT,

    amount              NUMERIC(38,18) NOT NULL CHECK (amount > 0),
    wallet_type         SMALLINT,

    -- NOT Binance's withdrawal status, which is always queried live. This
    -- answers one question: did our request reach Binance?
    --   pending   -- written before the call; outcome unknown if it stays here
    --   submitted -- Binance accepted and returned an id
    --   failed    -- Binance answered and declined
    submit_state        TEXT           NOT NULL
                        CHECK (submit_state IN ('pending', 'submitted', 'failed')),

    binance_error_code  INTEGER,
    binance_error_msg   TEXT,

    -- The exact parameter set sent, for audit, and a place for future Binance
    -- parameters to land without a schema change.
    request_payload     JSONB          NOT NULL,

    created_at          TIMESTAMPTZ    NOT NULL DEFAULT now(),
    updated_at          TIMESTAMPTZ    NOT NULL DEFAULT now()
);

-- Enforces withdrawal idempotency per account.
CREATE UNIQUE INDEX IF NOT EXISTS withdrawals_account_client_order_id_key
    ON withdrawals (account_id, client_order_id);

-- Partial, so the many NULLs left by timed-out submissions do not collide.
CREATE UNIQUE INDEX IF NOT EXISTS withdrawals_binance_withdraw_id_key
    ON withdrawals (binance_withdraw_id) WHERE binance_withdraw_id IS NOT NULL;

-- Serves the reconciliation query: pending submissions, newest first.
CREATE INDEX IF NOT EXISTS withdrawals_submit_state_created_at_idx
    ON withdrawals (submit_state, created_at DESC);

CREATE INDEX IF NOT EXISTS withdrawals_coin_created_at_idx
    ON withdrawals (coin, created_at DESC);
```

- [ ] **Step 2: Write the sqlc configuration and queries**

`sqlc.yaml`:

```yaml
version: "2"
sql:
  - engine: postgresql
    schema: db/schema.sql
    queries: internal/store/postgres/queries
    gen:
      go:
        package: gen
        out: internal/store/postgres/gen
        sql_package: pgx/v5
        emit_pointers_for_null_types: true
        emit_empty_slices: true
```

`internal/store/postgres/queries/withdrawals.sql`:

```sql
-- Every SELECT reads amount with ::text so it arrives in Go as a string and is
-- parsed with decimal.NewFromString. Writes bind pgtype.Numeric built from a
-- decimal string. Neither path involves a float.

-- name: CreateWithdrawal :one
INSERT INTO withdrawals (
    account_id, client_order_id, coin, network, address, address_tag,
    amount, wallet_type, submit_state, request_payload
) VALUES (
    @account_id, @client_order_id, @coin, @network, @address, @address_tag,
    @amount, @wallet_type, 'pending', @request_payload
)
RETURNING id, account_id, client_order_id, binance_withdraw_id, coin, network,
          address, address_tag, amount::text AS amount, wallet_type, submit_state,
          binance_error_code, binance_error_msg, created_at, updated_at;

-- name: MarkWithdrawalSubmitted :execrows
UPDATE withdrawals
SET binance_withdraw_id = @binance_withdraw_id,
    submit_state        = 'submitted',
    updated_at          = now()
WHERE client_order_id = @client_order_id;

-- name: MarkWithdrawalFailed :execrows
UPDATE withdrawals
SET submit_state       = 'failed',
    binance_error_code = @binance_error_code,
    binance_error_msg  = @binance_error_msg,
    updated_at         = now()
WHERE client_order_id = @client_order_id;

-- name: GetWithdrawalByClientOrderID :one
SELECT id, account_id, client_order_id, binance_withdraw_id, coin, network,
       address, address_tag, amount::text AS amount, wallet_type, submit_state,
       binance_error_code, binance_error_msg, created_at, updated_at
FROM withdrawals
WHERE client_order_id = @client_order_id;

-- name: GetWithdrawalsByBinanceIDs :many
SELECT id, account_id, client_order_id, binance_withdraw_id, coin, network,
       address, address_tag, amount::text AS amount, wallet_type, submit_state,
       binance_error_code, binance_error_msg, created_at, updated_at
FROM withdrawals
WHERE binance_withdraw_id = ANY(@binance_withdraw_ids::text[]);

-- name: ListWithdrawals :many
SELECT id, account_id, client_order_id, binance_withdraw_id, coin, network,
       address, address_tag, amount::text AS amount, wallet_type, submit_state,
       binance_error_code, binance_error_msg, created_at, updated_at
FROM withdrawals
WHERE (sqlc.narg('submit_state')::text IS NULL OR submit_state = sqlc.narg('submit_state')::text)
  AND (sqlc.narg('coin')::text IS NULL OR coin = sqlc.narg('coin')::text)
  AND (sqlc.narg('start_time')::timestamptz IS NULL OR created_at >= sqlc.narg('start_time')::timestamptz)
  AND (sqlc.narg('end_time')::timestamptz IS NULL OR created_at <= sqlc.narg('end_time')::timestamptz)
ORDER BY created_at DESC, id DESC
LIMIT @row_limit OFFSET @row_offset;
```

- [ ] **Step 3: Generate and inspect**

```bash
sqlc generate
go get github.com/jackc/pgx/v5@v5.10.0
go get github.com/shopspring/decimal@v1.4.0
```

Run: `sqlc generate && go build ./internal/store/...`
Expected: generation succeeds. Confirm `internal/store/postgres/gen/withdrawals.sql.go` contains `Amount pgtype.Numeric` in `CreateWithdrawalParams` and `Amount string` in the row structs. If either differs, stop — the rest of this task depends on those two types.

- [ ] **Step 4: Write the pool constructor**

`internal/store/postgres/db.go`:

```go
// Package postgres holds the pgx connection pool and the sqlc-generated queries.
package postgres

import (
	"context"
	"fmt"

	"github.com/jackc/pgx/v5/pgxpool"
)

// NewPool opens a connection pool and verifies it with a ping, so a bad
// DATABASE_URL fails at startup rather than on the first request.
func NewPool(ctx context.Context, databaseURL string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(databaseURL)
	if err != nil {
		return nil, fmt.Errorf("parse DATABASE_URL: %w", err)
	}

	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		return nil, fmt.Errorf("open postgres pool: %w", err)
	}

	if err := pool.Ping(ctx); err != nil {
		pool.Close()
		return nil, fmt.Errorf("ping postgres: %w", err)
	}

	return pool, nil
}
```

- [ ] **Step 5: Write the failing repository test**

`internal/store/withdraw_repository_test.go`:

```go
//go:build integration

// These tests run against a real PostgreSQL instance, because the behaviour
// under test IS the database's: unique constraints, a partial unique index, and
// NUMERIC precision. A fake would prove nothing about any of them.
//
// Run with: make test-integration
// Requires: TEST_DATABASE_URL pointing at a database where db/schema.sql has
// been applied. The local stack works: docker compose up -d db, then
// TEST_DATABASE_URL=postgres://binance:binance@localhost:5432/binance_trading?sslmode=disable
package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/store/postgres"
)

func testRepo(t *testing.T) (*WithdrawRepository, *pgxpool.Pool) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping integration test")
	}

	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return NewWithdrawRepository(pool), pool
}

// uniqueClientOrderID keeps tests independent without truncating a table the
// developer may also be using by hand.
func uniqueClientOrderID(t *testing.T) string {
	t.Helper()
	return "test-" + uuid.NewString()
}

// uniqueCoin returns a coin symbol no other test run can collide with.
//
// A timestamp-derived value is NOT sufficient here: the table is never
// truncated, so a narrow modulo of the clock collides with rows left behind by
// earlier runs and the list assertions then count rows they never inserted.
func uniqueCoin(t *testing.T) string {
	t.Helper()
	return "TST" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:12])
}

func sampleParams(t *testing.T) CreateParams {
	t.Helper()
	tag := "101764890"
	walletType := 0
	return CreateParams{
		AccountID:      "default",
		ClientOrderID:  uniqueClientOrderID(t),
		Coin:           "USDT",
		Network:        "ETH",
		Address:        "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		AddressTag:     &tag,
		Amount:         decimal.RequireFromString("8.91"),
		WalletType:     &walletType,
		RequestPayload: []byte(`{"coin":"USDT"}`),
	}
}

func TestCreateReturnsPendingRecord(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	rec, err := repo.Create(ctx, params)
	require.NoError(t, err)

	assert.NotZero(t, rec.ID)
	assert.Equal(t, params.ClientOrderID, rec.ClientOrderID)
	assert.Equal(t, "pending", rec.SubmitState, "a new row is pending until Binance answers")
	assert.Nil(t, rec.BinanceWithdrawID)
	assert.Equal(t, "USDT", rec.Coin)
	assert.Equal(t, "ETH", rec.Network)
	require.NotNil(t, rec.AddressTag)
	assert.Equal(t, "101764890", *rec.AddressTag)
	require.NotNil(t, rec.WalletType)
	assert.Equal(t, 0, *rec.WalletType)
	assert.True(t, params.Amount.Equal(rec.Amount))
	assert.False(t, rec.CreatedAt.IsZero())
}

// The whole point of NUMERIC(38,18) plus text round-tripping.
func TestAmountRoundTripsWithoutPrecisionLoss(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	for _, raw := range []string{
		"0.000000000000000001", // the smallest value the scale allows
		"8.910000000000000000",
		"123456789012345678.123456789012345678", // 38 significant digits
		"0.1",
		"1",
	} {
		t.Run(raw, func(t *testing.T) {
			params := sampleParams(t)
			params.Amount = decimal.RequireFromString(raw)

			created, err := repo.Create(ctx, params)
			require.NoError(t, err)
			assert.True(t, params.Amount.Equal(created.Amount),
				"create returned %s, want %s", created.Amount, params.Amount)

			fetched, err := repo.GetByClientOrderID(ctx, params.ClientOrderID)
			require.NoError(t, err)
			assert.True(t, params.Amount.Equal(fetched.Amount),
				"fetch returned %s, want %s", fetched.Amount, params.Amount)
		})
	}
}

func TestCreateRejectsNonPositiveAmount(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	for _, raw := range []string{"0", "-1"} {
		t.Run(raw, func(t *testing.T) {
			params := sampleParams(t)
			params.Amount = decimal.RequireFromString(raw)

			_, err := repo.Create(ctx, params)
			require.Error(t, err, "the CHECK (amount > 0) constraint must reject this")
		})
	}
}

func TestCreateRejectsDuplicateClientOrderID(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	_, err = repo.Create(ctx, params)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDuplicateClientOrderID),
		"a unique violation must surface as ErrDuplicateClientOrderID, got %v", err)
}

func TestMarkSubmittedSetsBinanceID(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	binanceID := uuid.NewString()
	require.NoError(t, repo.MarkSubmitted(ctx, params.ClientOrderID, binanceID))

	rec, err := repo.GetByClientOrderID(ctx, params.ClientOrderID)
	require.NoError(t, err)
	assert.Equal(t, "submitted", rec.SubmitState)
	require.NotNil(t, rec.BinanceWithdrawID)
	assert.Equal(t, binanceID, *rec.BinanceWithdrawID)
	assert.True(t, rec.UpdatedAt.After(rec.CreatedAt) || rec.UpdatedAt.Equal(rec.CreatedAt))
}

func TestMarkFailedStoresBinanceError(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	require.NoError(t, repo.MarkFailed(ctx, params.ClientOrderID, -4026, "Insufficient balance."))

	rec, err := repo.GetByClientOrderID(ctx, params.ClientOrderID)
	require.NoError(t, err)
	assert.Equal(t, "failed", rec.SubmitState)
	require.NotNil(t, rec.BinanceErrorCode)
	assert.Equal(t, -4026, *rec.BinanceErrorCode)
	require.NotNil(t, rec.BinanceErrorMsg)
	assert.Equal(t, "Insufficient balance.", *rec.BinanceErrorMsg)
	assert.Nil(t, rec.BinanceWithdrawID)
}

func TestMarkSubmittedAndMarkFailedReportMissingRows(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	err := repo.MarkSubmitted(ctx, uniqueClientOrderID(t), "some-id")
	assert.True(t, errors.Is(err, ErrNotFound), "got %v", err)

	err = repo.MarkFailed(ctx, uniqueClientOrderID(t), -1, "nope")
	assert.True(t, errors.Is(err, ErrNotFound), "got %v", err)
}

func TestGetByClientOrderIDReportsNotFound(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	_, err := repo.GetByClientOrderID(ctx, uniqueClientOrderID(t))
	assert.True(t, errors.Is(err, ErrNotFound), "got %v", err)
}

// The partial unique index must allow many NULL binance_withdraw_id rows, since
// every timed-out submission leaves one.
func TestManyPendingRowsCoexistWithNullBinanceID(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		params := sampleParams(t)
		_, err := repo.Create(ctx, params)
		require.NoError(t, err, "pending row %d collided; the unique index on binance_withdraw_id is not partial", i)
	}
}

func TestDuplicateBinanceWithdrawIDIsRejected(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	binanceID := uuid.NewString()

	first := sampleParams(t)
	_, err := repo.Create(ctx, first)
	require.NoError(t, err)
	require.NoError(t, repo.MarkSubmitted(ctx, first.ClientOrderID, binanceID))

	second := sampleParams(t)
	_, err = repo.Create(ctx, second)
	require.NoError(t, err)

	err = repo.MarkSubmitted(ctx, second.ClientOrderID, binanceID)
	require.Error(t, err, "two rows must not claim the same Binance withdrawal id")
}

func TestGetByBinanceIDs(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	ids := make([]string, 3)
	for i := range ids {
		params := sampleParams(t)
		_, err := repo.Create(ctx, params)
		require.NoError(t, err)
		ids[i] = uuid.NewString()
		require.NoError(t, repo.MarkSubmitted(ctx, params.ClientOrderID, ids[i]))
	}

	records, err := repo.GetByBinanceIDs(ctx, ids)
	require.NoError(t, err)
	assert.Len(t, records, 3)

	found := map[string]bool{}
	for _, rec := range records {
		require.NotNil(t, rec.BinanceWithdrawID)
		found[*rec.BinanceWithdrawID] = true
	}
	for _, id := range ids {
		assert.True(t, found[id], "expected %s in the result", id)
	}
}

func TestGetByBinanceIDsWithEmptyInputReturnsEmpty(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	records, err := repo.GetByBinanceIDs(ctx, nil)
	require.NoError(t, err, "an empty id list must not reach the database as a broken query")
	assert.Empty(t, records)
}

func TestListFiltersBySubmitState(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	coin := uniqueCoin(t)

	pending := sampleParams(t)
	pending.Coin = coin
	_, err := repo.Create(ctx, pending)
	require.NoError(t, err)

	submitted := sampleParams(t)
	submitted.Coin = coin
	_, err = repo.Create(ctx, submitted)
	require.NoError(t, err)
	require.NoError(t, repo.MarkSubmitted(ctx, submitted.ClientOrderID, uuid.NewString()))

	state := "pending"
	records, err := repo.List(ctx, ListFilter{SubmitState: &state, Coin: &coin, Limit: 100})
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, pending.ClientOrderID, records[0].ClientOrderID)
}

func TestListFiltersByCoinAndAppliesPaging(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	coin := uniqueCoin(t)
	for i := 0; i < 3; i++ {
		params := sampleParams(t)
		params.Coin = coin
		_, err := repo.Create(ctx, params)
		require.NoError(t, err)
	}

	all, err := repo.List(ctx, ListFilter{Coin: &coin, Limit: 100})
	require.NoError(t, err)
	require.Len(t, all, 3)

	page, err := repo.List(ctx, ListFilter{Coin: &coin, Limit: 2})
	require.NoError(t, err)
	assert.Len(t, page, 2)

	rest, err := repo.List(ctx, ListFilter{Coin: &coin, Limit: 2, Offset: 2})
	require.NoError(t, err)
	assert.Len(t, rest, 1)

	// Ordering is newest-first and stable, so paging cannot repeat or skip rows.
	assert.Equal(t, all[0].ID, page[0].ID)
	assert.Equal(t, all[2].ID, rest[0].ID)
}

func TestListFiltersByTimeWindow(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	coin := uniqueCoin(t)
	before := time.Now().UTC().Add(-time.Minute)

	params := sampleParams(t)
	params.Coin = coin
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	after := time.Now().UTC().Add(time.Minute)

	inWindow, err := repo.List(ctx, ListFilter{Coin: &coin, StartTime: &before, EndTime: &after, Limit: 100})
	require.NoError(t, err)
	assert.Len(t, inWindow, 1)

	longAgo := time.Now().UTC().Add(-48 * time.Hour)
	stillAgo := time.Now().UTC().Add(-47 * time.Hour)
	outOfWindow, err := repo.List(ctx, ListFilter{Coin: &coin, StartTime: &longAgo, EndTime: &stillAgo, Limit: 100})
	require.NoError(t, err)
	assert.Empty(t, outOfWindow)
}
```

- [ ] **Step 6: Run it to verify it fails**

Run: `go test -tags=integration ./internal/store/ -v`
Expected: FAIL — `undefined: WithdrawRepository`. (Without `TEST_DATABASE_URL` it will skip instead; export it first so the failure is real.)

To get a database:

```bash
docker compose up -d db   # available after Task 12; before that, run Postgres however you like
export TEST_DATABASE_URL='postgres://binance:binance@localhost:5432/binance_trading?sslmode=disable'
psql "$TEST_DATABASE_URL" -v ON_ERROR_STOP=1 -f db/schema.sql
```

- [ ] **Step 7: Write the repository**

`internal/store/withdraw_repository.go`:

```go
// Package store adapts the sqlc-generated queries to the domain's repository
// interface. Every pgx and sqlc type stays inside this package: callers see
// decimal.Decimal and time.Time.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/store/postgres/gen"
)

var (
	// ErrDuplicateClientOrderID means a row with this client_order_id already
	// exists for the account, so the submission is a repeat.
	ErrDuplicateClientOrderID = errors.New("store: duplicate client order id")
	// ErrNotFound means no row matched.
	ErrNotFound = errors.New("store: record not found")
)

// pgUniqueViolation is Postgres's SQLSTATE for a unique constraint breach.
const pgUniqueViolation = "23505"

// Record is a withdrawal submission row.
type Record struct {
	ID                int64
	AccountID         string
	ClientOrderID     string
	BinanceWithdrawID *string
	Coin              string
	Network           string
	Address           string
	AddressTag        *string
	Amount            decimal.Decimal
	WalletType        *int
	SubmitState       string
	BinanceErrorCode  *int
	BinanceErrorMsg   *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// CreateParams is the input for a new submission row. SubmitState is not a field
// because Create always writes 'pending'.
type CreateParams struct {
	AccountID      string
	ClientOrderID  string
	Coin           string
	Network        string
	Address        string
	AddressTag     *string
	Amount         decimal.Decimal
	WalletType     *int
	RequestPayload []byte
}

// ListFilter selects submission rows. Nil pointers mean "do not filter".
type ListFilter struct {
	SubmitState *string
	Coin        *string
	StartTime   *time.Time
	EndTime     *time.Time
	Offset      int
	Limit       int
}

// WithdrawRepository reads and writes withdrawal submission rows.
type WithdrawRepository struct {
	q *gen.Queries
}

// NewWithdrawRepository builds a repository over a pgx pool.
func NewWithdrawRepository(pool *pgxpool.Pool) *WithdrawRepository {
	return &WithdrawRepository{q: gen.New(pool)}
}

// Create inserts a submission row in 'pending' state. It returns
// ErrDuplicateClientOrderID when the client order id is already taken.
func (r *WithdrawRepository) Create(ctx context.Context, p CreateParams) (Record, error) {
	amount, err := toNumeric(p.Amount)
	if err != nil {
		return Record{}, err
	}

	row, err := r.q.CreateWithdrawal(ctx, gen.CreateWithdrawalParams{
		AccountID:      p.AccountID,
		ClientOrderID:  p.ClientOrderID,
		Coin:           p.Coin,
		Network:        p.Network,
		Address:        p.Address,
		AddressTag:     p.AddressTag,
		Amount:         amount,
		WalletType:     toInt16Ptr(p.WalletType),
		RequestPayload: p.RequestPayload,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return Record{}, fmt.Errorf("%w: %s", ErrDuplicateClientOrderID, p.ClientOrderID)
		}
		return Record{}, fmt.Errorf("create withdrawal: %w", err)
	}

	return recordFromCreateRow(row)
}

// MarkSubmitted records Binance's withdrawal id and moves the row to
// 'submitted'.
func (r *WithdrawRepository) MarkSubmitted(ctx context.Context, clientOrderID, binanceWithdrawID string) error {
	affected, err := r.q.MarkWithdrawalSubmitted(ctx, gen.MarkWithdrawalSubmittedParams{
		BinanceWithdrawID: &binanceWithdrawID,
		ClientOrderID:     clientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark withdrawal submitted: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
	}
	return nil
}

// MarkFailed records Binance's rejection and moves the row to 'failed'.
func (r *WithdrawRepository) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
	code32 := int32(code)
	affected, err := r.q.MarkWithdrawalFailed(ctx, gen.MarkWithdrawalFailedParams{
		BinanceErrorCode: &code32,
		BinanceErrorMsg:  &msg,
		ClientOrderID:    clientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark withdrawal failed: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
	}
	return nil
}

// GetByClientOrderID fetches one submission row, returning ErrNotFound when
// there is none.
func (r *WithdrawRepository) GetByClientOrderID(ctx context.Context, clientOrderID string) (Record, error) {
	row, err := r.q.GetWithdrawalByClientOrderID(ctx, clientOrderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Record{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return Record{}, fmt.Errorf("get withdrawal: %w", err)
	}
	return recordFromGetRow(row)
}

// GetByBinanceIDs fetches submission rows for the given Binance withdrawal ids.
// It is the enrichment lookup behind the exchange-view read endpoints.
func (r *WithdrawRepository) GetByBinanceIDs(ctx context.Context, ids []string) ([]Record, error) {
	if len(ids) == 0 {
		return []Record{}, nil
	}

	rows, err := r.q.GetWithdrawalsByBinanceIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("get withdrawals by binance ids: %w", err)
	}

	records := make([]Record, 0, len(rows))
	for _, row := range rows {
		rec, err := recordFromByBinanceIDsRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

// List selects submission rows newest-first.
func (r *WithdrawRepository) List(ctx context.Context, f ListFilter) ([]Record, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}

	rows, err := r.q.ListWithdrawals(ctx, gen.ListWithdrawalsParams{
		SubmitState: f.SubmitState,
		Coin:        f.Coin,
		StartTime:   toTimestamptz(f.StartTime),
		EndTime:     toTimestamptz(f.EndTime),
		RowLimit:    int32(limit),
		RowOffset:   int32(f.Offset),
	})
	if err != nil {
		return nil, fmt.Errorf("list withdrawals: %w", err)
	}

	records := make([]Record, 0, len(rows))
	for _, row := range rows {
		rec, err := recordFromListRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

// toNumeric converts a decimal to pgtype.Numeric through its text form. Scan
// parses the digits with big.Int, so no float is involved and no precision is
// lost. Encoding a Go string directly would fail: NumericCodec accepts only
// NumericValuer, Float64Valuer, and Int64Valuer.
func toNumeric(d decimal.Decimal) (pgtype.Numeric, error) {
	var n pgtype.Numeric
	if err := n.Scan(d.String()); err != nil {
		return pgtype.Numeric{}, fmt.Errorf("convert amount %s to numeric: %w", d, err)
	}
	return n, nil
}

// parseAmount converts the text form returned by `amount::text` back to a
// decimal.
func parseAmount(s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("parse amount %q: %w", s, err)
	}
	return d, nil
}

func toInt16Ptr(v *int) *int16 {
	if v == nil {
		return nil
	}
	converted := int16(*v)
	return &converted
}

func toIntPtr(v *int16) *int {
	if v == nil {
		return nil
	}
	converted := int(*v)
	return &converted
}

func toIntPtr32(v *int32) *int {
	if v == nil {
		return nil
	}
	converted := int(*v)
	return &converted
}

func toTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func fromTimestamptz(t pgtype.Timestamptz) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}
```

Every generated row struct has identical fields, so add one conversion per row type in the same file:

```go
func recordFromCreateRow(row gen.CreateWithdrawalRow) (Record, error) {
	amount, err := parseAmount(row.Amount)
	if err != nil {
		return Record{}, err
	}
	return Record{
		ID:                row.ID,
		AccountID:         row.AccountID,
		ClientOrderID:     row.ClientOrderID,
		BinanceWithdrawID: row.BinanceWithdrawID,
		Coin:              row.Coin,
		Network:           row.Network,
		Address:           row.Address,
		AddressTag:        row.AddressTag,
		Amount:            amount,
		WalletType:        toIntPtr(row.WalletType),
		SubmitState:       row.SubmitState,
		BinanceErrorCode:  toIntPtr32(row.BinanceErrorCode),
		BinanceErrorMsg:   row.BinanceErrorMsg,
		CreatedAt:         fromTimestamptz(row.CreatedAt),
		UpdatedAt:         fromTimestamptz(row.UpdatedAt),
	}, nil
}

func recordFromGetRow(row gen.GetWithdrawalByClientOrderIDRow) (Record, error) {
	return recordFromCreateRow(gen.CreateWithdrawalRow(row))
}

func recordFromByBinanceIDsRow(row gen.GetWithdrawalsByBinanceIDsRow) (Record, error) {
	return recordFromCreateRow(gen.CreateWithdrawalRow(row))
}

func recordFromListRow(row gen.ListWithdrawalsRow) (Record, error) {
	return recordFromCreateRow(gen.CreateWithdrawalRow(row))
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation
}
```

The `gen.CreateWithdrawalRow(row)` conversions compile only because every query selects the same columns in the same order. If `go build` rejects a conversion, the column lists in `withdrawals.sql` have drifted apart — realign them rather than writing four near-identical functions.

- [ ] **Step 8: Run it to verify it passes**

Run: `go test -tags=integration ./internal/store/ -v` with `TEST_DATABASE_URL` exported.
Expected: PASS, every test.

- [ ] **Step 9: Verify the default test run is unaffected**

Run: `go test ./...`
Expected: PASS with no database needed — `internal/store` reports `[no test files]` because its only tests carry the `integration` tag.

- [ ] **Step 10: Commit**

```bash
git add db/ sqlc.yaml internal/store/ go.mod go.sum
git commit -m "Add withdrawal schema and repository

One idempotent schema file as the single source of truth, sqlc-generated
queries, and a repository that keeps every pgx type internal and exposes
decimal.Decimal. Amounts are written through pgtype.Numeric built from a
decimal string and read back via amount::text, so no float touches a money
value. Unique violations surface as ErrDuplicateClientOrderID. Integration
tests behind a build tag cover the constraints, the partial unique index,
and NUMERIC precision, since those behaviours are the database's own."
```

---

### Task 6: Domain types, status mapping, errors, validation

**Files:**
- Create: `internal/wallet/models.go`
- Create: `internal/wallet/status.go`
- Create: `internal/wallet/errors.go`
- Create: `internal/wallet/ports.go`
- Create: `internal/wallet/validate.go`
- Test: `internal/wallet/status_test.go`, `internal/wallet/validate_test.go`

**Interfaces:**
- Consumes: `binance.WithdrawRequest`, `binance.WithdrawResponse`, `binance.DepositHistoryQuery`, `binance.DepositRecord`, `binance.WithdrawHistoryQuery`, `binance.WithdrawRecord` (Task 3); `store.CreateParams`, `store.Record`, `store.ListFilter` (Task 5).
- Produces:
  - `type SubmitState string` with `SubmitStatePending = "pending"`, `SubmitStateSubmitted = "submitted"`, `SubmitStateFailed = "failed"`
  - `type WithdrawStatus string` with `WithdrawStatusEmailSent`, `WithdrawStatusCancelled`, `WithdrawStatusAwaitingApproval`, `WithdrawStatusRejected`, `WithdrawStatusProcessing`, `WithdrawStatusFailure`, `WithdrawStatusCompleted`, `WithdrawStatusUnknown`
  - `type DepositStatus string` with `DepositStatusPending`, `DepositStatusSuccess`, `DepositStatusRejected`, `DepositStatusCreditedCannotWithdraw`, `DepositStatusWrongDeposit`, `DepositStatusAwaitingUserConfirm`, `DepositStatusUnknown`
  - `func WithdrawStatusFromCode(code int) WithdrawStatus`, `func WithdrawStatusToCode(s WithdrawStatus) (int, bool)`
  - `func DepositStatusFromCode(code int) DepositStatus`, `func DepositStatusToCode(s DepositStatus) (int, bool)`
  - `type SubmitWithdrawal struct { Coin, Network, Address, AddressTag, ClientOrderID, Name string; Amount decimal.Decimal; WalletType *int; TransactionFeeFlag *bool }`
  - `type Withdrawal struct{...}` and `type Deposit struct{...}` (fields below)
  - `type WithdrawalQuery struct{...}`, `type WithdrawalRequestQuery struct{...}`, `type DepositQuery struct{...}`
  - `type ValidationError struct { Field, Message string }` with `Error() string` and `Unwrap() error`; `var ErrInvalidRequest`, `var ErrDuplicateClientOrderID`, `var ErrNotFound`
  - `type CapitalClient interface{...}`, `type WithdrawRepository interface{...}`
  - `const MaxLimit = 1000`, `const DefaultLimit = 100`, `const MaxWindowDays = 90`, `const MaxClientOrderIDWindowDays = 7`
  - `func validateSubmitWithdrawal(in SubmitWithdrawal) error`, `func validateWindow(start, end *time.Time, maxDays int) error`, `func validatePaging(offset int, limit *int) (int, error)`

- [ ] **Step 1: Write the domain models**

`internal/wallet/models.go`:

```go
// Package wallet holds this service's domain logic. It declares the interfaces
// it consumes (see ports.go), so its tests run against fakes with no Binance
// connection and no database.
package wallet

import (
	"time"

	"github.com/shopspring/decimal"
)

// SubmitState records whether our withdrawal request reached Binance. It is NOT
// Binance's withdrawal status, which is always queried live.
type SubmitState string

const (
	// SubmitStatePending is written before the Binance call. A row left here
	// means the outcome is unknown -- the call may or may not have been
	// delivered -- and must be reconciled against withdraw history.
	SubmitStatePending SubmitState = "pending"
	// SubmitStateSubmitted means Binance accepted the request and returned an id.
	SubmitStateSubmitted SubmitState = "submitted"
	// SubmitStateFailed means Binance answered and declined.
	SubmitStateFailed SubmitState = "failed"
)

// WithdrawStatus is Binance's withdrawal status in domain terms.
type WithdrawStatus string

const (
	WithdrawStatusEmailSent        WithdrawStatus = "email_sent"
	WithdrawStatusCancelled        WithdrawStatus = "cancelled"
	WithdrawStatusAwaitingApproval WithdrawStatus = "awaiting_approval"
	WithdrawStatusRejected         WithdrawStatus = "rejected"
	WithdrawStatusProcessing       WithdrawStatus = "processing"
	WithdrawStatusFailure          WithdrawStatus = "failure"
	WithdrawStatusCompleted        WithdrawStatus = "completed"
	// WithdrawStatusUnknown covers any code Binance has not documented. Binance
	// does not enumerate every withdrawal status, so a new code must degrade to
	// this rather than fail a request.
	WithdrawStatusUnknown WithdrawStatus = "unknown"
)

// DepositStatus is Binance's deposit status in domain terms.
type DepositStatus string

const (
	DepositStatusPending                DepositStatus = "pending"
	DepositStatusSuccess                DepositStatus = "success"
	DepositStatusRejected               DepositStatus = "rejected"
	DepositStatusCreditedCannotWithdraw DepositStatus = "credited_cannot_withdraw"
	DepositStatusWrongDeposit           DepositStatus = "wrong_deposit"
	DepositStatusAwaitingUserConfirm    DepositStatus = "awaiting_user_confirm"
	DepositStatusUnknown                DepositStatus = "unknown"
)

// SubmitWithdrawal is a request to withdraw. Network is required even though
// Binance treats it as optional: letting Binance pick a default chain is a
// dangerous implicit behaviour for a money-moving operation.
type SubmitWithdrawal struct {
	Coin    string
	Network string
	Address string
	Amount  decimal.Decimal

	AddressTag    string
	ClientOrderID string
	Name          string

	WalletType         *int
	TransactionFeeFlag *bool
}

// Withdrawal is the merged view of a withdrawal. Which fields are populated
// depends on where the record was assembled from; see the read flows in
// service_query.go.
type Withdrawal struct {
	// From our own records; nil for a withdrawal made outside this service.
	ClientOrderID *string
	SubmitState   *SubmitState
	CreatedAt     *time.Time

	// From Binance; nil when the submission never reached it.
	BinanceWithdrawID *string
	Status            *WithdrawStatus
	StatusCode        *int
	TransactionFee    *decimal.Decimal
	TxID              *string
	ApplyTime         *time.Time
	CompleteTime      *time.Time
	Info              *string

	// Present either way.
	Coin       string
	Network    *string
	Address    string
	AddressTag *string
	Amount     decimal.Decimal
}

// Deposit is one deposit record.
type Deposit struct {
	ID            string
	Coin          string
	Network       string
	Status        DepositStatus
	StatusCode    int
	Address       string
	AddressTag    *string
	TxID          string
	Amount        decimal.Decimal
	InsertTime    time.Time
	ConfirmTimes  string
	UnlockConfirm int
	WalletType    int
	TransferType  int
}

// WithdrawalQuery filters the exchange-view withdrawal list.
type WithdrawalQuery struct {
	Coin          string
	ClientOrderID string
	Status        *WithdrawStatus
	StartTime     *time.Time
	EndTime       *time.Time
	Offset        int
	Limit         *int
}

// WithdrawalRequestQuery filters our own submission records.
type WithdrawalRequestQuery struct {
	Coin        string
	SubmitState *SubmitState
	StartTime   *time.Time
	EndTime     *time.Time
	Offset      int
	Limit       *int
}

// DepositQuery filters the deposit list.
type DepositQuery struct {
	Coin          string
	TxID          string
	Status        *DepositStatus
	StartTime     *time.Time
	EndTime       *time.Time
	Offset        int
	Limit         *int
	IncludeSource *bool
}
```

- [ ] **Step 2: Write the failing status-mapping test**

`internal/wallet/status_test.go`:

```go
package wallet

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithdrawStatusFromCode(t *testing.T) {
	tests := []struct {
		code int
		want WithdrawStatus
	}{
		{0, WithdrawStatusEmailSent},
		{1, WithdrawStatusCancelled},
		{2, WithdrawStatusAwaitingApproval},
		{3, WithdrawStatusRejected},
		{4, WithdrawStatusProcessing},
		{5, WithdrawStatusFailure},
		{6, WithdrawStatusCompleted},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, WithdrawStatusFromCode(tc.code), "code %d", tc.code)
	}
}

// Binance does not document every withdrawal status code. An undocumented code
// must degrade to unknown, never panic and never fail the request.
func TestWithdrawStatusFromCodeFallsBackToUnknown(t *testing.T) {
	for _, code := range []int{-1, 7, 42, 99, 1000} {
		assert.Equal(t, WithdrawStatusUnknown, WithdrawStatusFromCode(code), "code %d", code)
	}
}

func TestWithdrawStatusToCode(t *testing.T) {
	code, ok := WithdrawStatusToCode(WithdrawStatusCompleted)
	assert.True(t, ok)
	assert.Equal(t, 6, code)

	code, ok = WithdrawStatusToCode(WithdrawStatusEmailSent)
	assert.True(t, ok)
	assert.Equal(t, 0, code, "email_sent maps to 0, so a zero code must not be mistaken for absent")
}

func TestWithdrawStatusToCodeRejectsUnmappableValues(t *testing.T) {
	for _, status := range []WithdrawStatus{WithdrawStatusUnknown, WithdrawStatus("nonsense"), WithdrawStatus("")} {
		_, ok := WithdrawStatusToCode(status)
		assert.False(t, ok, "status %q must not be usable as a filter", status)
	}
}

func TestWithdrawStatusRoundTrip(t *testing.T) {
	for _, status := range []WithdrawStatus{
		WithdrawStatusEmailSent, WithdrawStatusCancelled, WithdrawStatusAwaitingApproval,
		WithdrawStatusRejected, WithdrawStatusProcessing, WithdrawStatusFailure,
		WithdrawStatusCompleted,
	} {
		code, ok := WithdrawStatusToCode(status)
		assert.True(t, ok, "status %q", status)
		assert.Equal(t, status, WithdrawStatusFromCode(code), "round trip for %q", status)
	}
}

func TestDepositStatusFromCode(t *testing.T) {
	tests := []struct {
		code int
		want DepositStatus
	}{
		{0, DepositStatusPending},
		{1, DepositStatusSuccess},
		{2, DepositStatusRejected},
		{6, DepositStatusCreditedCannotWithdraw},
		{7, DepositStatusWrongDeposit},
		{8, DepositStatusAwaitingUserConfirm},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, DepositStatusFromCode(tc.code), "code %d", tc.code)
	}
}

func TestDepositStatusFromCodeFallsBackToUnknown(t *testing.T) {
	for _, code := range []int{-1, 3, 4, 5, 9, 99} {
		assert.Equal(t, DepositStatusUnknown, DepositStatusFromCode(code), "code %d", code)
	}
}

func TestDepositStatusToCode(t *testing.T) {
	code, ok := DepositStatusToCode(DepositStatusSuccess)
	assert.True(t, ok)
	assert.Equal(t, 1, code)

	code, ok = DepositStatusToCode(DepositStatusPending)
	assert.True(t, ok)
	assert.Equal(t, 0, code)

	_, ok = DepositStatusToCode(DepositStatusUnknown)
	assert.False(t, ok)
}

func TestDepositStatusRoundTrip(t *testing.T) {
	for _, status := range []DepositStatus{
		DepositStatusPending, DepositStatusSuccess, DepositStatusRejected,
		DepositStatusCreditedCannotWithdraw, DepositStatusWrongDeposit,
		DepositStatusAwaitingUserConfirm,
	} {
		code, ok := DepositStatusToCode(status)
		assert.True(t, ok, "status %q", status)
		assert.Equal(t, status, DepositStatusFromCode(code), "round trip for %q", status)
	}
}
```

- [ ] **Step 3: Run it to verify it fails**

Run: `go test ./internal/wallet/ -run Status -v`
Expected: FAIL — `undefined: WithdrawStatusFromCode`.

- [ ] **Step 4: Implement status mapping**

`internal/wallet/status.go`:

```go
package wallet

// Status code tables from Binance's capital API documentation. The reverse maps
// are derived from the forward ones so the two can never drift apart.
//
// Binance does not enumerate every withdrawal status code, which is why
// *FromCode falls back to the unknown value while callers keep the raw integer.
var (
	withdrawStatusByCode = map[int]WithdrawStatus{
		0: WithdrawStatusEmailSent,
		1: WithdrawStatusCancelled,
		2: WithdrawStatusAwaitingApproval,
		3: WithdrawStatusRejected,
		4: WithdrawStatusProcessing,
		5: WithdrawStatusFailure,
		6: WithdrawStatusCompleted,
	}
	withdrawCodeByStatus = invertWithdraw(withdrawStatusByCode)

	depositStatusByCode = map[int]DepositStatus{
		0: DepositStatusPending,
		1: DepositStatusSuccess,
		2: DepositStatusRejected,
		6: DepositStatusCreditedCannotWithdraw,
		7: DepositStatusWrongDeposit,
		8: DepositStatusAwaitingUserConfirm,
	}
	depositCodeByStatus = invertDeposit(depositStatusByCode)
)

// WithdrawStatusFromCode maps a Binance withdrawal status code to its domain
// value, returning WithdrawStatusUnknown for anything undocumented.
func WithdrawStatusFromCode(code int) WithdrawStatus {
	if status, ok := withdrawStatusByCode[code]; ok {
		return status
	}
	return WithdrawStatusUnknown
}

// WithdrawStatusToCode maps a domain value back to Binance's code. The boolean
// is false for values with no code, including WithdrawStatusUnknown, which
// therefore cannot be used as a query filter.
func WithdrawStatusToCode(s WithdrawStatus) (int, bool) {
	code, ok := withdrawCodeByStatus[s]
	return code, ok
}

// DepositStatusFromCode maps a Binance deposit status code to its domain value,
// returning DepositStatusUnknown for anything undocumented.
func DepositStatusFromCode(code int) DepositStatus {
	if status, ok := depositStatusByCode[code]; ok {
		return status
	}
	return DepositStatusUnknown
}

// DepositStatusToCode maps a domain value back to Binance's code.
func DepositStatusToCode(s DepositStatus) (int, bool) {
	code, ok := depositCodeByStatus[s]
	return code, ok
}

func invertWithdraw(m map[int]WithdrawStatus) map[WithdrawStatus]int {
	out := make(map[WithdrawStatus]int, len(m))
	for code, status := range m {
		out[status] = code
	}
	return out
}

func invertDeposit(m map[int]DepositStatus) map[DepositStatus]int {
	out := make(map[DepositStatus]int, len(m))
	for code, status := range m {
		out[status] = code
	}
	return out
}
```

- [ ] **Step 5: Run it to verify it passes**

Run: `go test ./internal/wallet/ -run Status -v`
Expected: PASS.

- [ ] **Step 6: Write the domain errors and ports**

`internal/wallet/errors.go`:

```go
package wallet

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

func invalid(field, message string) error {
	return ValidationError{Field: field, Message: message}
}
```

`internal/wallet/ports.go`:

```go
package wallet

import (
	"context"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// CapitalClient is the slice of Binance this service uses. Adding a Binance
// capability means adding a method here and implementing it in the binance
// package.
type CapitalClient interface {
	WithdrawApply(ctx context.Context, req binance.WithdrawRequest) (binance.WithdrawResponse, error)
	DepositHistory(ctx context.Context, q binance.DepositHistoryQuery) ([]binance.DepositRecord, error)
	WithdrawHistory(ctx context.Context, q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error)
}

// WithdrawRepository persists withdrawal submissions. *store.WithdrawRepository
// satisfies it.
type WithdrawRepository interface {
	Create(ctx context.Context, p store.CreateParams) (store.Record, error)
	MarkSubmitted(ctx context.Context, clientOrderID, binanceWithdrawID string) error
	MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error
	GetByClientOrderID(ctx context.Context, clientOrderID string) (store.Record, error)
	GetByBinanceIDs(ctx context.Context, ids []string) ([]store.Record, error)
	List(ctx context.Context, f store.ListFilter) ([]store.Record, error)
}
```

- [ ] **Step 7: Write the failing validation test**

`internal/wallet/validate_test.go`:

```go
package wallet

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validSubmit() SubmitWithdrawal {
	return SubmitWithdrawal{
		Coin:    "USDT",
		Network: "ETH",
		Address: "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		Amount:  decimal.RequireFromString("8.91"),
	}
}

func TestValidateSubmitWithdrawalAcceptsValidRequest(t *testing.T) {
	assert.NoError(t, validateSubmitWithdrawal(validSubmit()))
}

func TestValidateSubmitWithdrawalRejectsMissingAndBadFields(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*SubmitWithdrawal)
		wantField string
	}{
		{"missing coin", func(s *SubmitWithdrawal) { s.Coin = "" }, "coin"},
		{"blank coin", func(s *SubmitWithdrawal) { s.Coin = "   " }, "coin"},
		{"missing network", func(s *SubmitWithdrawal) { s.Network = "" }, "network"},
		{"missing address", func(s *SubmitWithdrawal) { s.Address = "" }, "address"},
		{"zero amount", func(s *SubmitWithdrawal) { s.Amount = decimal.Zero }, "amount"},
		{"negative amount", func(s *SubmitWithdrawal) { s.Amount = decimal.RequireFromString("-1") }, "amount"},
		{"wallet type too low", func(s *SubmitWithdrawal) { v := -1; s.WalletType = &v }, "wallet_type"},
		{"wallet type too high", func(s *SubmitWithdrawal) { v := 2; s.WalletType = &v }, "wallet_type"},
		{"client order id too long", func(s *SubmitWithdrawal) { s.ClientOrderID = strings.Repeat("a", 65) }, "client_order_id"},
		{"client order id has illegal characters", func(s *SubmitWithdrawal) { s.ClientOrderID = "has spaces" }, "client_order_id"},
		{"client order id has a comma", func(s *SubmitWithdrawal) { s.ClientOrderID = "a,b" }, "client_order_id"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := validSubmit()
			tc.mutate(&in)

			err := validateSubmitWithdrawal(in)
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrInvalidRequest), "must unwrap to ErrInvalidRequest, got %v", err)

			var verr ValidationError
			require.True(t, errors.As(err, &verr))
			assert.Equal(t, tc.wantField, verr.Field)
		})
	}
}

func TestValidateSubmitWithdrawalAcceptsBoundaryValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*SubmitWithdrawal)
	}{
		{"wallet type spot", func(s *SubmitWithdrawal) { v := 0; s.WalletType = &v }},
		{"wallet type funding", func(s *SubmitWithdrawal) { v := 1; s.WalletType = &v }},
		{"client order id at the length limit", func(s *SubmitWithdrawal) { s.ClientOrderID = strings.Repeat("a", 64) }},
		{"client order id with dashes and underscores", func(s *SubmitWithdrawal) { s.ClientOrderID = "order_2026-08-12" }},
		{"very small amount", func(s *SubmitWithdrawal) { s.Amount = decimal.RequireFromString("0.000000000000000001") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := validSubmit()
			tc.mutate(&in)
			assert.NoError(t, validateSubmitWithdrawal(in))
		})
	}
}

func TestValidateWindowAcceptsAbsentAndValidWindows(t *testing.T) {
	assert.NoError(t, validateWindow(nil, nil, MaxWindowDays))

	start := time.Now().UTC().Add(-24 * time.Hour)
	end := time.Now().UTC()
	assert.NoError(t, validateWindow(&start, &end, MaxWindowDays))

	// Exactly at the limit is allowed.
	start = end.Add(-MaxWindowDays * 24 * time.Hour)
	assert.NoError(t, validateWindow(&start, &end, MaxWindowDays))
}

// A half-specified window would silently combine with a Binance default and
// produce a range the caller did not intend, so it is rejected.
func TestValidateWindowRejectsHalfSpecifiedWindow(t *testing.T) {
	now := time.Now().UTC()

	err := validateWindow(&now, nil, MaxWindowDays)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	err = validateWindow(nil, &now, MaxWindowDays)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
}

func TestValidateWindowRejectsInvertedWindow(t *testing.T) {
	end := time.Now().UTC().Add(-time.Hour)
	start := time.Now().UTC()

	err := validateWindow(&start, &end, MaxWindowDays)
	require.Error(t, err)

	var verr ValidationError
	require.True(t, errors.As(err, &verr))
	assert.Equal(t, "end_time", verr.Field)
}

func TestValidateWindowRejectsOverlongWindow(t *testing.T) {
	end := time.Now().UTC()
	start := end.Add(-(MaxWindowDays*24*time.Hour + time.Second))

	err := validateWindow(&start, &end, MaxWindowDays)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "90")
}

// Binance caps the window at 7 days once withdrawOrderId is in play.
func TestValidateWindowEnforcesSevenDayLimit(t *testing.T) {
	end := time.Now().UTC()

	ok := end.Add(-MaxClientOrderIDWindowDays * 24 * time.Hour)
	assert.NoError(t, validateWindow(&ok, &end, MaxClientOrderIDWindowDays))

	tooWide := end.Add(-(MaxClientOrderIDWindowDays*24*time.Hour + time.Second))
	err := validateWindow(&tooWide, &end, MaxClientOrderIDWindowDays)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "7")
}

func TestValidatePaging(t *testing.T) {
	limit, err := validatePaging(0, nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultLimit, limit, "an omitted limit defaults below Binance's 1000")

	requested := 250
	limit, err = validatePaging(10, &requested)
	require.NoError(t, err)
	assert.Equal(t, 250, limit)

	atMax := MaxLimit
	limit, err = validatePaging(0, &atMax)
	require.NoError(t, err)
	assert.Equal(t, MaxLimit, limit)
}

func TestValidatePagingRejectsBadValues(t *testing.T) {
	tests := []struct {
		name      string
		offset    int
		limit     *int
		wantField string
	}{
		{"negative offset", -1, nil, "offset"},
		{"limit above the maximum", 0, intPtr(MaxLimit + 1), "limit"},
		{"zero limit", 0, intPtr(0), "limit"},
		{"negative limit", 0, intPtr(-5), "limit"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validatePaging(tc.offset, tc.limit)
			require.Error(t, err)

			var verr ValidationError
			require.True(t, errors.As(err, &verr))
			assert.Equal(t, tc.wantField, verr.Field)
		})
	}
}

func intPtr(v int) *int { return &v }
```

- [ ] **Step 8: Run it to verify it fails**

Run: `go test ./internal/wallet/ -run 'TestValidate' -v`
Expected: FAIL — `undefined: validateSubmitWithdrawal`.

- [ ] **Step 9: Implement validation**

`internal/wallet/validate.go`:

```go
package wallet

import (
	"fmt"
	"strings"
	"time"
)

const (
	// MaxLimit is Binance's cap on the limit parameter.
	MaxLimit = 1000
	// DefaultLimit is this service's default page size. It is deliberately well
	// below MaxLimit so a caller that forgets to paginate does not pull a
	// thousand records.
	DefaultLimit = 100
	// MaxWindowDays is Binance's cap on a history query's interval.
	MaxWindowDays = 90
	// MaxClientOrderIDWindowDays is Binance's tighter cap once withdrawOrderId
	// is supplied.
	MaxClientOrderIDWindowDays = 7
	// maxClientOrderIDLen bounds the client order id. Binance does not document a
	// limit, so this is our own conservative ceiling.
	maxClientOrderIDLen = 64
)

func validateSubmitWithdrawal(in SubmitWithdrawal) error {
	if strings.TrimSpace(in.Coin) == "" {
		return invalid("coin", "is required")
	}
	if strings.TrimSpace(in.Network) == "" {
		// Required by this service even though Binance defaults it: sending a
		// withdrawal down an unintended chain loses the funds.
		return invalid("network", "is required")
	}
	if strings.TrimSpace(in.Address) == "" {
		return invalid("address", "is required")
	}
	if in.Amount.LessThanOrEqual(decimalZero) {
		return invalid("amount", "must be greater than zero")
	}
	if in.WalletType != nil && *in.WalletType != 0 && *in.WalletType != 1 {
		return invalid("wallet_type", "must be 0 for spot or 1 for funding")
	}
	if in.ClientOrderID != "" {
		if len(in.ClientOrderID) > maxClientOrderIDLen {
			return invalid("client_order_id",
				fmt.Sprintf("must be at most %d characters", maxClientOrderIDLen))
		}
		if !isSafeClientOrderID(in.ClientOrderID) {
			// A comma would break Binance's comma-separated idList parameter, and
			// whitespace round-trips unreliably through form encoding.
			return invalid("client_order_id",
				"may contain only letters, digits, hyphens, and underscores")
		}
	}
	return nil
}

// validateWindow enforces Binance's interval rules. Both bounds must be given
// together: a half-specified window would combine with a Binance default and
// produce a range the caller did not ask for.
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
	maxSpan := time.Duration(maxDays) * 24 * time.Hour
	if end.Sub(*start) > maxSpan {
		return invalid("start_time",
			fmt.Sprintf("the interval must be at most %d days, which is Binance's limit", maxDays))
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
		return 0, invalid("limit", fmt.Sprintf("must be at most %d, which is Binance's limit", MaxLimit))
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
```

Add the shared zero value to `models.go`, below the imports:

```go
// decimalZero avoids reallocating a zero decimal on every comparison.
var decimalZero = decimal.Zero
```

- [ ] **Step 10: Run the package to verify it passes**

Run: `go test ./internal/wallet/ -v`
Expected: PASS. Then `go build ./...` to confirm `ports.go` compiles against Tasks 3 and 5.

- [ ] **Step 11: Verify the repository satisfies the port**

Add `internal/wallet/ports_assert_test.go`:

```go
package wallet_test

import (
	"testing"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// Compile-time proof that the real implementations satisfy the domain's ports.
// If either drifts, this fails at build time rather than at wiring time in main.
func TestRealImplementationsSatisfyPorts(t *testing.T) {
	var _ wallet.CapitalClient = (*binance.Client)(nil)
	var _ wallet.WithdrawRepository = (*store.WithdrawRepository)(nil)
}
```

Run: `go test ./internal/wallet/ -run TestRealImplementationsSatisfyPorts -v`
Expected: PASS. A failure here means a signature mismatch between Task 3 or 5 and `ports.go` — fix the port or the implementation, not the assertion.

- [ ] **Step 12: Commit**

```bash
git add internal/wallet/
git commit -m "Add wallet domain types, status mapping, and validation

Domain models keep money in decimal.Decimal and time in time.Time. Status
tables derive their reverse maps from the forward ones so the two cannot
drift, and an undocumented Binance code degrades to unknown rather than
failing a request. Validation rejects a half-specified time window, which
would otherwise combine with a Binance default and query a range the caller
never asked for. A compile-time assertion proves the real client and
repository satisfy the domain's ports."
```

---

### Task 7: Withdrawal submission service (write-then-call)

**Files:**
- Create: `internal/wallet/service.go`
- Create: `internal/wallet/service_withdraw.go`
- Test: `internal/wallet/fakes_test.go`, `internal/wallet/service_withdraw_test.go`

**Interfaces:**
- Consumes: everything from Task 6, plus `binance.APIError`/`ErrKind*` (Task 2) and `store.CreateParams`/`store.Record`/`store.ErrDuplicateClientOrderID` (Task 5).
- Produces:
  - `type Service struct{...}`; `func NewService(client CapitalClient, repo WithdrawRepository, opts ...ServiceOption) *Service`
  - `func WithAccountID(string) ServiceOption`, `func WithIDGenerator(func() string) ServiceOption`
  - `func (s *Service) SubmitWithdrawal(ctx context.Context, in SubmitWithdrawal) (Withdrawal, error)`
  - `func withdrawalFromRecord(rec store.Record) (Withdrawal, error)` — used by Task 8's read flows.

This is the task where the design's central guarantee lives: a durable row exists before the Binance call, and a timeout leaves it `pending` so the outcome is recoverable.

- [ ] **Step 1: Write the fakes**

`internal/wallet/fakes_test.go`:

```go
package wallet

import (
	"context"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// fakeCapitalClient records every call and returns scripted results. Call counts
// matter as much as return values here: the tests assert that a withdrawal is
// attempted exactly once, and that a duplicate never reaches Binance at all.
type fakeCapitalClient struct {
	mu sync.Mutex

	withdrawApplyCalls   []binance.WithdrawRequest
	depositHistoryCalls  []binance.DepositHistoryQuery
	withdrawHistoryCalls []binance.WithdrawHistoryQuery

	withdrawApplyResp binance.WithdrawResponse
	withdrawApplyErr  error

	depositHistoryResp []binance.DepositRecord
	depositHistoryErr  error

	withdrawHistoryResp []binance.WithdrawRecord
	withdrawHistoryErr  error
	// withdrawHistoryFunc, when set, takes precedence and lets a test vary the
	// response per call (used for idList batching).
	withdrawHistoryFunc func(binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error)
}

func (f *fakeCapitalClient) WithdrawApply(_ context.Context, req binance.WithdrawRequest) (binance.WithdrawResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawApplyCalls = append(f.withdrawApplyCalls, req)
	return f.withdrawApplyResp, f.withdrawApplyErr
}

func (f *fakeCapitalClient) DepositHistory(_ context.Context, q binance.DepositHistoryQuery) ([]binance.DepositRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.depositHistoryCalls = append(f.depositHistoryCalls, q)
	return f.depositHistoryResp, f.depositHistoryErr
}

func (f *fakeCapitalClient) WithdrawHistory(_ context.Context, q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawHistoryCalls = append(f.withdrawHistoryCalls, q)
	if f.withdrawHistoryFunc != nil {
		return f.withdrawHistoryFunc(q)
	}
	return f.withdrawHistoryResp, f.withdrawHistoryErr
}

func (f *fakeCapitalClient) withdrawApplyCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.withdrawApplyCalls)
}

func (f *fakeCapitalClient) lastWithdrawApply() binance.WithdrawRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.withdrawApplyCalls[len(f.withdrawApplyCalls)-1]
}

func (f *fakeCapitalClient) withdrawHistoryQueries() []binance.WithdrawHistoryQuery {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]binance.WithdrawHistoryQuery, len(f.withdrawHistoryCalls))
	copy(out, f.withdrawHistoryCalls)
	return out
}

// fakeRepo is an in-memory WithdrawRepository. It reproduces the behaviours the
// domain depends on -- the duplicate-client-order-id error and not-found -- and
// nothing else; the real constraints are covered by Task 5's integration tests.
type fakeRepo struct {
	mu sync.Mutex

	records  map[string]*store.Record // keyed by client order id
	order    []string                 // insertion order, for List
	nextID   int64
	now      time.Time
	createdN int

	createErr        error
	markSubmittedErr error
	markFailedErr    error
	getErr           error
	listErr          error
	byBinanceIDsErr  error
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		records: map[string]*store.Record{},
		nextID:  1,
		now:     time.Date(2026, 8, 12, 9, 14, 0, 0, time.UTC),
	}
}

func (f *fakeRepo) Create(_ context.Context, p store.CreateParams) (store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.createErr != nil {
		return store.Record{}, f.createErr
	}
	if _, exists := f.records[p.ClientOrderID]; exists {
		return store.Record{}, store.ErrDuplicateClientOrderID
	}

	rec := store.Record{
		ID:            f.nextID,
		AccountID:     p.AccountID,
		ClientOrderID: p.ClientOrderID,
		Coin:          p.Coin,
		Network:       p.Network,
		Address:       p.Address,
		AddressTag:    p.AddressTag,
		Amount:        p.Amount,
		WalletType:    p.WalletType,
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     f.now,
		UpdatedAt:     f.now,
	}
	f.nextID++
	f.createdN++
	f.records[p.ClientOrderID] = &rec
	f.order = append(f.order, p.ClientOrderID)

	return rec, nil
}

func (f *fakeRepo) MarkSubmitted(_ context.Context, clientOrderID, binanceWithdrawID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.markSubmittedErr != nil {
		return f.markSubmittedErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.ErrNotFound
	}
	rec.SubmitState = string(SubmitStateSubmitted)
	rec.BinanceWithdrawID = &binanceWithdrawID
	return nil
}

func (f *fakeRepo) MarkFailed(_ context.Context, clientOrderID string, code int, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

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

func (f *fakeRepo) GetByClientOrderID(_ context.Context, clientOrderID string) (store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.getErr != nil {
		return store.Record{}, f.getErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.Record{}, store.ErrNotFound
	}
	return *rec, nil
}

func (f *fakeRepo) GetByBinanceIDs(_ context.Context, ids []string) ([]store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.byBinanceIDsErr != nil {
		return nil, f.byBinanceIDsErr
	}

	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}

	out := []store.Record{}
	for _, key := range f.order {
		rec := f.records[key]
		if rec.BinanceWithdrawID != nil && wanted[*rec.BinanceWithdrawID] {
			out = append(out, *rec)
		}
	}
	return out, nil
}

func (f *fakeRepo) List(_ context.Context, filter store.ListFilter) ([]store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.listErr != nil {
		return nil, f.listErr
	}

	matched := []store.Record{}
	for i := len(f.order) - 1; i >= 0; i-- { // newest first
		rec := f.records[f.order[i]]
		if filter.SubmitState != nil && rec.SubmitState != *filter.SubmitState {
			continue
		}
		if filter.Coin != nil && rec.Coin != *filter.Coin {
			continue
		}
		matched = append(matched, *rec)
	}

	if filter.Offset >= len(matched) {
		return []store.Record{}, nil
	}
	matched = matched[filter.Offset:]
	if filter.Limit > 0 && len(matched) > filter.Limit {
		matched = matched[:filter.Limit]
	}
	return matched, nil
}

// state reads a record's submit_state, for assertions.
func (f *fakeRepo) state(clientOrderID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.records[clientOrderID]
	if !ok {
		return ""
	}
	return rec.SubmitState
}

func (f *fakeRepo) get(clientOrderID string) store.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.records[clientOrderID]
}

// seed inserts a record directly, bypassing Create, for read-flow tests.
func (f *fakeRepo) seed(rec store.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := rec
	f.records[rec.ClientOrderID] = &copied
	f.order = append(f.order, rec.ClientOrderID)
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func strPtr(s string) *string { return &s }
```

- [ ] **Step 2: Write the failing service test**

`internal/wallet/service_withdraw_test.go`:

```go
package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

func newTestService(t *testing.T, client *fakeCapitalClient, repo *fakeRepo, opts ...ServiceOption) *Service {
	t.Helper()
	base := []ServiceOption{WithIDGenerator(func() string { return "generated-id" })}
	return NewService(client, repo, append(base, opts...)...)
}

func TestSubmitWithdrawalHappyPath(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	got, err := svc.SubmitWithdrawal(context.Background(), SubmitWithdrawal{
		Coin:    "usdt", // lower case on purpose: Binance expects upper
		Network: "eth",
		Address: "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		Amount:  dec("8.91"),
	})
	require.NoError(t, err)

	require.NotNil(t, got.ClientOrderID)
	assert.Equal(t, "generated-id", *got.ClientOrderID)
	require.NotNil(t, got.BinanceWithdrawID)
	assert.Equal(t, "binance-123", *got.BinanceWithdrawID)
	require.NotNil(t, got.SubmitState)
	assert.Equal(t, SubmitStateSubmitted, *got.SubmitState)
	assert.True(t, dec("8.91").Equal(got.Amount))

	assert.Equal(t, string(SubmitStateSubmitted), repo.state("generated-id"))
	stored := repo.get("generated-id")
	require.NotNil(t, stored.BinanceWithdrawID)
	assert.Equal(t, "binance-123", *stored.BinanceWithdrawID)

	// Coin and network are normalised to upper case before reaching Binance.
	sent := client.lastWithdrawApply()
	assert.Equal(t, "USDT", sent.Coin)
	assert.Equal(t, "ETH", sent.Network)
	assert.Equal(t, "8.91", sent.Amount, "the amount crosses as an exact decimal string")
	assert.Equal(t, "generated-id", sent.WithdrawOrderID)
}

// The row must exist before Binance is called, which is what makes a timeout
// recoverable. The probe reads the row's state from inside the Binance call.
func TestSubmitWithdrawalWritesRowBeforeCallingBinance(t *testing.T) {
	repo := newFakeRepo()

	var stateAtCallTime string
	probe := &probeClient{
		resp: binance.WithdrawResponse{ID: "binance-123"},
		onWithdrawApply: func() {
			stateAtCallTime = repo.state("generated-id")
		},
	}

	svc := NewService(probe, repo, WithIDGenerator(func() string { return "generated-id" }))

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	assert.Equal(t, string(SubmitStatePending), stateAtCallTime,
		"the row must already exist in pending state when Binance is called")
}

func TestSubmitWithdrawalUsesCallerSuppliedClientOrderID(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.ClientOrderID = "caller-order-1"

	got, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)

	assert.Equal(t, "caller-order-1", *got.ClientOrderID)
	assert.Equal(t, "caller-order-1", client.lastWithdrawApply().WithdrawOrderID)
	assert.Equal(t, string(SubmitStateSubmitted), repo.state("caller-order-1"))
}

// A duplicate must be rejected before any money moves.
func TestSubmitWithdrawalRejectsDuplicateWithoutCallingBinance(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.ClientOrderID = "repeat-me"

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 1, client.withdrawApplyCallCount())

	_, err = svc.SubmitWithdrawal(context.Background(), in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDuplicateClientOrderID), "got %v", err)

	assert.Equal(t, 1, client.withdrawApplyCallCount(),
		"a duplicate submission must never reach Binance")
}

func TestSubmitWithdrawalMarksFailedOnBinanceRejection(t *testing.T) {
	client := &fakeCapitalClient{
		withdrawApplyErr: &binance.APIError{
			HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected,
		},
	}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	var apiErr *binance.APIError
	require.True(t, errors.As(err, &apiErr), "the Binance error must reach the caller intact")
	assert.Equal(t, -4026, apiErr.Code)

	assert.Equal(t, string(SubmitStateFailed), repo.state("generated-id"))
	stored := repo.get("generated-id")
	require.NotNil(t, stored.BinanceErrorCode)
	assert.Equal(t, -4026, *stored.BinanceErrorCode)
	require.NotNil(t, stored.BinanceErrorMsg)
	assert.Equal(t, "Insufficient balance.", *stored.BinanceErrorMsg)
	assert.Nil(t, stored.BinanceWithdrawID)
}

// An auth or rate-limit answer means Binance declined before executing, so the
// row is definitively failed.
func TestSubmitWithdrawalMarksFailedOnAuthAndRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  *binance.APIError
	}{
		{"bad signature", &binance.APIError{HTTPStatus: 401, Code: -1022, Msg: "bad sig", Kind: binance.ErrKindAuth}},
		{"rate limited", &binance.APIError{HTTPStatus: 429, Code: -1003, Msg: "too many", Kind: binance.ErrKindRateLimit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeCapitalClient{withdrawApplyErr: tc.err}
			repo := newFakeRepo()
			svc := newTestService(t, client, repo)

			_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
			require.Error(t, err)

			assert.Equal(t, string(SubmitStateFailed), repo.state("generated-id"),
				"Binance answered and declined, so the outcome is known")
		})
	}
}

// The most important test in the service. A network failure or a 5xx leaves the
// outcome genuinely unknown, so the row must stay pending.
func TestSubmitWithdrawalLeavesRowPendingWhenOutcomeIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"network failure", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "connection reset"}},
		{"timeout", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded"}},
		{"binance 5xx", &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: "bad gateway"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeCapitalClient{withdrawApplyErr: tc.err}
			repo := newFakeRepo()
			svc := newTestService(t, client, repo)

			_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
			require.Error(t, err)

			assert.Equal(t, string(SubmitStatePending), repo.state("generated-id"),
				"the withdrawal may or may not have been delivered; pending records that")

			stored := repo.get("generated-id")
			assert.Nil(t, stored.BinanceWithdrawID)
			assert.Nil(t, stored.BinanceErrorCode)
		})
	}
}

// Binance must be called exactly once per submission, no matter how it fails.
func TestSubmitWithdrawalCallsBinanceExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"rejection", &binance.APIError{HTTPStatus: 400, Code: -4026, Kind: binance.ErrKindRejected}},
		{"timeout", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "timeout"}},
		{"server error", &binance.APIError{HTTPStatus: 500, Kind: binance.ErrKindServer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeCapitalClient{
				withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"},
				withdrawApplyErr:  tc.err,
			}
			repo := newFakeRepo()
			svc := newTestService(t, client, repo)

			_, _ = svc.SubmitWithdrawal(context.Background(), validSubmit())

			assert.Equal(t, 1, client.withdrawApplyCallCount())
		})
	}
}

func TestSubmitWithdrawalValidatesBeforeTouchingAnything(t *testing.T) {
	client := &fakeCapitalClient{}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.Network = "" // required by this service

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	assert.Equal(t, 0, client.withdrawApplyCallCount())
	assert.Equal(t, 0, repo.createdN, "an invalid request must not create a row")
}

func TestSubmitWithdrawalStoresAuditPayload(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()

	var captured store.CreateParams
	wrapped := &capturingRepo{fakeRepo: repo, onCreate: func(p store.CreateParams) { captured = p }}
	svc := NewService(client, wrapped, WithIDGenerator(func() string { return "generated-id" }))

	walletType := 1
	feeFlag := true
	in := validSubmit()
	in.AddressTag = "101764890"
	in.Name = "treasury"
	in.WalletType = &walletType
	in.TransactionFeeFlag = &feeFlag

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)

	require.NotEmpty(t, captured.RequestPayload)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(captured.RequestPayload, &payload))

	assert.Equal(t, "USDT", payload["coin"])
	assert.Equal(t, "ETH", payload["network"])
	assert.Equal(t, "8.91", payload["amount"], "the audit payload records the exact decimal string sent")
	assert.Equal(t, "101764890", payload["address_tag"])
	assert.Equal(t, "treasury", payload["name"])
	assert.Equal(t, float64(1), payload["wallet_type"])
	assert.Equal(t, true, payload["transaction_fee_flag"])

	// The audit payload must never carry credentials.
	_, hasKey := payload["api_key"]
	assert.False(t, hasKey)
}

func TestSubmitWithdrawalUsesConfiguredAccountID(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "b1"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo, WithAccountID("treasury-a"))

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	assert.Equal(t, "treasury-a", repo.get("generated-id").AccountID)
}

func TestSubmitWithdrawalDefaultsAccountID(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "b1"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	assert.Equal(t, "default", repo.get("generated-id").AccountID)
}

// A generated id must be safe to send as withdrawOrderId and to embed in a
// comma-separated idList.
func TestGeneratedClientOrderIDIsSafe(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "b1"}}
	repo := newFakeRepo()
	svc := NewService(client, repo) // real generator, not the fixed test one

	got, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	id := *got.ClientOrderID
	assert.Len(t, id, 32, "a dash-free uuid is 32 hex characters")
	assert.NotContains(t, id, "-")
	assert.NoError(t, validateSubmitWithdrawal(SubmitWithdrawal{
		Coin: "USDT", Network: "ETH", Address: "0xabc", Amount: dec("1"), ClientOrderID: id,
	}), "the generated id must pass our own validation")
}

// probeClient runs a hook at the moment WithdrawApply is called.
type probeClient struct {
	onWithdrawApply func()
	resp            binance.WithdrawResponse
	err             error
}

func (p *probeClient) WithdrawApply(context.Context, binance.WithdrawRequest) (binance.WithdrawResponse, error) {
	if p.onWithdrawApply != nil {
		p.onWithdrawApply()
	}
	return p.resp, p.err
}

func (p *probeClient) DepositHistory(context.Context, binance.DepositHistoryQuery) ([]binance.DepositRecord, error) {
	return nil, nil
}

func (p *probeClient) WithdrawHistory(context.Context, binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
	return nil, nil
}

// capturingRepo observes Create's parameters while delegating to fakeRepo.
type capturingRepo struct {
	*fakeRepo
	onCreate func(store.CreateParams)
}

func (c *capturingRepo) Create(ctx context.Context, p store.CreateParams) (store.Record, error) {
	if c.onCreate != nil {
		c.onCreate(p)
	}
	return c.fakeRepo.Create(ctx, p)
}
```

- [ ] **Step 3: Run it to verify it fails**

Run: `go test ./internal/wallet/ -run TestSubmitWithdrawal -v`
Expected: FAIL — `undefined: NewService`.

- [ ] **Step 4: Write the service constructor**

`internal/wallet/service.go`:

```go
package wallet

import (
	"strings"

	"github.com/google/uuid"
)

// defaultAccountID is the single account this service manages today. The field
// exists so multi-account support needs no schema or interface change.
const defaultAccountID = "default"

// Service is the domain service. It owns the withdrawal submission flow and the
// deposit and withdrawal read flows.
type Service struct {
	client    CapitalClient
	repo      WithdrawRepository
	accountID string
	newID     func() string
}

// ServiceOption customises a Service.
type ServiceOption func(*Service)

// WithAccountID sets the account these submissions belong to.
func WithAccountID(id string) ServiceOption {
	return func(s *Service) { s.accountID = id }
}

// WithIDGenerator replaces the client order id generator, which makes submissions
// deterministic in tests.
func WithIDGenerator(f func() string) ServiceOption {
	return func(s *Service) { s.newID = f }
}

// NewService builds a Service.
func NewService(client CapitalClient, repo WithdrawRepository, opts ...ServiceOption) *Service {
	s := &Service{
		client:    client,
		repo:      repo,
		accountID: defaultAccountID,
		newID:     newClientOrderID,
	}
	for _, opt := range opts {
		opt(s)
	}
	return s
}

// newClientOrderID returns a dash-free UUID. Dashes are stripped so the value is
// safe inside Binance's comma-separated idList and passes our own client order id
// validation.
func newClientOrderID() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}
```

Run `go get github.com/google/uuid@v1.6.0`.

- [ ] **Step 5: Write the withdrawal flow**

`internal/wallet/service_withdraw.go`:

```go
package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// SubmitWithdrawal submits a withdrawal to Binance using a write-then-call flow.
//
//  1. validate, so a bad request creates nothing
//  2. write a row in 'pending' state, which also enforces idempotency
//  3. call Binance exactly once, never retried
//  4. on success, record Binance's id and move to 'submitted'
//  5. on an answer from Binance declining the request, move to 'failed'
//  6. on a network failure or a 5xx, LEAVE THE ROW PENDING
//
// Step 6 is the reason this table exists. A timeout does not tell us whether the
// withdrawal was delivered, and 'pending' is the durable record of that
// uncertainty. Reconcile by querying withdraw history for the client order id.
func (s *Service) SubmitWithdrawal(ctx context.Context, in SubmitWithdrawal) (Withdrawal, error) {
	if err := validateSubmitWithdrawal(in); err != nil {
		return Withdrawal{}, err
	}

	// Binance expects upper-case symbols.
	in.Coin = strings.ToUpper(strings.TrimSpace(in.Coin))
	in.Network = strings.ToUpper(strings.TrimSpace(in.Network))
	in.Address = strings.TrimSpace(in.Address)

	clientOrderID := in.ClientOrderID
	if clientOrderID == "" {
		clientOrderID = s.newID()
	}

	// The amount crosses every boundary as an exact decimal string.
	amountStr := in.Amount.String()

	payload, err := auditPayload(in, clientOrderID, amountStr)
	if err != nil {
		return Withdrawal{}, err
	}

	rec, err := s.repo.Create(ctx, store.CreateParams{
		AccountID:      s.accountID,
		ClientOrderID:  clientOrderID,
		Coin:           in.Coin,
		Network:        in.Network,
		Address:        in.Address,
		AddressTag:     optionalString(in.AddressTag),
		Amount:         in.Amount,
		WalletType:     in.WalletType,
		RequestPayload: payload,
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicateClientOrderID) {
			return Withdrawal{}, fmt.Errorf("%w: %s", ErrDuplicateClientOrderID, clientOrderID)
		}
		return Withdrawal{}, fmt.Errorf("record withdrawal submission: %w", err)
	}

	// Exactly one attempt. WithdrawApply is marked noRetry inside the client.
	resp, submitErr := s.client.WithdrawApply(ctx, binance.WithdrawRequest{
		Coin:               in.Coin,
		Network:            in.Network,
		Address:            in.Address,
		AddressTag:         in.AddressTag,
		Amount:             amountStr,
		WithdrawOrderID:    clientOrderID,
		Name:               in.Name,
		WalletType:         in.WalletType,
		TransactionFeeFlag: in.TransactionFeeFlag,
	})
	if submitErr != nil {
		s.recordSubmitFailure(ctx, clientOrderID, submitErr)
		return Withdrawal{}, submitErr
	}

	if err := s.repo.MarkSubmitted(ctx, clientOrderID, resp.ID); err != nil {
		// The withdrawal IS submitted; only our bookkeeping failed. Report the
		// error so the caller knows the record may be stale, but never imply the
		// withdrawal did not happen.
		return Withdrawal{}, fmt.Errorf(
			"withdrawal was submitted to binance as %s but recording it failed, "+
				"client order id %s needs reconciliation: %w", resp.ID, clientOrderID, err)
	}

	rec.BinanceWithdrawID = &resp.ID
	rec.SubmitState = string(SubmitStateSubmitted)

	return withdrawalFromRecord(rec)
}

// recordSubmitFailure decides what a failed Binance call means for the row.
//
// If Binance answered and declined -- a business rejection, an auth failure, or a
// rate limit -- the withdrawal definitively did not execute, so the row is
// 'failed'. If the call never got a well-formed answer, or Binance returned 5xx,
// the outcome is unknown and the row stays 'pending'.
func (s *Service) recordSubmitFailure(ctx context.Context, clientOrderID string, submitErr error) {
	var apiErr *binance.APIError
	if !errors.As(submitErr, &apiErr) {
		return // unknown shape; treat as unknown outcome
	}

	switch apiErr.Kind {
	case binance.ErrKindRejected, binance.ErrKindAuth, binance.ErrKindRateLimit:
		// Best effort: the caller already has the real error, and losing this
		// bookkeeping update is less bad than masking the Binance failure.
		_ = s.repo.MarkFailed(ctx, clientOrderID, apiErr.Code, apiErr.Msg)
	case binance.ErrKindNetwork, binance.ErrKindServer:
		// Deliberately leave the row pending. Do not "tidy up" this branch.
	}
}

// auditPayload records exactly what was sent, for audit, and gives future Binance
// parameters somewhere to land without a schema change. It must never contain
// credentials.
func auditPayload(in SubmitWithdrawal, clientOrderID, amount string) ([]byte, error) {
	payload := map[string]any{
		"coin":            in.Coin,
		"network":         in.Network,
		"address":         in.Address,
		"amount":          amount,
		"client_order_id": clientOrderID,
	}
	if in.AddressTag != "" {
		payload["address_tag"] = in.AddressTag
	}
	if in.Name != "" {
		payload["name"] = in.Name
	}
	if in.WalletType != nil {
		payload["wallet_type"] = *in.WalletType
	}
	if in.TransactionFeeFlag != nil {
		payload["transaction_fee_flag"] = *in.TransactionFeeFlag
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode audit payload: %w", err)
	}
	return encoded, nil
}

// withdrawalFromRecord converts a stored row into the domain view, with the
// Binance-sourced fields left nil.
func withdrawalFromRecord(rec store.Record) (Withdrawal, error) {
	state := SubmitState(rec.SubmitState)
	createdAt := rec.CreatedAt

	out := Withdrawal{
		ClientOrderID:     &rec.ClientOrderID,
		SubmitState:       &state,
		CreatedAt:         &createdAt,
		BinanceWithdrawID: rec.BinanceWithdrawID,
		Coin:              rec.Coin,
		Network:           &rec.Network,
		Address:           rec.Address,
		AddressTag:        rec.AddressTag,
		Amount:            rec.Amount,
	}

	// A failed row carries Binance's rejection message, which is the most useful
	// thing a caller can be told about it.
	if rec.BinanceErrorMsg != nil {
		out.Info = rec.BinanceErrorMsg
	}

	return out, nil
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
```

- [ ] **Step 6: Run it to verify it passes**

Run: `go test ./internal/wallet/ -v`
Expected: PASS, every test in the package.

- [ ] **Step 7: Commit**

```bash
git add internal/wallet/
git commit -m "Add withdrawal submission service

Write-then-call flow: validate, write a pending row that also enforces
idempotency, call Binance exactly once, then record the outcome. A rejection,
auth failure, or rate limit means Binance declined without executing, so the
row becomes failed; a network fault or 5xx leaves it pending, because a
timeout cannot be distinguished from a delivered withdrawal. A duplicate
client order id is rejected before Binance is called at all. If bookkeeping
fails after a successful submission, the error says so explicitly rather
than implying the withdrawal did not happen."
```

---

### Task 8: Deposit and withdrawal read flows

**Files:**
- Create: `internal/wallet/service_query.go`
- Test: `internal/wallet/service_query_test.go`

**Interfaces:**
- Consumes: everything from Tasks 6 and 7.
- Produces:
  - `func (s *Service) ListDeposits(ctx context.Context, q DepositQuery) ([]Deposit, error)`
  - `func (s *Service) ListWithdrawals(ctx context.Context, q WithdrawalQuery) ([]Withdrawal, error)`
  - `func (s *Service) GetWithdrawal(ctx context.Context, binanceID string) (Withdrawal, error)`
  - `func (s *Service) ListWithdrawalRequests(ctx context.Context, q WithdrawalRequestQuery) ([]Withdrawal, error)`
  - `func (s *Service) GetWithdrawalRequest(ctx context.Context, clientOrderID string) (Withdrawal, error)`

The two resource families assemble the same `Withdrawal` shape from opposite directions. Exchange-view reads start from Binance and enrich from the local rows; request-view reads start from the local rows and enrich from Binance.

- [ ] **Step 1: Write the failing test**

`internal/wallet/service_query_test.go`:

```go
package wallet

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

func timePtr(t time.Time) *time.Time { return &t }

func TestListDepositsMapsRecords(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{{
		ID:            "769800519366885376",
		Amount:        "0.00100000",
		Coin:          "BNB",
		Network:       "BNB",
		Status:        1,
		Address:       "bnb136ns6lfw4zs5hg4n85vdthaad7hq5m4gtkgf23",
		AddressTag:    "101764890",
		TxID:          "98A3EA560C6B3336D348B6C83F0F95ECE4F1F5919E94BD006E5BF3BF264FACFC",
		InsertTime:    1661493146000,
		TransferType:  0,
		ConfirmTimes:  "1/1",
		UnlockConfirm: 0,
		WalletType:    0,
	}}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListDeposits(context.Background(), DepositQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	dep := got[0]
	assert.Equal(t, "769800519366885376", dep.ID)
	assert.True(t, dec("0.001").Equal(dep.Amount))
	assert.Equal(t, DepositStatusSuccess, dep.Status)
	assert.Equal(t, 1, dep.StatusCode)
	require.NotNil(t, dep.AddressTag)
	assert.Equal(t, "101764890", *dep.AddressTag)
	assert.Equal(t, time.Date(2022, 8, 26, 5, 52, 26, 0, time.UTC), dep.InsertTime)
	assert.Equal(t, "1/1", dep.ConfirmTimes)
}

func TestListDepositsPreservesUnknownStatusCode(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{
		{ID: "1", Amount: "1", Coin: "BTC", Status: 42},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListDeposits(context.Background(), DepositQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	assert.Equal(t, DepositStatusUnknown, got[0].Status)
	assert.Equal(t, 42, got[0].StatusCode, "the raw code survives so a caller can still act on it")
}

func TestListDepositsTranslatesFilters(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{}}
	svc := NewService(client, newFakeRepo())

	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	status := DepositStatusSuccess
	limit := 50

	_, err := svc.ListDeposits(context.Background(), DepositQuery{
		Coin:      "usdt",
		TxID:      "0xabc",
		Status:    &status,
		StartTime: &start,
		EndTime:   &end,
		Offset:    20,
		Limit:     &limit,
	})
	require.NoError(t, err)

	require.Len(t, client.depositHistoryCalls, 1)
	sent := client.depositHistoryCalls[0]
	assert.Equal(t, "USDT", sent.Coin, "the coin is upper-cased for Binance")
	assert.Equal(t, "0xabc", sent.TxID)
	require.NotNil(t, sent.Status)
	assert.Equal(t, 1, *sent.Status)
	require.NotNil(t, sent.StartTimeMS)
	assert.Equal(t, start.UnixMilli(), *sent.StartTimeMS)
	require.NotNil(t, sent.EndTimeMS)
	assert.Equal(t, end.UnixMilli(), *sent.EndTimeMS)
	require.NotNil(t, sent.Offset)
	assert.Equal(t, 20, *sent.Offset)
	require.NotNil(t, sent.Limit)
	assert.Equal(t, 50, *sent.Limit)
}

func TestListDepositsAppliesDefaultLimitAndOmitsAbsentWindow(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.ListDeposits(context.Background(), DepositQuery{})
	require.NoError(t, err)

	sent := client.depositHistoryCalls[0]
	require.NotNil(t, sent.Limit)
	assert.Equal(t, DefaultLimit, *sent.Limit)
	assert.Nil(t, sent.StartTimeMS, "an absent window is left to Binance's own default")
	assert.Nil(t, sent.EndTimeMS)
	assert.Nil(t, sent.Status)
}

func TestListDepositsRejectsUnusableStatusFilter(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	status := DepositStatusUnknown
	_, err := svc.ListDeposits(context.Background(), DepositQuery{Status: &status})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	assert.Empty(t, client.depositHistoryCalls, "an unusable filter must not reach Binance")
}

func TestListDepositsValidatesWindowAndPaging(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	end := time.Now().UTC()
	tooWide := end.Add(-(MaxWindowDays*24*time.Hour + time.Hour))

	_, err := svc.ListDeposits(context.Background(), DepositQuery{StartTime: &tooWide, EndTime: &end})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	tooBig := MaxLimit + 1
	_, err = svc.ListDeposits(context.Background(), DepositQuery{Limit: &tooBig})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	assert.Empty(t, client.depositHistoryCalls)
}

func TestListWithdrawalsMapsAndEnriches(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{{
		ID:              "binance-1",
		Amount:          "8.91000000",
		TransactionFee:  "0.004",
		Coin:            "USDT",
		Status:          6,
		Address:         "0x94df",
		TxID:            "0xb5ef",
		ApplyTime:       "2019-10-12 11:12:02",
		Network:         "ETH",
		WithdrawOrderID: "our-order-1",
		Info:            "all good",
		CompleteTime:    "2023-03-23 16:52:41",
	}}}

	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID:     "our-order-1",
		BinanceWithdrawID: strPtr("binance-1"),
		Coin:              "USDT",
		Network:           "ETH",
		Address:           "0x94df",
		Amount:            dec("8.91"),
		SubmitState:       string(SubmitStateSubmitted),
		CreatedAt:         time.Date(2026, 8, 12, 9, 14, 0, 0, time.UTC),
	})

	svc := NewService(client, repo)

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	w := got[0]
	require.NotNil(t, w.BinanceWithdrawID)
	assert.Equal(t, "binance-1", *w.BinanceWithdrawID)
	require.NotNil(t, w.Status)
	assert.Equal(t, WithdrawStatusCompleted, *w.Status)
	require.NotNil(t, w.StatusCode)
	assert.Equal(t, 6, *w.StatusCode)
	require.NotNil(t, w.TransactionFee)
	assert.True(t, dec("0.004").Equal(*w.TransactionFee))
	require.NotNil(t, w.ApplyTime)
	assert.Equal(t, time.Date(2019, 10, 12, 11, 12, 2, 0, time.UTC), *w.ApplyTime)
	require.NotNil(t, w.CompleteTime)
	assert.Equal(t, time.Date(2023, 3, 23, 16, 52, 41, 0, time.UTC), *w.CompleteTime)

	// Enriched from the local row.
	require.NotNil(t, w.ClientOrderID)
	assert.Equal(t, "our-order-1", *w.ClientOrderID)
	require.NotNil(t, w.SubmitState)
	assert.Equal(t, SubmitStateSubmitted, *w.SubmitState)
	require.NotNil(t, w.CreatedAt)
}

// A withdrawal made outside this service has no local row; the local-only fields
// must be nil rather than fabricated.
func TestListWithdrawalsWithoutLocalRow(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{{
		ID: "foreign-1", Amount: "1.0", Coin: "BTC", Status: 6, Network: "BTC",
	}}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	assert.Nil(t, got[0].ClientOrderID)
	assert.Nil(t, got[0].SubmitState)
	assert.Nil(t, got[0].CreatedAt)
	require.NotNil(t, got[0].BinanceWithdrawID)
	assert.Equal(t, "foreign-1", *got[0].BinanceWithdrawID)
}

// Binance omits network on older records, so it must stay nil rather than "".
func TestListWithdrawalsHandlesMissingOptionalFields(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{{
		ID: "x", Amount: "1.0", Coin: "BTC", Status: 4,
	}}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)

	w := got[0]
	assert.Nil(t, w.Network)
	assert.Nil(t, w.TransactionFee)
	assert.Nil(t, w.TxID)
	assert.Nil(t, w.ApplyTime)
	assert.Nil(t, w.CompleteTime)
	assert.Nil(t, w.Info)
}

func TestListWithdrawalsPreservesUnknownStatusCode(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "x", Amount: "1.0", Coin: "BTC", Status: 99},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)

	require.NotNil(t, got[0].Status)
	assert.Equal(t, WithdrawStatusUnknown, *got[0].Status)
	require.NotNil(t, got[0].StatusCode)
	assert.Equal(t, 99, *got[0].StatusCode)
}

func TestListWithdrawalsTranslatesFilters(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	start := time.Date(2026, 8, 8, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	status := WithdrawStatusProcessing
	limit := 25

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		Coin:      "usdt",
		Status:    &status,
		StartTime: &start,
		EndTime:   &end,
		Offset:    5,
		Limit:     &limit,
	})
	require.NoError(t, err)

	sent := client.withdrawHistoryQueries()[0]
	assert.Equal(t, "USDT", sent.Coin)
	require.NotNil(t, sent.Status)
	assert.Equal(t, 4, *sent.Status)
	require.NotNil(t, sent.StartTimeMS)
	assert.Equal(t, start.UnixMilli(), *sent.StartTimeMS)
	require.NotNil(t, sent.Offset)
	assert.Equal(t, 5, *sent.Offset)
	require.NotNil(t, sent.Limit)
	assert.Equal(t, 25, *sent.Limit)
}

// Binance narrows the window to 7 days once withdrawOrderId is in play, so the
// wider 90-day allowance must not apply here.
func TestListWithdrawalsEnforcesSevenDayWindowWithClientOrderID(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	end := time.Now().UTC()
	eightDaysAgo := end.Add(-8 * 24 * time.Hour)

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		ClientOrderID: "our-order-1",
		StartTime:     &eightDaysAgo,
		EndTime:       &end,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
	assert.Contains(t, err.Error(), "7")

	assert.Empty(t, client.withdrawHistoryQueries())

	// The same window is fine without the client order id filter.
	_, err = svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		StartTime: &eightDaysAgo,
		EndTime:   &end,
	})
	require.NoError(t, err)
}

func TestListWithdrawalsPassesClientOrderIDAsWithdrawOrderID(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{ClientOrderID: "our-order-1"})
	require.NoError(t, err)

	assert.Equal(t, "our-order-1", client.withdrawHistoryQueries()[0].WithdrawOrderID)
}

func TestGetWithdrawalUsesIDList(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "binance-1", Amount: "1.0", Coin: "BTC", Status: 6, Network: "BTC"},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.GetWithdrawal(context.Background(), "binance-1")
	require.NoError(t, err)

	require.NotNil(t, got.BinanceWithdrawID)
	assert.Equal(t, "binance-1", *got.BinanceWithdrawID)

	sent := client.withdrawHistoryQueries()[0]
	assert.Equal(t, []string{"binance-1"}, sent.IDList,
		"a single withdrawal is fetched by idList, which needs no time window")
	assert.Nil(t, sent.StartTimeMS)
	assert.Nil(t, sent.EndTimeMS)
}

func TestGetWithdrawalReportsNotFound(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.GetWithdrawal(context.Background(), "missing")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

func TestGetWithdrawalRejectsEmptyID(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	_, err := svc.GetWithdrawal(context.Background(), "  ")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
	assert.Empty(t, client.withdrawHistoryQueries())
}

// Ignores the Binance record whose id was not asked for, guarding against a
// filter Binance did not honour.
func TestGetWithdrawalIgnoresUnrelatedRecords(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "other", Amount: "1.0", Coin: "BTC", Status: 6},
		{ID: "binance-1", Amount: "2.0", Coin: "ETH", Status: 4},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.GetWithdrawal(context.Background(), "binance-1")
	require.NoError(t, err)

	assert.Equal(t, "ETH", got.Coin)
}

func TestListWithdrawalRequestsReadsLocalRowsFirst(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "pending-1",
		Coin:          "USDT",
		Network:       "ETH",
		Address:       "0xabc",
		Amount:        dec("5"),
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{}
	svc := NewService(client, repo)

	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	w := got[0]
	require.NotNil(t, w.ClientOrderID)
	assert.Equal(t, "pending-1", *w.ClientOrderID)
	require.NotNil(t, w.SubmitState)
	assert.Equal(t, SubmitStatePending, *w.SubmitState)

	// A pending row has no Binance id, so its live status is unknown.
	assert.Nil(t, w.Status)
	assert.Nil(t, w.StatusCode)
	assert.Nil(t, w.BinanceWithdrawID)
	assert.Empty(t, client.withdrawHistoryQueries(), "a pending row needs no Binance lookup")
}

func TestListWithdrawalRequestsEnrichesSubmittedRows(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "pending-1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStatePending),
		CreatedAt: time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})
	repo.seed(store.Record{
		ClientOrderID: "submitted-1", BinanceWithdrawID: strPtr("binance-1"),
		Coin: "USDT", Network: "ETH", Address: "0xb",
		Amount: dec("2"), SubmitState: string(SubmitStateSubmitted),
		CreatedAt: time.Date(2026, 8, 12, 9, 5, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "binance-1", Amount: "2", Coin: "USDT", Status: 6, Network: "ETH", TxID: "0xtx"},
	}}
	svc := NewService(client, repo)

	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err)
	require.Len(t, got, 2)

	byID := map[string]Withdrawal{}
	for _, w := range got {
		byID[*w.ClientOrderID] = w
	}

	submitted := byID["submitted-1"]
	require.NotNil(t, submitted.Status)
	assert.Equal(t, WithdrawStatusCompleted, *submitted.Status)
	require.NotNil(t, submitted.TxID)
	assert.Equal(t, "0xtx", *submitted.TxID)

	pending := byID["pending-1"]
	assert.Nil(t, pending.Status)

	// Only the submitted row's id is looked up, in a single batched call.
	queries := client.withdrawHistoryQueries()
	require.Len(t, queries, 1)
	assert.Equal(t, []string{"binance-1"}, queries[0].IDList)
}

// Binance caps idList at 45, so a larger page must be split across calls.
func TestListWithdrawalRequestsBatchesIDListAtBinanceLimit(t *testing.T) {
	repo := newFakeRepo()
	total := binance.MaxIDListSize*2 + 3 // 93 submitted rows
	for i := 0; i < total; i++ {
		id := "binance-" + itoa(i)
		repo.seed(store.Record{
			ClientOrderID:     "order-" + itoa(i),
			BinanceWithdrawID: &id,
			Coin:              "USDT",
			Network:           "ETH",
			Address:           "0xa",
			Amount:            dec("1"),
			SubmitState:       string(SubmitStateSubmitted),
			CreatedAt:         time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
		})
	}

	client := &fakeCapitalClient{}
	client.withdrawHistoryFunc = func(q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
		out := make([]binance.WithdrawRecord, 0, len(q.IDList))
		for _, id := range q.IDList {
			out = append(out, binance.WithdrawRecord{ID: id, Amount: "1", Coin: "USDT", Status: 6})
		}
		return out, nil
	}
	svc := NewService(client, repo)

	limit := total
	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{Limit: &limit})
	require.NoError(t, err)
	require.Len(t, got, total)

	queries := client.withdrawHistoryQueries()
	assert.Len(t, queries, 3, "93 ids split into batches of at most 45")
	for _, q := range queries {
		assert.LessOrEqual(t, len(q.IDList), binance.MaxIDListSize)
	}

	for _, w := range got {
		require.NotNil(t, w.Status, "every submitted row must be enriched")
		assert.Equal(t, WithdrawStatusCompleted, *w.Status)
	}
}

func TestListWithdrawalRequestsFiltersBySubmitState(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "p1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStatePending),
	})
	repo.seed(store.Record{
		ClientOrderID: "s1", BinanceWithdrawID: strPtr("b1"), Coin: "USDT",
		Network: "ETH", Address: "0xb", Amount: dec("1"),
		SubmitState: string(SubmitStateSubmitted),
	})

	svc := NewService(&fakeCapitalClient{}, repo)

	state := SubmitStatePending
	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{SubmitState: &state})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "p1", *got[0].ClientOrderID)
}

func TestListWithdrawalRequestsRejectsUnknownSubmitState(t *testing.T) {
	svc := NewService(&fakeCapitalClient{}, newFakeRepo())

	bogus := SubmitState("nonsense")
	_, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{SubmitState: &bogus})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
}

// Enrichment is a convenience: if Binance is unreachable, the local records are
// still worth returning, because they are exactly what a reconciliation caller
// needs during an outage.
func TestListWithdrawalRequestsSurvivesBinanceFailure(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "s1", BinanceWithdrawID: strPtr("b1"), Coin: "USDT",
		Network: "ETH", Address: "0xb", Amount: dec("1"),
		SubmitState: string(SubmitStateSubmitted),
	})

	client := &fakeCapitalClient{withdrawHistoryErr: &binance.APIError{
		HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: "bad gateway",
	}}
	svc := NewService(client, repo)

	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err, "a Binance outage must not hide our own records")
	require.Len(t, got, 1)

	assert.Equal(t, "s1", *got[0].ClientOrderID)
	assert.Nil(t, got[0].Status, "live status is simply unavailable")
}

func TestGetWithdrawalRequestMergesLiveStatus(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "s1", BinanceWithdrawID: strPtr("b1"), Coin: "USDT",
		Network: "ETH", Address: "0xb", Amount: dec("2"),
		SubmitState: string(SubmitStateSubmitted),
		CreatedAt:   time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "b1", Amount: "2", Coin: "USDT", Status: 4, TransactionFee: "0.01"},
	}}
	svc := NewService(client, repo)

	got, err := svc.GetWithdrawalRequest(context.Background(), "s1")
	require.NoError(t, err)

	require.NotNil(t, got.Status)
	assert.Equal(t, WithdrawStatusProcessing, *got.Status)
	require.NotNil(t, got.TransactionFee)
	assert.True(t, dec("0.01").Equal(*got.TransactionFee))
	require.NotNil(t, got.SubmitState)
	assert.Equal(t, SubmitStateSubmitted, *got.SubmitState)
}

// The flow that matters most after a timeout.
func TestGetWithdrawalRequestReportsPendingWithNoLiveStatus(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "p1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStatePending),
		CreatedAt: time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{}
	svc := NewService(client, repo)

	got, err := svc.GetWithdrawalRequest(context.Background(), "p1")
	require.NoError(t, err)

	require.NotNil(t, got.SubmitState)
	assert.Equal(t, SubmitStatePending, *got.SubmitState)
	assert.Nil(t, got.Status, "pending plus no status is the explicit outcome-unknown signal")
	assert.Nil(t, got.BinanceWithdrawID)
	assert.Empty(t, client.withdrawHistoryQueries())
}

func TestGetWithdrawalRequestSurfacesFailureMessage(t *testing.T) {
	code := -4026
	msg := "Insufficient balance."
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "f1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStateFailed),
		BinanceErrorCode: &code, BinanceErrorMsg: &msg,
	})

	svc := NewService(&fakeCapitalClient{}, repo)

	got, err := svc.GetWithdrawalRequest(context.Background(), "f1")
	require.NoError(t, err)

	require.NotNil(t, got.Info)
	assert.Equal(t, "Insufficient balance.", *got.Info)
	assert.Equal(t, SubmitStateFailed, *got.SubmitState)
}

func TestGetWithdrawalRequestReportsNotFound(t *testing.T) {
	svc := NewService(&fakeCapitalClient{}, newFakeRepo())

	_, err := svc.GetWithdrawalRequest(context.Background(), "nope")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

func TestGetWithdrawalRequestRejectsEmptyID(t *testing.T) {
	svc := NewService(&fakeCapitalClient{}, newFakeRepo())

	_, err := svc.GetWithdrawalRequest(context.Background(), "   ")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
}

func itoa(i int) string { return strconv.Itoa(i) }
```

Add `"strconv"` to this file's import block for the `itoa` helper.

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./internal/wallet/ -run 'TestList|TestGet' -v`
Expected: FAIL — `undefined: (*Service).ListDeposits`.

- [ ] **Step 3: Implement the read flows**

`internal/wallet/service_query.go`:

```go
package wallet

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// ListDeposits queries deposit history live from Binance. There is no local
// deposit table: a deposit is an externally originated event with no id of ours
// to correlate against.
func (s *Service) ListDeposits(ctx context.Context, q DepositQuery) ([]Deposit, error) {
	if err := validateWindow(q.StartTime, q.EndTime, MaxWindowDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	var statusCode *int
	if q.Status != nil {
		code, ok := DepositStatusToCode(*q.Status)
		if !ok {
			return nil, invalid("status", fmt.Sprintf("%q is not a deposit status that can be filtered on", *q.Status))
		}
		statusCode = &code
	}

	offset := q.Offset
	records, err := s.client.DepositHistory(ctx, binance.DepositHistoryQuery{
		Coin:          strings.ToUpper(strings.TrimSpace(q.Coin)),
		TxID:          q.TxID,
		Status:        statusCode,
		StartTimeMS:   toUnixMillis(q.StartTime),
		EndTimeMS:     toUnixMillis(q.EndTime),
		Offset:        &offset,
		Limit:         &limit,
		IncludeSource: q.IncludeSource,
	})
	if err != nil {
		return nil, err
	}

	out := make([]Deposit, 0, len(records))
	for _, rec := range records {
		deposit, err := depositFromBinance(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, deposit)
	}
	return out, nil
}

// ListWithdrawals queries withdraw history live from Binance, then fills in the
// fields only our own records know: client order id, submit state, created at.
func (s *Service) ListWithdrawals(ctx context.Context, q WithdrawalQuery) ([]Withdrawal, error) {
	// Binance narrows the window to 7 days once withdrawOrderId is supplied.
	maxDays := MaxWindowDays
	if q.ClientOrderID != "" {
		maxDays = MaxClientOrderIDWindowDays
	}
	if err := validateWindow(q.StartTime, q.EndTime, maxDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	var statusCode *int
	if q.Status != nil {
		code, ok := WithdrawStatusToCode(*q.Status)
		if !ok {
			return nil, invalid("status", fmt.Sprintf("%q is not a withdrawal status that can be filtered on", *q.Status))
		}
		statusCode = &code
	}

	offset := q.Offset
	records, err := s.client.WithdrawHistory(ctx, binance.WithdrawHistoryQuery{
		Coin:            strings.ToUpper(strings.TrimSpace(q.Coin)),
		WithdrawOrderID: q.ClientOrderID,
		Status:          statusCode,
		Offset:          &offset,
		Limit:           &limit,
		StartTimeMS:     toUnixMillis(q.StartTime),
		EndTimeMS:       toUnixMillis(q.EndTime),
	})
	if err != nil {
		return nil, err
	}

	return s.enrichFromLocalRecords(ctx, records)
}

// GetWithdrawal fetches one withdrawal by Binance's id. It uses idList, which
// needs no time window, so a withdrawal older than 90 days is still reachable.
func (s *Service) GetWithdrawal(ctx context.Context, binanceID string) (Withdrawal, error) {
	binanceID = strings.TrimSpace(binanceID)
	if binanceID == "" {
		return Withdrawal{}, invalid("id", "is required")
	}

	records, err := s.client.WithdrawHistory(ctx, binance.WithdrawHistoryQuery{
		IDList: []string{binanceID},
	})
	if err != nil {
		return Withdrawal{}, err
	}

	// Do not trust the filter blindly: pick the record we actually asked for.
	for _, rec := range records {
		if rec.ID != binanceID {
			continue
		}
		enriched, err := s.enrichFromLocalRecords(ctx, []binance.WithdrawRecord{rec})
		if err != nil {
			return Withdrawal{}, err
		}
		return enriched[0], nil
	}

	return Withdrawal{}, fmt.Errorf("%w: withdrawal %s", ErrNotFound, binanceID)
}

// ListWithdrawalRequests lists our own submission records, merging in live status
// for those that reached Binance.
func (s *Service) ListWithdrawalRequests(ctx context.Context, q WithdrawalRequestQuery) ([]Withdrawal, error) {
	if err := validateWindow(q.StartTime, q.EndTime, MaxWindowDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	var submitState *string
	if q.SubmitState != nil {
		if !isKnownSubmitState(*q.SubmitState) {
			return nil, invalid("submit_state", "must be pending, submitted, or failed")
		}
		state := string(*q.SubmitState)
		submitState = &state
	}

	var coin *string
	if trimmed := strings.ToUpper(strings.TrimSpace(q.Coin)); trimmed != "" {
		coin = &trimmed
	}

	records, err := s.repo.List(ctx, store.ListFilter{
		SubmitState: submitState,
		Coin:        coin,
		StartTime:   q.StartTime,
		EndTime:     q.EndTime,
		Offset:      q.Offset,
		Limit:       limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list withdrawal requests: %w", err)
	}

	out := make([]Withdrawal, 0, len(records))
	for _, rec := range records {
		withdrawal, err := withdrawalFromRecord(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, withdrawal)
	}

	s.mergeLiveStatus(ctx, out)
	return out, nil
}

// GetWithdrawalRequest fetches one of our submission records, merging in live
// status when it has a Binance id.
//
// A record in pending state has no Binance id, so it comes back with a nil
// Status. That combination is the explicit "we do not know whether this was
// submitted" signal.
func (s *Service) GetWithdrawalRequest(ctx context.Context, clientOrderID string) (Withdrawal, error) {
	clientOrderID = strings.TrimSpace(clientOrderID)
	if clientOrderID == "" {
		return Withdrawal{}, invalid("client_order_id", "is required")
	}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Withdrawal{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return Withdrawal{}, fmt.Errorf("get withdrawal request: %w", err)
	}

	withdrawal, err := withdrawalFromRecord(rec)
	if err != nil {
		return Withdrawal{}, err
	}

	merged := []Withdrawal{withdrawal}
	s.mergeLiveStatus(ctx, merged)
	return merged[0], nil
}

// enrichFromLocalRecords fills the local-only fields on Binance-sourced records.
// Records with no local row keep those fields nil, which is the honest answer for
// a withdrawal made outside this service.
func (s *Service) enrichFromLocalRecords(ctx context.Context, records []binance.WithdrawRecord) ([]Withdrawal, error) {
	out := make([]Withdrawal, 0, len(records))
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		withdrawal, err := withdrawalFromBinance(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, withdrawal)
		if rec.ID != "" {
			ids = append(ids, rec.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	local := map[string]store.Record{}
	for _, batch := range chunk(ids, binance.MaxIDListSize) {
		rows, err := s.repo.GetByBinanceIDs(ctx, batch)
		if err != nil {
			// Enrichment is additive. Losing it must not hide Binance's answer.
			return out, nil
		}
		for _, row := range rows {
			if row.BinanceWithdrawID != nil {
				local[*row.BinanceWithdrawID] = row
			}
		}
	}

	for i := range out {
		if out[i].BinanceWithdrawID == nil {
			continue
		}
		row, ok := local[*out[i].BinanceWithdrawID]
		if !ok {
			continue
		}
		state := SubmitState(row.SubmitState)
		createdAt := row.CreatedAt
		out[i].ClientOrderID = &row.ClientOrderID
		out[i].SubmitState = &state
		out[i].CreatedAt = &createdAt
	}

	return out, nil
}

// mergeLiveStatus fills Binance-sourced fields on records assembled from our own
// rows. It mutates in place and never fails: if Binance is unreachable the local
// records are still returned, because during an outage they are exactly what a
// reconciliation caller needs.
func (s *Service) mergeLiveStatus(ctx context.Context, withdrawals []Withdrawal) {
	ids := make([]string, 0, len(withdrawals))
	for _, w := range withdrawals {
		if w.BinanceWithdrawID != nil && *w.BinanceWithdrawID != "" {
			ids = append(ids, *w.BinanceWithdrawID)
		}
	}
	if len(ids) == 0 {
		return
	}

	live := map[string]binance.WithdrawRecord{}
	// Binance caps idList at 45, so split larger pages across calls.
	for _, batch := range chunk(ids, binance.MaxIDListSize) {
		records, err := s.client.WithdrawHistory(ctx, binance.WithdrawHistoryQuery{IDList: batch})
		if err != nil {
			return // leave what we have; live status is simply unavailable
		}
		for _, rec := range records {
			live[rec.ID] = rec
		}
	}

	for i := range withdrawals {
		if withdrawals[i].BinanceWithdrawID == nil {
			continue
		}
		rec, ok := live[*withdrawals[i].BinanceWithdrawID]
		if !ok {
			continue
		}
		applyLiveFields(&withdrawals[i], rec)
	}
}

// applyLiveFields copies Binance's view onto a record, leaving the local fields
// untouched. A malformed amount or timestamp is skipped rather than failing the
// whole request, since the local record is still worth returning.
func applyLiveFields(w *Withdrawal, rec binance.WithdrawRecord) {
	status := WithdrawStatusFromCode(rec.Status)
	code := rec.Status
	w.Status = &status
	w.StatusCode = &code

	if rec.Network != "" {
		network := rec.Network
		w.Network = &network
	}
	if rec.TxID != "" {
		txID := rec.TxID
		w.TxID = &txID
	}
	if rec.Info != "" {
		info := rec.Info
		w.Info = &info
	}
	if fee, err := decimal.NewFromString(rec.TransactionFee); err == nil && rec.TransactionFee != "" {
		w.TransactionFee = &fee
	}
	if applyTime, err := binance.ParseTime(rec.ApplyTime); err == nil {
		w.ApplyTime = &applyTime
	}
	if completeTime, err := binance.ParseTime(rec.CompleteTime); err == nil {
		w.CompleteTime = &completeTime
	}
}

func withdrawalFromBinance(rec binance.WithdrawRecord) (Withdrawal, error) {
	amount, err := decimal.NewFromString(rec.Amount)
	if err != nil {
		return Withdrawal{}, fmt.Errorf("parse withdrawal %s amount %q: %w", rec.ID, rec.Amount, err)
	}

	out := Withdrawal{
		Coin:    rec.Coin,
		Address: rec.Address,
		Amount:  amount,
	}
	if rec.ID != "" {
		id := rec.ID
		out.BinanceWithdrawID = &id
	}
	applyLiveFields(&out, rec)
	return out, nil
}

func depositFromBinance(rec binance.DepositRecord) (Deposit, error) {
	amount, err := decimal.NewFromString(rec.Amount)
	if err != nil {
		return Deposit{}, fmt.Errorf("parse deposit %s amount %q: %w", rec.ID, rec.Amount, err)
	}

	out := Deposit{
		ID:            rec.ID,
		Coin:          rec.Coin,
		Network:       rec.Network,
		Status:        DepositStatusFromCode(rec.Status),
		StatusCode:    rec.Status,
		Address:       rec.Address,
		TxID:          rec.TxID,
		Amount:        amount,
		ConfirmTimes:  rec.ConfirmTimes,
		UnlockConfirm: rec.UnlockConfirm,
		WalletType:    rec.WalletType,
		TransferType:  rec.TransferType,
	}
	if rec.AddressTag != "" {
		tag := rec.AddressTag
		out.AddressTag = &tag
	}
	if rec.InsertTime > 0 {
		out.InsertTime = binance.FromUnixMillis(rec.InsertTime)
	}
	return out, nil
}

func isKnownSubmitState(s SubmitState) bool {
	switch s {
	case SubmitStatePending, SubmitStateSubmitted, SubmitStateFailed:
		return true
	default:
		return false
	}
}

func toUnixMillis(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

// chunk splits ids into slices of at most size, which is how Binance's 45-id
// idList cap is respected for any page size.
func chunk(ids []string, size int) [][]string {
	if size < 1 {
		size = 1
	}
	out := make([][]string, 0, (len(ids)+size-1)/size)
	for start := 0; start < len(ids); start += size {
		end := start + size
		if end > len(ids) {
			end = len(ids)
		}
		out = append(out, ids[start:end])
	}
	return out
}
```

- [ ] **Step 4: Run the package to verify it passes**

Run: `go test ./internal/wallet/ -v`
Expected: PASS, every test.

- [ ] **Step 5: Commit**

```bash
git add internal/wallet/
git commit -m "Add deposit and withdrawal read flows

Exchange-view reads start from Binance and enrich with our own rows;
request-view reads start from our rows and merge in live status. Single
withdrawals resolve through idList, which needs no time window, and larger
pages are batched at Binance's 45-id cap. The 7-day window limit applies
whenever a client order id filter is present. Enrichment is additive in both
directions: a Binance outage still returns our own records, since during an
outage those are exactly what a reconciliation caller needs."
```

---

### Task 9: HTTP router, middleware, error mapping, health

**Files:**
- Create: `internal/httpapi/errors.go`
- Create: `internal/httpapi/middleware.go`
- Create: `internal/httpapi/router.go`
- Create: `internal/httpapi/routes_v1.go` (the seam Task 10 fills in)
- Create: `internal/httpapi/health_handler.go`
- Test: `internal/httpapi/errors_test.go`, `internal/httpapi/health_handler_test.go`

**Interfaces:**
- Consumes: `wallet.*` (Tasks 6-8), `binance.APIError`/`ErrKind*` (Task 2).
- Produces:
  - `type WalletService interface{...}` — the slice of `*wallet.Service` the handlers use
  - `type Pinger interface { Ping(ctx context.Context) error }`
  - `func NewRouter(svc WalletService, pinger Pinger, logger *slog.Logger) *gin.Engine`
  - `func respondError(c *gin.Context, err error)`
  - `func statusForError(err error) (int, string)`
  - `const headerRequestID = "X-Request-ID"`

- [ ] **Step 1: Write the failing error-mapping test**

`internal/httpapi/errors_test.go`:

```go
package httpapi

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

func TestStatusForError(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{
			name:       "validation error",
			err:        wallet.ValidationError{Field: "coin", Message: "is required"},
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "wrapped validation error",
			err:        fmt.Errorf("submitting: %w", wallet.ValidationError{Field: "amount", Message: "bad"}),
			wantStatus: http.StatusBadRequest,
			wantCode:   "invalid_request",
		},
		{
			name:       "duplicate client order id",
			err:        fmt.Errorf("%w: abc", wallet.ErrDuplicateClientOrderID),
			wantStatus: http.StatusConflict,
			wantCode:   "duplicate_client_order_id",
		},
		{
			name:       "not found",
			err:        fmt.Errorf("%w: abc", wallet.ErrNotFound),
			wantStatus: http.StatusNotFound,
			wantCode:   "not_found",
		},
		{
			name:       "binance business rejection",
			err:        &binance.APIError{HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected},
			wantStatus: http.StatusUnprocessableEntity,
			wantCode:   "upstream_rejected",
		},
		{
			name:       "binance auth failure is not the caller's fault",
			err:        &binance.APIError{HTTPStatus: 401, Code: -2015, Msg: "bad key", Kind: binance.ErrKindAuth},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_error",
		},
		{
			name:       "rate limited",
			err:        &binance.APIError{HTTPStatus: 429, Code: -1003, Kind: binance.ErrKindRateLimit},
			wantStatus: http.StatusTooManyRequests,
			wantCode:   "rate_limited",
		},
		{
			name:       "binance server error",
			err:        &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer},
			wantStatus: http.StatusBadGateway,
			wantCode:   "upstream_error",
		},
		{
			name:       "network failure means the outcome is unknown",
			err:        &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded"},
			wantStatus: http.StatusGatewayTimeout,
			wantCode:   "upstream_timeout",
		},
		{
			name:       "anything else is our fault",
			err:        errors.New("boom"),
			wantStatus: http.StatusInternalServerError,
			wantCode:   "internal_error",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			status, code := statusForError(tc.err)
			assert.Equal(t, tc.wantStatus, status)
			assert.Equal(t, tc.wantCode, code)
		})
	}
}

func TestRespondErrorWritesEnvelope(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, wallet.ValidationError{Field: "network", Message: "is required"})

	assert.Equal(t, http.StatusBadRequest, rec.Code)

	var body struct {
		Error struct {
			Code        string `json:"code"`
			Message     string `json:"message"`
			BinanceCode *int   `json:"binance_code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, "invalid_request", body.Error.Code)
	assert.Contains(t, body.Error.Message, "network")
	assert.Nil(t, body.Error.BinanceCode)
}

func TestRespondErrorIncludesBinanceCode(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{
		HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected,
	})

	assert.Equal(t, http.StatusUnprocessableEntity, rec.Code)

	var body struct {
		Error struct {
			Code        string `json:"code"`
			Message     string `json:"message"`
			BinanceCode *int   `json:"binance_code"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, "upstream_rejected", body.Error.Code)
	assert.Equal(t, "Insufficient balance.", body.Error.Message)
	require.NotNil(t, body.Error.BinanceCode)
	assert.Equal(t, -4026, *body.Error.BinanceCode)
}

func TestRespondErrorSetsRetryAfterOnRateLimit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, &binance.APIError{
		HTTPStatus: 429, Code: -1003, Kind: binance.ErrKindRateLimit, RetryAfter: 30_000_000_000,
	})

	assert.Equal(t, http.StatusTooManyRequests, rec.Code)
	assert.Equal(t, "30", rec.Header().Get("Retry-After"))
}

// An internal error must not leak its detail to the caller; the log keeps it.
func TestRespondErrorHidesInternalDetail(t *testing.T) {
	gin.SetMode(gin.TestMode)
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)

	respondError(c, errors.New("pq: password authentication failed for user \"binance\""))

	assert.Equal(t, http.StatusInternalServerError, rec.Code)
	assert.NotContains(t, rec.Body.String(), "password")
	assert.Contains(t, rec.Body.String(), "internal_error")
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./internal/httpapi/ -v`
Expected: FAIL — `undefined: statusForError`. Install gin first: `go get github.com/gin-gonic/gin@v1.12.0`.

- [ ] **Step 3: Implement error mapping**

`internal/httpapi/errors.go`:

```go
// Package httpapi exposes the service over HTTP using gin.
package httpapi

import (
	"errors"
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// errorBody is the single error shape every failing response uses.
type errorBody struct {
	Error errorDetail `json:"error"`
}

type errorDetail struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	// BinanceCode is Binance's own error code, present only when the failure
	// came from Binance.
	BinanceCode *int `json:"binance_code,omitempty"`
}

// statusForError maps a domain or upstream error onto an HTTP status and a stable
// machine-readable code.
//
// The distinction that matters: a Binance auth failure or 5xx is OUR problem, not
// the caller's, so it becomes 502 rather than passing Binance's 401 through. A
// network failure becomes 504 because the outcome is genuinely unknown.
func statusForError(err error) (int, string) {
	switch {
	case errors.Is(err, wallet.ErrInvalidRequest):
		return http.StatusBadRequest, "invalid_request"
	case errors.Is(err, wallet.ErrDuplicateClientOrderID):
		return http.StatusConflict, "duplicate_client_order_id"
	case errors.Is(err, wallet.ErrNotFound):
		return http.StatusNotFound, "not_found"
	}

	var apiErr *binance.APIError
	if errors.As(err, &apiErr) {
		switch apiErr.Kind {
		case binance.ErrKindRejected:
			return http.StatusUnprocessableEntity, "upstream_rejected"
		case binance.ErrKindRateLimit:
			return http.StatusTooManyRequests, "rate_limited"
		case binance.ErrKindNetwork:
			return http.StatusGatewayTimeout, "upstream_timeout"
		case binance.ErrKindAuth, binance.ErrKindServer:
			// A misconfigured API key is an operator problem, not a client one.
			return http.StatusBadGateway, "upstream_error"
		}
	}

	return http.StatusInternalServerError, "internal_error"
}

// respondError writes the error envelope and aborts the handler chain. The full
// error is attached to the gin context so the logging middleware records it even
// when the response body is deliberately vague.
func respondError(c *gin.Context, err error) {
	status, code := statusForError(err)

	_ = c.Error(err) // recorded by the logging middleware

	body := errorBody{Error: errorDetail{Code: code}}

	var apiErr *binance.APIError
	switch {
	case status == http.StatusInternalServerError:
		// Never leak internal detail: it can carry connection strings and
		// credentials. The log has the real message.
		body.Error.Message = "an internal error occurred"
	case errors.As(err, &apiErr):
		body.Error.Message = apiErr.Msg
		if apiErr.Code != 0 {
			binanceCode := apiErr.Code
			body.Error.BinanceCode = &binanceCode
		}
		if apiErr.RetryAfter > 0 {
			c.Header("Retry-After", strconv.Itoa(int(apiErr.RetryAfter.Seconds())))
		}
	default:
		body.Error.Message = err.Error()
	}

	c.AbortWithStatusJSON(status, body)
}
```

- [ ] **Step 4: Run it to verify it passes**

Run: `go test ./internal/httpapi/ -v`
Expected: PASS.

- [ ] **Step 5: Write the middleware**

`internal/httpapi/middleware.go`:

```go
package httpapi

import (
	"log/slog"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// headerRequestID carries a correlation id between services.
const headerRequestID = "X-Request-ID"

// contextKeyRequestID is where the request id lives on the gin context.
const contextKeyRequestID = "request_id"

// requestIDMiddleware reuses an inbound request id or mints one, and echoes it on
// the response so a caller can correlate its own logs with ours.
func requestIDMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := c.GetHeader(headerRequestID)
		if id == "" {
			id = uuid.NewString()
		}
		c.Set(contextKeyRequestID, id)
		c.Header(headerRequestID, id)
		c.Next()
	}
}

// loggingMiddleware emits one structured line per request. Query strings are
// logged but request bodies are not: a withdrawal body is audited in the database
// instead, so the log never becomes a second copy of it.
func loggingMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		elapsed := time.Since(start)

		attrs := []any{
			slog.String("method", c.Request.Method),
			slog.String("path", c.FullPath()),
			slog.String("query", c.Request.URL.RawQuery),
			slog.Int("status", c.Writer.Status()),
			slog.Duration("elapsed", elapsed),
			slog.String("request_id", c.GetString(contextKeyRequestID)),
		}

		// Errors attached by respondError carry the detail the response hides.
		if len(c.Errors) > 0 {
			attrs = append(attrs, slog.String("error", c.Errors.String()))
		}

		switch {
		case c.Writer.Status() >= 500:
			logger.Error("request failed", attrs...)
		case c.Writer.Status() >= 400:
			logger.Warn("request rejected", attrs...)
		default:
			logger.Info("request completed", attrs...)
		}
	}
}

// recoveryMiddleware turns a panic into a 500 with the standard error envelope,
// so a bug in one handler cannot take the process down mid-withdrawal.
func recoveryMiddleware(logger *slog.Logger) gin.HandlerFunc {
	return func(c *gin.Context) {
		defer func() {
			if recovered := recover(); recovered != nil {
				logger.Error("handler panicked",
					slog.Any("panic", recovered),
					slog.String("path", c.FullPath()),
					slog.String("request_id", c.GetString(contextKeyRequestID)),
				)
				respondError(c, errPanic)
			}
		}()
		c.Next()
	}
}
```

Add the sentinel to `errors.go`:

```go
// errPanic maps a recovered panic onto the generic internal error path.
var errPanic = errors.New("handler panicked")
```

- [ ] **Step 6: Write the failing health test**

`internal/httpapi/health_handler_test.go`:

```go
package httpapi

import (
	"context"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type fakePinger struct{ err error }

func (f fakePinger) Ping(context.Context) error { return f.err }

func discardLogger() *slog.Logger {
	return slog.New(slog.NewJSONHandler(io.Discard, nil))
}

func newTestRouter(t *testing.T, svc WalletService, pinger Pinger) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	return NewRouter(svc, pinger, discardLogger())
}

func TestHealthzIsAlwaysOK(t *testing.T) {
	// Liveness must not depend on the database: a dead database should not get
	// the container killed and restarted in a loop.
	router := newTestRouter(t, nil, fakePinger{err: errors.New("db down")})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), "ok")
}

func TestReadyzChecksTheDatabase(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusOK, rec.Code)
}

func TestReadyzFailsWhenDatabaseIsUnreachable(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{err: errors.New("connection refused")})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/readyz", nil))

	assert.Equal(t, http.StatusServiceUnavailable, rec.Code)
	assert.NotContains(t, rec.Body.String(), "connection refused",
		"readiness reports unreadiness, not database internals")
}

func TestRequestIDIsEchoed(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	req := httptest.NewRequest(http.MethodGet, "/healthz", nil)
	req.Header.Set(headerRequestID, "caller-supplied-id")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	assert.Equal(t, "caller-supplied-id", rec.Header().Get(headerRequestID))
}

func TestRequestIDIsGeneratedWhenAbsent(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/healthz", nil))

	assert.NotEmpty(t, rec.Header().Get(headerRequestID))
}

func TestUnknownRouteReturnsErrorEnvelope(t *testing.T) {
	router := newTestRouter(t, nil, fakePinger{})

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/nope", nil))

	require.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "not_found",
		"even a 404 uses the standard envelope so callers parse one shape")
}
```

- [ ] **Step 7: Run it to verify it fails**

Run: `go test ./internal/httpapi/ -run 'TestHealthz|TestReadyz|TestRequestID|TestUnknownRoute' -v`
Expected: FAIL — `undefined: NewRouter`.

- [ ] **Step 8: Implement health handlers and the router**

`internal/httpapi/health_handler.go`:

```go
package httpapi

import (
	"context"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
)

// Pinger reports whether a dependency is reachable. *pgxpool.Pool satisfies it.
type Pinger interface {
	Ping(ctx context.Context) error
}

type healthHandler struct {
	pinger Pinger
	logger *slog.Logger
}

// healthz is liveness. It deliberately does not check the database: an
// unreachable database is a readiness problem, and failing liveness would get the
// container restarted in a loop without fixing anything.
func (h healthHandler) healthz(c *gin.Context) {
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}

// readyz is readiness. It checks the database, because a service that cannot
// write a withdrawal row must not receive traffic.
func (h healthHandler) readyz(c *gin.Context) {
	if err := h.pinger.Ping(c.Request.Context()); err != nil {
		h.logger.Warn("readiness check failed", slog.String("error", err.Error()))
		c.JSON(http.StatusServiceUnavailable, gin.H{"status": "unavailable", "reason": "database"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": "ok"})
}
```

`internal/httpapi/router.go`:

```go
package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

// WalletService is the slice of the domain service the HTTP layer uses. Declaring
// it here lets handler tests run against a fake without a database or Binance.
type WalletService interface {
	SubmitWithdrawal(ctx context.Context, in wallet.SubmitWithdrawal) (wallet.Withdrawal, error)
	ListWithdrawals(ctx context.Context, q wallet.WithdrawalQuery) ([]wallet.Withdrawal, error)
	GetWithdrawal(ctx context.Context, binanceID string) (wallet.Withdrawal, error)
	ListWithdrawalRequests(ctx context.Context, q wallet.WithdrawalRequestQuery) ([]wallet.Withdrawal, error)
	GetWithdrawalRequest(ctx context.Context, clientOrderID string) (wallet.Withdrawal, error)
	ListDeposits(ctx context.Context, q wallet.DepositQuery) ([]wallet.Deposit, error)
}

// NewRouter builds the gin engine with every route and middleware registered.
//
// There is deliberately no authentication middleware: this service is protected
// by network isolation, and its port must never be exposed outside the internal
// network. Adding an API-key or mTLS layer means inserting one handler into the
// chain below.
func NewRouter(svc WalletService, pinger Pinger, logger *slog.Logger) *gin.Engine {
	engine := gin.New()
	engine.Use(
		requestIDMiddleware(),
		loggingMiddleware(logger),
		recoveryMiddleware(logger),
	)

	// Unmatched routes and methods use the same error envelope as everything else.
	engine.NoRoute(func(c *gin.Context) {
		respondError(c, fmt.Errorf("%w: no such route %s %s", wallet.ErrNotFound, c.Request.Method, c.Request.URL.Path))
	})
	engine.NoMethod(func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusMethodNotAllowed, errorBody{Error: errorDetail{
			Code:    "method_not_allowed",
			Message: fmt.Sprintf("%s is not allowed on %s", c.Request.Method, c.Request.URL.Path),
		}})
	})
	engine.HandleMethodNotAllowed = true

	health := healthHandler{pinger: pinger, logger: logger}
	engine.GET("/healthz", health.healthz)
	engine.GET("/readyz", health.readyz)

	// Task 10 registers the /v1 routes here. Until then the service exposes only
	// health endpoints, and /v1/* correctly falls through to NoRoute.
	registerV1Routes(engine, svc)

	return engine
}
```

`registerV1Routes` is where Task 10 plugs in. Add it now as its own file so this task's tree compiles and its tests run, with no fake handler bodies anywhere:

`internal/httpapi/routes_v1.go`:

```go
package httpapi

import "github.com/gin-gonic/gin"

// registerV1Routes mounts the /v1 API. Task 10 fills this in; until then the
// service intentionally serves health endpoints only.
func registerV1Routes(engine *gin.Engine, svc WalletService) {}
```

- [ ] **Step 9: Run it to verify it passes**

Run: `go test ./internal/httpapi/ -v`
Expected: PASS.

- [ ] **Step 10: Commit**

```bash
git add internal/httpapi/ go.mod go.sum
git commit -m "Add HTTP router, middleware, and error mapping

One error envelope for every failure, including 404 and 405. Binance auth
failures and 5xx map to 502 rather than passing Binance's status through,
since a misconfigured API key is an operator problem and not the caller's;
a network failure maps to 504 because the outcome is genuinely unknown.
Internal errors log their detail but never return it, so a connection string
cannot leak into a response. Liveness ignores the database while readiness
checks it, so an unreachable database does not cause a restart loop."
```

---

### Task 10: Withdrawal and deposit handlers

**Files:**
- Create: `internal/httpapi/withdraw_handler.go`
- Create: `internal/httpapi/deposit_handler.go`
- Create: `internal/httpapi/dto.go`
- Modify: `internal/httpapi/routes_v1.go` (fill in the Task 9 seam)
- Test: `internal/httpapi/withdraw_handler_test.go`, `internal/httpapi/deposit_handler_test.go`

**Interfaces:**
- Consumes: `WalletService`, `respondError`, `NewRouter` (Task 9); `wallet.*` (Tasks 6-8).
- Produces:
  - `type submitWithdrawalRequest struct{...}` with gin binding tags
  - `type withdrawalResponse struct{...}`, `type depositResponse struct{...}`
  - `type listResponse struct { Items any; Offset int; Limit int }`
  - `func toWithdrawalResponse(wallet.Withdrawal) withdrawalResponse`, `func toDepositResponse(wallet.Deposit) depositResponse`

Wire types are separate from domain types on purpose: amounts render as decimal strings and times as RFC3339 UTC, and neither concern belongs in the domain.

- [ ] **Step 1: Write the DTOs**

`internal/httpapi/dto.go`:

```go
package httpapi

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

// submitWithdrawalRequest is the POST /v1/withdrawals body.
//
// Amount is a string because a JSON number cannot represent a crypto amount
// exactly. Network is required even though Binance treats it as optional.
type submitWithdrawalRequest struct {
	Coin    string `json:"coin" binding:"required"`
	Network string `json:"network" binding:"required"`
	Address string `json:"address" binding:"required"`
	Amount  string `json:"amount" binding:"required"`

	AddressTag    string `json:"address_tag"`
	ClientOrderID string `json:"client_order_id"`
	Name          string `json:"name"`

	WalletType         *int  `json:"wallet_type" binding:"omitempty,oneof=0 1"`
	TransactionFeeFlag *bool `json:"transaction_fee_flag"`
}

// withdrawalResponse is the wire form of a withdrawal. Nil pointers marshal as
// null, which is meaningful here: a null status on a pending record means the
// outcome is unknown, not that the status is zero.
type withdrawalResponse struct {
	ClientOrderID     *string `json:"client_order_id"`
	BinanceWithdrawID *string `json:"binance_withdraw_id"`
	SubmitState       *string `json:"submit_state"`
	Status            *string `json:"status"`
	StatusCode        *int    `json:"status_code"`

	Coin       string  `json:"coin"`
	Network    *string `json:"network"`
	Address    string  `json:"address"`
	AddressTag *string `json:"address_tag"`
	Amount     string  `json:"amount"`

	TransactionFee *string `json:"transaction_fee"`
	TxID           *string `json:"tx_id"`
	ApplyTime      *string `json:"apply_time"`
	CompleteTime   *string `json:"complete_time"`
	Info           *string `json:"info"`
	CreatedAt      *string `json:"created_at"`
}

// depositResponse is the wire form of a deposit.
type depositResponse struct {
	ID            string  `json:"id"`
	Coin          string  `json:"coin"`
	Network       string  `json:"network"`
	Status        string  `json:"status"`
	StatusCode    int     `json:"status_code"`
	Address       string  `json:"address"`
	AddressTag    *string `json:"address_tag"`
	TxID          string  `json:"tx_id"`
	Amount        string  `json:"amount"`
	InsertTime    *string `json:"insert_time"`
	ConfirmTimes  string  `json:"confirm_times"`
	UnlockConfirm int     `json:"unlock_confirm"`
	WalletType    int     `json:"wallet_type"`
	TransferType  int     `json:"transfer_type"`
}

// listResponse wraps every collection. Binance reports no total count, so none is
// invented here.
type listResponse struct {
	Items  any `json:"items"`
	Offset int `json:"offset"`
	Limit  int `json:"limit"`
}

func toWithdrawalResponse(w wallet.Withdrawal) withdrawalResponse {
	out := withdrawalResponse{
		ClientOrderID:     w.ClientOrderID,
		BinanceWithdrawID: w.BinanceWithdrawID,
		StatusCode:        w.StatusCode,
		Coin:              w.Coin,
		Network:           w.Network,
		Address:           w.Address,
		AddressTag:        w.AddressTag,
		Amount:            w.Amount.String(),
		TxID:              w.TxID,
		Info:              w.Info,
		ApplyTime:         formatTimePtr(w.ApplyTime),
		CompleteTime:      formatTimePtr(w.CompleteTime),
		CreatedAt:         formatTimePtr(w.CreatedAt),
	}
	if w.SubmitState != nil {
		state := string(*w.SubmitState)
		out.SubmitState = &state
	}
	if w.Status != nil {
		status := string(*w.Status)
		out.Status = &status
	}
	if w.TransactionFee != nil {
		fee := w.TransactionFee.String()
		out.TransactionFee = &fee
	}
	return out
}

func toDepositResponse(d wallet.Deposit) depositResponse {
	out := depositResponse{
		ID:            d.ID,
		Coin:          d.Coin,
		Network:       d.Network,
		Status:        string(d.Status),
		StatusCode:    d.StatusCode,
		Address:       d.Address,
		AddressTag:    d.AddressTag,
		TxID:          d.TxID,
		Amount:        d.Amount.String(),
		ConfirmTimes:  d.ConfirmTimes,
		UnlockConfirm: d.UnlockConfirm,
		WalletType:    d.WalletType,
		TransferType:  d.TransferType,
	}
	if !d.InsertTime.IsZero() {
		out.InsertTime = formatTimePtr(&d.InsertTime)
	}
	return out
}

// formatTimePtr renders a time as RFC3339 in UTC, the one format this API uses.
func formatTimePtr(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	formatted := t.UTC().Format(time.RFC3339)
	return &formatted
}

// parseAmount converts the wire string into an exact decimal.
func parseAmount(raw string) (decimal.Decimal, error) {
	return decimal.NewFromString(raw)
}
```

- [ ] **Step 2: Write the failing handler tests**

`internal/httpapi/withdraw_handler_test.go`:

```go
package httpapi

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// fakeWalletService records what the handlers asked for and returns scripted
// results, so the tests cover translation and validation only.
type fakeWalletService struct {
	submitCalls []wallet.SubmitWithdrawal
	submitResp  wallet.Withdrawal
	submitErr   error

	listWithdrawalsCalls []wallet.WithdrawalQuery
	listWithdrawalsResp  []wallet.Withdrawal
	listWithdrawalsErr   error

	getWithdrawalIDs  []string
	getWithdrawalResp wallet.Withdrawal
	getWithdrawalErr  error

	listRequestsCalls []wallet.WithdrawalRequestQuery
	listRequestsResp  []wallet.Withdrawal
	listRequestsErr   error

	getRequestIDs  []string
	getRequestResp wallet.Withdrawal
	getRequestErr  error

	listDepositsCalls []wallet.DepositQuery
	listDepositsResp  []wallet.Deposit
	listDepositsErr   error
}

func (f *fakeWalletService) SubmitWithdrawal(_ context.Context, in wallet.SubmitWithdrawal) (wallet.Withdrawal, error) {
	f.submitCalls = append(f.submitCalls, in)
	return f.submitResp, f.submitErr
}

func (f *fakeWalletService) ListWithdrawals(_ context.Context, q wallet.WithdrawalQuery) ([]wallet.Withdrawal, error) {
	f.listWithdrawalsCalls = append(f.listWithdrawalsCalls, q)
	return f.listWithdrawalsResp, f.listWithdrawalsErr
}

func (f *fakeWalletService) GetWithdrawal(_ context.Context, id string) (wallet.Withdrawal, error) {
	f.getWithdrawalIDs = append(f.getWithdrawalIDs, id)
	return f.getWithdrawalResp, f.getWithdrawalErr
}

func (f *fakeWalletService) ListWithdrawalRequests(_ context.Context, q wallet.WithdrawalRequestQuery) ([]wallet.Withdrawal, error) {
	f.listRequestsCalls = append(f.listRequestsCalls, q)
	return f.listRequestsResp, f.listRequestsErr
}

func (f *fakeWalletService) GetWithdrawalRequest(_ context.Context, id string) (wallet.Withdrawal, error) {
	f.getRequestIDs = append(f.getRequestIDs, id)
	return f.getRequestResp, f.getRequestErr
}

func (f *fakeWalletService) ListDeposits(_ context.Context, q wallet.DepositQuery) ([]wallet.Deposit, error) {
	f.listDepositsCalls = append(f.listDepositsCalls, q)
	return f.listDepositsResp, f.listDepositsErr
}

func doJSON(t *testing.T, svc WalletService, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()
	router := newTestRouter(t, svc, fakePinger{})

	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, target, reader)
	req.Header.Set("Content-Type", "application/json")

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	return rec
}

func submittedWithdrawal() wallet.Withdrawal {
	clientOrderID := "abc123"
	binanceID := "binance-1"
	state := wallet.SubmitStateSubmitted
	status := wallet.WithdrawStatusProcessing
	code := 4
	network := "ETH"
	fee := decimal.RequireFromString("0.004")
	applyTime := time.Date(2026, 8, 12, 9, 14, 0, 0, time.UTC)
	createdAt := time.Date(2026, 8, 12, 9, 13, 0, 0, time.UTC)

	return wallet.Withdrawal{
		ClientOrderID:     &clientOrderID,
		BinanceWithdrawID: &binanceID,
		SubmitState:       &state,
		Status:            &status,
		StatusCode:        &code,
		Coin:              "USDT",
		Network:           &network,
		Address:           "0x94df",
		Amount:            decimal.RequireFromString("8.91"),
		TransactionFee:    &fee,
		ApplyTime:         &applyTime,
		CreatedAt:         &createdAt,
	}
}

func TestSubmitWithdrawalReturns201AndTranslatesTheBody(t *testing.T) {
	svc := &fakeWalletService{submitResp: submittedWithdrawal()}

	rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals", `{
	  "coin": "USDT",
	  "network": "ETH",
	  "address": "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
	  "amount": "8.91",
	  "address_tag": "101764890",
	  "client_order_id": "abc123",
	  "name": "treasury",
	  "wallet_type": 1,
	  "transaction_fee_flag": true
	}`)

	require.Equal(t, http.StatusCreated, rec.Code, rec.Body.String())

	require.Len(t, svc.submitCalls, 1)
	sent := svc.submitCalls[0]
	assert.Equal(t, "USDT", sent.Coin)
	assert.Equal(t, "ETH", sent.Network)
	assert.True(t, decimal.RequireFromString("8.91").Equal(sent.Amount))
	assert.Equal(t, "101764890", sent.AddressTag)
	assert.Equal(t, "abc123", sent.ClientOrderID)
	assert.Equal(t, "treasury", sent.Name)
	require.NotNil(t, sent.WalletType)
	assert.Equal(t, 1, *sent.WalletType)
	require.NotNil(t, sent.TransactionFeeFlag)
	assert.True(t, *sent.TransactionFeeFlag)

	var body withdrawalResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "8.91", body.Amount, "the amount is a string, never a JSON number")
	require.NotNil(t, body.TransactionFee)
	assert.Equal(t, "0.004", *body.TransactionFee)
	require.NotNil(t, body.ApplyTime)
	assert.Equal(t, "2026-08-12T09:14:00Z", *body.ApplyTime, "times are RFC3339 UTC")
	require.NotNil(t, body.SubmitState)
	assert.Equal(t, "submitted", *body.SubmitState)
	require.NotNil(t, body.Status)
	assert.Equal(t, "processing", *body.Status)
}

func TestSubmitWithdrawalRejectsMissingFields(t *testing.T) {
	tests := []struct {
		name string
		body string
	}{
		{"no coin", `{"network":"ETH","address":"0xa","amount":"1"}`},
		{"no network", `{"coin":"USDT","address":"0xa","amount":"1"}`},
		{"no address", `{"coin":"USDT","network":"ETH","amount":"1"}`},
		{"no amount", `{"coin":"USDT","network":"ETH","address":"0xa"}`},
		{"empty body", `{}`},
		{"malformed json", `{"coin":`},
		{"wallet type out of range", `{"coin":"USDT","network":"ETH","address":"0xa","amount":"1","wallet_type":2}`},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeWalletService{}

			rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals", tc.body)

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "invalid_request")
			assert.Empty(t, svc.submitCalls, "an invalid body must not reach the service")
		})
	}
}

func TestSubmitWithdrawalRejectsNonNumericAmount(t *testing.T) {
	for _, amount := range []string{`"abc"`, `"1.2.3"`, `""`} {
		svc := &fakeWalletService{}
		body := fmt.Sprintf(`{"coin":"USDT","network":"ETH","address":"0xa","amount":%s}`, amount)

		rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals", body)

		require.Equal(t, http.StatusBadRequest, rec.Code, "amount %s", amount)
		assert.Empty(t, svc.submitCalls)
	}
}

// A JSON number for amount is rejected rather than silently coerced, because
// float parsing is exactly the precision loss this API is designed to avoid.
func TestSubmitWithdrawalRejectsNumericAmount(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals",
		`{"coin":"USDT","network":"ETH","address":"0xa","amount":8.91}`)

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.submitCalls)
}

func TestSubmitWithdrawalMapsServiceErrors(t *testing.T) {
	tests := []struct {
		name       string
		err        error
		wantStatus int
		wantCode   string
	}{
		{"duplicate", fmt.Errorf("%w: abc", wallet.ErrDuplicateClientOrderID), http.StatusConflict, "duplicate_client_order_id"},
		{"validation", wallet.ValidationError{Field: "amount", Message: "must be greater than zero"}, http.StatusBadRequest, "invalid_request"},
		{"binance rejection", &binance.APIError{HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected}, http.StatusUnprocessableEntity, "upstream_rejected"},
		{"timeout", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "deadline exceeded"}, http.StatusGatewayTimeout, "upstream_timeout"},
		{"binance 5xx", &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer}, http.StatusBadGateway, "upstream_error"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeWalletService{submitErr: tc.err}

			rec := doJSON(t, svc, http.MethodPost, "/v1/withdrawals",
				`{"coin":"USDT","network":"ETH","address":"0xa","amount":"1"}`)

			assert.Equal(t, tc.wantStatus, rec.Code)
			assert.Contains(t, rec.Body.String(), tc.wantCode)
		})
	}
}

func TestListWithdrawalsTranslatesQueryParameters(t *testing.T) {
	svc := &fakeWalletService{listWithdrawalsResp: []wallet.Withdrawal{submittedWithdrawal()}}

	rec := doJSON(t, svc, http.MethodGet,
		"/v1/withdrawals?coin=usdt&status=completed&client_order_id=abc123"+
			"&start_time=2026-08-10T00:00:00Z&end_time=2026-08-12T00:00:00Z&offset=10&limit=50", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Len(t, svc.listWithdrawalsCalls, 1)
	q := svc.listWithdrawalsCalls[0]
	assert.Equal(t, "usdt", q.Coin, "normalisation is the domain's job, not the handler's")
	require.NotNil(t, q.Status)
	assert.Equal(t, wallet.WithdrawStatusCompleted, *q.Status)
	assert.Equal(t, "abc123", q.ClientOrderID)
	require.NotNil(t, q.StartTime)
	assert.Equal(t, time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC), q.StartTime.UTC())
	require.NotNil(t, q.EndTime)
	assert.Equal(t, 10, q.Offset)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 50, *q.Limit)

	var body struct {
		Items  []withdrawalResponse `json:"items"`
		Offset int                  `json:"offset"`
		Limit  int                  `json:"limit"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Len(t, body.Items, 1)
	assert.Equal(t, 10, body.Offset)
	assert.Equal(t, 50, body.Limit)
}

func TestListWithdrawalsWithNoParameters(t *testing.T) {
	svc := &fakeWalletService{listWithdrawalsResp: []wallet.Withdrawal{}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals", "")

	require.Equal(t, http.StatusOK, rec.Code)

	q := svc.listWithdrawalsCalls[0]
	assert.Nil(t, q.Status)
	assert.Nil(t, q.StartTime)
	assert.Nil(t, q.EndTime)
	assert.Nil(t, q.Limit)
	assert.Equal(t, 0, q.Offset)

	// An empty result is an empty array, never null: callers should not need to
	// handle both.
	assert.Contains(t, rec.Body.String(), `"items":[]`)
}

func TestListWithdrawalsRejectsMalformedParameters(t *testing.T) {
	tests := []struct {
		name  string
		query string
	}{
		{"bad time format", "start_time=2026-08-10&end_time=2026-08-12T00:00:00Z"},
		{"unix millis instead of rfc3339", "start_time=1700000000000&end_time=1700086400000"},
		{"non numeric offset", "offset=abc"},
		{"non numeric limit", "limit=many"},
		{"unknown status", "status=teleported"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			svc := &fakeWalletService{}

			rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals?"+tc.query, "")

			require.Equal(t, http.StatusBadRequest, rec.Code, rec.Body.String())
			assert.Contains(t, rec.Body.String(), "invalid_request")
			assert.Empty(t, svc.listWithdrawalsCalls)
		})
	}
}

func TestGetWithdrawal(t *testing.T) {
	svc := &fakeWalletService{getWithdrawalResp: submittedWithdrawal()}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals/binance-1", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"binance-1"}, svc.getWithdrawalIDs)

	var body withdrawalResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.NotNil(t, body.BinanceWithdrawID)
	assert.Equal(t, "binance-1", *body.BinanceWithdrawID)
}

func TestGetWithdrawalReturns404(t *testing.T) {
	svc := &fakeWalletService{getWithdrawalErr: fmt.Errorf("%w: nope", wallet.ErrNotFound)}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawals/nope", "")

	assert.Equal(t, http.StatusNotFound, rec.Code)
	assert.Contains(t, rec.Body.String(), "not_found")
}

func TestListWithdrawalRequestsTranslatesSubmitState(t *testing.T) {
	svc := &fakeWalletService{listRequestsResp: []wallet.Withdrawal{submittedWithdrawal()}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests?submit_state=pending&coin=USDT&limit=5", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	q := svc.listRequestsCalls[0]
	require.NotNil(t, q.SubmitState)
	assert.Equal(t, wallet.SubmitStatePending, *q.SubmitState)
	assert.Equal(t, "USDT", q.Coin)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 5, *q.Limit)
}

func TestListWithdrawalRequestsRejectsUnknownSubmitState(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests?submit_state=teleported", "")

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.listRequestsCalls)
}

// The response shape that matters after a timeout: pending, with a null status.
func TestGetWithdrawalRequestRendersPendingAsNullStatus(t *testing.T) {
	clientOrderID := "abc123"
	state := wallet.SubmitStatePending
	network := "ETH"
	createdAt := time.Date(2026, 8, 12, 9, 13, 0, 0, time.UTC)

	svc := &fakeWalletService{getRequestResp: wallet.Withdrawal{
		ClientOrderID: &clientOrderID,
		SubmitState:   &state,
		Coin:          "USDT",
		Network:       &network,
		Address:       "0x94df",
		Amount:        decimal.RequireFromString("8.91"),
		CreatedAt:     &createdAt,
	}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests/abc123", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"abc123"}, svc.getRequestIDs)

	var body map[string]any
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))

	assert.Equal(t, "pending", body["submit_state"])
	assert.Nil(t, body["status"], "a null status is the explicit outcome-unknown signal")
	assert.Nil(t, body["binance_withdraw_id"])
	assert.Contains(t, rec.Body.String(), `"status":null`, "the field is present and null, not omitted")
}

func TestGetWithdrawalRequestReturns404(t *testing.T) {
	svc := &fakeWalletService{getRequestErr: fmt.Errorf("%w: nope", wallet.ErrNotFound)}

	rec := doJSON(t, svc, http.MethodGet, "/v1/withdrawal-requests/nope", "")

	assert.Equal(t, http.StatusNotFound, rec.Code)
}
```

`internal/httpapi/deposit_handler_test.go`:

```go
package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

func TestListDepositsTranslatesAndRenders(t *testing.T) {
	tag := "101764890"
	svc := &fakeWalletService{listDepositsResp: []wallet.Deposit{{
		ID:            "769800519366885376",
		Coin:          "BNB",
		Network:       "BNB",
		Status:        wallet.DepositStatusSuccess,
		StatusCode:    1,
		Address:       "bnb136ns",
		AddressTag:    &tag,
		TxID:          "98A3EA56",
		Amount:        decimal.RequireFromString("0.001"),
		InsertTime:    time.Date(2022, 8, 26, 5, 52, 26, 0, time.UTC),
		ConfirmTimes:  "1/1",
		UnlockConfirm: 0,
		WalletType:    0,
	}}}

	rec := doJSON(t, svc, http.MethodGet,
		"/v1/deposits?coin=bnb&status=success&tx_id=98A3EA56&offset=5&limit=20&include_source=true", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Len(t, svc.listDepositsCalls, 1)
	q := svc.listDepositsCalls[0]
	assert.Equal(t, "bnb", q.Coin)
	require.NotNil(t, q.Status)
	assert.Equal(t, wallet.DepositStatusSuccess, *q.Status)
	assert.Equal(t, "98A3EA56", q.TxID)
	assert.Equal(t, 5, q.Offset)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 20, *q.Limit)
	require.NotNil(t, q.IncludeSource)
	assert.True(t, *q.IncludeSource)

	var body struct {
		Items []depositResponse `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Items, 1)

	dep := body.Items[0]
	assert.Equal(t, "0.001", dep.Amount)
	assert.Equal(t, "success", dep.Status)
	assert.Equal(t, 1, dep.StatusCode)
	require.NotNil(t, dep.InsertTime)
	assert.Equal(t, "2022-08-26T05:52:26Z", *dep.InsertTime)
	require.NotNil(t, dep.AddressTag)
	assert.Equal(t, "101764890", *dep.AddressTag)
}

func TestListDepositsRejectsUnknownStatus(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodGet, "/v1/deposits?status=teleported", "")

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid_request")
	assert.Empty(t, svc.listDepositsCalls)
}

func TestListDepositsRejectsMalformedIncludeSource(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodGet, "/v1/deposits?include_source=perhaps", "")

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.listDepositsCalls)
}

func TestListDepositsReturnsEmptyArray(t *testing.T) {
	svc := &fakeWalletService{listDepositsResp: []wallet.Deposit{}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/deposits", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"items":[]`)
}
```

- [ ] **Step 3: Run it to verify it fails**

Run: `go test ./internal/httpapi/ -v`
Expected: FAIL — every `/v1/*` request returns `404 not_found`, because Task 9's
`registerV1Routes` is still empty.

- [ ] **Step 4: Implement the withdrawal handlers**

Create `internal/httpapi/withdraw_handler.go`:

```go
package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

type withdrawHandler struct{ svc WalletService }

// submit handles POST /v1/withdrawals.
func (h withdrawHandler) submit(c *gin.Context) {
	var req submitWithdrawalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, wallet.ValidationError{Field: "body", Message: err.Error()})
		return
	}

	// A JSON number here would already have lost precision, so amount arrives as
	// a string and is parsed exactly.
	amount, err := parseAmount(req.Amount)
	if err != nil {
		respondError(c, wallet.ValidationError{
			Field:   "amount",
			Message: "must be a decimal string such as \"8.91\"",
		})
		return
	}

	result, err := h.svc.SubmitWithdrawal(c.Request.Context(), wallet.SubmitWithdrawal{
		Coin:               req.Coin,
		Network:            req.Network,
		Address:            req.Address,
		Amount:             amount,
		AddressTag:         req.AddressTag,
		ClientOrderID:      req.ClientOrderID,
		Name:               req.Name,
		WalletType:         req.WalletType,
		TransactionFeeFlag: req.TransactionFeeFlag,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	c.JSON(http.StatusCreated, toWithdrawalResponse(result))
}

// list handles GET /v1/withdrawals.
func (h withdrawHandler) list(c *gin.Context) {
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

	var status *wallet.WithdrawStatus
	if raw := c.Query("status"); raw != "" {
		parsed := wallet.WithdrawStatus(raw)
		if _, ok := wallet.WithdrawStatusToCode(parsed); !ok {
			respondError(c, wallet.ValidationError{
				Field:   "status",
				Message: "must be one of email_sent, cancelled, awaiting_approval, rejected, processing, failure, completed",
			})
			return
		}
		status = &parsed
	}

	results, err := h.svc.ListWithdrawals(c.Request.Context(), wallet.WithdrawalQuery{
		Coin:          c.Query("coin"),
		ClientOrderID: c.Query("client_order_id"),
		Status:        status,
		StartTime:     start,
		EndTime:       end,
		Offset:        offset,
		Limit:         limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toWithdrawalResponse, offset, limit)
}

// get handles GET /v1/withdrawals/:id, where :id is Binance's withdrawal id.
func (h withdrawHandler) get(c *gin.Context) {
	result, err := h.svc.GetWithdrawal(c.Request.Context(), c.Param("id"))
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, toWithdrawalResponse(result))
}

// listRequests handles GET /v1/withdrawal-requests, our own submission records.
func (h withdrawHandler) listRequests(c *gin.Context) {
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

	var submitState *wallet.SubmitState
	if raw := c.Query("submit_state"); raw != "" {
		parsed := wallet.SubmitState(raw)
		switch parsed {
		case wallet.SubmitStatePending, wallet.SubmitStateSubmitted, wallet.SubmitStateFailed:
			submitState = &parsed
		default:
			respondError(c, wallet.ValidationError{
				Field:   "submit_state",
				Message: "must be pending, submitted, or failed",
			})
			return
		}
	}

	results, err := h.svc.ListWithdrawalRequests(c.Request.Context(), wallet.WithdrawalRequestQuery{
		Coin:        c.Query("coin"),
		SubmitState: submitState,
		StartTime:   start,
		EndTime:     end,
		Offset:      offset,
		Limit:       limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toWithdrawalResponse, offset, limit)
}

// getRequest handles GET /v1/withdrawal-requests/:client_order_id.
func (h withdrawHandler) getRequest(c *gin.Context) {
	result, err := h.svc.GetWithdrawalRequest(c.Request.Context(), c.Param("client_order_id"))
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, toWithdrawalResponse(result))
}

// parsePaging reads offset and limit. Range checking belongs to the domain; this
// only rejects values that are not numbers at all.
func parsePaging(c *gin.Context) (offset int, limit *int, err error) {
	if raw := c.Query("offset"); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return 0, nil, wallet.ValidationError{Field: "offset", Message: "must be an integer"}
		}
		offset = parsed
	}
	if raw := c.Query("limit"); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return 0, nil, wallet.ValidationError{Field: "limit", Message: "must be an integer"}
		}
		limit = &parsed
	}
	return offset, limit, nil
}

// parseWindow reads start_time and end_time as RFC3339. Whether both must be
// present is the domain's rule, not this function's.
func parseWindow(c *gin.Context) (start, end *time.Time, err error) {
	if start, err = parseRFC3339Query(c, "start_time"); err != nil {
		return nil, nil, err
	}
	if end, err = parseRFC3339Query(c, "end_time"); err != nil {
		return nil, nil, err
	}
	return start, end, nil
}

func parseRFC3339Query(c *gin.Context, name string) (*time.Time, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, wallet.ValidationError{
			Field:   name,
			Message: "must be an RFC3339 timestamp such as 2026-08-12T09:14:00Z",
		}
	}
	utc := parsed.UTC()
	return &utc, nil
}

// respondList renders a collection through its wire mapper. The slice is built
// with a non-nil backing array so an empty result marshals as [] and not null.
func respondList[T any, R any](c *gin.Context, items []T, convert func(T) R, offset int, limit *int) {
	rendered := make([]R, 0, len(items))
	for _, item := range items {
		rendered = append(rendered, convert(item))
	}

	effectiveLimit := wallet.DefaultLimit
	if limit != nil {
		effectiveLimit = *limit
	}

	c.JSON(http.StatusOK, listResponse{Items: rendered, Offset: offset, Limit: effectiveLimit})
}
```

- [ ] **Step 5: Implement the deposit handler**

Create `internal/httpapi/deposit_handler.go`:

```go
package httpapi

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

type depositHandler struct{ svc WalletService }

// list handles GET /v1/deposits.
func (h depositHandler) list(c *gin.Context) {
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

	var status *wallet.DepositStatus
	if raw := c.Query("status"); raw != "" {
		parsed := wallet.DepositStatus(raw)
		if _, ok := wallet.DepositStatusToCode(parsed); !ok {
			respondError(c, wallet.ValidationError{
				Field:   "status",
				Message: "must be one of pending, success, rejected, credited_cannot_withdraw, wrong_deposit, awaiting_user_confirm",
			})
			return
		}
		status = &parsed
	}

	var includeSource *bool
	if raw := c.Query("include_source"); raw != "" {
		parsed, convErr := strconv.ParseBool(raw)
		if convErr != nil {
			respondError(c, wallet.ValidationError{Field: "include_source", Message: "must be true or false"})
			return
		}
		includeSource = &parsed
	}

	results, err := h.svc.ListDeposits(c.Request.Context(), wallet.DepositQuery{
		Coin:          c.Query("coin"),
		TxID:          c.Query("tx_id"),
		Status:        status,
		StartTime:     start,
		EndTime:       end,
		Offset:        offset,
		Limit:         limit,
		IncludeSource: includeSource,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toDepositResponse, offset, limit)
}
```

- [ ] **Step 6: Register the routes**

Replace `internal/httpapi/routes_v1.go` entirely:

```go
package httpapi

import "github.com/gin-gonic/gin"

// registerV1Routes mounts the /v1 API onto the engine.
func registerV1Routes(engine *gin.Engine, svc WalletService) {
	withdrawals := withdrawHandler{svc: svc}
	deposits := depositHandler{svc: svc}

	v1 := engine.Group("/v1")
	{
		v1.POST("/withdrawals", withdrawals.submit)
		v1.GET("/withdrawals", withdrawals.list)
		v1.GET("/withdrawals/:id", withdrawals.get)
		v1.GET("/withdrawal-requests", withdrawals.listRequests)
		v1.GET("/withdrawal-requests/:client_order_id", withdrawals.getRequest)
		v1.GET("/deposits", deposits.list)
	}
}
```

- [ ] **Step 7: Run the package to verify it passes**

Run: `go test ./internal/httpapi/ -v`
Expected: PASS, every test.

If `TestSubmitWithdrawalRejectsNumericAmount` fails, `Amount` is not declared as a `string` in `submitWithdrawalRequest`. Keep it a string; do not accept a number.

- [ ] **Step 8: Run the whole suite**

Run: `go test ./... && go vet ./...`
Expected: PASS with no database and no credentials.

- [ ] **Step 9: Commit**

```bash
git add internal/httpapi/
git commit -m "Add withdrawal and deposit HTTP handlers

Wire types are separate from domain types so amounts render as exact decimal
strings and times as RFC3339 UTC. A JSON number for amount is rejected rather
than coerced, since float parsing is the precision loss this API exists to
avoid. Status filters use the domain's string values in both directions.
Empty collections marshal as [] rather than null, and a pending record
renders status as an explicit null rather than omitting the field."
```

---

### Task 11: Server wiring and graceful shutdown

**Files:**
- Create: `cmd/server/main.go`
- Test: `cmd/server/main_test.go`

**Interfaces:**
- Consumes: `config.Load` (Task 1), `binance.New`/`SyncTime` (Task 2), `postgres.NewPool`/`store.NewWithdrawRepository` (Task 5), `wallet.NewService` (Task 7), `httpapi.NewRouter` (Task 9).
- Produces: the `server` binary. Nothing consumes it.

- [ ] **Step 1: Write the failing test**

`cmd/server/main_test.go`:

```go
package main

import (
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseLogLevel(t *testing.T) {
	tests := []struct {
		raw  string
		want slog.Level
	}{
		{"debug", slog.LevelDebug},
		{"DEBUG", slog.LevelDebug},
		{"info", slog.LevelInfo},
		{"warn", slog.LevelWarn},
		{"error", slog.LevelError},
		{"", slog.LevelInfo},
		{"nonsense", slog.LevelInfo},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, parseLogLevel(tc.raw), "input %q", tc.raw)
	}
}
```

- [ ] **Step 2: Run it to verify it fails**

Run: `go test ./cmd/server/ -v`
Expected: FAIL — `undefined: parseLogLevel`.

- [ ] **Step 3: Write main**

`cmd/server/main.go`:

```go
// Command server runs the Binance trading service HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/config"
	"github.com/infquant/binance-trading-service/internal/httpapi"
	"github.com/infquant/binance-trading-service/internal/store"
	"github.com/infquant/binance-trading-service/internal/store/postgres"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

func main() {
	if err := run(); err != nil {
		// The logger may not exist yet, so report to stderr directly.
		slog.Error("startup failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(cfg.LogLevel),
	}))
	slog.SetDefault(logger)

	// Config.String redacts the API key, secret, and database URL.
	logger.Info("starting binance trading service", slog.String("config", cfg.String()))

	// A startup context, separate from request contexts.
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelStartup()

	pool, err := postgres.NewPool(startupCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	logger.Info("connected to postgres")

	// Argument order is (baseURL, apiKey, apiSecret) -- note that the natural
	// reading order of "key, secret, url" would silently sign with the wrong value.
	binanceClient := binance.New(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceAPISecret,
		binance.WithHTTPClient(&http.Client{Timeout: cfg.BinanceTimeout}),
		binance.WithRecvWindow(cfg.BinanceRecvWindowMS),
	)

	if cfg.BinanceTimeSync {
		if err := binanceClient.SyncTime(startupCtx); err != nil {
			// Not fatal: requests may still succeed if the local clock is close
			// enough. Failing to start over this would be worse than the -1021
			// errors it risks.
			logger.Warn("binance server time sync failed; signed requests will use the local clock",
				slog.String("error", err.Error()))
		} else {
			logger.Info("synced binance server time",
				slog.Int64("offset_ms", binanceClient.TimeOffsetMS()))
		}
	}

	repo := store.NewWithdrawRepository(pool)
	svc := wallet.NewService(binanceClient, repo)

	gin.SetMode(gin.ReleaseMode)
	router := httpapi.NewRouter(svc, pool, logger)

	server := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Shut down on SIGTERM or SIGINT. Draining matters here more than usual: a
	// withdrawal request killed midway is the worst outcome this service can
	// produce.
	shutdownCtx, stopListening := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopListening()

	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("listening", slog.String("addr", server.Addr))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
			return
		}
		serverErrors <- nil
	}()

	select {
	case err := <-serverErrors:
		return err
	case <-shutdownCtx.Done():
		logger.Info("shutdown signal received; draining in-flight requests",
			slog.Duration("grace", cfg.ShutdownTimeout))
	}

	drainCtx, cancelDrain := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelDrain()

	if err := server.Shutdown(drainCtx); err != nil {
		logger.Error("graceful shutdown timed out; some requests were cut off",
			slog.String("error", err.Error()))
		return err
	}

	logger.Info("shutdown complete")
	return nil
}

// parseLogLevel maps LOG_LEVEL onto a slog level, defaulting to info for an
// empty or unrecognised value rather than failing to start.
func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
```

- [ ] **Step 4: Run it to verify it passes**

Run: `go test ./cmd/server/ -v && go build ./cmd/server`
Expected: PASS and a successful build.

- [ ] **Step 5: Verify it fails fast on bad configuration**

Run: `env -u BINANCE_API_KEY go run ./cmd/server`
Expected: exits non-zero within a second, logging `BINANCE_API_KEY is required`. It must not start listening.

- [ ] **Step 6: Commit**

```bash
git add cmd/
git commit -m "Add server entrypoint with graceful shutdown

Wires config, the pgx pool, the Binance client, the domain service, and the
router, then drains in-flight requests on SIGTERM before closing the pool.
A withdrawal cut off midway is the worst outcome this service can produce,
so draining is not best-effort. Clock sync failure warns rather than aborts
startup, and the startup config line goes through Config.String so the API
key, secret, and database URL are redacted."
```

---

### Task 12: Dockerfile, docker-compose, and local stack verification

**Files:**
- Create: `Dockerfile`
- Create: `.dockerignore`
- Create: `docker-compose.yml`

**Interfaces:**
- Consumes: the `server` binary from Task 11, `db/schema.sql` from Task 5.
- Produces: a runnable local stack. Nothing in Go consumes it.

- [ ] **Step 1: Write the Dockerfile**

`Dockerfile`:

```dockerfile
# Build stage.
FROM golang:1.25-alpine AS build

WORKDIR /src

# Download dependencies first so a source-only change reuses this layer.
COPY go.mod go.sum ./
RUN go mod download

COPY . .

# CGO_ENABLED=0 produces a static binary that runs on a distroless base.
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/server ./cmd/server

# Run stage: distroless has no shell and no package manager, which removes most
# of what an attacker could use after a compromise.
FROM gcr.io/distroless/static-debian12:nonroot

COPY --from=build /out/server /server

USER nonroot:nonroot
EXPOSE 8080

ENTRYPOINT ["/server"]
```

`.dockerignore`:

```
.git
.env
bin
docs
*.md
```

- [ ] **Step 2: Write the compose file**

`docker-compose.yml`:

```yaml
services:
  db:
    image: postgres:17-alpine
    environment:
      POSTGRES_USER: binance
      POSTGRES_PASSWORD: binance
      POSTGRES_DB: binance_trading
    ports:
      # Published for local development and integration tests. Do not publish
      # this in a deployed environment.
      - "5432:5432"
    volumes:
      - db-data:/var/lib/postgresql/data
      # Runs on first start against an empty volume only. Later schema changes
      # need `make db-apply`.
      - ./db/schema.sql:/docker-entrypoint-initdb.d/01-schema.sql:ro
    healthcheck:
      test: ["CMD-SHELL", "pg_isready -U binance -d binance_trading"]
      interval: 5s
      timeout: 5s
      retries: 10

  app:
    build: .
    depends_on:
      db:
        condition: service_healthy
    environment:
      HTTP_PORT: 8080
      DATABASE_URL: postgres://binance:binance@db:5432/binance_trading?sslmode=disable
      BINANCE_API_KEY: ${BINANCE_API_KEY:?BINANCE_API_KEY must be set}
      BINANCE_API_SECRET: ${BINANCE_API_SECRET:?BINANCE_API_SECRET must be set}
      BINANCE_BASE_URL: ${BINANCE_BASE_URL:-https://api.binance.com}
      BINANCE_RECV_WINDOW_MS: ${BINANCE_RECV_WINDOW_MS:-5000}
      BINANCE_TIMEOUT: ${BINANCE_TIMEOUT:-15s}
      BINANCE_TIME_SYNC: ${BINANCE_TIME_SYNC:-true}
      LOG_LEVEL: ${LOG_LEVEL:-info}
      SHUTDOWN_TIMEOUT: ${SHUTDOWN_TIMEOUT:-10s}
    ports:
      # WARNING: this port can initiate withdrawals and has no application-layer
      # authentication. Never expose it outside the internal network.
      - "8080:8080"
    healthcheck:
      test: ["CMD", "/server", "-healthcheck"]
      interval: 10s
      timeout: 3s
      retries: 3
      start_period: 5s

volumes:
  db-data:
```

The `app` healthcheck cannot use `curl` or `wget`: distroless has neither. Either drop the healthcheck block entirely, or add a `-healthcheck` flag to `cmd/server/main.go` that probes `/healthz` and exits 0 or 1. Take the flag route:

```go
// In main(), before run():
if len(os.Args) > 1 && os.Args[1] == "-healthcheck" {
	os.Exit(healthcheck())
}

// healthcheck probes the local /healthz endpoint. It exists because the
// distroless runtime image has no shell, curl, or wget for docker-compose to use.
func healthcheck() int {
	port := os.Getenv("HTTP_PORT")
	if port == "" {
		port = "8080"
	}

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
```

Add a test for the flag dispatch in `cmd/server/main_test.go`:

```go
func TestHealthcheckFailsWhenNothingIsListening(t *testing.T) {
	t.Setenv("HTTP_PORT", "1") // nothing listens on port 1

	assert.Equal(t, 1, healthcheck())
}
```

- [ ] **Step 3: Verify the image builds**

Run: `docker build -t binance-trading-service:local .`
Expected: build succeeds. Check the image is small: `docker images binance-trading-service:local` should show tens of megabytes, not hundreds.

- [ ] **Step 4: Verify the database starts and applies the schema**

```bash
docker compose up -d db
docker compose exec db psql -U binance -d binance_trading -c '\d withdrawals'
```

Expected: the table exists with the columns from `db/schema.sql`. Then confirm the indexes:

```bash
docker compose exec db psql -U binance -d binance_trading -c '\di withdrawals*'
```

Expected: four indexes plus the primary key.

- [ ] **Step 5: Run the integration tests against it**

```bash
export TEST_DATABASE_URL='postgres://binance:binance@localhost:5432/binance_trading?sslmode=disable'
make test-integration
```

Expected: PASS. This is the first point where Task 5's tests run against the real schema file rather than a hand-applied one — a failure here means `db/schema.sql` and the sqlc queries disagree.

- [ ] **Step 6: Verify the full stack**

```bash
docker compose up -d
docker compose ps            # app should become healthy
curl -fsS localhost:8080/healthz
curl -fsS localhost:8080/readyz
curl -fsS 'localhost:8080/v1/deposits?limit=5'
```

Expected: `/healthz` and `/readyz` return `{"status":"ok"}`. `/v1/deposits` returns an items envelope if the credentials are valid, or a `502`/`upstream_error` envelope if not — either proves the wiring, since both are structured responses from our own error mapping rather than a crash.

Verify graceful shutdown drains rather than kills:

```bash
docker compose stop app     # default SIGTERM
docker compose logs app | tail -20
```

Expected: log lines `shutdown signal received; draining in-flight requests` followed by `shutdown complete`.

- [ ] **Step 7: Verify idempotent schema re-application**

```bash
make db-apply DATABASE_URL="$TEST_DATABASE_URL"
```

Expected: succeeds with no error against the already-populated database. If it fails, `db/schema.sql` is not idempotent, which breaks the documented change workflow.

- [ ] **Step 8: Tear down and commit**

```bash
docker compose down
git add Dockerfile .dockerignore docker-compose.yml cmd/
git commit -m "Add Dockerfile and local docker-compose stack

Multi-stage build producing a static binary on a distroless nonroot base.
Compose brings up Postgres with schema.sql mounted into the init directory
and gates the app on a database healthcheck. The app healthcheck uses a
-healthcheck flag on the binary because distroless has no shell, curl, or
wget. The published app port is commented as internal-only, since it can
initiate withdrawals and has no application-layer authentication."
```

---

### Task 13: README and CLAUDE.md

**Files:**
- Create: `README.md`
- Create: `CLAUDE.md`

**Interfaces:**
- Consumes: everything. Documents the finished service.
- Produces: nothing consumed by code.

- [ ] **Step 1: Write README.md**

````markdown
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
| 500 | `internal_error` | A fault in this service; detail is logged, not returned |

A Binance auth failure becomes `502`, not `401`: a misconfigured API key is an
operator problem, not the caller's fault.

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
  permissions all work, while an auth error (-1022, -2015) means the integration
  is genuinely broken.

**Never modify `internal/binance/live_test.go` to send a withdrawal that could
succeed.**

If the live withdraw test fails on the `-2015` assertion, the API key lacks the
withdrawal permission or the calling IP is not on its allowlist. That is a real
finding about the deployment, not a test defect.

## Security

- **No application-layer authentication.** Anyone who can reach the port can
  initiate a withdrawal. Deployment must guarantee network isolation. The
  middleware chain in `internal/httpapi/router.go` is where an API-key or mTLS
  layer would be inserted.
- Credentials are never logged. Internal error detail is logged but never
  returned, so a connection string cannot leak into a response.
- POST parameters travel in a form body, not a query string, so a withdrawal's
  destination address and amount never reach a proxy or web-server access log.
- Withdrawal coin, network, amount, and address **are** logged: this is an
  internal service, and the audit value outweighs the concealment.

## Operational notes

- **Clock drift.** Binance rejects signed requests whose timestamp falls outside
  `recvWindow` (error -1021). The client probes Binance's server time once at
  startup and applies the offset. If sync fails, startup continues with a warning.
  Persistent -1021 errors mean the host clock has drifted since startup — restart
  the container or fix NTP.
- **Rate limits.** There is no proactive client-side limiter. The relevant weights
  (UID 900 for withdraw, UID 18000 for history) sit far above expected traffic.
  Binance's 429 (rate limit) and 418 (IP ban) both classify as the same
  `ErrKindRateLimit` and surface identically as `429 rate_limited`, with
  `Retry-After` propagated when Binance sends it. The service does **not**
  distinguish a ban from an ordinary rate limit. A token bucket, and surfacing
  418 distinctly, are documented future extension points.
- **Retries.** Read endpoints retry transient failures with exponential backoff.
  **The withdraw endpoint is never retried** — see below.

## Known extension points

- Client-side rate limiter in `internal/binance/client.go`
- Multi-account support: the `account_id` column and the credential seam already
  exist, so neither the schema nor the domain interfaces need changing
- Background status polling, if a caller ever needs push-style updates rather
  than polling this service
- API-key or mTLS authentication middleware
````

- [ ] **Step 2: Write CLAUDE.md**

````markdown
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
4. Register the route in `NewRouter`.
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
| A Binance `401` is returned to the caller as `502` | A bad API key is an operator problem, not the caller's fault. |
| Reads are split across `/v1/withdrawals` and `/v1/withdrawal-requests` | A timed-out submission has no Binance id, so it is invisible to the exchange view. Both id forms are 32-char hex, so one path cannot serve both. |
| Enrichment failures are swallowed | Enrichment is additive. During a Binance outage, our own records are exactly what a reconciliation caller needs. |
| `limit` defaults to 100 while Binance allows 1000 | A caller that forgets to paginate should not pull a thousand records. |
| `network` is required although Binance treats it as optional | Letting Binance pick a default chain can send funds down the wrong network. |
````

- [ ] **Step 3: Verify every documented command works**

Run each command in the README's Testing section and confirm the behaviour matches
what is written. Correct the documentation rather than the reader's expectations if
anything differs.

Run: `make test && make lint`
Expected: PASS.

- [ ] **Step 4: Verify the documented curl examples**

With the stack up (`docker compose up -d`), run each `curl` from the README. Every
one must return either the documented success shape or a documented error envelope.

- [ ] **Step 5: Commit**

```bash
git add README.md CLAUDE.md
git commit -m "Add README and CLAUDE.md

README covers the quickstart, configuration, the full API with curl examples,
status semantics, and a dedicated section on recovering from a timed-out
withdrawal. CLAUDE.md records the rules that are easy to break by accident:
never retry the withdraw endpoint, never use a float for money, and preserve
the pending state that means the outcome is unknown. It also lists the things
that look like bugs but are deliberate, so a future reader does not tidy them
away."
```

---

## Plan Self-Review

Checked against the spec. Findings, all resolved inline above:

**Spec coverage** — every spec section maps to a task:

| Spec section | Task |
|---|---|
| §2 Decisions, §2.1 trade-offs | Recorded in Global Constraints, documented in Task 13 |
| §3 Binance API facts | Tasks 2, 3 (parameters, constraints, status tables) |
| §3.4 Status codes with `unknown` fallback | Task 6 |
| §3.5 No testnet for `/sapi/*` | Task 4 |
| §4 Architecture, §4.1 extension points | File Structure table; Tasks 1-11; documented in Task 13 |
| §5 HTTP API, §5.1 two resources | Tasks 9, 10 |
| §5.2 `POST` body, network required | Task 10 |
| §5.3 Query parameters, validation, defaults | Tasks 6 (rules), 10 (parsing) |
| §5.4 Withdrawal representation, field provenance | Tasks 8 (assembly), 10 (wire form) |
| §5.5 Error envelope | Task 9 |
| §6 Binance client: signing, retry, clock skew, classification, rate limits | Task 2 |
| §7 Database, §7.1 write-then-call, §7.2 schema management | Tasks 5, 7, 12 |
| §8 Testing, all five layers | Tasks 1-10 (unit), 4 (live), 5 (integration) |
| §9 Deployment and configuration | Tasks 1 (config), 11 (shutdown), 12 (containers) |
| §10 Documentation | Task 13 |

**Placeholder scan** — three real defects found and fixed:

- Task 7 originally had the implementer write a broken test and repair it in a
  later step. The test is now correct as written and the fixup step is gone.
- Task 8 contained an empty placeholder test function and a hand-rolled integer
  formatter. Both removed.
- Task 9's `router.go` originally referenced handlers that Task 10 creates. Rather
  than have Task 9 write fake handler bodies that a reviewer would rightly flag as
  stubs, the two tasks now meet at an empty `registerV1Routes` seam in
  `routes_v1.go`: Task 9 ships health endpoints only and `/v1/*` legitimately
  falls through to `NoRoute`; Task 10 fills the seam in. The tree compiles and
  every test passes at each commit, with no placeholder logic at any point.

**Type consistency** — verified across task boundaries:

- `binance.New(baseURL, apiKey, apiSecret, opts...)` — argument order is stated in
  Task 2 and Task 11 flags it explicitly, because the natural reading order
  (key, secret, url) is wrong.
- `WithdrawApply` returns `WithdrawResponse` by value, matching `wallet.CapitalClient`.
- `store.Record.Amount` is `decimal.Decimal`; `gen.CreateWithdrawalParams.Amount` is
  `pgtype.Numeric`; `gen.*Row.Amount` is `string`. All three verified against real
  `sqlc generate` output before writing the plan.
- `MaxIDListSize` (45) is defined once in Task 3 and consumed by Task 8's batching.
- `wallet.DefaultLimit` is used by both Task 6's validation and Task 10's
  `respondList`.

**Scope** — one service, one plan. No decomposition needed.

**Verified before writing, not assumed:**

- The HMAC test vector in Task 2 is Binance's own documented example, computed and
  confirmed.
- `sqlc` parses the real schema including the partial unique index and the CHECK
  constraint; `= ANY(@ids::text[])` generates `[]string`.
- `pgtype.NumericCodec.PlanEncode` accepts only `NumericValuer`/`Float64Valuer`/
  `Int64Valuer`, so binding a Go `string` to a numeric column **fails**. This is why
  Task 5 uses `(*pgtype.Numeric).Scan(string)` instead — checked in the pgx source.
- Library versions pinned in Global Constraints are the current releases.

**One thing deliberately left out:** Task 12's `app` healthcheck needs a
`-healthcheck` flag on the binary because the distroless image has no shell, curl,
or wget. The plan adds the flag rather than silently shipping a healthcheck that
can never pass.
