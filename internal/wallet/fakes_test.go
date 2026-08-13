package wallet

import (
	"context"
	"sync"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// fakeCapitalClient records every call and returns scripted results. Call counts
// matter as much as return values here: the tests assert that a withdrawal is
// attempted exactly once, and that a duplicate never reaches Binance at all.
type fakeCapitalClient struct {
	mu sync.Mutex

	withdrawApplyCalls   []binance.WithdrawRequest
	depositHistoryCalls  []binance.DepositHistoryQuery
	withdrawHistoryCalls []binance.WithdrawHistoryQuery

	withdrawApplyResp binance.WithdrawResponse
	withdrawApplyErr  error

	depositHistoryResp []binance.DepositRecord
	depositHistoryErr  error

	withdrawHistoryResp []binance.WithdrawRecord
	withdrawHistoryErr  error
	// withdrawHistoryFunc, when set, takes precedence and lets a test vary the
	// response per call (used for idList batching).
	withdrawHistoryFunc func(binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error)
}

func (f *fakeCapitalClient) WithdrawApply(_ context.Context, req binance.WithdrawRequest) (binance.WithdrawResponse, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawApplyCalls = append(f.withdrawApplyCalls, req)
	return f.withdrawApplyResp, f.withdrawApplyErr
}

func (f *fakeCapitalClient) DepositHistory(_ context.Context, q binance.DepositHistoryQuery) ([]binance.DepositRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.depositHistoryCalls = append(f.depositHistoryCalls, q)
	return f.depositHistoryResp, f.depositHistoryErr
}

func (f *fakeCapitalClient) WithdrawHistory(_ context.Context, q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.withdrawHistoryCalls = append(f.withdrawHistoryCalls, q)
	if f.withdrawHistoryFunc != nil {
		return f.withdrawHistoryFunc(q)
	}
	return f.withdrawHistoryResp, f.withdrawHistoryErr
}

func (f *fakeCapitalClient) withdrawApplyCallCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.withdrawApplyCalls)
}

func (f *fakeCapitalClient) lastWithdrawApply() binance.WithdrawRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.withdrawApplyCalls[len(f.withdrawApplyCalls)-1]
}

func (f *fakeCapitalClient) withdrawHistoryQueries() []binance.WithdrawHistoryQuery {
	f.mu.Lock()
	defer f.mu.Unlock()
	out := make([]binance.WithdrawHistoryQuery, len(f.withdrawHistoryCalls))
	copy(out, f.withdrawHistoryCalls)
	return out
}

// fakeRepo is an in-memory WithdrawRepository. It reproduces the behaviours the
// domain depends on -- the duplicate-client-order-id error and not-found -- and
// nothing else; the real constraints are covered by Task 5's integration tests.
type fakeRepo struct {
	mu sync.Mutex

	records  map[string]*store.Record // keyed by client order id
	order    []string                 // insertion order, for List
	nextID   int64
	now      time.Time
	createdN int

	createErr        error
	markSubmittedErr error
	markFailedErr    error
	getErr           error
	listErr          error
	byBinanceIDsErr  error
}

func newFakeRepo() *fakeRepo {
	return &fakeRepo{
		records: map[string]*store.Record{},
		nextID:  1,
		now:     time.Date(2026, 8, 12, 9, 14, 0, 0, time.UTC),
	}
}

func (f *fakeRepo) Create(_ context.Context, p store.CreateParams) (store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.createErr != nil {
		return store.Record{}, f.createErr
	}
	if _, exists := f.records[p.ClientOrderID]; exists {
		return store.Record{}, store.ErrDuplicateClientOrderID
	}

	rec := store.Record{
		ID:            f.nextID,
		AccountID:     p.AccountID,
		ClientOrderID: p.ClientOrderID,
		Coin:          p.Coin,
		Network:       p.Network,
		Address:       p.Address,
		AddressTag:    p.AddressTag,
		Amount:        p.Amount,
		WalletType:    p.WalletType,
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     f.now,
		UpdatedAt:     f.now,
	}
	f.nextID++
	f.createdN++
	f.records[p.ClientOrderID] = &rec
	f.order = append(f.order, p.ClientOrderID)

	return rec, nil
}

func (f *fakeRepo) MarkSubmitted(ctx context.Context, clientOrderID, binanceWithdrawID string) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	if err := ctx.Err(); err != nil {
		return err
	}
	if f.markSubmittedErr != nil {
		return f.markSubmittedErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.ErrNotFound
	}
	rec.SubmitState = string(SubmitStateSubmitted)
	rec.BinanceWithdrawID = &binanceWithdrawID
	return nil
}

func (f *fakeRepo) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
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

func (f *fakeRepo) GetByClientOrderID(_ context.Context, clientOrderID string) (store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.getErr != nil {
		return store.Record{}, f.getErr
	}
	rec, ok := f.records[clientOrderID]
	if !ok {
		return store.Record{}, store.ErrNotFound
	}
	return *rec, nil
}

func (f *fakeRepo) GetByBinanceIDs(_ context.Context, ids []string) ([]store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.byBinanceIDsErr != nil {
		return nil, f.byBinanceIDsErr
	}

	wanted := map[string]bool{}
	for _, id := range ids {
		wanted[id] = true
	}

	out := []store.Record{}
	for _, key := range f.order {
		rec := f.records[key]
		if rec.BinanceWithdrawID != nil && wanted[*rec.BinanceWithdrawID] {
			out = append(out, *rec)
		}
	}
	return out, nil
}

func (f *fakeRepo) List(_ context.Context, filter store.ListFilter) ([]store.Record, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.listErr != nil {
		return nil, f.listErr
	}

	matched := []store.Record{}
	for i := len(f.order) - 1; i >= 0; i-- { // newest first
		rec := f.records[f.order[i]]
		if filter.SubmitState != nil && rec.SubmitState != *filter.SubmitState {
			continue
		}
		if filter.Coin != nil && rec.Coin != *filter.Coin {
			continue
		}
		matched = append(matched, *rec)
	}

	if filter.Offset >= len(matched) {
		return []store.Record{}, nil
	}
	matched = matched[filter.Offset:]
	if filter.Limit > 0 && len(matched) > filter.Limit {
		matched = matched[:filter.Limit]
	}
	return matched, nil
}

// state reads a record's submit_state, for assertions.
func (f *fakeRepo) state(clientOrderID string) string {
	f.mu.Lock()
	defer f.mu.Unlock()
	rec, ok := f.records[clientOrderID]
	if !ok {
		return ""
	}
	return rec.SubmitState
}

func (f *fakeRepo) get(clientOrderID string) store.Record {
	f.mu.Lock()
	defer f.mu.Unlock()
	return *f.records[clientOrderID]
}

// seed inserts a record directly, bypassing Create, for read-flow tests.
func (f *fakeRepo) seed(rec store.Record) {
	f.mu.Lock()
	defer f.mu.Unlock()
	copied := rec
	f.records[rec.ClientOrderID] = &copied
	f.order = append(f.order, rec.ClientOrderID)
}

func dec(s string) decimal.Decimal { return decimal.RequireFromString(s) }

func strPtr(s string) *string { return &s }
