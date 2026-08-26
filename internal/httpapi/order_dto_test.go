package httpapi

import (
	"errors"
	"net/http"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/trade"
)

func TestToOrderResponseRendersDecimalStringsAndDerivedAverage(t *testing.T) {
	status := trade.OrderStatusFilled
	raw := "FILLED"
	source := trade.StatusSourceSnapshot
	orderID := int64(28)
	transactTime := time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC)

	resp := toOrderResponse(trade.Order{
		ClientOrderID:      "cid-1",
		SubmitState:        trade.SubmitStateSubmitted,
		CreatedAt:          transactTime,
		Symbol:             "BTCUSDT",
		Side:               trade.SideBuy,
		Type:               trade.OrderTypeMarket,
		QuoteOrderQty:      decPtrH("100"),
		BinanceOrderID:     &orderID,
		Status:             &status,
		StatusRaw:          &raw,
		StatusSource:       &source,
		ExecutedQty:        decPtrH("0.00231"),
		CumulativeQuoteQty: decPtrH("99.98"),
		TransactTime:       &transactTime,
		Fills: []trade.Fill{{
			Price:           mustDec("43281.38"),
			Qty:             mustDec("0.00231"),
			Commission:      mustDec("0.0000999"),
			CommissionAsset: "BNB",
			TradeID:         56,
		}},
	})

	assert.Equal(t, "cid-1", resp.ClientOrderID)
	assert.Equal(t, "submitted", resp.SubmitState)
	require.NotNil(t, resp.BinanceOrderID)
	assert.Equal(t, int64(28), *resp.BinanceOrderID)
	assert.Equal(t, "BTCUSDT", resp.Symbol)
	assert.Equal(t, "BUY", resp.Side)
	assert.Equal(t, "MARKET", resp.Type)

	// Amounts are strings, never JSON numbers.
	assert.Nil(t, resp.Quantity)
	require.NotNil(t, resp.QuoteOrderQty)
	assert.Equal(t, "100", *resp.QuoteOrderQty)
	assert.Nil(t, resp.Price)
	assert.Nil(t, resp.TimeInForce)

	require.NotNil(t, resp.Status)
	assert.Equal(t, "filled", *resp.Status)
	require.NotNil(t, resp.StatusRaw)
	assert.Equal(t, "FILLED", *resp.StatusRaw)
	require.NotNil(t, resp.StatusSource)
	assert.Equal(t, "snapshot", *resp.StatusSource)

	require.NotNil(t, resp.AveragePrice)
	// 99.98 / 0.00231 at averagePriceScale (18), matching
	// internal/trade/status_test.go's TestAveragePrice for the same inputs.
	assert.Equal(t, "43281.385281385281385281", *resp.AveragePrice)

	require.NotNil(t, resp.TransactTime)
	assert.Equal(t, "2026-08-25T04:15:22Z", *resp.TransactTime)

	require.Len(t, resp.Fills, 1)
	assert.Equal(t, "43281.38", resp.Fills[0].Price)
	assert.Equal(t, "BNB", resp.Fills[0].CommissionAsset)
	assert.Equal(t, int64(56), resp.Fills[0].TradeID)
}

func TestToOrderResponseOnPendingOrder(t *testing.T) {
	resp := toOrderResponse(trade.Order{
		ClientOrderID: "cid-timeout",
		SubmitState:   trade.SubmitStatePending,
		CreatedAt:     time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
		Symbol:        "BTCUSDT",
		Side:          trade.SideBuy,
		Type:          trade.OrderTypeMarket,
		QuoteOrderQty: decPtrH("100"),
	})

	// A null status on a pending order means the outcome is unknown, not zero.
	// The trio is null together, and so is the derived average.
	assert.Nil(t, resp.Status)
	assert.Nil(t, resp.StatusRaw)
	assert.Nil(t, resp.StatusSource)
	assert.Nil(t, resp.AveragePrice)
	assert.Nil(t, resp.BinanceOrderID)
	// Never null: an empty collection is [].
	assert.NotNil(t, resp.Fills)
	assert.Empty(t, resp.Fills)
}

func TestStatusForErrorMapsTradeErrors(t *testing.T) {
	status, code := statusForError(trade.ValidationError{Field: "symbol", Message: "nope"})
	assert.Equal(t, http.StatusBadRequest, status)
	assert.Equal(t, "invalid_request", code)

	status, code = statusForError(&trade.DuplicateSubmission{ClientOrderID: "cid-1"})
	assert.Equal(t, http.StatusConflict, status)
	assert.Equal(t, "duplicate_client_order_id", code)

	status, code = statusForError(trade.ErrNotFound)
	assert.Equal(t, http.StatusNotFound, status)
	assert.Equal(t, "not_found", code)
}

func TestStatusForErrorFlagsPlacedButUnrecordedOrder(t *testing.T) {
	orderID := int64(28)
	err := &trade.SubmitFailure{
		ClientOrderID:  "cid-1",
		BinanceOrderID: &orderID,
		Err:            errors.New("connection reset"),
	}

	status, code := statusForError(err)

	// The worst state this service can reach must not fold into internal_error:
	// the caller has to be able to tell "your order was placed, our bookkeeping
	// was not" apart from an ordinary bug.
	assert.Equal(t, http.StatusInternalServerError, status)
	assert.Equal(t, codeOrderPlacedButUnrecorded, code)
}

func TestStatusForErrorOnUnknownOrderOutcome(t *testing.T) {
	err := &trade.SubmitFailure{
		ClientOrderID: "cid-1",
		Err:           &binance.APIError{Kind: binance.ErrKindNetwork},
	}

	status, code := statusForError(err)

	// No order id, so the outcome is genuinely unknown: a gateway timeout, not a
	// bookkeeping failure.
	assert.Equal(t, http.StatusGatewayTimeout, status)
	assert.Equal(t, "upstream_timeout", code)
}

func TestParseOptionalAmount(t *testing.T) {
	empty, err := parseOptionalAmount("quantity", "")
	require.NoError(t, err)
	assert.Nil(t, empty, "an absent amount is nil, not zero")

	parsed, err := parseOptionalAmount("quantity", "0.001")
	require.NoError(t, err)
	require.NotNil(t, parsed)
	assert.Equal(t, "0.001", parsed.String())

	_, err = parseOptionalAmount("quantity", "not-a-number")
	require.ErrorIs(t, err, trade.ErrInvalidRequest)
	assert.Contains(t, err.Error(), "quantity")
}

func mustDec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decPtrH(s string) *decimal.Decimal {
	d := mustDec(s)
	return &d
}
