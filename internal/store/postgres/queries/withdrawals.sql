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
