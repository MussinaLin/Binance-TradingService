package wallet

import (
	"context"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// CapitalClient is the slice of Binance this service uses. Adding a Binance
// capability means adding a method here and implementing it in the binance
// package.
type CapitalClient interface {
	WithdrawApply(ctx context.Context, req binance.WithdrawRequest) (binance.WithdrawResponse, error)
	DepositHistory(ctx context.Context, q binance.DepositHistoryQuery) ([]binance.DepositRecord, error)
	WithdrawHistory(ctx context.Context, q binance.WithdrawHistoryQuery) ([]binance.WithdrawRecord, error)
}

// WithdrawRepository persists withdrawal submissions. *store.WithdrawRepository
// satisfies it.
type WithdrawRepository interface {
	Create(ctx context.Context, p store.CreateParams) (store.Record, error)
	MarkSubmitted(ctx context.Context, clientOrderID, binanceWithdrawID string) error
	MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error
	GetByClientOrderID(ctx context.Context, clientOrderID string) (store.Record, error)
	GetByBinanceIDs(ctx context.Context, ids []string) ([]store.Record, error)
	List(ctx context.Context, f store.ListFilter) ([]store.Record, error)
}
