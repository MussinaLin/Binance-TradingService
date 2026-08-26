//go:build integration

// These tests run against a real PostgreSQL instance, because the behaviour
// under test IS the database's: unique constraints, a partial unique index, and
// NUMERIC precision.
//
// Run with: make test-integration
// Requires: TEST_DATABASE_URL pointing at a database where db/schema.sql has
// been applied.
package store

import (
	"context"
	"testing"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func testOrderRepo(t *testing.T) (*OrderRepository, *pgxpool.Pool) {
	t.Helper()
	_, pool := testRepo(t)
	return NewOrderRepository(pool), pool
}

// uniqueSymbol returns a symbol no other test run can collide with. The orders
// table is never truncated, so a narrow or timestamp-derived value collides
// with rows left behind by earlier runs.
func uniqueSymbol(t *testing.T) string {
	t.Helper()
	return "AAA" + uniqueCoin(t)
}

func decPtr(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}

func TestCreateOrderWritesPendingAndPreservesPrecision(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	clientOrderID := uniqueClientOrderID(t)

	rec, err := repo.Create(ctx, CreateOrderParams{
		AccountID:      "default",
		ClientOrderID:  clientOrderID,
		Symbol:         "BTCUSDT",
		Side:           "BUY",
		OrderType:      "MARKET",
		QuoteOrderQty:  decPtr("100.123456789012345678"),
		RequestPayload: []byte(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)

	assert.Equal(t, "pending", rec.SubmitState)
	assert.Nil(t, rec.BinanceOrderID)
	assert.Nil(t, rec.Quantity)
	require.NotNil(t, rec.QuoteOrderQty)
	// The full 18 decimal places must survive the round trip. A float64 would
	// have lost digits here.
	assert.Equal(t, "100.123456789012345678", rec.QuoteOrderQty.String())
}

// TestCreateOrderWithQuantityLeavesQuoteOrderQtyNil is the mirror of the case
// above: a base-asset quantity is set and quote_order_qty is NULL. This pins
// the COALESCE(col::text, '')::text workaround (see orders.sql) on the other
// of the two mutually-exclusive columns, and confirms the empty string coming
// back from either column is read as nil, not as a real zero amount.
func TestCreateOrderWithQuantityLeavesQuoteOrderQtyNil(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	clientOrderID := uniqueClientOrderID(t)

	rec, err := repo.Create(ctx, CreateOrderParams{
		AccountID:      "default",
		ClientOrderID:  clientOrderID,
		Symbol:         "BTCUSDT",
		Side:           "BUY",
		OrderType:      "MARKET",
		Quantity:       decPtr("0.123456789012345678"),
		RequestPayload: []byte(`{"symbol":"BTCUSDT"}`),
	})
	require.NoError(t, err)

	assert.Equal(t, "pending", rec.SubmitState)
	require.NotNil(t, rec.Quantity)
	assert.Equal(t, "0.123456789012345678", rec.Quantity.String())
	assert.Nil(t, rec.QuoteOrderQty)
}

func TestCreateOrderRejectsDuplicateClientOrderID(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	params := CreateOrderParams{
		AccountID:      "default",
		ClientOrderID:  uniqueClientOrderID(t),
		Symbol:         "BTCUSDT",
		Side:           "BUY",
		OrderType:      "MARKET",
		QuoteOrderQty:  decPtr("100"),
		RequestPayload: []byte(`{}`),
	}

	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	_, err = repo.Create(ctx, params)
	assert.ErrorIs(t, err, ErrDuplicateClientOrderID)
}

func TestMarkOrderSubmittedRecordsSnapshot(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	// A symbol unique to this run: binance_order_id (28, below) is fixed, and
	// the orders table is never truncated, so a repeat run would otherwise
	// collide on orders_binance_order_id_key (account_id, symbol,
	// binance_order_id).
	symbol := uniqueSymbol(t)

	clientOrderID := uniqueClientOrderID(t)
	_, err := repo.Create(ctx, CreateOrderParams{
		AccountID: "default", ClientOrderID: clientOrderID,
		Symbol: symbol, Side: "BUY", OrderType: "MARKET",
		QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
	})
	require.NoError(t, err)

	transactTime := time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC)
	require.NoError(t, repo.MarkSubmitted(ctx, MarkOrderSubmittedParams{
		ClientOrderID:      clientOrderID,
		BinanceOrderID:     28,
		OrderStatus:        "FILLED",
		ExecutedQty:        decimal.RequireFromString("0.00231"),
		CumulativeQuoteQty: decimal.RequireFromString("99.98"),
		TransactTime:       transactTime,
		ResponsePayload:    []byte(`{"orderId":28,"fills":[]}`),
	}))

	rec, err := repo.GetByClientOrderID(ctx, clientOrderID)
	require.NoError(t, err)

	assert.Equal(t, "submitted", rec.SubmitState)
	require.NotNil(t, rec.BinanceOrderID)
	assert.Equal(t, int64(28), *rec.BinanceOrderID)
	require.NotNil(t, rec.OrderStatus)
	assert.Equal(t, "FILLED", *rec.OrderStatus)
	require.NotNil(t, rec.ExecutedQty)
	assert.Equal(t, "0.00231", rec.ExecutedQty.String())
	require.NotNil(t, rec.CumulativeQuoteQty)
	assert.Equal(t, "99.98", rec.CumulativeQuoteQty.String())
	require.NotNil(t, rec.TransactTime)
	assert.True(t, transactTime.Equal(*rec.TransactTime))
	assert.JSONEq(t, `{"orderId":28,"fills":[]}`, string(rec.ResponsePayload))
}

func TestMarkOrderFailedRecordsBinanceRejection(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	clientOrderID := uniqueClientOrderID(t)
	_, err := repo.Create(ctx, CreateOrderParams{
		AccountID: "default", ClientOrderID: clientOrderID,
		Symbol: "BTCUSDT", Side: "BUY", OrderType: "MARKET",
		QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
	})
	require.NoError(t, err)

	require.NoError(t, repo.MarkFailed(ctx, clientOrderID, -2010, "insufficient balance"))

	rec, err := repo.GetByClientOrderID(ctx, clientOrderID)
	require.NoError(t, err)
	assert.Equal(t, "failed", rec.SubmitState)
	require.NotNil(t, rec.BinanceErrorCode)
	assert.Equal(t, -2010, *rec.BinanceErrorCode)
	require.NotNil(t, rec.BinanceErrorMsg)
	assert.Equal(t, "insufficient balance", *rec.BinanceErrorMsg)
}

func TestMarkOrderSubmittedOnMissingRowReportsNotFound(t *testing.T) {
	repo, _ := testOrderRepo(t)

	err := repo.MarkSubmitted(context.Background(), MarkOrderSubmittedParams{
		ClientOrderID:      "does-not-exist-" + uniqueClientOrderID(t),
		BinanceOrderID:     1,
		OrderStatus:        "FILLED",
		ExecutedQty:        decimal.Zero,
		CumulativeQuoteQty: decimal.Zero,
		TransactTime:       time.Now().UTC(),
		ResponsePayload:    []byte(`{}`),
	})
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestGetOrderByClientOrderIDReportsNotFound(t *testing.T) {
	repo, _ := testOrderRepo(t)

	_, err := repo.GetByClientOrderID(context.Background(), "missing-"+uniqueClientOrderID(t))
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestListOrdersFiltersAndOrdersNewestFirst(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	// A symbol unique to this run, so the assertions are unaffected by rows any
	// other test left behind.
	symbol := uniqueSymbol(t)

	first := uniqueClientOrderID(t)
	second := uniqueClientOrderID(t)
	for _, id := range []string{first, second} {
		_, err := repo.Create(ctx, CreateOrderParams{
			AccountID: "default", ClientOrderID: id,
			Symbol: symbol, Side: "BUY", OrderType: "MARKET",
			QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
		})
		require.NoError(t, err)
	}
	require.NoError(t, repo.MarkFailed(ctx, first, -2010, "declined"))

	sym := symbol
	all, err := repo.List(ctx, OrderListFilter{Symbol: &sym, Limit: 10})
	require.NoError(t, err)
	require.Len(t, all, 2)
	assert.Equal(t, second, all[0].ClientOrderID, "newest first")

	state := "failed"
	failed, err := repo.List(ctx, OrderListFilter{Symbol: &sym, SubmitState: &state, Limit: 10})
	require.NoError(t, err)
	require.Len(t, failed, 1)
	assert.Equal(t, first, failed[0].ClientOrderID)

	empty, err := repo.List(ctx, OrderListFilter{Symbol: &sym, Offset: 99, Limit: 10})
	require.NoError(t, err)
	// Never nil: the HTTP layer must be able to render [] rather than null.
	assert.NotNil(t, empty)
	assert.Empty(t, empty)
}

// TestListOrdersFiltersEveryField is Finding 4's repository-side coverage: the
// cross-boundary review found that Side, OrderType, OrderStatus,
// BinanceOrderID, StartTime, and EndTime reached ListOrders (orders.sql) with
// no integration test exercising any of them against real Postgres -- only
// Symbol and SubmitState were covered. This seeds two rows that differ on
// every one of those fields and asserts each filter alone narrows to the
// right row.
func TestListOrdersFiltersEveryField(t *testing.T) {
	repo, _ := testOrderRepo(t)
	ctx := context.Background()

	symbol := uniqueSymbol(t)
	buyMarketFilled := uniqueClientOrderID(t)
	sellLimitNew := uniqueClientOrderID(t)

	_, err := repo.Create(ctx, CreateOrderParams{
		AccountID: "default", ClientOrderID: buyMarketFilled,
		Symbol: symbol, Side: "BUY", OrderType: "MARKET",
		QuoteOrderQty: decPtr("100"), RequestPayload: []byte(`{}`),
	})
	require.NoError(t, err)
	require.NoError(t, repo.MarkSubmitted(ctx, MarkOrderSubmittedParams{
		ClientOrderID:      buyMarketFilled,
		BinanceOrderID:     111111,
		OrderStatus:        "FILLED",
		ExecutedQty:        decimal.RequireFromString("0.001"),
		CumulativeQuoteQty: decimal.RequireFromString("100"),
		TransactTime:       time.Now().UTC(),
		ResponsePayload:    []byte(`{}`),
	}))

	time.Sleep(10 * time.Millisecond)

	_, err = repo.Create(ctx, CreateOrderParams{
		AccountID: "default", ClientOrderID: sellLimitNew,
		Symbol: symbol, Side: "SELL", OrderType: "LIMIT",
		Quantity: decPtr("0.5"), RequestPayload: []byte(`{}`),
	})
	require.NoError(t, err)
	require.NoError(t, repo.MarkSubmitted(ctx, MarkOrderSubmittedParams{
		ClientOrderID:      sellLimitNew,
		BinanceOrderID:     222222,
		OrderStatus:        "NEW",
		ExecutedQty:        decimal.Zero,
		CumulativeQuoteQty: decimal.Zero,
		TransactTime:       time.Now().UTC(),
		ResponsePayload:    []byte(`{}`),
	}))

	// created_at is assigned by the database's own now(), not the test
	// process's clock, so the window bounds below are derived from what the
	// database actually recorded rather than from client-side wall-clock
	// timestamps -- the two can disagree by more than the gap between these
	// two rows, which is exactly what made this window flaky before.
	first, err := repo.GetByClientOrderID(ctx, buyMarketFilled)
	require.NoError(t, err)
	second, err := repo.GetByClientOrderID(ctx, sellLimitNew)
	require.NoError(t, err)
	require.True(t, second.CreatedAt.After(first.CreatedAt),
		"the 10ms sleep between the two Create calls must be reflected in created_at")

	windowStart := first.CreatedAt.Add(1 * time.Millisecond)
	windowEnd := second.CreatedAt.Add(1 * time.Hour)

	sym := symbol

	side := "SELL"
	bySide, err := repo.List(ctx, OrderListFilter{Symbol: &sym, Side: &side, Limit: 10})
	require.NoError(t, err)
	require.Len(t, bySide, 1)
	assert.Equal(t, sellLimitNew, bySide[0].ClientOrderID)

	orderType := "LIMIT"
	byType, err := repo.List(ctx, OrderListFilter{Symbol: &sym, OrderType: &orderType, Limit: 10})
	require.NoError(t, err)
	require.Len(t, byType, 1)
	assert.Equal(t, sellLimitNew, byType[0].ClientOrderID)

	status := "FILLED"
	byStatus, err := repo.List(ctx, OrderListFilter{Symbol: &sym, OrderStatus: &status, Limit: 10})
	require.NoError(t, err)
	require.Len(t, byStatus, 1)
	assert.Equal(t, buyMarketFilled, byStatus[0].ClientOrderID)

	binanceID := int64(222222)
	byBinanceID, err := repo.List(ctx, OrderListFilter{Symbol: &sym, BinanceOrderID: &binanceID, Limit: 10})
	require.NoError(t, err)
	require.Len(t, byBinanceID, 1)
	assert.Equal(t, sellLimitNew, byBinanceID[0].ClientOrderID)

	// [windowStart, windowEnd] brackets only the second row's created_at.
	byWindow, err := repo.List(ctx, OrderListFilter{
		Symbol: &sym, StartTime: &windowStart, EndTime: &windowEnd, Limit: 10,
	})
	require.NoError(t, err)
	require.Len(t, byWindow, 1)
	assert.Equal(t, sellLimitNew, byWindow[0].ClientOrderID)
}
