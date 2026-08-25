// Package trade holds this service's spot-trading domain logic. It declares the
// interfaces it consumes (see ports.go), so its tests run against fakes with no
// Binance connection and no database.
//
// It is deliberately separate from internal/wallet: the trading domain is
// symbol/side/type/quantity, the wallet domain is coin/network/address, and they
// share no types. Neither package imports the other.
package trade

import (
	"time"

	"github.com/shopspring/decimal"
)

// averagePriceScale bounds the derived average price. Binance reports no such
// figure, so this service computes it, and a division needs an explicit scale.
// 18 matches the NUMERIC(38,18) columns the amounts themselves are stored in.
const averagePriceScale = 18

// Side is an order's direction.
type Side string

const (
	SideBuy  Side = "BUY"
	SideSell Side = "SELL"
)

// OrderType is an order's type. Only OrderTypeMarket is accepted today;
// OrderTypeLimit exists so the value, the database column, and the validation
// switch are already in place when limit orders are enabled.
type OrderType string

const (
	OrderTypeMarket OrderType = "MARKET"
	OrderTypeLimit  OrderType = "LIMIT"
)

// TimeInForce applies to limit orders only. Unused by market orders.
type TimeInForce string

const (
	TimeInForceGTC TimeInForce = "GTC"
	TimeInForceIOC TimeInForce = "IOC"
	TimeInForceFOK TimeInForce = "FOK"
)

// SubmitState records whether our order request reached Binance. It is NOT
// Binance's order status.
type SubmitState string

const (
	// SubmitStatePending is written before the Binance call. A row left here
	// means the outcome is unknown -- the call may or may not have been
	// delivered -- and must be resolved by querying the order.
	SubmitStatePending SubmitState = "pending"
	// SubmitStateSubmitted means Binance accepted the order and returned an id.
	SubmitStateSubmitted SubmitState = "submitted"
	// SubmitStateFailed means Binance answered and declined.
	SubmitStateFailed SubmitState = "failed"
)

// OrderStatus is Binance's order status in domain terms.
type OrderStatus string

const (
	OrderStatusNew             OrderStatus = "new"
	OrderStatusPendingNew      OrderStatus = "pending_new"
	OrderStatusPartiallyFilled OrderStatus = "partially_filled"
	OrderStatusFilled          OrderStatus = "filled"
	OrderStatusCanceled        OrderStatus = "canceled"
	OrderStatusPendingCancel   OrderStatus = "pending_cancel"
	OrderStatusRejected        OrderStatus = "rejected"
	OrderStatusExpired         OrderStatus = "expired"
	OrderStatusExpiredInMatch  OrderStatus = "expired_in_match"
	// OrderStatusUnknown covers any status Binance has not documented. Binance
	// does not promise its list is closed, so a new value must degrade to this
	// rather than fail a request. The raw string is kept alongside it.
	OrderStatusUnknown OrderStatus = "unknown"
)

// StatusSource says how fresh an order's status is, so a caller does not have to
// guess.
type StatusSource string

const (
	// StatusSourceSnapshot means the status is the one recorded when the order
	// was placed. For a market order that is normally the final truth.
	StatusSourceSnapshot StatusSource = "snapshot"
	// StatusSourceLive means the status was just queried from Binance.
	StatusSourceLive StatusSource = "live"
)

// Fill is one execution within an order.
type Fill struct {
	Price           decimal.Decimal
	Qty             decimal.Decimal
	Commission      decimal.Decimal
	CommissionAsset string
	TradeID         int64
}

// PlaceOrder is a request to place an order.
//
// Exactly one of Quantity and QuoteOrderQty must be set for a market order:
// Quantity is an amount of the base asset ("sell 0.001 BTC"), QuoteOrderQty an
// amount of the quote asset ("spend 100 USDT"). Price and TimeInForce are
// rejected while Type is MARKET; they are here so enabling limit orders is a
// change to validate.go alone.
type PlaceOrder struct {
	Symbol string
	Side   Side
	Type   OrderType

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal

	Price       *decimal.Decimal
	TimeInForce *TimeInForce

	ClientOrderID string
}

// Order is the view of an order this service returns. Which of the Binance-
// sourced fields are populated depends on whether the submission reached
// Binance and on whether a live query succeeded; see service_query.go.
type Order struct {
	// From our own records. ClientOrderID is always set.
	ClientOrderID string
	SubmitState   SubmitState
	CreatedAt     time.Time

	Symbol string
	Side   Side
	Type   OrderType

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal
	Price         *decimal.Decimal
	TimeInForce   *TimeInForce

	// BinanceOrderID is nil when the submission's outcome is unknown.
	BinanceOrderID *int64

	// Status, StatusRaw, and StatusSource are always all nil or all non-nil.
	Status       *OrderStatus
	StatusRaw    *string
	StatusSource *StatusSource

	ExecutedQty        *decimal.Decimal
	CumulativeQuoteQty *decimal.Decimal
	TransactTime       *time.Time

	// Fills come only from the placement response; Binance's order query does
	// not return them. Empty for an order this service did not place, or one
	// whose submission outcome is unknown.
	Fills []Fill

	// Info carries Binance's rejection message on a failed order.
	Info *string
}

// AveragePrice derives the volume-weighted average execution price. It is nil
// when nothing executed: zero would read as a price of zero rather than as an
// absent one. Derived rather than stored, because it is exactly recomputable
// from the two figures it divides.
func (o Order) AveragePrice() *decimal.Decimal {
	if o.ExecutedQty == nil || o.CumulativeQuoteQty == nil || o.ExecutedQty.IsZero() {
		return nil
	}
	avg := o.CumulativeQuoteQty.DivRound(*o.ExecutedQty, averagePriceScale)
	return &avg
}

// OrderQuery filters the order list. Nil pointers mean "do not filter".
type OrderQuery struct {
	Symbol         string
	Side           *Side
	Type           *OrderType
	Status         *OrderStatus
	SubmitState    *SubmitState
	BinanceOrderID *int64
	StartTime      *time.Time
	EndTime        *time.Time
	Offset         int
	Limit          *int
}
