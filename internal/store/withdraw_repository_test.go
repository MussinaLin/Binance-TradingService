//go:build integration

// These tests run against a real PostgreSQL instance, because the behaviour
// under test IS the database's: unique constraints, a partial unique index, and
// NUMERIC precision. A fake would prove nothing about any of them.
//
// Run with: make test-integration
// Requires: TEST_DATABASE_URL pointing at a database where db/schema.sql has
// been applied. The local stack works: docker compose up -d db, then
// TEST_DATABASE_URL=postgres://binance:binance@localhost:5432/binance_trading?sslmode=disable
package store

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/store/postgres"
)

func testRepo(t *testing.T) (*WithdrawRepository, *pgxpool.Pool) {
	t.Helper()

	dsn := os.Getenv("TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("TEST_DATABASE_URL is not set; skipping integration test")
	}

	ctx := context.Background()
	pool, err := postgres.NewPool(ctx, dsn)
	require.NoError(t, err)
	t.Cleanup(pool.Close)

	return NewWithdrawRepository(pool), pool
}

// uniqueClientOrderID keeps tests independent without truncating a table the
// developer may also be using by hand.
func uniqueClientOrderID(t *testing.T) string {
	t.Helper()
	return "test-" + uuid.NewString()
}

// uniqueCoin returns a coin symbol no other test run can collide with. A
// timestamp-derived value is not sufficient: the table is never truncated, so a
// narrow modulo collides with rows left behind by earlier runs.
func uniqueCoin(t *testing.T) string {
	t.Helper()
	return "TST" + strings.ToUpper(strings.ReplaceAll(uuid.NewString(), "-", "")[:12])
}

func sampleParams(t *testing.T) CreateParams {
	t.Helper()
	tag := "101764890"
	walletType := 0
	return CreateParams{
		AccountID:      "default",
		ClientOrderID:  uniqueClientOrderID(t),
		Coin:           "USDT",
		Network:        "ETH",
		Address:        "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		AddressTag:     &tag,
		Amount:         decimal.RequireFromString("8.91"),
		WalletType:     &walletType,
		RequestPayload: []byte(`{"coin":"USDT"}`),
	}
}

func TestCreateReturnsPendingRecord(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	rec, err := repo.Create(ctx, params)
	require.NoError(t, err)

	assert.NotZero(t, rec.ID)
	assert.Equal(t, params.ClientOrderID, rec.ClientOrderID)
	assert.Equal(t, "pending", rec.SubmitState, "a new row is pending until Binance answers")
	assert.Nil(t, rec.BinanceWithdrawID)
	assert.Equal(t, "USDT", rec.Coin)
	assert.Equal(t, "ETH", rec.Network)
	require.NotNil(t, rec.AddressTag)
	assert.Equal(t, "101764890", *rec.AddressTag)
	require.NotNil(t, rec.WalletType)
	assert.Equal(t, 0, *rec.WalletType)
	assert.True(t, params.Amount.Equal(rec.Amount))
	assert.False(t, rec.CreatedAt.IsZero())
}

// The whole point of NUMERIC(38,18) plus text round-tripping.
func TestAmountRoundTripsWithoutPrecisionLoss(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	for _, raw := range []string{
		"0.000000000000000001", // the smallest value the scale allows
		"8.910000000000000000",
		"123456789012345678.123456789012345678", // 38 significant digits
		"0.1",
		"1",
	} {
		t.Run(raw, func(t *testing.T) {
			params := sampleParams(t)
			params.Amount = decimal.RequireFromString(raw)

			created, err := repo.Create(ctx, params)
			require.NoError(t, err)
			assert.True(t, params.Amount.Equal(created.Amount),
				"create returned %s, want %s", created.Amount, params.Amount)

			fetched, err := repo.GetByClientOrderID(ctx, params.ClientOrderID)
			require.NoError(t, err)
			assert.True(t, params.Amount.Equal(fetched.Amount),
				"fetch returned %s, want %s", fetched.Amount, params.Amount)
		})
	}
}

func TestCreateRejectsNonPositiveAmount(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	for _, raw := range []string{"0", "-1"} {
		t.Run(raw, func(t *testing.T) {
			params := sampleParams(t)
			params.Amount = decimal.RequireFromString(raw)

			_, err := repo.Create(ctx, params)
			require.Error(t, err, "the CHECK (amount > 0) constraint must reject this")
		})
	}
}

func TestCreateRejectsDuplicateClientOrderID(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	_, err = repo.Create(ctx, params)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDuplicateClientOrderID),
		"a unique violation must surface as ErrDuplicateClientOrderID, got %v", err)
}

func TestMarkSubmittedSetsBinanceID(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	binanceID := uuid.NewString()
	require.NoError(t, repo.MarkSubmitted(ctx, params.ClientOrderID, binanceID))

	rec, err := repo.GetByClientOrderID(ctx, params.ClientOrderID)
	require.NoError(t, err)
	assert.Equal(t, "submitted", rec.SubmitState)
	require.NotNil(t, rec.BinanceWithdrawID)
	assert.Equal(t, binanceID, *rec.BinanceWithdrawID)
	assert.True(t, rec.UpdatedAt.After(rec.CreatedAt) || rec.UpdatedAt.Equal(rec.CreatedAt))
}

func TestMarkFailedStoresBinanceError(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	params := sampleParams(t)
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	require.NoError(t, repo.MarkFailed(ctx, params.ClientOrderID, -4026, "Insufficient balance."))

	rec, err := repo.GetByClientOrderID(ctx, params.ClientOrderID)
	require.NoError(t, err)
	assert.Equal(t, "failed", rec.SubmitState)
	require.NotNil(t, rec.BinanceErrorCode)
	assert.Equal(t, -4026, *rec.BinanceErrorCode)
	require.NotNil(t, rec.BinanceErrorMsg)
	assert.Equal(t, "Insufficient balance.", *rec.BinanceErrorMsg)
	assert.Nil(t, rec.BinanceWithdrawID)
}

func TestMarkSubmittedAndMarkFailedReportMissingRows(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	err := repo.MarkSubmitted(ctx, uniqueClientOrderID(t), "some-id")
	assert.True(t, errors.Is(err, ErrNotFound), "got %v", err)

	err = repo.MarkFailed(ctx, uniqueClientOrderID(t), -1, "nope")
	assert.True(t, errors.Is(err, ErrNotFound), "got %v", err)
}

func TestGetByClientOrderIDReportsNotFound(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	_, err := repo.GetByClientOrderID(ctx, uniqueClientOrderID(t))
	assert.True(t, errors.Is(err, ErrNotFound), "got %v", err)
}

// The partial unique index must allow many NULL binance_withdraw_id rows, since
// every timed-out submission leaves one.
func TestManyPendingRowsCoexistWithNullBinanceID(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	for i := 0; i < 3; i++ {
		params := sampleParams(t)
		_, err := repo.Create(ctx, params)
		require.NoError(t, err, "pending row %d collided; the unique index on binance_withdraw_id is not partial", i)
	}
}

func TestDuplicateBinanceWithdrawIDIsRejected(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	binanceID := uuid.NewString()

	first := sampleParams(t)
	_, err := repo.Create(ctx, first)
	require.NoError(t, err)
	require.NoError(t, repo.MarkSubmitted(ctx, first.ClientOrderID, binanceID))

	second := sampleParams(t)
	_, err = repo.Create(ctx, second)
	require.NoError(t, err)

	err = repo.MarkSubmitted(ctx, second.ClientOrderID, binanceID)
	require.Error(t, err, "two rows must not claim the same Binance withdrawal id")
}

func TestGetByBinanceIDs(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	ids := make([]string, 3)
	for i := range ids {
		params := sampleParams(t)
		_, err := repo.Create(ctx, params)
		require.NoError(t, err)
		ids[i] = uuid.NewString()
		require.NoError(t, repo.MarkSubmitted(ctx, params.ClientOrderID, ids[i]))
	}

	records, err := repo.GetByBinanceIDs(ctx, ids)
	require.NoError(t, err)
	assert.Len(t, records, 3)

	found := map[string]bool{}
	for _, rec := range records {
		require.NotNil(t, rec.BinanceWithdrawID)
		found[*rec.BinanceWithdrawID] = true
	}
	for _, id := range ids {
		assert.True(t, found[id], "expected %s in the result", id)
	}
}

func TestGetByBinanceIDsWithEmptyInputReturnsEmpty(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	records, err := repo.GetByBinanceIDs(ctx, nil)
	require.NoError(t, err, "an empty id list must not reach the database as a broken query")
	assert.Empty(t, records)
}

func TestListFiltersBySubmitState(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	coin := uniqueCoin(t)

	pending := sampleParams(t)
	pending.Coin = coin
	_, err := repo.Create(ctx, pending)
	require.NoError(t, err)

	submitted := sampleParams(t)
	submitted.Coin = coin
	_, err = repo.Create(ctx, submitted)
	require.NoError(t, err)
	require.NoError(t, repo.MarkSubmitted(ctx, submitted.ClientOrderID, uuid.NewString()))

	state := "pending"
	records, err := repo.List(ctx, ListFilter{SubmitState: &state, Coin: &coin, Limit: 100})
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, pending.ClientOrderID, records[0].ClientOrderID)
}

func TestListFiltersByCoinAndAppliesPaging(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	coin := uniqueCoin(t)
	for i := 0; i < 3; i++ {
		params := sampleParams(t)
		params.Coin = coin
		_, err := repo.Create(ctx, params)
		require.NoError(t, err)
	}

	all, err := repo.List(ctx, ListFilter{Coin: &coin, Limit: 100})
	require.NoError(t, err)
	require.Len(t, all, 3)

	page, err := repo.List(ctx, ListFilter{Coin: &coin, Limit: 2})
	require.NoError(t, err)
	assert.Len(t, page, 2)

	rest, err := repo.List(ctx, ListFilter{Coin: &coin, Limit: 2, Offset: 2})
	require.NoError(t, err)
	assert.Len(t, rest, 1)

	// Ordering is newest-first and stable, so paging cannot repeat or skip rows.
	assert.Equal(t, all[0].ID, page[0].ID)
	assert.Equal(t, all[2].ID, rest[0].ID)
}

func TestListFiltersByTimeWindow(t *testing.T) {
	repo, _ := testRepo(t)
	ctx := context.Background()

	coin := uniqueCoin(t)
	before := time.Now().UTC().Add(-time.Minute)

	params := sampleParams(t)
	params.Coin = coin
	_, err := repo.Create(ctx, params)
	require.NoError(t, err)

	after := time.Now().UTC().Add(time.Minute)

	inWindow, err := repo.List(ctx, ListFilter{Coin: &coin, StartTime: &before, EndTime: &after, Limit: 100})
	require.NoError(t, err)
	assert.Len(t, inWindow, 1)

	longAgo := time.Now().UTC().Add(-48 * time.Hour)
	stillAgo := time.Now().UTC().Add(-47 * time.Hour)
	outOfWindow, err := repo.List(ctx, ListFilter{Coin: &coin, StartTime: &longAgo, EndTime: &stillAgo, Limit: 100})
	require.NoError(t, err)
	assert.Empty(t, outOfWindow)
}
