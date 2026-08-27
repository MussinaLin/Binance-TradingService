package wallet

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

func captureService(t *testing.T, client *fakeCapitalClient, repo *fakeRepo) (*Service, *bytes.Buffer) {
	t.Helper()
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return newTestService(t, client, repo, WithLogger(logger)), &buf
}

// Every Binance call is traced before it is sent and after it returns. For the
// withdrawal submission the full parameter set is logged, destination address
// included -- a deliberate project decision, so it needs a test holding it in
// place. See CLAUDE.md's "DO appear in the application log" row.
func TestSubmitWithdrawalLogsTheCallAndItsParameters(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	svc, buf := captureService(t, client, newFakeRepo())

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "submitting withdrawal to binance", "the call must be logged before it is sent")
	assert.Contains(t, logged, "binance accepted withdrawal", "the outcome must be logged after it returns")
	assert.Contains(t, logged, "generated-id")
	assert.Contains(t, logged, "binance-123")
	assert.Contains(t, logged, "USDT")
	assert.Contains(t, logged, "0x94df8b352de7f46f64b01d3666bf6e936e44ce60")
	assert.Contains(t, logged, "8.91")
}

// The unknown-outcome branch is the one that most needs a trace: the row is left
// pending precisely because we do not know whether the money moved.
func TestSubmitWithdrawalLogsAnUnknownOutcome(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyErr: &binance.APIError{
		Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded",
	}}
	repo := newFakeRepo()
	svc, buf := captureService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	assert.Equal(t, "pending", repo.state("generated-id"), "the row must stay pending")
	logged := buf.String()
	assert.Contains(t, logged, "withdrawal outcome unknown")
	assert.Contains(t, logged, "generated-id")
	assert.Contains(t, logged, "kind=network")
}

func TestSubmitWithdrawalLogsAnUnrecognisedErrorShape(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyErr: errors.New("something entirely unexpected")}
	repo := newFakeRepo()
	svc, buf := captureService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	assert.Equal(t, "pending", repo.state("generated-id"))
	logged := buf.String()
	assert.Contains(t, logged, "unrecognised error")
	assert.Contains(t, logged, "something entirely unexpected")
}

func TestListDepositsLogsTheCallAndTheResultCount(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryResp: []binance.DepositRecord{
		{ID: "d1", Coin: "USDT", Network: "ETH", Amount: "1", Status: 1, InsertTime: 1700000000000},
	}}
	svc, buf := captureService(t, client, newFakeRepo())

	_, err := svc.ListDeposits(context.Background(), DepositQuery{Coin: "USDT"})
	require.NoError(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "querying binance deposit history")
	assert.Contains(t, logged, "binance returned deposit history")
	assert.Contains(t, logged, "records=1")
}

func TestListDepositsLogsAFailure(t *testing.T) {
	client := &fakeCapitalClient{depositHistoryErr: &binance.APIError{
		HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: "bad gateway",
	}}
	svc, buf := captureService(t, client, newFakeRepo())

	_, err := svc.ListDeposits(context.Background(), DepositQuery{Coin: "USDT"})
	require.Error(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "querying binance deposit history")
	assert.Contains(t, logged, "binance deposit history query failed")
}

func TestListWithdrawalsLogsTheCallAndTheResultCount(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryResp: []binance.WithdrawRecord{}}
	svc, buf := captureService(t, client, newFakeRepo())

	_, err := svc.ListWithdrawals(context.Background(), WithdrawalQuery{Coin: "USDT"})
	require.NoError(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "querying binance withdraw history")
	assert.Contains(t, logged, "binance returned withdraw history")
	assert.Contains(t, logged, "records=0")
}

func TestGetWithdrawalLogsTheCall(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryErr: &binance.APIError{
		Kind: binance.ErrKindNetwork, Msg: "timeout",
	}}
	svc, buf := captureService(t, client, newFakeRepo())

	_, err := svc.GetWithdrawal(context.Background(), "abc123")
	require.Error(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "querying binance for one withdrawal")
	assert.Contains(t, logged, "binance single-withdrawal query failed")
	assert.Contains(t, logged, "abc123")
}

// Enrichment failures are swallowed so a Binance outage still returns our own
// records -- but the swallow must leave a trace, or a response missing its live
// status looks like a bug with no explanation.
func TestWithdrawalEnrichmentFailureIsLoggedNotSilent(t *testing.T) {
	client := &fakeCapitalClient{withdrawHistoryFunc: func(q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
		if len(q.IDList) > 0 {
			return nil, &binance.APIError{Kind: binance.ErrKindServer, HTTPStatus: 503, Msg: "unavailable"}
		}
		return []binance.WithdrawRecord{}, nil
	}}
	repo := newFakeRepo()
	binanceID := "binance-abc"
	repo.seed(store.Record{
		ClientOrderID:     "cid-1",
		BinanceWithdrawID: &binanceID,
		Coin:              "USDT",
		Network:           "ETH",
		Address:           "0xabc",
		Amount:            dec("1.5"),
		SubmitState:       string(SubmitStateSubmitted),
		CreatedAt:         time.Date(2026, 8, 27, 0, 0, 0, 0, time.UTC),
	})
	svc, buf := captureService(t, client, repo)

	_, err := svc.ListWithdrawalRequests(context.Background(), WithdrawalRequestQuery{})
	require.NoError(t, err, "an enrichment failure must not fail the read")

	logged := buf.String()
	assert.Contains(t, logged, "enriching withdrawals from binance")
	assert.Contains(t, logged, "withdrawal enrichment failed")
}
