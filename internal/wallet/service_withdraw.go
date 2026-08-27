package wallet

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// bookkeepingWriteTimeout bounds the post-answer writes (MarkSubmitted,
// MarkFailed). They run on a context detached from the caller's, so this is the
// only thing that can still bound them.
const bookkeepingWriteTimeout = 5 * time.Second

// SubmitWithdrawal submits a withdrawal to Binance using a write-then-call flow.
//
//  1. validate, so a bad request creates nothing
//  2. write a row in 'pending' state, which also enforces idempotency
//  3. call Binance exactly once, never retried
//  4. on success, record Binance's id and move to 'submitted'
//  5. on an answer from Binance declining the request, move to 'failed'
//  6. on a network failure or a 5xx, LEAVE THE ROW PENDING
//
// Step 6 is the reason this table exists. A timeout does not tell us whether the
// withdrawal was delivered, and 'pending' is the durable record of that
// uncertainty. Reconcile by querying withdraw history for the client order id.
func (s *Service) SubmitWithdrawal(ctx context.Context, in SubmitWithdrawal) (Withdrawal, error) {
	if err := validateSubmitWithdrawal(in); err != nil {
		return Withdrawal{}, err
	}

	// Binance expects upper-case symbols.
	in.Coin = strings.ToUpper(strings.TrimSpace(in.Coin))
	in.Network = strings.ToUpper(strings.TrimSpace(in.Network))
	in.Address = strings.TrimSpace(in.Address)

	clientOrderID := in.ClientOrderID
	if clientOrderID == "" {
		clientOrderID = s.newID()
	}

	// The amount crosses every boundary as an exact decimal string.
	amountStr := in.Amount.String()

	payload, err := auditPayload(in, clientOrderID, amountStr)
	if err != nil {
		return Withdrawal{}, err
	}

	rec, err := s.repo.Create(ctx, store.CreateParams{
		AccountID:      s.accountID,
		ClientOrderID:  clientOrderID,
		Coin:           in.Coin,
		Network:        in.Network,
		Address:        in.Address,
		AddressTag:     optionalString(in.AddressTag),
		Amount:         in.Amount,
		WalletType:     in.WalletType,
		RequestPayload: payload,
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicateClientOrderID) {
			return Withdrawal{}, s.duplicateSubmissionError(ctx, clientOrderID)
		}
		return Withdrawal{}, fmt.Errorf("record withdrawal submission: %w", err)
	}

	// The full parameter set is logged, address included. That is a deliberate
	// project decision: a withdrawal that goes wrong is diagnosed from the log
	// first, and withholding the destination made the log useless for exactly
	// the incident it exists to serve. The audit copy in
	// withdrawals.request_payload remains the record of what was sent; this is
	// the operational trace of when it was sent.
	s.logger.Info("submitting withdrawal to binance",
		slog.String("client_order_id", clientOrderID),
		slog.String("coin", in.Coin),
		slog.String("network", in.Network),
		slog.String("address", in.Address),
		slog.String("address_tag", in.AddressTag),
		slog.String("amount", amountStr))

	// Exactly one attempt. WithdrawApply is marked noRetry inside the client.
	resp, submitErr := s.client.WithdrawApply(ctx, binance.WithdrawRequest{
		Coin:               in.Coin,
		Network:            in.Network,
		Address:            in.Address,
		AddressTag:         in.AddressTag,
		Amount:             amountStr,
		WithdrawOrderID:    clientOrderID,
		Name:               in.Name,
		WalletType:         in.WalletType,
		TransactionFeeFlag: in.TransactionFeeFlag,
	})
	if submitErr != nil {
		s.recordSubmitFailure(ctx, clientOrderID, submitErr)
		return Withdrawal{}, &SubmitFailure{ClientOrderID: clientOrderID, Err: submitErr}
	}

	s.logger.Info("binance accepted withdrawal",
		slog.String("client_order_id", clientOrderID),
		slog.String("binance_withdraw_id", resp.ID),
		slog.String("coin", in.Coin),
		slog.String("amount", amountStr))

	// From here on Binance has already answered, so this write must not be at the
	// mercy of a caller who has already given up: a client-side timeout must not
	// turn an accepted withdrawal into an unrecorded one.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingWriteTimeout)
	defer cancel()
	if err := s.repo.MarkSubmitted(writeCtx, clientOrderID, resp.ID); err != nil {
		// The withdrawal IS submitted; only our bookkeeping failed. Report the
		// error so the caller knows the record may be stale, but never imply the
		// withdrawal did not happen.
		return Withdrawal{}, &SubmitFailure{
			ClientOrderID:     clientOrderID,
			BinanceWithdrawID: resp.ID,
			Err: fmt.Errorf(
				"withdrawal was submitted to binance as %s but recording it failed, "+
					"client order id %s needs reconciliation: %w", resp.ID, clientOrderID, err),
		}
	}

	rec.BinanceWithdrawID = &resp.ID
	rec.SubmitState = string(SubmitStateSubmitted)

	return withdrawalFromRecord(rec)
}

// recordSubmitFailure decides what a failed Binance call means for the row.
//
// If Binance answered and declined -- a business rejection, an auth failure, or a
// rate limit -- the withdrawal definitively did not execute, so the row is
// 'failed'. If the call never got a well-formed answer, or Binance returned 5xx,
// the outcome is unknown and the row stays 'pending'.
func (s *Service) recordSubmitFailure(ctx context.Context, clientOrderID string, submitErr error) {
	var apiErr *binance.APIError
	if !errors.As(submitErr, &apiErr) {
		// Unknown shape; treated as an unknown outcome, so the row stays
		// pending. Logged for the same reason as the network/5xx branch below:
		// a row left pending must never be left unexplained.
		s.logger.Warn("withdrawal failed with an unrecognised error; row left pending",
			slog.String("client_order_id", clientOrderID),
			slog.String("error", submitErr.Error()))
		return
	}

	switch apiErr.Kind {
	case binance.ErrKindRejected, binance.ErrKindAuth, binance.ErrKindRateLimit:
		// Best effort: the caller already has the real error, and losing this
		// bookkeeping update is less bad than masking the Binance failure. It must
		// not be silent, though, so a stuck-pending row can still be diagnosed.
		// This write runs after Binance has already answered, so it must not
		// inherit a caller context that may already be cancelled.
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingWriteTimeout)
		defer cancel()
		if err := s.repo.MarkFailed(writeCtx, clientOrderID, apiErr.Code, apiErr.Msg); err != nil {
			s.logger.Warn("failed to record withdrawal failure; row may be left pending",
				slog.String("client_order_id", clientOrderID),
				slog.Int("binance_code", apiErr.Code),
				slog.String("error", err.Error()))
		}
	case binance.ErrKindNetwork, binance.ErrKindServer:
		// Deliberately leave the row pending. Do not "tidy up" this branch.
		//
		// This is the branch where we do not know whether the money moved, so it
		// is the one that most needs to be traceable: it must never be silent.
		s.logger.Warn("withdrawal outcome unknown; row left pending for reconciliation",
			slog.String("client_order_id", clientOrderID),
			slog.String("kind", apiErr.Kind.String()),
			slog.Int("http_status", apiErr.HTTPStatus),
			slog.Int("binance_code", apiErr.Code))
	}
}

// duplicateSubmissionError builds the error returned for a repeat
// client_order_id, fetching the original record so the caller can learn what
// happened the first time. If the fetch fails, the 409 is still returned rather
// than masked -- only the enrichment is lost.
func (s *Service) duplicateSubmissionError(ctx context.Context, clientOrderID string) error {
	dup := &DuplicateSubmission{ClientOrderID: clientOrderID}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		return dup
	}
	withdrawal, err := withdrawalFromRecord(rec)
	if err != nil {
		return dup
	}
	dup.Existing = &withdrawal
	return dup
}

// auditPayload records exactly what was sent, for audit, and gives future Binance
// parameters somewhere to land without a schema change. It must never contain
// credentials.
func auditPayload(in SubmitWithdrawal, clientOrderID, amount string) ([]byte, error) {
	payload := map[string]any{
		"coin":            in.Coin,
		"network":         in.Network,
		"address":         in.Address,
		"amount":          amount,
		"client_order_id": clientOrderID,
	}
	if in.AddressTag != "" {
		payload["address_tag"] = in.AddressTag
	}
	if in.Name != "" {
		payload["name"] = in.Name
	}
	if in.WalletType != nil {
		payload["wallet_type"] = *in.WalletType
	}
	if in.TransactionFeeFlag != nil {
		payload["transaction_fee_flag"] = *in.TransactionFeeFlag
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode audit payload: %w", err)
	}
	return encoded, nil
}

// withdrawalFromRecord converts a stored row into the domain view, with the
// Binance-sourced fields left nil.
func withdrawalFromRecord(rec store.Record) (Withdrawal, error) {
	state := SubmitState(rec.SubmitState)
	createdAt := rec.CreatedAt

	out := Withdrawal{
		ClientOrderID:     &rec.ClientOrderID,
		SubmitState:       &state,
		CreatedAt:         &createdAt,
		BinanceWithdrawID: rec.BinanceWithdrawID,
		Coin:              rec.Coin,
		Network:           &rec.Network,
		Address:           rec.Address,
		AddressTag:        rec.AddressTag,
		Amount:            rec.Amount,
	}

	// A failed row carries Binance's rejection message, which is the most useful
	// thing a caller can be told about it.
	if rec.BinanceErrorMsg != nil {
		out.Info = rec.BinanceErrorMsg
	}

	return out, nil
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
