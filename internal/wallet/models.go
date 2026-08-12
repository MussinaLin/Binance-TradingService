// Package wallet holds this service's domain logic. It declares the interfaces
// it consumes (see ports.go), so its tests run against fakes with no Binance
// connection and no database.
package wallet

import (
	"time"

	"github.com/shopspring/decimal"
)

// decimalZero avoids reallocating a zero decimal on every comparison.
var decimalZero = decimal.Zero

// SubmitState records whether our withdrawal request reached Binance. It is NOT
// Binance's withdrawal status, which is always queried live.
type SubmitState string

const (
	// SubmitStatePending is written before the Binance call. A row left here
	// means the outcome is unknown -- the call may or may not have been
	// delivered -- and must be reconciled against withdraw history.
	SubmitStatePending SubmitState = "pending"
	// SubmitStateSubmitted means Binance accepted the request and returned an id.
	SubmitStateSubmitted SubmitState = "submitted"
	// SubmitStateFailed means Binance answered and declined.
	SubmitStateFailed SubmitState = "failed"
)

// WithdrawStatus is Binance's withdrawal status in domain terms.
type WithdrawStatus string

const (
	WithdrawStatusEmailSent        WithdrawStatus = "email_sent"
	WithdrawStatusCancelled        WithdrawStatus = "cancelled"
	WithdrawStatusAwaitingApproval WithdrawStatus = "awaiting_approval"
	WithdrawStatusRejected         WithdrawStatus = "rejected"
	WithdrawStatusProcessing       WithdrawStatus = "processing"
	WithdrawStatusFailure          WithdrawStatus = "failure"
	WithdrawStatusCompleted        WithdrawStatus = "completed"
	// WithdrawStatusUnknown covers any code Binance has not documented. Binance
	// does not enumerate every withdrawal status, so a new code must degrade to
	// this rather than fail a request.
	WithdrawStatusUnknown WithdrawStatus = "unknown"
)

// DepositStatus is Binance's deposit status in domain terms.
type DepositStatus string

const (
	DepositStatusPending                DepositStatus = "pending"
	DepositStatusSuccess                DepositStatus = "success"
	DepositStatusRejected               DepositStatus = "rejected"
	DepositStatusCreditedCannotWithdraw DepositStatus = "credited_cannot_withdraw"
	DepositStatusWrongDeposit           DepositStatus = "wrong_deposit"
	DepositStatusAwaitingUserConfirm    DepositStatus = "awaiting_user_confirm"
	DepositStatusUnknown                DepositStatus = "unknown"
)

// SubmitWithdrawal is a request to withdraw. Network is required even though
// Binance treats it as optional: letting Binance pick a default chain is a
// dangerous implicit behaviour for a money-moving operation.
type SubmitWithdrawal struct {
	Coin    string
	Network string
	Address string
	Amount  decimal.Decimal

	AddressTag    string
	ClientOrderID string
	Name          string

	WalletType         *int
	TransactionFeeFlag *bool
}

// Withdrawal is the merged view of a withdrawal. Which fields are populated
// depends on where the record was assembled from; see the read flows in
// service_query.go.
type Withdrawal struct {
	// From our own records; nil for a withdrawal made outside this service.
	ClientOrderID *string
	SubmitState   *SubmitState
	CreatedAt     *time.Time

	// From Binance; nil when the submission never reached it.
	BinanceWithdrawID *string
	Status            *WithdrawStatus
	StatusCode        *int
	TransactionFee    *decimal.Decimal
	TxID              *string
	ApplyTime         *time.Time
	CompleteTime      *time.Time
	Info              *string

	// Present either way.
	Coin       string
	Network    *string
	Address    string
	AddressTag *string
	Amount     decimal.Decimal
}

// Deposit is one deposit record.
type Deposit struct {
	ID            string
	Coin          string
	Network       string
	Status        DepositStatus
	StatusCode    int
	Address       string
	AddressTag    *string
	TxID          string
	Amount        decimal.Decimal
	InsertTime    time.Time
	ConfirmTimes  string
	UnlockConfirm int
	WalletType    int
	TransferType  int
}

// WithdrawalQuery filters the exchange-view withdrawal list.
type WithdrawalQuery struct {
	Coin          string
	ClientOrderID string
	Status        *WithdrawStatus
	StartTime     *time.Time
	EndTime       *time.Time
	Offset        int
	Limit         *int
}

// WithdrawalRequestQuery filters our own submission records.
type WithdrawalRequestQuery struct {
	Coin        string
	SubmitState *SubmitState
	StartTime   *time.Time
	EndTime     *time.Time
	Offset      int
	Limit       *int
}

// DepositQuery filters the deposit list.
type DepositQuery struct {
	Coin          string
	TxID          string
	Status        *DepositStatus
	StartTime     *time.Time
	EndTime       *time.Time
	Offset        int
	Limit         *int
	IncludeSource *bool
}
