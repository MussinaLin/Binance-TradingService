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
