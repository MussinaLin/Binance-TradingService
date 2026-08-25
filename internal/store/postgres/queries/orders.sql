-- Every SELECT reads the NUMERIC columns with ::text so they arrive in Go as
-- strings and are parsed with decimal.NewFromString. Writes bind pgtype.Numeric
-- built from a decimal string. Neither path involves a float.
--
-- quantity, quote_order_qty, price, executed_qty, and cumulative_quote_qty are
-- nullable, unlike withdrawals.amount, so a plain `col::text` is not enough:
-- sqlc cannot carry a column's nullability through a CAST, and generates a
-- plain (non-pointer) Go string for it, which panics on a NULL scan. The
-- COALESCE(col::text, '')::text form below works around that. See the comment
-- on the first occurrence for why the outer ::text is required.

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
-- The outer ::text is NOT redundant. COALESCE(col::text, '') alone makes sqlc
-- generate interface{}; the extra cast is what pins the field to a Go string.
-- The empty string means SQL NULL, which is unambiguous because a decimal
-- string is never empty. Nullability cannot survive a cast in sqlc, which is
-- why these columns cannot use the plain col::text form the withdrawals
-- queries use -- those columns are NOT NULL.
RETURNING id, account_id, client_order_id, binance_order_id, symbol, side,
          order_type, COALESCE(quantity::text, '')::text AS quantity,
          COALESCE(quote_order_qty::text, '')::text AS quote_order_qty,
          COALESCE(price::text, '')::text AS price,
          time_in_force, submit_state, order_status,
          COALESCE(executed_qty::text, '')::text AS executed_qty,
          COALESCE(cumulative_quote_qty::text, '')::text AS cumulative_quote_qty,
          transact_time,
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
       order_type, COALESCE(quantity::text, '')::text AS quantity,
       COALESCE(quote_order_qty::text, '')::text AS quote_order_qty,
       COALESCE(price::text, '')::text AS price,
       time_in_force, submit_state, order_status,
       COALESCE(executed_qty::text, '')::text AS executed_qty,
       COALESCE(cumulative_quote_qty::text, '')::text AS cumulative_quote_qty,
       transact_time,
       binance_error_code, binance_error_msg, response_payload,
       created_at, updated_at
FROM orders
WHERE client_order_id = @client_order_id;

-- name: ListOrders :many
SELECT id, account_id, client_order_id, binance_order_id, symbol, side,
       order_type, COALESCE(quantity::text, '')::text AS quantity,
       COALESCE(quote_order_qty::text, '')::text AS quote_order_qty,
       COALESCE(price::text, '')::text AS price,
       time_in_force, submit_state, order_status,
       COALESCE(executed_qty::text, '')::text AS executed_qty,
       COALESCE(cumulative_quote_qty::text, '')::text AS cumulative_quote_qty,
       transact_time,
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
