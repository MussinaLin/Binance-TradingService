package trade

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

func strP(s string) *string { return &s }
func i64P(v int64) *int64   { return &v }

// pendingRecord is a row whose submission outcome is unknown: no order id, no
// snapshot. This is the row GetOrder exists to resolve.
func pendingRecord(clientOrderID string) store.OrderRecord {
	return store.OrderRecord{
		ID:            1,
		AccountID:     "default",
		ClientOrderID: clientOrderID,
		Symbol:        "BTCUSDT",
		Side:          "BUY",
		OrderType:     "MARKET",
		QuoteOrderQty: decP("100"),
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
	}
}

func submittedRecord(clientOrderID string) store.OrderRecord {
	rec := pendingRecord(clientOrderID)
	rec.SubmitState = string(SubmitStateSubmitted)
	rec.BinanceOrderID = i64P(28)
	rec.OrderStatus = strP("FILLED")
	rec.ExecutedQty = decP("0.00231")
	rec.CumulativeQuoteQty = decP("99.98")
	return rec
}

func TestGetOrderOverlaysLiveStatus(t *testing.T) {
	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{
		Symbol:              "BTCUSDT",
		OrderID:             28,
		Status:              "PARTIALLY_FILLED",
		ExecutedQty:         "0.00100000",
		CummulativeQuoteQty: "43.28000000",
		UpdateTime:          1507725176595,
	}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	// The query is scoped by the symbol from our own record and keyed by our own
	// client order id -- the handle that exists even on a pending row.
	sent := client.lastQueryOrder()
	assert.Equal(t, "BTCUSDT", sent.Symbol)
	assert.Equal(t, "cid-1", sent.OrigClientOrderID)
	assert.Nil(t, sent.OrderID)

	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusPartiallyFilled, *order.Status)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceLive, *order.StatusSource)
	require.NotNil(t, order.ExecutedQty)
	assert.Equal(t, "0.001", order.ExecutedQty.String())
	require.NotNil(t, order.CumulativeQuoteQty)
	assert.Equal(t, "43.28", order.CumulativeQuoteQty.String())
}

func TestGetOrderResolvesPendingRow(t *testing.T) {
	// The recovery path: the submission timed out, so our row has no order id,
	// but Binance did receive it.
	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{
		Symbol: "BTCUSDT", OrderID: 28, Status: "FILLED",
		ExecutedQty: "0.00231000", CummulativeQuoteQty: "99.98000000",
	}}
	repo := newFakeOrderRepo()
	repo.seed(pendingRecord("cid-timeout"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-timeout")
	require.NoError(t, err)

	// submit_state stays pending: it records what OUR request did, and that is
	// still unresolved in our own bookkeeping. The live status is what tells the
	// caller the order actually exists.
	assert.Equal(t, SubmitStatePending, order.SubmitState)
	require.NotNil(t, order.BinanceOrderID)
	assert.Equal(t, int64(28), *order.BinanceOrderID)
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusFilled, *order.Status)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceLive, *order.StatusSource)
}

func TestGetOrderSwallowsEnrichmentFailure(t *testing.T) {
	client := &fakeSpotClient{queryOrderErr: &binance.APIError{Kind: binance.ErrKindServer}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")

	// Enrichment is additive. During a Binance outage our own record is exactly
	// what a reconciliation caller needs, so the failure must not mask it.
	require.NoError(t, err)
	assert.Equal(t, "cid-1", order.ClientOrderID)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceSnapshot, *order.StatusSource, "falls back to the stored snapshot")
}

func TestGetOrderLeavesStatusUnsetWhenPendingAndBinanceUnreachable(t *testing.T) {
	client := &fakeSpotClient{queryOrderErr: &binance.APIError{Kind: binance.ErrKindNetwork}}
	repo := newFakeOrderRepo()
	repo.seed(pendingRecord("cid-timeout"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-timeout")
	require.NoError(t, err)

	// Nothing is known about the order's fate, and the response must say so
	// rather than inventing a status. The trio stays all-nil together.
	assert.Nil(t, order.Status)
	assert.Nil(t, order.StatusRaw)
	assert.Nil(t, order.StatusSource)
}

func TestGetOrderRequiresClientOrderID(t *testing.T) {
	svc := testService(&fakeSpotClient{}, newFakeOrderRepo())

	_, err := svc.GetOrder(context.Background(), "  ")
	assert.ErrorIs(t, err, ErrInvalidRequest)
}

func TestGetOrderReportsNotFound(t *testing.T) {
	repo := newFakeOrderRepo()
	svc := testService(&fakeSpotClient{}, repo)

	_, err := svc.GetOrder(context.Background(), "nope")

	assert.ErrorIs(t, err, ErrNotFound)
}

func TestListOrdersReadsOwnRecordsWithoutCallingBinance(t *testing.T) {
	client := &fakeSpotClient{}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	repo.seed(pendingRecord("cid-2"))
	svc := testService(client, repo)

	orders, err := svc.ListOrders(context.Background(), OrderQuery{})
	require.NoError(t, err)

	require.Len(t, orders, 2)
	// N records would mean N Binance calls, so the list deliberately does not
	// enrich.
	assert.Equal(t, 0, client.queryOrderCallCount())
	assert.Equal(t, "cid-2", orders[0].ClientOrderID, "newest first")
	// Empty, never nil: the HTTP layer renders [] rather than null.
	assert.NotNil(t, orders[1].Fills)
}

func TestListOrdersPassesFiltersThrough(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(&fakeSpotClient{}, repo)

	state := SubmitStateSubmitted
	side := SideBuy
	orders, err := svc.ListOrders(context.Background(), OrderQuery{
		Symbol:      " btcusdt ",
		Side:        &side,
		SubmitState: &state,
	})
	require.NoError(t, err)
	assert.Len(t, orders, 1)
}

func TestListOrdersRejectsUnfilterableStatus(t *testing.T) {
	svc := testService(&fakeSpotClient{}, newFakeOrderRepo())

	status := OrderStatusUnknown
	_, err := svc.ListOrders(context.Background(), OrderQuery{Status: &status})

	// unknown has no Binance equivalent, so it cannot select rows.
	assert.ErrorIs(t, err, ErrInvalidRequest)
}

func TestListOrdersValidatesWindowAndPaging(t *testing.T) {
	svc := testService(&fakeSpotClient{}, newFakeOrderRepo())
	start := time.Date(2026, 8, 25, 0, 0, 0, 0, time.UTC)

	_, err := svc.ListOrders(context.Background(), OrderQuery{StartTime: &start})
	assert.ErrorIs(t, err, ErrInvalidRequest)

	tooBig := MaxLimit + 1
	_, err = svc.ListOrders(context.Background(), OrderQuery{Limit: &tooBig})
	assert.ErrorIs(t, err, ErrInvalidRequest)
}

func TestListOrdersPropagatesRepositoryError(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.listErr = errors.New("connection reset")
	svc := testService(&fakeSpotClient{}, repo)

	_, err := svc.ListOrders(context.Background(), OrderQuery{})
	assert.Error(t, err)
}
