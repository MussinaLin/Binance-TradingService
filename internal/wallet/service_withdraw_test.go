package wallet

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

func newTestService(t *testing.T, client *fakeCapitalClient, repo *fakeRepo, opts ...ServiceOption) *Service {
	t.Helper()
	base := []ServiceOption{WithIDGenerator(func() string { return "generated-id" })}
	return NewService(client, repo, append(base, opts...)...)
}

func TestSubmitWithdrawalHappyPath(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	got, err := svc.SubmitWithdrawal(context.Background(), SubmitWithdrawal{
		Coin:    "usdt", // lower case on purpose: Binance expects upper
		Network: "eth",
		Address: "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		Amount:  dec("8.91"),
	})
	require.NoError(t, err)

	require.NotNil(t, got.ClientOrderID)
	assert.Equal(t, "generated-id", *got.ClientOrderID)
	require.NotNil(t, got.BinanceWithdrawID)
	assert.Equal(t, "binance-123", *got.BinanceWithdrawID)
	require.NotNil(t, got.SubmitState)
	assert.Equal(t, SubmitStateSubmitted, *got.SubmitState)
	assert.True(t, dec("8.91").Equal(got.Amount))

	assert.Equal(t, string(SubmitStateSubmitted), repo.state("generated-id"))
	stored := repo.get("generated-id")
	require.NotNil(t, stored.BinanceWithdrawID)
	assert.Equal(t, "binance-123", *stored.BinanceWithdrawID)

	// Coin and network are normalised to upper case before reaching Binance.
	sent := client.lastWithdrawApply()
	assert.Equal(t, "USDT", sent.Coin)
	assert.Equal(t, "ETH", sent.Network)
	assert.Equal(t, "8.91", sent.Amount, "the amount crosses as an exact decimal string")
	assert.Equal(t, "generated-id", sent.WithdrawOrderID)
}

// The row must exist before Binance is called, which is what makes a timeout
// recoverable. The probe reads the row's state from inside the Binance call.
func TestSubmitWithdrawalWritesRowBeforeCallingBinance(t *testing.T) {
	repo := newFakeRepo()

	var stateAtCallTime string
	probe := &probeClient{
		resp: binance.WithdrawResponse{ID: "binance-123"},
		onWithdrawApply: func() {
			stateAtCallTime = repo.state("generated-id")
		},
	}

	svc := NewService(probe, repo, WithIDGenerator(func() string { return "generated-id" }))

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	assert.Equal(t, string(SubmitStatePending), stateAtCallTime,
		"the row must already exist in pending state when Binance is called")
}

func TestSubmitWithdrawalUsesCallerSuppliedClientOrderID(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.ClientOrderID = "caller-order-1"

	got, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)

	assert.Equal(t, "caller-order-1", *got.ClientOrderID)
	assert.Equal(t, "caller-order-1", client.lastWithdrawApply().WithdrawOrderID)
	assert.Equal(t, string(SubmitStateSubmitted), repo.state("caller-order-1"))
}

// A timeout is the case where the client order id is the ONLY handle a caller
// ever gets, since the service generated it. If this is not surfaced, the
// recovery procedure the README documents is unreachable.
func TestSubmitWithdrawalTimeoutSurfacesClientOrderIDViaSubmitFailure(t *testing.T) {
	client := &fakeCapitalClient{
		withdrawApplyErr: &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded"},
	}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	var failure *SubmitFailure
	require.True(t, errors.As(err, &failure), "got %v", err)
	assert.Equal(t, "generated-id", failure.ClientOrderID)
	assert.Empty(t, failure.BinanceWithdrawID, "binance never answered, so there is no withdraw id")

	// Status mapping for the wrapped binance.APIError must be unaffected.
	var apiErr *binance.APIError
	require.True(t, errors.As(err, &apiErr))
	assert.Equal(t, binance.ErrKindNetwork, apiErr.Kind)
}

// A duplicate must be rejected before any money moves.
func TestSubmitWithdrawalRejectsDuplicateWithoutCallingBinance(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.ClientOrderID = "repeat-me"

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)
	require.Equal(t, 1, client.withdrawApplyCallCount())

	_, err = svc.SubmitWithdrawal(context.Background(), in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDuplicateClientOrderID), "got %v", err)

	assert.Equal(t, 1, client.withdrawApplyCallCount(),
		"a duplicate submission must never reach Binance")
}

// A caller supplying client_order_id for idempotency retries precisely so it can
// learn the original outcome. The 409 must come back with that record attached.
func TestSubmitWithdrawalDuplicateReturnsExistingRecord(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.ClientOrderID = "repeat-me"

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)

	_, err = svc.SubmitWithdrawal(context.Background(), in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDuplicateClientOrderID))

	var dup *DuplicateSubmission
	require.True(t, errors.As(err, &dup), "got %v", err)
	require.NotNil(t, dup.Existing, "the original record must be attached to the 409")
	require.NotNil(t, dup.Existing.ClientOrderID)
	assert.Equal(t, "repeat-me", *dup.Existing.ClientOrderID)
	require.NotNil(t, dup.Existing.BinanceWithdrawID)
	assert.Equal(t, "binance-123", *dup.Existing.BinanceWithdrawID)
}

// If fetching the original record fails, the 409 must still come back rather
// than being masked by that secondary failure.
func TestSubmitWithdrawalDuplicateFallsBackWhenFetchFails(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.ClientOrderID = "repeat-me"

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)

	repo.getErr = errors.New("connection reset by peer")
	_, err = svc.SubmitWithdrawal(context.Background(), in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrDuplicateClientOrderID))

	var dup *DuplicateSubmission
	require.True(t, errors.As(err, &dup), "got %v", err)
	assert.Nil(t, dup.Existing, "the fetch failed, so no record can be attached")
}

func TestSubmitWithdrawalMarksFailedOnBinanceRejection(t *testing.T) {
	client := &fakeCapitalClient{
		withdrawApplyErr: &binance.APIError{
			HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected,
		},
	}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	var apiErr *binance.APIError
	require.True(t, errors.As(err, &apiErr), "the Binance error must reach the caller intact")
	assert.Equal(t, -4026, apiErr.Code)

	assert.Equal(t, string(SubmitStateFailed), repo.state("generated-id"))
	stored := repo.get("generated-id")
	require.NotNil(t, stored.BinanceErrorCode)
	assert.Equal(t, -4026, *stored.BinanceErrorCode)
	require.NotNil(t, stored.BinanceErrorMsg)
	assert.Equal(t, "Insufficient balance.", *stored.BinanceErrorMsg)
	assert.Nil(t, stored.BinanceWithdrawID)
}

// An auth or rate-limit answer means Binance declined before executing, so the
// row is definitively failed.
func TestSubmitWithdrawalMarksFailedOnAuthAndRateLimit(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  *binance.APIError
	}{
		{"bad signature", &binance.APIError{HTTPStatus: 401, Code: -1022, Msg: "bad sig", Kind: binance.ErrKindAuth}},
		{"rate limited", &binance.APIError{HTTPStatus: 429, Code: -1003, Msg: "too many", Kind: binance.ErrKindRateLimit}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeCapitalClient{withdrawApplyErr: tc.err}
			repo := newFakeRepo()
			svc := newTestService(t, client, repo)

			_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
			require.Error(t, err)

			assert.Equal(t, string(SubmitStateFailed), repo.state("generated-id"),
				"Binance answered and declined, so the outcome is known")
		})
	}
}

// The most important test in the service. A network failure or a 5xx leaves the
// outcome genuinely unknown, so the row must stay pending.
func TestSubmitWithdrawalLeavesRowPendingWhenOutcomeIsUnknown(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"network failure", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "connection reset"}},
		{"timeout", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "context deadline exceeded"}},
		{"binance 5xx", &binance.APIError{HTTPStatus: 502, Kind: binance.ErrKindServer, Msg: "bad gateway"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeCapitalClient{withdrawApplyErr: tc.err}
			repo := newFakeRepo()
			svc := newTestService(t, client, repo)

			_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
			require.Error(t, err)

			assert.Equal(t, string(SubmitStatePending), repo.state("generated-id"),
				"the withdrawal may or may not have been delivered; pending records that")

			stored := repo.get("generated-id")
			assert.Nil(t, stored.BinanceWithdrawID)
			assert.Nil(t, stored.BinanceErrorCode)
		})
	}
}

// Binance must be called exactly once per submission, no matter how it fails.
func TestSubmitWithdrawalCallsBinanceExactlyOnce(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
	}{
		{"success", nil},
		{"rejection", &binance.APIError{HTTPStatus: 400, Code: -4026, Kind: binance.ErrKindRejected}},
		{"timeout", &binance.APIError{Kind: binance.ErrKindNetwork, Msg: "timeout"}},
		{"server error", &binance.APIError{HTTPStatus: 500, Kind: binance.ErrKindServer}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client := &fakeCapitalClient{
				withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"},
				withdrawApplyErr:  tc.err,
			}
			repo := newFakeRepo()
			svc := newTestService(t, client, repo)

			_, _ = svc.SubmitWithdrawal(context.Background(), validSubmit())

			assert.Equal(t, 1, client.withdrawApplyCallCount())
		})
	}
}

// Binance accepted the withdrawal but our bookkeeping failed. This is the most
// dangerous branch in the service: if the error reads like a failure to
// withdraw, a caller may retry and withdraw twice.
func TestSubmitWithdrawalReportsThatWithdrawalHappenedWhenBookkeepingFails(t *testing.T) {
	bookkeepingErr := errors.New("connection reset by peer")

	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()
	repo.markSubmittedErr = bookkeepingErr
	svc := newTestService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	// The message must make clear the money moved.
	assert.Contains(t, err.Error(), "binance-123", "the error must name the Binance withdrawal id")
	assert.Contains(t, err.Error(), "generated-id", "the error must name the client order id for reconciliation")
	assert.Contains(t, err.Error(), "was submitted",
		"the error must state the withdrawal happened, not that it failed")
	assert.True(t, errors.Is(err, bookkeepingErr), "the underlying repo error must be wrapped")

	assert.Equal(t, 1, client.withdrawApplyCallCount(),
		"Binance must not be called again after a bookkeeping failure")
}

// If the caller's client gave up right as Binance answered, ctx is already
// cancelled by the time MarkSubmitted runs. That write must not inherit the
// cancellation, or an accepted withdrawal is never recorded.
func TestSubmitWithdrawalMarkSubmittedSurvivesCallerContextCancellation(t *testing.T) {
	repo := newFakeRepo()
	ctx, cancel := context.WithCancel(context.Background())

	probe := &probeClient{
		resp:            binance.WithdrawResponse{ID: "binance-123"},
		onWithdrawApply: cancel, // simulate the caller's own timeout firing here
	}
	svc := NewService(probe, repo, WithIDGenerator(func() string { return "generated-id" }))

	_, err := svc.SubmitWithdrawal(ctx, validSubmit())
	require.NoError(t, err)

	assert.Equal(t, string(SubmitStateSubmitted), repo.state("generated-id"))
	stored := repo.get("generated-id")
	require.NotNil(t, stored.BinanceWithdrawID)
	assert.Equal(t, "binance-123", *stored.BinanceWithdrawID)
}

// The same guarantee on the failure bookkeeping path: recordSubmitFailure's
// MarkFailed write must also survive a caller context cancelled by the time
// Binance's rejection comes back.
func TestSubmitWithdrawalMarkFailedSurvivesCallerContextCancellation(t *testing.T) {
	repo := newFakeRepo()
	ctx, cancel := context.WithCancel(context.Background())

	probe := &probeClient{
		err:             &binance.APIError{HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected},
		onWithdrawApply: cancel,
	}
	svc := NewService(probe, repo, WithIDGenerator(func() string { return "generated-id" }))

	_, err := svc.SubmitWithdrawal(ctx, validSubmit())
	require.Error(t, err)

	assert.Equal(t, string(SubmitStateFailed), repo.state("generated-id"),
		"the failure write must not be lost just because the caller's context died")
}

// recordSubmitFailure's MarkFailed swallow must not be silent: it is logged so a
// row stuck 'pending' behind a bookkeeping failure can still be diagnosed.
func TestRecordSubmitFailureLogsSwallowedMarkFailedError(t *testing.T) {
	var buf bytes.Buffer
	logger := slog.New(slog.NewTextHandler(&buf, nil))

	client := &fakeCapitalClient{
		withdrawApplyErr: &binance.APIError{HTTPStatus: 400, Code: -4026, Msg: "Insufficient balance.", Kind: binance.ErrKindRejected},
	}
	repo := newFakeRepo()
	repo.markFailedErr = errors.New("connection reset by peer")
	svc := newTestService(t, client, repo, WithLogger(logger))

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.Error(t, err)

	logged := buf.String()
	assert.Contains(t, logged, "generated-id")
	assert.Contains(t, logged, "connection reset by peer")
}

func TestSubmitWithdrawalValidatesBeforeTouchingAnything(t *testing.T) {
	client := &fakeCapitalClient{}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	in := validSubmit()
	in.Network = "" // required by this service

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	assert.Equal(t, 0, client.withdrawApplyCallCount())
	assert.Equal(t, 0, repo.createdN, "an invalid request must not create a row")
}

func TestSubmitWithdrawalStoresAuditPayload(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "binance-123"}}
	repo := newFakeRepo()

	var captured store.CreateParams
	wrapped := &capturingRepo{fakeRepo: repo, onCreate: func(p store.CreateParams) { captured = p }}
	svc := NewService(client, wrapped, WithIDGenerator(func() string { return "generated-id" }))

	walletType := 1
	feeFlag := true
	in := validSubmit()
	in.AddressTag = "101764890"
	in.Name = "treasury"
	in.WalletType = &walletType
	in.TransactionFeeFlag = &feeFlag

	_, err := svc.SubmitWithdrawal(context.Background(), in)
	require.NoError(t, err)

	require.NotEmpty(t, captured.RequestPayload)
	var payload map[string]any
	require.NoError(t, json.Unmarshal(captured.RequestPayload, &payload))

	assert.Equal(t, "USDT", payload["coin"])
	assert.Equal(t, "ETH", payload["network"])
	assert.Equal(t, "8.91", payload["amount"], "the audit payload records the exact decimal string sent")
	assert.Equal(t, "101764890", payload["address_tag"])
	assert.Equal(t, "treasury", payload["name"])
	assert.Equal(t, float64(1), payload["wallet_type"])
	assert.Equal(t, true, payload["transaction_fee_flag"])

	// The audit payload must never carry credentials.
	_, hasKey := payload["api_key"]
	assert.False(t, hasKey)
}

func TestSubmitWithdrawalUsesConfiguredAccountID(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "b1"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo, WithAccountID("treasury-a"))

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	assert.Equal(t, "treasury-a", repo.get("generated-id").AccountID)
}

func TestSubmitWithdrawalDefaultsAccountID(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "b1"}}
	repo := newFakeRepo()
	svc := newTestService(t, client, repo)

	_, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	assert.Equal(t, "default", repo.get("generated-id").AccountID)
}

// A generated id must be safe to send as withdrawOrderId and to embed in a
// comma-separated idList.
func TestGeneratedClientOrderIDIsSafe(t *testing.T) {
	client := &fakeCapitalClient{withdrawApplyResp: binance.WithdrawResponse{ID: "b1"}}
	repo := newFakeRepo()
	svc := NewService(client, repo) // real generator, not the fixed test one

	got, err := svc.SubmitWithdrawal(context.Background(), validSubmit())
	require.NoError(t, err)

	id := *got.ClientOrderID
	assert.Len(t, id, 32, "a dash-free uuid is 32 hex characters")
	assert.NotContains(t, id, "-")
	assert.NoError(t, validateSubmitWithdrawal(SubmitWithdrawal{
		Coin: "USDT", Network: "ETH", Address: "0xabc", Amount: dec("1"), ClientOrderID: id,
	}), "the generated id must pass our own validation")
}

// probeClient runs a hook at the moment WithdrawApply is called.
type probeClient struct {
	onWithdrawApply func()
	resp            binance.WithdrawResponse
	err             error
}

func (p *probeClient) WithdrawApply(context.Context, binance.WithdrawRequest) (binance.WithdrawResponse, error) {
	if p.onWithdrawApply != nil {
		p.onWithdrawApply()
	}
	return p.resp, p.err
}

func (p *probeClient) DepositHistory(context.Context, binance.DepositHistoryQuery) ([]binance.DepositRecord, error) {
	return nil, nil
}

func (p *probeClient) WithdrawHistory(context.Context, binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error) {
	return nil, nil
}

// capturingRepo observes Create's parameters while delegating to fakeRepo.
type capturingRepo struct {
	*fakeRepo
	onCreate func(store.CreateParams)
}

func (c *capturingRepo) Create(ctx context.Context, p store.CreateParams) (store.Record, error) {
	if c.onCreate != nil {
		c.onCreate(p)
	}
	return c.fakeRepo.Create(ctx, p)
}
