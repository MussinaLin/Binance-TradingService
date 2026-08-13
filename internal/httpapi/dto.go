package httpapi

import (
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

// submitWithdrawalRequest is the POST /v1/withdrawals body.
//
// Amount is a string because a JSON number cannot represent a crypto amount
// exactly. Network is required even though Binance treats it as optional.
type submitWithdrawalRequest struct {
	Coin    string `json:"coin" binding:"required"`
	Network string `json:"network" binding:"required"`
	Address string `json:"address" binding:"required"`
	Amount  string `json:"amount" binding:"required"`

	AddressTag    string `json:"address_tag"`
	ClientOrderID string `json:"client_order_id"`
	Name          string `json:"name"`

	WalletType         *int  `json:"wallet_type" binding:"omitempty,oneof=0 1"`
	TransactionFeeFlag *bool `json:"transaction_fee_flag"`
}

// withdrawalResponse is the wire form of a withdrawal. Nil pointers marshal as
// null, which is meaningful here: a null status on a pending record means the
// outcome is unknown, not that the status is zero.
type withdrawalResponse struct {
	ClientOrderID     *string `json:"client_order_id"`
	BinanceWithdrawID *string `json:"binance_withdraw_id"`
	SubmitState       *string `json:"submit_state"`
	Status            *string `json:"status"`
	StatusCode        *int    `json:"status_code"`

	Coin       string  `json:"coin"`
	Network    *string `json:"network"`
	Address    string  `json:"address"`
	AddressTag *string `json:"address_tag"`
	Amount     string  `json:"amount"`

	TransactionFee *string `json:"transaction_fee"`
	TxID           *string `json:"tx_id"`
	ApplyTime      *string `json:"apply_time"`
	CompleteTime   *string `json:"complete_time"`
	Info           *string `json:"info"`
	CreatedAt      *string `json:"created_at"`
}

// depositResponse is the wire form of a deposit.
type depositResponse struct {
	ID            string  `json:"id"`
	Coin          string  `json:"coin"`
	Network       string  `json:"network"`
	Status        string  `json:"status"`
	StatusCode    int     `json:"status_code"`
	Address       string  `json:"address"`
	AddressTag    *string `json:"address_tag"`
	TxID          string  `json:"tx_id"`
	Amount        string  `json:"amount"`
	InsertTime    *string `json:"insert_time"`
	ConfirmTimes  string  `json:"confirm_times"`
	UnlockConfirm int     `json:"unlock_confirm"`
	WalletType    int     `json:"wallet_type"`
	TransferType  int     `json:"transfer_type"`
}

// listResponse wraps every collection. Binance reports no total count, so none is
// invented here.
type listResponse struct {
	Items  any `json:"items"`
	Offset int `json:"offset"`
	Limit  int `json:"limit"`
}

func toWithdrawalResponse(w wallet.Withdrawal) withdrawalResponse {
	out := withdrawalResponse{
		ClientOrderID:     w.ClientOrderID,
		BinanceWithdrawID: w.BinanceWithdrawID,
		StatusCode:        w.StatusCode,
		Coin:              w.Coin,
		Network:           w.Network,
		Address:           w.Address,
		AddressTag:        w.AddressTag,
		Amount:            w.Amount.String(),
		TxID:              w.TxID,
		Info:              w.Info,
		ApplyTime:         formatTimePtr(w.ApplyTime),
		CompleteTime:      formatTimePtr(w.CompleteTime),
		CreatedAt:         formatTimePtr(w.CreatedAt),
	}
	if w.SubmitState != nil {
		state := string(*w.SubmitState)
		out.SubmitState = &state
	}
	if w.Status != nil {
		status := string(*w.Status)
		out.Status = &status
	}
	if w.TransactionFee != nil {
		fee := w.TransactionFee.String()
		out.TransactionFee = &fee
	}
	return out
}

func toDepositResponse(d wallet.Deposit) depositResponse {
	out := depositResponse{
		ID:            d.ID,
		Coin:          d.Coin,
		Network:       d.Network,
		Status:        string(d.Status),
		StatusCode:    d.StatusCode,
		Address:       d.Address,
		AddressTag:    d.AddressTag,
		TxID:          d.TxID,
		Amount:        d.Amount.String(),
		ConfirmTimes:  d.ConfirmTimes,
		UnlockConfirm: d.UnlockConfirm,
		WalletType:    d.WalletType,
		TransferType:  d.TransferType,
	}
	if !d.InsertTime.IsZero() {
		out.InsertTime = formatTimePtr(&d.InsertTime)
	}
	return out
}

// formatTimePtr renders a time as RFC3339 in UTC, the one format this API uses.
func formatTimePtr(t *time.Time) *string {
	if t == nil || t.IsZero() {
		return nil
	}
	formatted := t.UTC().Format(time.RFC3339)
	return &formatted
}

// parseAmount converts the wire string into an exact decimal.
func parseAmount(raw string) (decimal.Decimal, error) {
	return decimal.NewFromString(raw)
}
