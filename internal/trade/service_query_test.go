package trade

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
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

func TestGetOrderIgnoresAllZeroLiveResponse(t *testing.T) {
	// Finding 2: a 2xx body that decodes to an all-zero OrderStatusRecord (the
	// same failure mode as Finding 1, on the query side) must not overwrite a
	// good stored snapshot with an "unknown"/zeroed one labelled as fresher.
	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	assert.Equal(t, 1, client.queryOrderCallCount())
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceSnapshot, *order.StatusSource, "stored snapshot must survive untouched")
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusFilled, *order.Status, "must not become unknown")
	require.NotNil(t, order.ExecutedQty)
	assert.Equal(t, "0.00231", order.ExecutedQty.String(), "must not be zeroed")
	require.NotNil(t, order.CumulativeQuoteQty)
	assert.Equal(t, "99.98", order.CumulativeQuoteQty.String())
}

func TestGetOrderIgnoresLiveResponseForADifferentOrder(t *testing.T) {
	// A response naming a different client order id -- e.g. a proxy or Binance
	// bug returning the wrong record -- must also be ignored rather than
	// overwriting this order's snapshot.
	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{
		Symbol: "BTCUSDT", OrderID: 999, Status: "FILLED",
		ClientOrderID: "some-other-order",
		ExecutedQty:   "1.00000000", CummulativeQuoteQty: "50000.00000000",
	}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := testService(client, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceSnapshot, *order.StatusSource)
	require.NotNil(t, order.BinanceOrderID)
	assert.Equal(t, int64(28), *order.BinanceOrderID, "must not adopt the other order's id")
	require.NotNil(t, order.ExecutedQty)
	assert.Equal(t, "0.00231", order.ExecutedQty.String())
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

// TestListOrdersStatusFilterTranslatesToBinanceSpelling is Finding 4's core
// assertion: orders.order_status stores Binance's raw string ("FILLED"), so a
// domain Status filter (OrderStatusFilled, "filled") must reach the repository
// translated to that spelling, not passed through unchanged. Before this test
// existed, fakeOrderRepo.List did not even look at OrderStatus, so the
// translation could be dropped, inverted, or applied to the wrong field and
// every test in the repo would still pass.
func TestListOrdersStatusFilterTranslatesToBinanceSpelling(t *testing.T) {
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-filled")) // OrderStatus: "FILLED"
	rejected := pendingRecord("cid-rejected")
	rejected.SubmitState = string(SubmitStateFailed)
	status := "REJECTED"
	rejected.OrderStatus = &status
	repo.seed(rejected)
	svc := testService(&fakeSpotClient{}, repo)

	filled := OrderStatusFilled
	orders, err := svc.ListOrders(context.Background(), OrderQuery{Status: &filled})
	require.NoError(t, err)

	require.Len(t, orders, 1)
	assert.Equal(t, "cid-filled", orders[0].ClientOrderID)
	require.NotNil(t, orders[0].StatusRaw)
	assert.Equal(t, "FILLED", *orders[0].StatusRaw)
}

// TestListOrdersEachFilterSelects pins that every field of
// store.OrderListFilter actually narrows the result, one at a time. Without
// this, a filter that silently stopped being wired through ListOrders (or was
// wired to the wrong field) would still pass every other test in the suite.
func TestListOrdersEachFilterSelects(t *testing.T) {
	base := time.Date(2026, 8, 20, 0, 0, 0, 0, time.UTC)

	buyMarketFilled := submittedRecord("cid-buy-market-filled")
	buyMarketFilled.CreatedAt = base
	repo := newFakeOrderRepo()
	repo.seed(buyMarketFilled)

	sellLimitNew := pendingRecord("cid-sell-limit-new")
	sellLimitNew.Side = "SELL"
	sellLimitNew.OrderType = "LIMIT"
	sellLimitNew.SubmitState = string(SubmitStateSubmitted)
	sellLimitNew.BinanceOrderID = i64P(99)
	newStatus := "NEW"
	sellLimitNew.OrderStatus = &newStatus
	sellLimitNew.CreatedAt = base.Add(48 * time.Hour)
	repo.seed(sellLimitNew)

	svc := testService(&fakeSpotClient{}, repo)

	side := SideSell
	orders, err := svc.ListOrders(context.Background(), OrderQuery{Side: &side})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-sell-limit-new", orders[0].ClientOrderID)

	orderType := OrderTypeLimit
	orders, err = svc.ListOrders(context.Background(), OrderQuery{Type: &orderType})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-sell-limit-new", orders[0].ClientOrderID)

	orders, err = svc.ListOrders(context.Background(), OrderQuery{BinanceOrderID: i64P(99)})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-sell-limit-new", orders[0].ClientOrderID)

	orders, err = svc.ListOrders(context.Background(), OrderQuery{BinanceOrderID: i64P(28)})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-buy-market-filled", orders[0].ClientOrderID)

	newDomainStatus := OrderStatusNew
	orders, err = svc.ListOrders(context.Background(), OrderQuery{Status: &newDomainStatus})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-sell-limit-new", orders[0].ClientOrderID)

	pending := SubmitStatePending
	orders, err = svc.ListOrders(context.Background(), OrderQuery{SubmitState: &pending})
	require.NoError(t, err)
	require.Empty(t, orders, "neither seeded record is pending")

	// created_at window: only cid-buy-market-filled (at base) is inside
	// [base, base+1h).
	start := base
	end := base.Add(time.Hour)
	orders, err = svc.ListOrders(context.Background(), OrderQuery{StartTime: &start, EndTime: &end})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-buy-market-filled", orders[0].ClientOrderID)

	start2 := base.Add(24 * time.Hour)
	end2 := base.Add(72 * time.Hour)
	orders, err = svc.ListOrders(context.Background(), OrderQuery{StartTime: &start2, EndTime: &end2})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	assert.Equal(t, "cid-sell-limit-new", orders[0].ClientOrderID)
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

// Every Binance call is traced before it is sent and after it returns. The
// QueryOrder call is the reconciliation path, so a missing trace here is a
// missing trace on the one read that resolves an unknown outcome.
func TestGetOrderLogsTheLiveQueryAndItsOutcome(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client := &fakeSpotClient{queryOrderResp: binance.OrderStatusRecord{
		Symbol: "BTCUSDT", OrderID: 28, ClientOrderID: "cid-1", Status: "FILLED",
		ExecutedQty: "0.00231", CummulativeQuoteQty: "99.98",
	}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := NewService(client, repo, []string{"BTCUSDT"}, WithLogger(logger))

	_, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "querying binance for live order status", "the call must be logged before it is sent")
	assert.Contains(t, logged, "applied live order status", "the outcome must be logged after it returns")
	assert.Contains(t, logged, "cid-1")
	assert.Contains(t, logged, "BTCUSDT")
	assert.Contains(t, logged, "order_status=FILLED")
}

func TestGetOrderLogsASwallowedLiveQueryFailure(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))

	client := &fakeSpotClient{queryOrderErr: &binance.APIError{Kind: binance.ErrKindServer, HTTPStatus: 503}}
	repo := newFakeOrderRepo()
	repo.seed(submittedRecord("cid-1"))
	svc := NewService(client, repo, []string{"BTCUSDT"}, WithLogger(logger))

	_, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err, "an enrichment failure must not fail the read")

	logged := buf.String()
	assert.Contains(t, logged, "querying binance for live order status")
	assert.Contains(t, logged, "live order status unavailable")
	assert.NotContains(t, logged, "applied live order status")
}
