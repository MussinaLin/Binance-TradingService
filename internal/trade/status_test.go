package trade_test

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/infquant/binance-trading-service/internal/trade"
)

func TestOrderStatusFromBinanceMapsDocumentedValues(t *testing.T) {
	cases := map[string]trade.OrderStatus{
		"NEW":              trade.OrderStatusNew,
		"PENDING_NEW":      trade.OrderStatusPendingNew,
		"PARTIALLY_FILLED": trade.OrderStatusPartiallyFilled,
		"FILLED":           trade.OrderStatusFilled,
		"CANCELED":         trade.OrderStatusCanceled,
		"PENDING_CANCEL":   trade.OrderStatusPendingCancel,
		"REJECTED":         trade.OrderStatusRejected,
		"EXPIRED":          trade.OrderStatusExpired,
		"EXPIRED_IN_MATCH": trade.OrderStatusExpiredInMatch,
	}
	for raw, want := range cases {
		assert.Equal(t, want, trade.OrderStatusFromBinance(raw), raw)
	}
}

func TestOrderStatusFromBinanceFallsBackToUnknown(t *testing.T) {
	// Binance does not promise its status list is closed. An undocumented value
	// must degrade, never fail a request. The raw string is preserved by the
	// caller, not discarded here.
	assert.Equal(t, trade.OrderStatusUnknown, trade.OrderStatusFromBinance("SOMETHING_NEW"))
	assert.Equal(t, trade.OrderStatusUnknown, trade.OrderStatusFromBinance(""))
}

func TestOrderStatusToBinanceRejectsUnknown(t *testing.T) {
	raw, ok := trade.OrderStatusToBinance(trade.OrderStatusFilled)
	assert.True(t, ok)
	assert.Equal(t, "FILLED", raw)

	// unknown has no Binance value, so it cannot be used as a query filter.
	_, ok = trade.OrderStatusToBinance(trade.OrderStatusUnknown)
	assert.False(t, ok)

	_, ok = trade.OrderStatusToBinance(trade.OrderStatus("nonsense"))
	assert.False(t, ok)
}

func TestAveragePrice(t *testing.T) {
	order := trade.Order{
		ExecutedQty:        decPtrT("0.00231"),
		CumulativeQuoteQty: decPtrT("99.98"),
	}
	avg := order.AveragePrice()
	if assert.NotNil(t, avg) {
		// 99.98 / 0.00231, to the fixed scale AveragePrice documents.
		assert.Equal(t, "43281.385281385281385281", avg.String())
	}

	// No execution means no average price -- not zero, which would read as a
	// price of zero.
	assert.Nil(t, trade.Order{ExecutedQty: decPtrT("0"), CumulativeQuoteQty: decPtrT("0")}.AveragePrice())
	assert.Nil(t, trade.Order{}.AveragePrice())

	// Each of the next two isolates one nil guard as the deciding clause: with
	// only one field set, AveragePrice must still return nil rather than call
	// DivRound with a nil operand. Dropping either guard fails one of these
	// tests instead of shipping a nil-pointer panic.

	// ExecutedQty present and non-zero, CumulativeQuoteQty absent. This is the
	// case that pins the second nil guard: without it, DivRound would be called
	// on a nil pointer and panic.
	assert.Nil(t, trade.Order{ExecutedQty: decPtrT("0.001")}.AveragePrice())

	// The mirror: CumulativeQuoteQty present, ExecutedQty absent.
	assert.Nil(t, trade.Order{CumulativeQuoteQty: decPtrT("10")}.AveragePrice())
}
