package wallet

import (
	"context"
	"errors"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

func timePtr(t time.Time) *time.Time { return &t }

func TestListDepositsMapsRecords(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{{
		ID:            "769800519366885376",
		Amount:        "0.00100000",
		Coin:          "BNB",
		Network:       "BNB",
		Status:        1,
		Address:       "bnb136ns6lfw4zs5hg4n85vdthaad7hq5m4gtkgf23",
		AddressTag:    "101764890",
		TxID:          "98A3EA560C6B3336D348B6C83F0F95ECE4F1F5919E94BD006E5BF3BF264FACFC",
		InsertTime:    1661493146000,
		TransferType:  0,
		ConfirmTimes:  "1/1",
		UnlockConfirm: 0,
		WalletType:    0,
	}}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListDeposits(context.Background(), DepositQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	dep := got[0]
	assert.Equal(t, "769800519366885376", dep.ID)
	assert.True(t, dec("0.001").Equal(dep.Amount))
	assert.Equal(t, DepositStatusSuccess, dep.Status)
	assert.Equal(t, 1, dep.StatusCode)
	require.NotNil(t, dep.AddressTag)
	assert.Equal(t, "101764890", *dep.AddressTag)
	assert.Equal(t, time.Date(2022, 8, 26, 5, 52, 26, 0, time.UTC), dep.InsertTime)
	assert.Equal(t, "1/1", dep.ConfirmTimes)
}

func TestListDepositsPreservesUnknownStatusCode(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{
		{ID: "1", Amount: "1", Coin: "BTC", Status: 42},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListDeposits(context.Background(), DepositQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	assert.Equal(t, DepositStatusUnknown, got[0].Status)
	assert.Equal(t, 42, got[0].StatusCode, "the raw code survives so a caller can still act on it")
}

func TestListDepositsTranslatesFilters(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{}}
	svc := NewService(client, newFakeRepo())

	start := time.Date(2026, 8, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	status := DepositStatusSuccess
	limit := 50

	_, err := svc.ListDeposits(context.Background(), DepositQuery{
		Coin:      "usdt",
		TxID:      "0xabc",
		Status:    &status,
		StartTime: &start,
		EndTime:   &end,
		Offset:    20,
		Limit:     &limit,
	})
	require.NoError(t, err)

	require.Len(t, client.depositHistoryCalls, 1)
	sent := client.depositHistoryCalls[0]
	assert.Equal(t, "USDT", sent.Coin, "the coin is upper-cased for Binance")
	assert.Equal(t, "0xabc", sent.TxID)
	require.NotNil(t, sent.Status)
	assert.Equal(t, 1, *sent.Status)
	require.NotNil(t, sent.StartTimeMS)
	assert.Equal(t, start.UnixMilli(), *sent.StartTimeMS)
	require.NotNil(t, sent.EndTimeMS)
	assert.Equal(t, end.UnixMilli(), *sent.EndTimeMS)
	require.NotNil(t, sent.Offset)
	assert.Equal(t, 20, *sent.Offset)
	require.NotNil(t, sent.Limit)
	assert.Equal(t, 50, *sent.Limit)
}

func TestListDepositsAppliesDefaultLimitAndOmitsAbsentWindow(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.ListDeposits(context.Background(), DepositQuery{})
	require.NoError(t, err)

	sent := client.depositHistoryCalls[0]
	require.NotNil(t, sent.Limit)
	assert.Equal(t, DefaultLimit, *sent.Limit)
	assert.Nil(t, sent.StartTimeMS, "an absent window is left to Binance's own default")
	assert.Nil(t, sent.EndTimeMS)
	assert.Nil(t, sent.Status)
}

func TestListDepositsRejectsUnusableStatusFilter(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	status := DepositStatusUnknown
	_, err := svc.ListDeposits(context.Background(), DepositQuery{Status: &status})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	assert.Empty(t, client.depositHistoryCalls, "an unusable filter must not reach Binance")
}

func TestListDepositsValidatesWindowAndPaging(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	end := time.Now().UTC()
	tooWide := end.Add(-(MaxWindowDays*24*time.Hour + time.Hour))

	_, err := svc.ListDeposits(context.Background(), DepositQuery{StartTime: &tooWide, EndTime: &end})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	tooBig := MaxLimit + 1
	_, err = svc.ListDeposits(context.Background(), DepositQuery{Limit: &tooBig})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	assert.Empty(t, client.depositHistoryCalls)
}

func TestListWithdrawalsMapsAndEnriches(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{{
		ID:              "binance-1",
		Amount:          "8.91000000",
		TransactionFee:  "0.004",
		Coin:            "USDT",
		Status:          6,
		Address:         "0x94df",
		TxID:            "0xb5ef",
		ApplyTime:       "2019-10-12 11:12:02",
		Network:         "ETH",
		WithdrawOrderID: "our-order-1",
		Info:            "all good",
		CompleteTime:    "2023-03-23 16:52:41",
	}}}

	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID:     "our-order-1",
		BinanceWithdrawID: strPtr("binance-1"),
		Coin:              "USDT",
		Network:           "ETH",
		Address:           "0x94df",
		Amount:            dec("8.91"),
		SubmitState:       string(SubmitStateSubmitted),
		CreatedAt:         time.Date(2026, 8, 12, 9, 14, 0, 0, time.UTC),
	})

	svc := NewService(client, repo)

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	w := got[0]
	require.NotNil(t, w.BinanceWithdrawID)
	assert.Equal(t, "binance-1", *w.BinanceWithdrawID)
	require.NotNil(t, w.Status)
	assert.Equal(t, WithdrawStatusCompleted, *w.Status)
	require.NotNil(t, w.StatusCode)
	assert.Equal(t, 6, *w.StatusCode)
	require.NotNil(t, w.TransactionFee)
	assert.True(t, dec("0.004").Equal(*w.TransactionFee))
	require.NotNil(t, w.ApplyTime)
	assert.Equal(t, time.Date(2019, 10, 12, 11, 12, 2, 0, time.UTC), *w.ApplyTime)
	require.NotNil(t, w.CompleteTime)
	assert.Equal(t, time.Date(2023, 3, 23, 16, 52, 41, 0, time.UTC), *w.CompleteTime)

	// Enriched from the local row.
	require.NotNil(t, w.ClientOrderID)
	assert.Equal(t, "our-order-1", *w.ClientOrderID)
	require.NotNil(t, w.SubmitState)
	assert.Equal(t, SubmitStateSubmitted, *w.SubmitState)
	require.NotNil(t, w.CreatedAt)
}

// A withdrawal made outside this service has no local row; the local-only fields
// must be nil rather than fabricated.
func TestListWithdrawalsWithoutLocalRow(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{{
		ID: "foreign-1", Amount: "1.0", Coin: "BTC", Status: 6, Network: "BTC",
	}}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	assert.Nil(t, got[0].ClientOrderID)
	assert.Nil(t, got[0].SubmitState)
	assert.Nil(t, got[0].CreatedAt)
	require.NotNil(t, got[0].BinanceWithdrawID)
	assert.Equal(t, "foreign-1", *got[0].BinanceWithdrawID)
}

// Binance omits network on older records, so it must stay nil rather than "".
func TestListWithdrawalsHandlesMissingOptionalFields(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{{
		ID: "x", Amount: "1.0", Coin: "BTC", Status: 4,
	}}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)

	w := got[0]
	assert.Nil(t, w.Network)
	assert.Nil(t, w.TransactionFee)
	assert.Nil(t, w.TxID)
	assert.Nil(t, w.ApplyTime)
	assert.Nil(t, w.CompleteTime)
	assert.Nil(t, w.Info)
}

func TestListWithdrawalsPreservesUnknownStatusCode(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "x", Amount: "1.0", Coin: "BTC", Status: 99},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{})
	require.NoError(t, err)

	require.NotNil(t, got[0].Status)
	assert.Equal(t, WithdrawStatusUnknown, *got[0].Status)
	require.NotNil(t, got[0].StatusCode)
	assert.Equal(t, 99, *got[0].StatusCode)
}

func TestListWithdrawalsTranslatesFilters(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	start := time.Date(2026, 8, 8, 0, 0, 0, 0, time.UTC)
	end := time.Date(2026, 8, 10, 0, 0, 0, 0, time.UTC)
	status := WithdrawStatusProcessing
	limit := 25

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		Coin:      "usdt",
		Status:    &status,
		StartTime: &start,
		EndTime:   &end,
		Offset:    5,
		Limit:     &limit,
	})
	require.NoError(t, err)

	sent := client.withdrawHistoryQueries()[0]
	assert.Equal(t, "USDT", sent.Coin)
	require.NotNil(t, sent.Status)
	assert.Equal(t, 4, *sent.Status)
	require.NotNil(t, sent.StartTimeMS)
	assert.Equal(t, start.UnixMilli(), *sent.StartTimeMS)
	require.NotNil(t, sent.Offset)
	assert.Equal(t, 5, *sent.Offset)
	require.NotNil(t, sent.Limit)
	assert.Equal(t, 25, *sent.Limit)
}

// Binance narrows the window to 7 days once withdrawOrderId is in play, so the
// wider 90-day allowance must not apply here.
func TestListWithdrawalsEnforcesSevenDayWindowWithClientOrderID(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	end := time.Now().UTC()
	eightDaysAgo := end.Add(-8 * 24 * time.Hour)

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		ClientOrderID: "our-order-1",
		StartTime:     &eightDaysAgo,
		EndTime:       &end,
	})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
	assert.Contains(t, err.Error(), "7")

	assert.Empty(t, client.withdrawHistoryQueries())

	// The same window is fine without the client order id filter.
	_, err = svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		StartTime: &eightDaysAgo,
		EndTime:   &end,
	})
	require.NoError(t, err)
}

// A non-empty client_order_id with surrounding whitespace must be trimmed
// before being sent to Binance, exactly like the other filters.
func TestListWithdrawalsTrimsNonEmptyClientOrderID(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{ClientOrderID: "  our-order-1  "})
	require.NoError(t, err)
	assert.Equal(t, "our-order-1", client.withdrawHistoryQueries()[0].WithdrawOrderID)
}

// A whitespace-only client_order_id is equivalent to none supplied at all: it
// must not silently narrow the window to Binance's 7-day limit, nor be sent to
// Binance literally.
func TestListWithdrawalsTreatsWhitespaceOnlyClientOrderIDAsAbsent(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	end := time.Now().UTC()
	eightDaysAgo := end.Add(-8 * 24 * time.Hour)

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{
		ClientOrderID: "   ",
		StartTime:     &eightDaysAgo,
		EndTime:       &end,
	})
	require.NoError(t, err, "whitespace-only must not narrow the window to 7 days")
	assert.Empty(t, client.withdrawHistoryQueries()[0].WithdrawOrderID,
		"whitespace-only must not be sent to Binance literally")
}

func TestListWithdrawalsPassesClientOrderIDAsWithdrawOrderID(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{ClientOrderID: "our-order-1"})
	require.NoError(t, err)

	assert.Equal(t, "our-order-1", client.withdrawHistoryQueries()[0].WithdrawOrderID)
}

func TestGetWithdrawalUsesIDList(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "binance-1", Amount: "1.0", Coin: "BTC", Status: 6, Network: "BTC"},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.GetWithdrawal(context.Background(), "binance-1")
	require.NoError(t, err)

	require.NotNil(t, got.BinanceWithdrawID)
	assert.Equal(t, "binance-1", *got.BinanceWithdrawID)

	sent := client.withdrawHistoryQueries()[0]
	assert.Equal(t, []string{"binance-1"}, sent.IDList,
		"a single withdrawal is fetched by idList, which needs no time window")
	assert.Nil(t, sent.StartTimeMS)
	assert.Nil(t, sent.EndTimeMS)
}

func TestGetWithdrawalReportsNotFound(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc := NewService(client, newFakeRepo())

	_, err := svc.GetWithdrawal(context.Background(), "missing")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

func TestGetWithdrawalRejectsEmptyID(t *testing.T) {
	client := &fakeCapitalClient{}
	svc := NewService(client, newFakeRepo())

	_, err := svc.GetWithdrawal(context.Background(), "  ")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
	assert.Empty(t, client.withdrawHistoryQueries())
}

// Ignores the Binance record whose id was not asked for, guarding against a
// filter Binance did not honour.
func TestGetWithdrawalIgnoresUnrelatedRecords(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "other", Amount: "1.0", Coin: "BTC", Status: 6},
		{ID: "binance-1", Amount: "2.0", Coin: "ETH", Status: 4},
	}}
	svc := NewService(client, newFakeRepo())

	got, err := svc.GetWithdrawal(context.Background(), "binance-1")
	require.NoError(t, err)

	assert.Equal(t, "ETH", got.Coin)
}

func TestListWithdrawalRequestsReadsLocalRowsFirst(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "pending-1",
		Coin:          "USDT",
		Network:       "ETH",
		Address:       "0xabc",
		Amount:        dec("5"),
		SubmitState:   string(SubmitStatePending),
		CreatedAt:     time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{}
	svc := NewService(client, repo)

	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err)
	require.Len(t, got, 1)

	w := got[0]
	require.NotNil(t, w.ClientOrderID)
	assert.Equal(t, "pending-1", *w.ClientOrderID)
	require.NotNil(t, w.SubmitState)
	assert.Equal(t, SubmitStatePending, *w.SubmitState)

	// A pending row has no Binance id, so its live status is unknown.
	assert.Nil(t, w.Status)
	assert.Nil(t, w.StatusCode)
	assert.Nil(t, w.BinanceWithdrawID)
	assert.Empty(t, client.withdrawHistoryQueries(), "a pending row needs no Binance lookup")
}

func TestListWithdrawalRequestsEnrichesSubmittedRows(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "pending-1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStatePending),
		CreatedAt: time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})
	repo.seed(store.Record{
		ClientOrderID: "submitted-1", BinanceWithdrawID: strPtr("binance-1"),
		Coin: "USDT", Network: "ETH", Address: "0xb",
		Amount: dec("2"), SubmitState: string(SubmitStateSubmitted),
		CreatedAt: time.Date(2026, 8, 12, 9, 5, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "binance-1", Amount: "2", Coin: "USDT", Status: 6, Network: "ETH", TxID: "0xtx"},
	}}
	svc := NewService(client, repo)

	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err)
	require.Len(t, got, 2)

	byID := map[string]Withdrawal{}
	for _, w := range got {
		byID[*w.ClientOrderID] = w
	}

	submitted := byID["submitted-1"]
	require.NotNil(t, submitted.Status)
	assert.Equal(t, WithdrawStatusCompleted, *submitted.Status)
	require.NotNil(t, submitted.TxID)
	assert.Equal(t, "0xtx", *submitted.TxID)

	pending := byID["pending-1"]
	assert.Nil(t, pending.Status)

	// Only the submitted row's id is looked up, in a single batched call.
	queries := client.withdrawHistoryQueries()
	require.Len(t, queries, 1)
	assert.Equal(t, []string{"binance-1"}, queries[0].IDList)
}

// Binance caps idList at 45, so a larger page must be split across calls.
func TestListWithdrawalRequestsBatchesIDListAtBinanceLimit(t *testing.T) {
	repo := newFakeRepo()
	total := binance.MaxIDListSize*2 + 3 // 93 submitted rows
	for i := 0; i < total; i++ {
		id := "binance-" + itoa(i)
		repo.seed(store.Record{
			ClientOrderID:     "order-" + itoa(i),
			BinanceWithdrawID: &id,
			Coin:              "USDT",
			Network:           "ETH",
			Address:           "0xa",
			Amount:            dec("1"),
			SubmitState:       string(SubmitStateSubmitted),
			CreatedAt:         time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
		})
	}

	client := &fakeCapitalClient{}
	client.withdrawHistoryFunc = func(q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
		out := make([]binance.WithdrawRecord, 0, len(q.IDList))
		for _, id := range q.IDList {
			out = append(out, binance.WithdrawRecord{ID: id, Amount: "1", Coin: "USDT", Status: 6})
		}
		return out, nil
	}
	svc := NewService(client, repo)

	limit := total
	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{Limit: &limit})
	require.NoError(t, err)
	require.Len(t, got, total)

	queries := client.withdrawHistoryQueries()
	assert.Len(t, queries, 3, "93 ids split into batches of at most 45")
	for _, q := range queries {
		assert.LessOrEqual(t, len(q.IDList), binance.MaxIDListSize)
	}

	for _, w := range got {
		require.NotNil(t, w.Status, "every submitted row must be enriched")
		assert.Equal(t, WithdrawStatusCompleted, *w.Status)
	}
}

func TestListWithdrawalRequestsFiltersBySubmitState(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "p1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStatePending),
	})
	repo.seed(store.Record{
		ClientOrderID: "s1", BinanceWithdrawID: strPtr("b1"), Coin: "USDT",
		Network: "ETH", Address: "0xb", Amount: dec("1"),
		SubmitState: string(SubmitStateSubmitted),
	})

	svc := NewService(&fakeCapitalClient{}, repo)

	state := SubmitStatePending
	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{SubmitState: &state})
	require.NoError(t, err)
	require.Len(t, got, 1)
	assert.Equal(t, "p1", *got[0].ClientOrderID)
}

func TestListWithdrawalRequestsRejectsUnknownSubmitState(t *testing.T) {
	svc := NewService(&fakeCapitalClient{}, newFakeRepo())

	bogus := SubmitState("nonsense")
	_, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{SubmitState: &bogus})
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
}

// Enrichment is a convenience: if Binance is unreachable, the local records are
// still worth returning, because they are exactly what a reconciliation caller
// needs during an outage.
func TestListWithdrawalRequestsSurvivesBinanceFailure(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "s1", BinanceWithdrawID: strPtr("b1"), Coin: "USDT",
		Network: "ETH", Address: "0xb", Amount: dec("1"),
		SubmitState: string(SubmitStateSubmitted),
	})

	client := &fakeCapitalClient{withdrawHistoryErr: &binance.APIError{
		HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: "bad gateway",
	}}
	svc := NewService(client, repo)

	got, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err, "a Binance outage must not hide our own records")
	require.Len(t, got, 1)

	assert.Equal(t, "s1", *got[0].ClientOrderID)
	assert.Nil(t, got[0].Status, "live status is simply unavailable")
}

func TestGetWithdrawalRequestMergesLiveStatus(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "s1", BinanceWithdrawID: strPtr("b1"), Coin: "USDT",
		Network: "ETH", Address: "0xb", Amount: dec("2"),
		SubmitState: string(SubmitStateSubmitted),
		CreatedAt:   time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{
		{ID: "b1", Amount: "2", Coin: "USDT", Status: 4, TransactionFee: "0.01"},
	}}
	svc := NewService(client, repo)

	got, err := svc.GetWithdrawalRequest(context.Background(), "s1")
	require.NoError(t, err)

	require.NotNil(t, got.Status)
	assert.Equal(t, WithdrawStatusProcessing, *got.Status)
	require.NotNil(t, got.TransactionFee)
	assert.True(t, dec("0.01").Equal(*got.TransactionFee))
	require.NotNil(t, got.SubmitState)
	assert.Equal(t, SubmitStateSubmitted, *got.SubmitState)
}

// The flow that matters most after a timeout.
func TestGetWithdrawalRequestReportsPendingWithNoLiveStatus(t *testing.T) {
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "p1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStatePending),
		CreatedAt: time.Date(2026, 8, 12, 9, 0, 0, 0, time.UTC),
	})

	client := &fakeCapitalClient{}
	svc := NewService(client, repo)

	got, err := svc.GetWithdrawalRequest(context.Background(), "p1")
	require.NoError(t, err)

	require.NotNil(t, got.SubmitState)
	assert.Equal(t, SubmitStatePending, *got.SubmitState)
	assert.Nil(t, got.Status, "pending plus no status is the explicit outcome-unknown signal")
	assert.Nil(t, got.BinanceWithdrawID)
	assert.Empty(t, client.withdrawHistoryQueries())
}

func TestGetWithdrawalRequestSurfacesFailureMessage(t *testing.T) {
	code := -4026
	msg := "Insufficient balance."
	repo := newFakeRepo()
	repo.seed(store.Record{
		ClientOrderID: "f1", Coin: "USDT", Network: "ETH", Address: "0xa",
		Amount: dec("1"), SubmitState: string(SubmitStateFailed),
		BinanceErrorCode: &code, BinanceErrorMsg: &msg,
	})

	svc := NewService(&fakeCapitalClient{}, repo)

	got, err := svc.GetWithdrawalRequest(context.Background(), "f1")
	require.NoError(t, err)

	require.NotNil(t, got.Info)
	assert.Equal(t, "Insufficient balance.", *got.Info)
	assert.Equal(t, SubmitStateFailed, *got.SubmitState)
}

func TestGetWithdrawalRequestReportsNotFound(t *testing.T) {
	svc := NewService(&fakeCapitalClient{}, newFakeRepo())

	_, err := svc.GetWithdrawalRequest(context.Background(), "nope")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrNotFound))
}

func TestGetWithdrawalRequestRejectsEmptyID(t *testing.T) {
	svc := NewService(&fakeCapitalClient{}, newFakeRepo())

	_, err := svc.GetWithdrawalRequest(context.Background(), "   ")
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
}

func itoa(i int) string { return strconv.Itoa(i) }
