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
    -- Deliberately unconstrained, for the same reason as order_type above:
    -- GTC/IOC/FOK is Binance's set, not ours, and this file has no
    -- migrations, so a CHECK here would turn every future value into a
    -- documented manual step. The domain validates it instead.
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
