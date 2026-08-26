package httpapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/trade"
)

// fakeTradeService records what the handlers asked for and returns scripted
// results, so the tests cover translation and malformed-input rejection only.
type fakeTradeService struct {
	placeCalls []trade.PlaceOrder
	placeResp  trade.Order
	placeErr   error

	getIDs  []string
	getResp trade.Order
	getErr  error

	listCalls []trade.OrderQuery
	listResp  []trade.Order
	listErr   error
}

func (f *fakeTradeService) PlaceOrder(_ context.Context, in trade.PlaceOrder) (trade.Order, error) {
	f.placeCalls = append(f.placeCalls, in)
	return f.placeResp, f.placeErr
}

func (f *fakeTradeService) GetOrder(_ context.Context, id string) (trade.Order, error) {
	f.getIDs = append(f.getIDs, id)
	return f.getResp, f.getErr
}

func (f *fakeTradeService) ListOrders(_ context.Context, q trade.OrderQuery) ([]trade.Order, error) {
	f.listCalls = append(f.listCalls, q)
	return f.listResp, f.listErr
}

// newOrderTestRouter builds a router whose wallet side is inert.
func newOrderTestRouter(tradeSvc TradeService) *gin.Engine {
	return NewRouter(&fakeWalletService{}, tradeSvc, &fakePinger{}, discardLogger())
}

func placedOrder() trade.Order {
	status := trade.OrderStatusFilled
	raw := "FILLED"
	source := trade.StatusSourceSnapshot
	orderID := int64(28)
	return trade.Order{
		ClientOrderID:      "cid-1",
		SubmitState:        trade.SubmitStateSubmitted,
		CreatedAt:          time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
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
	}
}

func TestPlaceOrderHandlerTranslatesRequest(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"100","client_order_id":"cid-1"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code)

	require.Len(t, svc.placeCalls, 1)
	in := svc.placeCalls[0]
	assert.Equal(t, "BTCUSDT", in.Symbol)
	assert.Equal(t, trade.SideBuy, in.Side)
	assert.Equal(t, trade.OrderTypeMarket, in.Type)
	require.NotNil(t, in.QuoteOrderQty)
	assert.Equal(t, "100", in.QuoteOrderQty.String())
	assert.Nil(t, in.Quantity)
	assert.Nil(t, in.Price)
	assert.Nil(t, in.TimeInForce)
	assert.Equal(t, "cid-1", in.ClientOrderID)

	var body orderResponse
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "cid-1", body.ClientOrderID)
	assert.Equal(t, "submitted", body.SubmitState)
}

func TestPlaceOrderHandlerRejectsMalformedAmount(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"lots"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	// Malformed input is the handler's business; it must not reach the domain.
	assert.Empty(t, svc.placeCalls)
	assert.Contains(t, rec.Body.String(), "quote_order_qty")
}

func TestPlaceOrderHandlerRejectsUnknownField(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	// "quoteOrderQty" is Binance's spelling, not ours. Accepting it silently
	// would place an order with no quantity at all.
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quoteOrderQty":"100"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	assert.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.placeCalls)
}

func TestPlaceOrderHandlerRequiresTypeAndSide(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	for _, body := range []string{
		`{"symbol":"BTCUSDT","side":"BUY","quote_order_qty":"100"}`,
		`{"symbol":"BTCUSDT","type":"MARKET","quote_order_qty":"100"}`,
		`{"side":"BUY","type":"MARKET","quote_order_qty":"100"}`,
	} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(body))
		req.Header.Set("Content-Type", "application/json")
		router.ServeHTTP(rec, req)

		assert.Equal(t, http.StatusBadRequest, rec.Code, body)
	}
	assert.Empty(t, svc.placeCalls)
}

func TestPlaceOrderHandlerUpperCasesSideAndType(t *testing.T) {
	svc := &fakeTradeService{placeResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"btcusdt","side":"buy","type":"market","quantity":"0.001"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusCreated, rec.Code)
	require.Len(t, svc.placeCalls, 1)
	assert.Equal(t, trade.SideBuy, svc.placeCalls[0].Side)
	assert.Equal(t, trade.OrderTypeMarket, svc.placeCalls[0].Type)
}

func TestPlaceOrderHandlerReportsDuplicateWithOriginalOrder(t *testing.T) {
	existing := placedOrder()
	svc := &fakeTradeService{placeErr: &trade.DuplicateSubmission{
		ClientOrderID: "cid-1", Existing: &existing,
	}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"100","client_order_id":"cid-1"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusConflict, rec.Code)

	var body struct {
		Error struct{ Code string } `json:"error"`
		Order *orderResponse        `json:"order"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "duplicate_client_order_id", body.Error.Code)
	require.NotNil(t, body.Order, "the caller must learn what happened the first time")
	assert.Equal(t, "cid-1", body.Order.ClientOrderID)
}

func TestPlaceOrderHandlerSurfacesReconciliationHandles(t *testing.T) {
	orderID := int64(28)
	svc := &fakeTradeService{placeErr: &trade.SubmitFailure{
		ClientOrderID:  "cid-1",
		BinanceOrderID: &orderID,
		Err:            errors.New("connection reset"),
	}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/orders", strings.NewReader(
		`{"symbol":"BTCUSDT","side":"BUY","type":"MARKET","quote_order_qty":"100"}`))
	req.Header.Set("Content-Type", "application/json")
	router.ServeHTTP(rec, req)

	require.Equal(t, http.StatusInternalServerError, rec.Code)

	var body struct {
		Error struct {
			Code           string `json:"code"`
			Message        string `json:"message"`
			ClientOrderID  string `json:"client_order_id"`
			BinanceOrderID *int64 `json:"binance_order_id"`
		} `json:"error"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	assert.Equal(t, "order_placed_but_unrecorded", body.Error.Code)
	assert.Equal(t, "cid-1", body.Error.ClientOrderID)
	require.NotNil(t, body.Error.BinanceOrderID)
	assert.Equal(t, int64(28), *body.Error.BinanceOrderID)
	// The message must not let the caller think the order never happened.
	assert.Contains(t, body.Error.Message, "was placed")
}

func TestGetOrderHandlerUsesClientOrderIDFromPath(t *testing.T) {
	svc := &fakeTradeService{getResp: placedOrder()}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders/cid-1", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, []string{"cid-1"}, svc.getIDs)
}

func TestGetOrderHandlerReportsNotFound(t *testing.T) {
	svc := &fakeTradeService{getErr: trade.ErrNotFound}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders/nope", nil))

	assert.Equal(t, http.StatusNotFound, rec.Code)
}

func TestListOrdersHandlerParsesFilters(t *testing.T) {
	svc := &fakeTradeService{listResp: []trade.Order{placedOrder()}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet,
		"/v1/orders?symbol=BTCUSDT&side=BUY&type=MARKET&status=filled&submit_state=submitted"+
			"&binance_order_id=28&start_time=2026-08-20T00:00:00Z&end_time=2026-08-25T00:00:00Z"+
			"&offset=5&limit=20", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	require.Len(t, svc.listCalls, 1)

	q := svc.listCalls[0]
	assert.Equal(t, "BTCUSDT", q.Symbol)
	require.NotNil(t, q.Side)
	assert.Equal(t, trade.SideBuy, *q.Side)
	require.NotNil(t, q.Type)
	assert.Equal(t, trade.OrderTypeMarket, *q.Type)
	require.NotNil(t, q.Status)
	assert.Equal(t, trade.OrderStatusFilled, *q.Status)
	require.NotNil(t, q.SubmitState)
	assert.Equal(t, trade.SubmitStateSubmitted, *q.SubmitState)
	require.NotNil(t, q.BinanceOrderID)
	assert.Equal(t, int64(28), *q.BinanceOrderID)
	require.NotNil(t, q.StartTime)
	require.NotNil(t, q.EndTime)
	assert.Equal(t, 5, q.Offset)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 20, *q.Limit)
}

func TestListOrdersHandlerRejectsMalformedFilters(t *testing.T) {
	svc := &fakeTradeService{}
	router := newOrderTestRouter(svc)

	for _, query := range []string{
		"?status=not_a_status",
		"?submit_state=weird",
		"?side=sideways",
		"?type=STOP_LOSS",
		"?binance_order_id=abc",
		"?limit=many",
		"?start_time=yesterday",
	} {
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders"+query, nil))
		assert.Equal(t, http.StatusBadRequest, rec.Code, query)
	}
	assert.Empty(t, svc.listCalls)
}

func TestListOrdersHandlerRendersEmptyCollectionAsArray(t *testing.T) {
	svc := &fakeTradeService{listResp: []trade.Order{}}
	router := newOrderTestRouter(svc)

	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/v1/orders", nil))

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"items":[]`)
	assert.NotContains(t, rec.Body.String(), `"items":null`)
}
