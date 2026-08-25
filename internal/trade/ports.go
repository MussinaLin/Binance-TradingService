package trade

import (
	"context"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// SpotClient is the slice of Binance's spot trading API this service uses.
// Adding a capability means adding a method here and implementing it in the
// binance package.
type SpotClient interface {
	NewOrder(ctx context.Context, req binance.NewOrderRequest) (binance.NewOrderResponse, error)
	QueryOrder(ctx context.Context, req binance.QueryOrderRequest) (binance.OrderStatusRecord, error)
}

// OrderRepository persists orders. *store.OrderRepository satisfies it.
type OrderRepository interface {
	Create(ctx context.Context, p store.CreateOrderParams) (store.OrderRecord, error)
	MarkSubmitted(ctx context.Context, p store.MarkOrderSubmittedParams) error
	MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error
	GetByClientOrderID(ctx context.Context, clientOrderID string) (store.OrderRecord, error)
	List(ctx context.Context, f store.OrderListFilter) ([]store.OrderRecord, error)
}
