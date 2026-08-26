package trade

import (
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func decP(s string) *decimal.Decimal {
	d := dec(s)
	return &d
}

func allowlist(symbols ...string) map[string]bool {
	out := map[string]bool{}
	for _, s := range symbols {
		out[s] = true
	}
	return out
}

// marketOrder returns a valid market order, so each test can invalidate exactly
// one thing.
func marketOrder() PlaceOrder {
	return PlaceOrder{
		Symbol:        "BTCUSDT",
		Side:          SideBuy,
		Type:          OrderTypeMarket,
		QuoteOrderQty: decP("100"),
	}
}

func TestValidatePlaceOrderAcceptsBothQuantityModes(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	byQuote := marketOrder()
	require.NoError(t, validatePlaceOrder(byQuote, allowed))

	byQuantity := marketOrder()
	byQuantity.QuoteOrderQty = nil
	byQuantity.Quantity = decP("0.001")
	require.NoError(t, validatePlaceOrder(byQuantity, allowed))
}

func TestValidatePlaceOrderRequiresExactlyOneQuantityMode(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	both := marketOrder()
	both.Quantity = decP("0.001")
	err := validatePlaceOrder(both, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "not both")

	neither := marketOrder()
	neither.QuoteOrderQty = nil
	err = validatePlaceOrder(neither, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "one of")
}

func TestValidatePlaceOrderRejectsNonPositiveAmounts(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	// The two checks in validateMarketFields are independent, so both must be able
	// to reject on their own. All four combinations are tested: each field is
	// tested both zero and negative.

	zero := marketOrder()
	zero.QuoteOrderQty = decP("0")
	assert.ErrorIs(t, validatePlaceOrder(zero, allowed), ErrInvalidRequest)

	negative := marketOrder()
	negative.QuoteOrderQty = nil
	negative.Quantity = decP("-1")
	assert.ErrorIs(t, validatePlaceOrder(negative, allowed), ErrInvalidRequest)

	zeroQuantity := marketOrder()
	zeroQuantity.QuoteOrderQty = nil
	zeroQuantity.Quantity = decP("0")
	assert.ErrorIs(t, validatePlaceOrder(zeroQuantity, allowed), ErrInvalidRequest)

	negativeQuote := marketOrder()
	negativeQuote.QuoteOrderQty = decP("-1")
	assert.ErrorIs(t, validatePlaceOrder(negativeQuote, allowed), ErrInvalidRequest)
}

func TestValidatePlaceOrderEnforcesSymbolAllowlist(t *testing.T) {
	order := marketOrder()
	order.Symbol = "DOGEUSDT"

	err := validatePlaceOrder(order, allowlist("BTCUSDT", "ETHUSDT"))

	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "symbol")
	// The message names what is permitted, so an operator can see the guard
	// worked rather than suspecting a Binance problem.
	assert.Contains(t, err.Error(), "BTCUSDT")
}

func TestValidatePlaceOrderMatchesAllowlistCaseInsensitively(t *testing.T) {
	order := marketOrder()
	order.Symbol = "btcusdt"

	assert.NoError(t, validatePlaceOrder(order, allowlist("BTCUSDT")))

	// The HTTP layer does not trim, so the domain must. Trim is pinned by this case.
	trimmed := marketOrder()
	trimmed.Symbol = " btcusdt "

	assert.NoError(t, validatePlaceOrder(trimmed, allowlist("BTCUSDT")))
}

func TestValidatePlaceOrderRejectsUnknownSideAndType(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	badSide := marketOrder()
	badSide.Side = Side("SIDEWAYS")
	err := validatePlaceOrder(badSide, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "side")

	badType := marketOrder()
	badType.Type = OrderType("STOP_LOSS")
	err = validatePlaceOrder(badType, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "type")
}

// Enabling limit orders means changing this test's expectation and the branch it
// covers -- nothing else in the codebase.
func TestValidatePlaceOrderRejectsLimitForNow(t *testing.T) {
	order := marketOrder()
	order.Type = OrderTypeLimit
	order.QuoteOrderQty = nil
	order.Quantity = decP("0.001")
	order.Price = decP("40000")
	tif := TimeInForceGTC
	order.TimeInForce = &tif

	err := validatePlaceOrder(order, allowlist("BTCUSDT"))

	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "type")
}

func TestValidatePlaceOrderRejectsLimitFieldsOnMarketOrder(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	withPrice := marketOrder()
	withPrice.Price = decP("40000")
	err := validatePlaceOrder(withPrice, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "price")

	withTIF := marketOrder()
	tif := TimeInForceGTC
	withTIF.TimeInForce = &tif
	err = validatePlaceOrder(withTIF, allowed)
	require.ErrorIs(t, err, ErrInvalidRequest)
	assert.Contains(t, err.Error(), "time_in_force")
}

func TestValidatePlaceOrderChecksClientOrderID(t *testing.T) {
	allowed := allowlist("BTCUSDT")

	tooLong := marketOrder()
	tooLong.ClientOrderID = strings.Repeat("a", maxClientOrderIDLen+1)
	assert.ErrorIs(t, validatePlaceOrder(tooLong, allowed), ErrInvalidRequest)

	unsafe := marketOrder()
	unsafe.ClientOrderID = "has space"
	assert.ErrorIs(t, validatePlaceOrder(unsafe, allowed), ErrInvalidRequest)

	fine := marketOrder()
	fine.ClientOrderID = "order_1-ABC"
	assert.NoError(t, validatePlaceOrder(fine, allowed))
}

func TestValidateWindowRequiresBothBounds(t *testing.T) {
	now := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)
	later := now.Add(time.Hour)

	assert.NoError(t, validateWindow(nil, nil, MaxWindowDays))
	assert.NoError(t, validateWindow(&now, &later, MaxWindowDays))
	assert.ErrorIs(t, validateWindow(&now, nil, MaxWindowDays), ErrInvalidRequest)
	assert.ErrorIs(t, validateWindow(nil, &later, MaxWindowDays), ErrInvalidRequest)
	assert.ErrorIs(t, validateWindow(&later, &now, MaxWindowDays), ErrInvalidRequest)

	tooWide := now.AddDate(0, 0, MaxWindowDays+1)
	assert.ErrorIs(t, validateWindow(&now, &tooWide, MaxWindowDays), ErrInvalidRequest)
}

func TestValidatePaging(t *testing.T) {
	limit, err := validatePaging(0, nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultLimit, limit)

	twenty := 20
	limit, err = validatePaging(5, &twenty)
	require.NoError(t, err)
	assert.Equal(t, 20, limit)

	zero := 0
	_, err = validatePaging(0, &zero)
	assert.ErrorIs(t, err, ErrInvalidRequest)

	tooBig := MaxLimit + 1
	_, err = validatePaging(0, &tooBig)
	assert.ErrorIs(t, err, ErrInvalidRequest)

	_, err = validatePaging(-1, nil)
	assert.ErrorIs(t, err, ErrInvalidRequest)
}
