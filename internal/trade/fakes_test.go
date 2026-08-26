package trade

import (
	"context"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// fakeSpotClient records every call and returns scripted results. Call counts
// matter as much as return values here: the tests assert that an order is
// attempted exactly once, and that a rejected request never reaches Binance.
type fakeSpotClient struct {
	mu sync.Mutex

	newOrderCalls   []binance.NewOrderRequest
	queryOrderCalls []binance.QueryOrderRequest

	newOrderResp binance.NewOrderResponse
	newOrderErr  error

	queryOrderResp binance.OrderStatusRecord
	queryOrderErr  error
}

func (f *fakeSpotClient) NewOrder(_ context.Context, req binance.NewOrderRequest) (binance.NewOrderResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.newOrderCalls = append(f.newOrderCalls, req)
	return f.newOrderResp, f.newOrderErr
}

func (f *fakeSpotClient) QueryOrder(_ context.Context, req binance.QueryOrderRequest) (binance.OrderStatusRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.queryOrderCalls = append(f.queryOrderCalls, req)
	return f.queryOrderResp, f.queryOrderErr
}

func (f *fakeSpotClient) newOrderCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.newOrderCalls)
}

func (f *fakeSpotClient) lastNewOrder() binance.NewOrderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.newOrderCalls[len(f.newOrderCalls)-1]
}

func (f *fakeSpotClient) lastQueryOrder() binance.QueryOrderRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.queryOrderCalls[len(f.queryOrderCalls)-1]
}

func (f *fakeSpotClient) queryOrderCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.queryOrderCalls)
}

// fakeOrderRepo is an in-memory OrderRepository. It reproduces the behaviours
// the domain depends on -- the duplicate-client-order-id error and not-found --
// and nothing else; the real constraints are covered by the store integration
// tests.
type fakeOrderRepo struct {
	mu sync.Mutex

	records map[string]*store.OrderRecord // keyed by client order id
	order   []string                      // insertion order, for List
	nextID  int64
	now     time.Time

	createErr        error
	markSubmittedErr error
	markFailedErr    error
	getErr           error
	listErr          error
}

func newFakeOrderRepo() *fakeOrderRepo {
	return &fakeOrderRepo{
		records: map[string]*store.OrderRecord{},
		nextID:  1,
		now:     time.Date(2026, 8, 25, 4, 15, 22, 0, time.UTC),
	}
}

func (f *fakeOrderRepo) Create(_ context.Context, p store.CreateOrderParams) (store.OrderRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.createErr != nil {
		return store.OrderRecord{}, f.createErr
	}
	if _, exists := f.records[p.ClientOrderID]; exists {
		return store.OrderRecord{}, store.ErrDuplicateClientOrderID
	}

	rec := store.OrderRecord{
		ID:            f.nextID,
		AccountID:     p.AccountID,
		ClientOrderID: p.ClientOrderID,
		Symbol:        p.Symbol,
		Side:          p.Side,
		OrderType:     p.OrderType,
		Quantity:      p.Quantity,
		QuoteOrderQty: p.QuoteOrderQty,
		Price:         p.Price,
		TimeInForce:   p.TimeInForce,
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     f.now,
		UpdatedAt:     f.now,
	}
	f.nextID++
	f.records[p.ClientOrderID] = &rec
	f.order = append(f.order, p.ClientOrderID)

	return rec, nil
}

func (f *fakeOrderRepo) MarkSubmitted(ctx context.Context, p store.MarkOrderSubmittedParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if f.markSubmittedErr != nil {
		return f.markSubmittedErr
	}
	rec, ok := f.records[p.ClientOrderID]
	if !ok {
		return store.ErrNotFound
	}

	orderID := p.BinanceOrderID
	status := p.OrderStatus
	executed := p.ExecutedQty
	cumulative := p.CumulativeQuoteQty
	transactTime := p.TransactTime

	rec.SubmitState = string(SubmitStateSubmitted)
	rec.BinanceOrderID = &orderID
	rec.OrderStatus = &status
	rec.ExecutedQty = &executed
	rec.CumulativeQuoteQty = &cumulative
	rec.TransactTime = &transactTime
	rec.ResponsePayload = p.ResponsePayload
	return nil
}

func (f *fakeOrderRepo) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if f.markFailedErr != nil {
		return f.markFailedErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.ErrNotFound
	}
	rec.SubmitState = string(SubmitStateFailed)
	rec.BinanceErrorCode = &code
	rec.BinanceErrorMsg = &msg
	return nil
}

func (f *fakeOrderRepo) GetByClientOrderID(_ context.Context, clientOrderID string) (store.OrderRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.getErr != nil {
		return store.OrderRecord{}, f.getErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.OrderRecord{}, store.ErrNotFound
	}
	return *rec, nil
}

func (f *fakeOrderRepo) List(_ context.Context, filter store.OrderListFilter) ([]store.OrderRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.listErr != nil {
		return nil, f.listErr
	}

	matched := []store.OrderRecord{}
	for i := len(f.order) - 1; i >= 0; i-- { // newest first
		rec := f.records[f.order[i]]
		if filter.Symbol != nil && rec.Symbol != *filter.Symbol {
			continue
		}
		if filter.SubmitState != nil && rec.SubmitState != *filter.SubmitState {
			continue
		}
		if filter.Side != nil && rec.Side != *filter.Side {
			continue
		}
		if filter.OrderType != nil && rec.OrderType != *filter.OrderType {
			continue
		}
		// The column stores Binance's own string ("FILLED", not "filled"); a
		// nil rec.OrderStatus (no snapshot yet) never matches a real filter.
		if filter.OrderStatus != nil && (rec.OrderStatus == nil || *rec.OrderStatus != *filter.OrderStatus) {
			continue
		}
		if filter.BinanceOrderID != nil && (rec.BinanceOrderID == nil || *rec.BinanceOrderID != *filter.BinanceOrderID) {
			continue
		}
		if filter.StartTime != nil && rec.CreatedAt.Before(*filter.StartTime) {
			continue
		}
		if filter.EndTime != nil && rec.CreatedAt.After(*filter.EndTime) {
			continue
		}
		matched = append(matched, *rec)
	}

	if filter.Offset >= len(matched) {
		return []store.OrderRecord{}, nil
	}
	matched = matched[filter.Offset:]
	if filter.Limit > 0 && len(matched) > filter.Limit {
		matched = matched[:filter.Limit]
	}
	return matched, nil
}

// state reads a record's submit_state, for assertions.
func (f *fakeOrderRepo) state(clientOrderID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.records[clientOrderID]
	if !ok {
		return ""
	}
	return rec.SubmitState
}

func (f *fakeOrderRepo) get(clientOrderID string) store.OrderRecord {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.records[clientOrderID]
}

// seed inserts a record directly, bypassing Create, for read-flow tests.
func (f *fakeOrderRepo) seed(rec store.OrderRecord) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := rec
	f.records[rec.ClientOrderID] = &copied
	f.order = append(f.order, rec.ClientOrderID)
}

// testService builds a Service whose client order ids are deterministic.
func testService(client SpotClient, repo OrderRepository) *Service {
	return NewService(client, repo, []string{"BTCUSDT", "ETHUSDT"},
		WithIDGenerator(func() string { return "generated-id" }),
		WithLogger(discardLogger()),
	)
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}
