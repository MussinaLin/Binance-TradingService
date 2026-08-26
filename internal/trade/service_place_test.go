package trade

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

func filledResponse() binance.NewOrderResponse {
	return binance.NewOrderResponse{
		Symbol:              "BTCUSDT",
		OrderID:             28,
		ClientOrderID:       "generated-id",
		TransactTime:        1507725176595,
		OrigQty:             "0.00231000",
		ExecutedQty:         "0.00231000",
		CummulativeQuoteQty: "99.98000000",
		Status:              "FILLED",
		Type:                "MARKET",
		Side:                "BUY",
		Fills: []binance.OrderFill{{
			Price: "43281.38000000", Qty: "0.00231000",
			Commission: "0.00009990", CommissionAsset: "BNB", TradeID: 56,
		}},
	}
}

func TestPlaceOrderSubmitsOnceAndRecordsSnapshot(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	order, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.NoError(t, err)

	// Exactly one attempt, always.
	assert.Equal(t, 1, client.newOrderCallCount())

	sent := client.lastNewOrder()
	assert.Equal(t, "BTCUSDT", sent.Symbol)
	assert.Equal(t, "BUY", sent.Side)
	assert.Equal(t, "MARKET", sent.Type)
	assert.Equal(t, "100", sent.QuoteOrderQty)
	assert.Empty(t, sent.Quantity)
	assert.Equal(t, "generated-id", sent.NewClientOrderID)

	assert.Equal(t, "generated-id", order.ClientOrderID)
	assert.Equal(t, SubmitStateSubmitted, order.SubmitState)
	require.NotNil(t, order.BinanceOrderID)
	assert.Equal(t, int64(28), *order.BinanceOrderID)
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusFilled, *order.Status)
	require.NotNil(t, order.StatusRaw)
	assert.Equal(t, "FILLED", *order.StatusRaw)
	require.NotNil(t, order.StatusSource)
	assert.Equal(t, StatusSourceSnapshot, *order.StatusSource)
	require.NotNil(t, order.ExecutedQty)
	assert.Equal(t, "0.00231", order.ExecutedQty.String())
	require.NotNil(t, order.CumulativeQuoteQty)
	assert.Equal(t, "99.98", order.CumulativeQuoteQty.String())
	require.NotNil(t, order.TransactTime)
	assert.Equal(t, int64(1507725176595), order.TransactTime.UnixMilli())

	require.Len(t, order.Fills, 1)
	assert.Equal(t, "43281.38", order.Fills[0].Price.String())
	assert.Equal(t, "0.0000999", order.Fills[0].Commission.String())
	assert.Equal(t, "BNB", order.Fills[0].CommissionAsset)
	assert.Equal(t, int64(56), order.Fills[0].TradeID)

	assert.Equal(t, "submitted", repo.state("generated-id"))
	assert.NotEmpty(t, repo.get("generated-id").ResponsePayload,
		"the raw response is the only durable record of commission and fill prices")
}

func TestPlaceOrderUsesCallerClientOrderID(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	in := marketOrder()
	in.ClientOrderID = "caller-supplied"

	order, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)

	assert.Equal(t, "caller-supplied", order.ClientOrderID)
	assert.Equal(t, "caller-supplied", client.lastNewOrder().NewClientOrderID)
}

func TestPlaceOrderSendsQuantityWhenGiven(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	svc := testService(client, newFakeOrderRepo())

	in := marketOrder()
	in.QuoteOrderQty = nil
	in.Quantity = decP("0.001")

	_, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)

	sent := client.lastNewOrder()
	assert.Equal(t, "0.001", sent.Quantity)
	assert.Empty(t, sent.QuoteOrderQty)
}

func TestPlaceOrderNormalisesSymbol(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	svc := testService(client, newFakeOrderRepo())

	in := marketOrder()
	in.Symbol = " btcusdt "

	_, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)

	assert.Equal(t, "BTCUSDT", client.lastNewOrder().Symbol)
}

func TestPlaceOrderRejectsDisallowedSymbolWithoutCallingBinance(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	in := marketOrder()
	in.Symbol = "DOGEUSDT"

	_, err := svc.PlaceOrder(context.Background(), in)

	require.ErrorIs(t, err, ErrInvalidRequest)
	// A rejected request must create nothing and reach nothing.
	assert.Equal(t, 0, client.newOrderCallCount())
	assert.Equal(t, "", repo.state("generated-id"))
}

func TestPlaceOrderMarksFailedWhenBinanceDeclines(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusBadRequest,
		Code:       -2010,
		Msg:        "Account has insufficient balance for requested action.",
		Kind:       binance.ErrKindRejected,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())

	require.Error(t, err)

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	// Binance never accepted it, so there is no order id to reconcile against.
	assert.Nil(t, submitFailure.BinanceOrderID)

	// Binance answered and declined, so the order definitively did not execute.
	assert.Equal(t, "failed", repo.state("generated-id"))

	var apiErr *binance.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, -2010, apiErr.Code)
}

func TestPlaceOrderReturnsBinanceErrorEvenWhenMarkFailedFails(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusBadRequest,
		Code:       -2010,
		Msg:        "Account has insufficient balance for requested action.",
		Kind:       binance.ErrKindRejected,
	}}
	repo := newFakeOrderRepo()
	repo.markFailedErr = errors.New("connection reset")
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// MarkFailed's own error is swallowed and logged (see recordSubmitFailure),
	// not returned: the caller already has the real reason the order was
	// declined, and that reason must survive even though the bookkeeping update
	// for the decline itself failed.
	var apiErr *binance.APIError
	require.ErrorAs(t, err, &apiErr)
	assert.Equal(t, -2010, apiErr.Code)
}

func TestPlaceOrderMarksFailedOnAuthFailure(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusUnauthorized, Code: -2015, Kind: binance.ErrKindAuth,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// An auth failure means Binance answered and declined before executing
	// anything, so the row is not left in doubt.
	assert.Equal(t, "failed", repo.state("generated-id"))
}

func TestPlaceOrderMarksFailedOnRateLimit(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusTooManyRequests, Code: -1003, Kind: binance.ErrKindRateLimit,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// A rate limit means Binance answered and declined without executing the
	// request, so -- like rejection and auth failure -- the row is not left in
	// doubt. ErrKindRateLimit shares recordSubmitFailure's case with Rejected and
	// Auth; this pins that it is actually reached, not merely listed.
	assert.Equal(t, "failed", repo.state("generated-id"))
}

func TestPlaceOrderLeavesRowPendingOnNetworkFailure(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded",
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// THE POINT OF THE TABLE. A timeout does not tell us whether the order was
	// delivered, and 'pending' is the durable record of that uncertainty. Do not
	// "fix" this to 'failed'.
	assert.Equal(t, "pending", repo.state("generated-id"))

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	assert.Nil(t, submitFailure.BinanceOrderID)
}

func TestPlaceOrderLeavesRowPendingOnServerError(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: &binance.APIError{
		HTTPStatus: http.StatusInternalServerError, Kind: binance.ErrKindServer,
	}}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// Binance may or may not have executed it. Unknown, so pending.
	assert.Equal(t, "pending", repo.state("generated-id"))
}

func TestPlaceOrderLeavesRowPendingOnUnrecognisedSubmitError(t *testing.T) {
	client := &fakeSpotClient{newOrderErr: errors.New("unexpected")}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// A submit error that is not a *binance.APIError is the real shape of a 2xx
	// response with an undecodable body: internal/binance/client.go returns a
	// bare error in that case, not an APIError. The order may well have been
	// placed, so the outcome is unknown and the row must stay pending, exactly
	// like the network/server-error branches.
	assert.Equal(t, "pending", repo.state("generated-id"))

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	assert.Nil(t, submitFailure.BinanceOrderID)
}

func TestPlaceOrderReportsOrderIDWhenBookkeepingFails(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	repo.markSubmittedErr = errors.New("connection reset")
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	// The worst state this service can reach: the order IS placed and only our
	// bookkeeping failed. The order id must be reported so it can be reconciled,
	// and the error must never imply the order did not happen.
	require.NotNil(t, submitFailure.BinanceOrderID)
	assert.Equal(t, int64(28), *submitFailure.BinanceOrderID)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	assert.Contains(t, err.Error(), "28")
	assert.Contains(t, err.Error(), "reconcil")
	// Rule 4: this path must never read as though the order did not happen.
	// Without this assertion the message could be inverted and every test would
	// still pass.
	assert.Contains(t, err.Error(), "was placed on binance")
}

func TestPlaceOrderReportsOrderIDWhenSnapshotParsingFails(t *testing.T) {
	resp := filledResponse()
	resp.ExecutedQty = "not-a-number"
	client := &fakeSpotClient{newOrderResp: resp}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	// Binance DID accept the order (id 28); only parsing its own figures back
	// failed. The id must survive so the order can be reconciled, and the
	// message must not read as though placement itself failed.
	require.NotNil(t, submitFailure.BinanceOrderID)
	assert.Equal(t, int64(28), *submitFailure.BinanceOrderID)
	assert.Contains(t, err.Error(), "was placed on binance")

	// Binance answered and accepted -- MarkSubmitted was simply never reached
	// because the response could not be parsed first -- so the row must be left
	// exactly where Create put it, not marked failed.
	assert.Equal(t, "pending", repo.state("generated-id"))
}

func TestPlaceOrderSurvivesCallerCancellationAfterBinanceAnswers(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	// The caller gives up while the request is in flight. Binance has already
	// answered, so the bookkeeping write must not inherit the dead context: a
	// client-side timeout must not turn a placed order into an unrecorded one.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	order, err := svc.PlaceOrder(ctx, marketOrder())
	require.NoError(t, err)
	assert.Equal(t, SubmitStateSubmitted, order.SubmitState)
	assert.Equal(t, "submitted", repo.state("generated-id"))
}

func TestPlaceOrderReportsDuplicateWithOriginalRecord(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	in := marketOrder()
	in.ClientOrderID = "repeat"

	_, err := svc.PlaceOrder(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 1, client.newOrderCallCount())

	_, err = svc.PlaceOrder(context.Background(), in)
	require.Error(t, err)

	// A repeat must not reach Binance at all.
	assert.Equal(t, 1, client.newOrderCallCount())

	require.ErrorIs(t, err, ErrDuplicateClientOrderID)
	var dup *DuplicateSubmission
	require.ErrorAs(t, err, &dup)
	assert.Equal(t, "repeat", dup.ClientOrderID)
	require.NotNil(t, dup.Existing)
	assert.Equal(t, SubmitStateSubmitted, dup.Existing.SubmitState)
}

func TestPlaceOrderStillReports409WhenOriginalCannotBeFetched(t *testing.T) {
	client := &fakeSpotClient{newOrderResp: filledResponse()}
	repo := newFakeOrderRepo()
	repo.createErr = store.ErrDuplicateClientOrderID
	repo.getErr = errors.New("connection reset")
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())

	// The conflict must survive even when the enrichment fetch fails; only the
	// record is lost, never the 409.
	require.ErrorIs(t, err, ErrDuplicateClientOrderID)
	var dup *DuplicateSubmission
	require.ErrorAs(t, err, &dup)
	assert.Nil(t, dup.Existing)
}

func TestPlaceOrderLeavesRowPendingWhenResponseDoesNotIdentifyAnOrder(t *testing.T) {
	// A 2xx body that is actually a Binance/proxy error envelope, e.g.
	// {"code":-1121,"msg":"Invalid symbol."}, decodes into an all-zero
	// NewOrderResponse: encoding/json ignores the unknown "code"/"msg" keys, and
	// internal/binance/client.go returns err == nil for any status below 400.
	// This is Finding 1: without the guard in PlaceOrder, this would be recorded
	// as 'submitted' with binance_order_id 0 -- a non-placement recorded as a
	// placement, the one direction reconciliation cannot recover from.
	resp := binance.NewOrderResponse{} // OrderID == 0, Status == ""
	client := &fakeSpotClient{newOrderResp: resp}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	// Exactly one attempt was made, and the row must stay pending -- the
	// outcome is unknown, not a failure.
	assert.Equal(t, 1, client.newOrderCallCount())
	assert.Equal(t, "pending", repo.state("generated-id"))

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Equal(t, "generated-id", submitFailure.ClientOrderID)
	assert.Nil(t, submitFailure.BinanceOrderID)

	// The message must claim neither that the order was placed nor that it was
	// not -- only that the outcome is unknown.
	assert.NotContains(t, err.Error(), "was placed on binance")
	assert.Contains(t, err.Error(), "unknown")

	// This must not be classified as a Binance business rejection: doing so
	// would route it to recordSubmitFailure's 'failed' branch and assert the
	// order definitively did not happen, which we cannot know.
	var apiErr *binance.APIError
	assert.False(t, errors.As(err, &apiErr))
}

func TestPlaceOrderLeavesRowPendingWhenResponseHasOrderIDButNoStatus(t *testing.T) {
	// Mirror case: an order id is present but the status is empty. Both fields
	// are required to trust the response identifies a real placed order.
	resp := binance.NewOrderResponse{OrderID: 28}
	client := &fakeSpotClient{newOrderResp: resp}
	repo := newFakeOrderRepo()
	svc := testService(client, repo)

	_, err := svc.PlaceOrder(context.Background(), marketOrder())
	require.Error(t, err)

	assert.Equal(t, 1, client.newOrderCallCount())
	assert.Equal(t, "pending", repo.state("generated-id"))

	var submitFailure *SubmitFailure
	require.ErrorAs(t, err, &submitFailure)
	assert.Nil(t, submitFailure.BinanceOrderID)
}

func TestGetOrderDecodesFillsFromResponsePayload(t *testing.T) {
	// Finding 3: response_payload is written at placement but was never read
	// back anywhere in internal/trade, so GET /v1/orders/{id} always returned
	// "fills": [] even for an order this service itself placed with real fills.
	payload := []byte(`{
		"orderId": 28,
		"status": "FILLED",
		"fills": [
			{"price":"43281.38000000","qty":"0.00231000","commission":"0.00009990","commissionAsset":"BNB","tradeId":56},
			{"price":"43282.00000000","qty":"0.00010000","commission":"0.00000434","commissionAsset":"BNB","tradeId":57}
		]
	}`)
	rec := submittedRecord("cid-1")
	rec.ResponsePayload = payload
	repo := newFakeOrderRepo()
	repo.seed(rec)
	svc := testService(&fakeSpotClient{queryOrderErr: errors.New("offline")}, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	require.Len(t, order.Fills, 2)
	assert.Equal(t, "43281.38", order.Fills[0].Price.String())
	assert.Equal(t, "0.00231", order.Fills[0].Qty.String())
	assert.Equal(t, "0.0000999", order.Fills[0].Commission.String())
	assert.Equal(t, "BNB", order.Fills[0].CommissionAsset)
	assert.Equal(t, int64(56), order.Fills[0].TradeID)
	assert.Equal(t, "43282", order.Fills[1].Price.String())
	assert.Equal(t, int64(57), order.Fills[1].TradeID)
}

func TestListOrdersDecodesFillsFromResponsePayload(t *testing.T) {
	payload := []byte(`{"orderId":28,"status":"FILLED","fills":[
		{"price":"43281.38000000","qty":"0.00231000","commission":"0.00009990","commissionAsset":"BNB","tradeId":56}
	]}`)
	rec := submittedRecord("cid-1")
	rec.ResponsePayload = payload
	repo := newFakeOrderRepo()
	repo.seed(rec)
	svc := testService(&fakeSpotClient{}, repo)

	orders, err := svc.ListOrders(context.Background(), OrderQuery{})
	require.NoError(t, err)
	require.Len(t, orders, 1)
	require.Len(t, orders[0].Fills, 1)
	assert.Equal(t, "43281.38", orders[0].Fills[0].Price.String())
}

func TestGetOrderReturnsEmptyFillsForNilResponsePayload(t *testing.T) {
	rec := submittedRecord("cid-1")
	rec.ResponsePayload = nil
	repo := newFakeOrderRepo()
	repo.seed(rec)
	svc := testService(&fakeSpotClient{queryOrderErr: errors.New("offline")}, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)

	assert.NotNil(t, order.Fills, "must be [] never nil, so the HTTP layer renders [] not null")
	assert.Empty(t, order.Fills)
}

func TestGetOrderSurvivesCorruptResponsePayload(t *testing.T) {
	rec := submittedRecord("cid-1")
	rec.ResponsePayload = []byte(`{not valid json`)
	repo := newFakeOrderRepo()
	repo.seed(rec)
	svc := testService(&fakeSpotClient{queryOrderErr: errors.New("offline")}, repo)

	// A corrupt audit blob must not make the order unreadable: enrichment (here,
	// decoding fills back out of storage) is additive, the same principle that
	// governs overlayLiveStatus.
	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)
	assert.NotNil(t, order.Fills)
	assert.Empty(t, order.Fills)
}

// TestGetOrderSurvivesUnparsableFillAmount is the sibling case: the payload is
// valid JSON but one fill's amount is not a valid decimal. This exercises
// parseFills's error return inside fillsFromResponsePayload specifically
// (distinct from the top-level json.Unmarshal failure above), pinning that it
// is swallowed the same way rather than failing the read.
func TestGetOrderSurvivesUnparsableFillAmount(t *testing.T) {
	rec := submittedRecord("cid-1")
	rec.ResponsePayload = []byte(`{"orderId":28,"status":"FILLED","fills":[
		{"price":"not-a-number","qty":"0.001","commission":"0","commissionAsset":"BNB","tradeId":1}
	]}`)
	repo := newFakeOrderRepo()
	repo.seed(rec)
	svc := testService(&fakeSpotClient{queryOrderErr: errors.New("offline")}, repo)

	order, err := svc.GetOrder(context.Background(), "cid-1")
	require.NoError(t, err)
	assert.NotNil(t, order.Fills)
	assert.Empty(t, order.Fills)
}

func TestPlaceOrderRecordsUnknownBinanceStatus(t *testing.T) {
	resp := filledResponse()
	resp.Status = "SOMETHING_BINANCE_INVENTED"
	client := &fakeSpotClient{newOrderResp: resp}
	svc := testService(client, newFakeOrderRepo())

	order, err := svc.PlaceOrder(context.Background(), marketOrder())

	// An undocumented status must never fail the request, and the raw value must
	// survive so it can be diagnosed.
	require.NoError(t, err)
	require.NotNil(t, order.Status)
	assert.Equal(t, OrderStatusUnknown, *order.Status)
	require.NotNil(t, order.StatusRaw)
	assert.Equal(t, "SOMETHING_BINANCE_INVENTED", *order.StatusRaw)
}
