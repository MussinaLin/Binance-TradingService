package wallet

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// ListDeposits queries deposit history live from Binance. There is no local
// deposit table: a deposit is an externally originated event with no id of ours
// to correlate against.
func (s *Service) ListDeposits(ctx context.Context, q DepositQuery) ([]Deposit, error) {
	if err := validateWindow(q.StartTime, q.EndTime, MaxWindowDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	var statusCode *int
	if q.Status != nil {
		code, ok := DepositStatusToCode(*q.Status)
		if !ok {
			return nil, invalid("status", fmt.Sprintf("%q is not a deposit status that can be filtered on", *q.Status))
		}
		statusCode = &code
	}

	offset := q.Offset
	s.logger.Info("querying binance deposit history",
		slog.String("coin", q.Coin),
		slog.String("tx_id", q.TxID),
		slog.Int("offset", offset),
		slog.Int("limit", limit))

	records, err := s.client.DepositHistory(ctx, binance.DepositHistoryQuery{
		Coin:          strings.ToUpper(strings.TrimSpace(q.Coin)),
		TxID:          q.TxID,
		Status:        statusCode,
		StartTimeMS:   toUnixMillis(q.StartTime),
		EndTimeMS:     toUnixMillis(q.EndTime),
		Offset:        &offset,
		Limit:         &limit,
		IncludeSource: q.IncludeSource,
	})
	if err != nil {
		s.logger.Warn("binance deposit history query failed",
			slog.String("coin", q.Coin),
			slog.String("error", err.Error()))
		return nil, err
	}
	s.logger.Info("binance returned deposit history",
		slog.String("coin", q.Coin),
		slog.Int("records", len(records)))

	out := make([]Deposit, 0, len(records))
	for _, rec := range records {
		deposit, err := depositFromBinance(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, deposit)
	}
	return out, nil
}

// ListWithdrawals queries withdraw history live from Binance, then fills in the
// fields only our own records know: client order id, submit state, created at.
func (s *Service) ListWithdrawals(ctx context.Context, q WithdrawalQuery) ([]Withdrawal, error) {
	// Untrimmed, a whitespace-only value would silently narrow the window to 7
	// days below and be sent to Binance literally.
	q.ClientOrderID = strings.TrimSpace(q.ClientOrderID)

	// Binance narrows the window to 7 days once withdrawOrderId is supplied.
	maxDays := MaxWindowDays
	if q.ClientOrderID != "" {
		maxDays = MaxClientOrderIDWindowDays
	}
	if err := validateWindow(q.StartTime, q.EndTime, maxDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	var statusCode *int
	if q.Status != nil {
		code, ok := WithdrawStatusToCode(*q.Status)
		if !ok {
			return nil, invalid("status", fmt.Sprintf("%q is not a withdrawal status that can be filtered on", *q.Status))
		}
		statusCode = &code
	}

	offset := q.Offset
	s.logger.Info("querying binance withdraw history",
		slog.String("coin", q.Coin),
		slog.String("client_order_id", q.ClientOrderID),
		slog.Int("offset", offset),
		slog.Int("limit", limit))

	records, err := s.client.WithdrawHistory(ctx, binance.WithdrawHistoryQuery{
		Coin:            strings.ToUpper(strings.TrimSpace(q.Coin)),
		WithdrawOrderID: q.ClientOrderID,
		Status:          statusCode,
		Offset:          &offset,
		Limit:           &limit,
		StartTimeMS:     toUnixMillis(q.StartTime),
		EndTimeMS:       toUnixMillis(q.EndTime),
	})
	if err != nil {
		s.logger.Warn("binance withdraw history query failed",
			slog.String("coin", q.Coin),
			slog.String("client_order_id", q.ClientOrderID),
			slog.String("error", err.Error()))
		return nil, err
	}
	s.logger.Info("binance returned withdraw history",
		slog.String("coin", q.Coin),
		slog.Int("records", len(records)))

	return s.enrichFromLocalRecords(ctx, records)
}

// GetWithdrawal fetches one withdrawal by Binance's id. It uses idList, which
// needs no time window, so a withdrawal older than 90 days is still reachable.
func (s *Service) GetWithdrawal(ctx context.Context, binanceID string) (Withdrawal, error) {
	binanceID = strings.TrimSpace(binanceID)
	if binanceID == "" {
		return Withdrawal{}, invalid("id", "is required")
	}

	s.logger.Info("querying binance for one withdrawal",
		slog.String("binance_withdraw_id", binanceID))

	records, err := s.client.WithdrawHistory(ctx, binance.WithdrawHistoryQuery{
		IDList: []string{binanceID},
	})
	if err != nil {
		s.logger.Warn("binance single-withdrawal query failed",
			slog.String("binance_withdraw_id", binanceID),
			slog.String("error", err.Error()))
		return Withdrawal{}, err
	}
	s.logger.Info("binance returned single-withdrawal query",
		slog.String("binance_withdraw_id", binanceID),
		slog.Int("records", len(records)))

	// Do not trust the filter blindly: pick the record we actually asked for.
	for _, rec := range records {
		if rec.ID != binanceID {
			continue
		}
		enriched, err := s.enrichFromLocalRecords(ctx, []binance.WithdrawRecord{rec})
		if err != nil {
			return Withdrawal{}, err
		}
		return enriched[0], nil
	}

	return Withdrawal{}, fmt.Errorf("%w: withdrawal %s", ErrNotFound, binanceID)
}

// ListWithdrawalRequests lists our own submission records, merging in live status
// for those that reached Binance.
func (s *Service) ListWithdrawalRequests(ctx context.Context, q WithdrawalRequestQuery) ([]Withdrawal, error) {
	if err := validateWindow(q.StartTime, q.EndTime, MaxWindowDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	var submitState *string
	if q.SubmitState != nil {
		if !isKnownSubmitState(*q.SubmitState) {
			return nil, invalid("submit_state", "must be pending, submitted, or failed")
		}
		state := string(*q.SubmitState)
		submitState = &state
	}

	var coin *string
	if trimmed := strings.ToUpper(strings.TrimSpace(q.Coin)); trimmed != "" {
		coin = &trimmed
	}

	records, err := s.repo.List(ctx, store.ListFilter{
		SubmitState: submitState,
		Coin:        coin,
		StartTime:   q.StartTime,
		EndTime:     q.EndTime,
		Offset:      q.Offset,
		Limit:       limit,
	})
	if err != nil {
		return nil, fmt.Errorf("list withdrawal requests: %w", err)
	}

	out := make([]Withdrawal, 0, len(records))
	for _, rec := range records {
		withdrawal, err := withdrawalFromRecord(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, withdrawal)
	}

	s.mergeLiveStatus(ctx, out)
	return out, nil
}

// GetWithdrawalRequest fetches one of our submission records, merging in live
// status when it has a Binance id.
//
// A record in pending state has no Binance id, so it comes back with a nil
// Status. That combination is the explicit "we do not know whether this was
// submitted" signal.
func (s *Service) GetWithdrawalRequest(ctx context.Context, clientOrderID string) (Withdrawal, error) {
	clientOrderID = strings.TrimSpace(clientOrderID)
	if clientOrderID == "" {
		return Withdrawal{}, invalid("client_order_id", "is required")
	}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return Withdrawal{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return Withdrawal{}, fmt.Errorf("get withdrawal request: %w", err)
	}

	withdrawal, err := withdrawalFromRecord(rec)
	if err != nil {
		return Withdrawal{}, err
	}

	merged := []Withdrawal{withdrawal}
	s.mergeLiveStatus(ctx, merged)
	return merged[0], nil
}

// enrichFromLocalRecords fills the local-only fields on Binance-sourced records.
// Records with no local row keep those fields nil, which is the honest answer for
// a withdrawal made outside this service.
func (s *Service) enrichFromLocalRecords(ctx context.Context, records []binance.WithdrawRecord) ([]Withdrawal, error) {
	out := make([]Withdrawal, 0, len(records))
	ids := make([]string, 0, len(records))
	for _, rec := range records {
		withdrawal, err := withdrawalFromBinance(rec)
		if err != nil {
			return nil, err
		}
		out = append(out, withdrawal)
		if rec.ID != "" {
			ids = append(ids, rec.ID)
		}
	}
	if len(ids) == 0 {
		return out, nil
	}

	local := map[string]store.Record{}
	for _, batch := range chunk(ids, binance.MaxIDListSize) {
		rows, err := s.repo.GetByBinanceIDs(ctx, batch)
		if err != nil {
			// Enrichment is additive. Losing it must not hide Binance's answer.
			return out, nil
		}
		for _, row := range rows {
			if row.BinanceWithdrawID != nil {
				local[*row.BinanceWithdrawID] = row
			}
		}
	}

	for i := range out {
		if out[i].BinanceWithdrawID == nil {
			continue
		}
		row, ok := local[*out[i].BinanceWithdrawID]
		if !ok {
			continue
		}
		state := SubmitState(row.SubmitState)
		createdAt := row.CreatedAt
		out[i].ClientOrderID = &row.ClientOrderID
		out[i].SubmitState = &state
		out[i].CreatedAt = &createdAt
	}

	return out, nil
}

// mergeLiveStatus fills Binance-sourced fields on records assembled from our own
// rows. It mutates in place and never fails: if Binance is unreachable the local
// records are still returned, because during an outage they are exactly what a
// reconciliation caller needs.
func (s *Service) mergeLiveStatus(ctx context.Context, withdrawals []Withdrawal) {
	ids := make([]string, 0, len(withdrawals))
	for _, w := range withdrawals {
		if w.BinanceWithdrawID != nil && *w.BinanceWithdrawID != "" {
			ids = append(ids, *w.BinanceWithdrawID)
		}
	}
	if len(ids) == 0 {
		return
	}

	live := map[string]binance.WithdrawRecord{}
	// Binance caps idList at 45, so split larger pages across calls.
	for i, batch := range chunk(ids, binance.MaxIDListSize) {
		s.logger.Info("enriching withdrawals from binance",
			slog.Int("batch", i+1),
			slog.Int("ids_in_batch", len(batch)),
			slog.Int("ids_total", len(ids)))

		records, err := s.client.WithdrawHistory(ctx, binance.WithdrawHistoryQuery{IDList: batch})
		if err != nil {
			// Leave what we have; live status is simply unavailable. Enrichment
			// is additive, so this must not fail the caller's read -- but it must
			// not be silent either, or a response missing its live status looks
			// like a bug with no trace of why.
			s.logger.Warn("withdrawal enrichment failed; returning our own records only",
				slog.Int("batch", i+1),
				slog.Int("ids_in_batch", len(batch)),
				slog.String("error", err.Error()))
			return
		}
		s.logger.Info("binance returned enrichment batch",
			slog.Int("batch", i+1),
			slog.Int("records", len(records)))
		for _, rec := range records {
			live[rec.ID] = rec
		}
	}

	for i := range withdrawals {
		if withdrawals[i].BinanceWithdrawID == nil {
			continue
		}
		rec, ok := live[*withdrawals[i].BinanceWithdrawID]
		if !ok {
			continue
		}
		applyLiveFields(&withdrawals[i], rec)
	}
}

// applyLiveFields copies Binance's view onto a record, leaving the local fields
// untouched. A malformed amount or timestamp is skipped rather than failing the
// whole request, since the local record is still worth returning.
func applyLiveFields(w *Withdrawal, rec binance.WithdrawRecord) {
	status := WithdrawStatusFromCode(rec.Status)
	code := rec.Status
	w.Status = &status
	w.StatusCode = &code

	if rec.Network != "" {
		network := rec.Network
		w.Network = &network
	}
	if rec.TxID != "" {
		txID := rec.TxID
		w.TxID = &txID
	}
	if rec.Info != "" {
		info := rec.Info
		w.Info = &info
	}
	if fee, err := decimal.NewFromString(rec.TransactionFee); err == nil && rec.TransactionFee != "" {
		w.TransactionFee = &fee
	}
	if applyTime, err := binance.ParseTime(rec.ApplyTime); err == nil {
		w.ApplyTime = &applyTime
	}
	if completeTime, err := binance.ParseTime(rec.CompleteTime); err == nil {
		w.CompleteTime = &completeTime
	}
}

func withdrawalFromBinance(rec binance.WithdrawRecord) (Withdrawal, error) {
	amount, err := decimal.NewFromString(rec.Amount)
	if err != nil {
		return Withdrawal{}, fmt.Errorf("parse withdrawal %s amount %q: %w", rec.ID, rec.Amount, err)
	}

	out := Withdrawal{
		Coin:    rec.Coin,
		Address: rec.Address,
		Amount:  amount,
	}
	if rec.ID != "" {
		id := rec.ID
		out.BinanceWithdrawID = &id
	}
	applyLiveFields(&out, rec)
	return out, nil
}

func depositFromBinance(rec binance.DepositRecord) (Deposit, error) {
	amount, err := decimal.NewFromString(rec.Amount)
	if err != nil {
		return Deposit{}, fmt.Errorf("parse deposit %s amount %q: %w", rec.ID, rec.Amount, err)
	}

	out := Deposit{
		ID:            rec.ID,
		Coin:          rec.Coin,
		Network:       rec.Network,
		Status:        DepositStatusFromCode(rec.Status),
		StatusCode:    rec.Status,
		Address:       rec.Address,
		TxID:          rec.TxID,
		Amount:        amount,
		ConfirmTimes:  rec.ConfirmTimes,
		UnlockConfirm: rec.UnlockConfirm,
		WalletType:    rec.WalletType,
		TransferType:  rec.TransferType,
	}
	if rec.AddressTag != "" {
		tag := rec.AddressTag
		out.AddressTag = &tag
	}
	if rec.InsertTime > 0 {
		out.InsertTime = binance.FromUnixMillis(rec.InsertTime)
	}
	return out, nil
}

func isKnownSubmitState(s SubmitState) bool {
	switch s {
	case SubmitStatePending, SubmitStateSubmitted, SubmitStateFailed:
		return true
	default:
		return false
	}
}

func toUnixMillis(t *time.Time) *int64 {
	if t == nil {
		return nil
	}
	ms := t.UnixMilli()
	return &ms
}

// chunk splits ids into slices of at most size, which is how Binance's 45-id
// idList cap is respected for any page size.
func chunk(ids []string, size int) [][]string {
	if size < 1 {
		size = 1
	}
	out := make([][]string, 0, (len(ids)+size-1)/size)
	for start := 0; start < len(ids); start += size {
		end := start + size
		if end > len(ids) {
			end = len(ids)
		}
		out = append(out, ids[start:end])
	}
	return out
}
