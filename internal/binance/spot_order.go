package binance

import (
	"context"
	"net/http"
	"net/url"
)

// NewOrderRequest is the parameter set for POST /api/v3/order. Every amount is a
// decimal string so no precision is lost in transit. Empty optional fields are
// omitted from the request entirely: Binance rejects a MARKET order that carries
// price or timeInForce, so sending them empty is not the same as not sending them.
//
// Price and TimeInForce are unused by market orders and are present so that
// enabling limit orders is a validation change in internal/trade, not a
// transport change here.
type NewOrderRequest struct {
	Symbol string
	Side   string // BUY or SELL
	Type   string // MARKET; LIMIT once the domain accepts it

	// Exactly one of these two for a MARKET order. Quantity is an amount of the
	// base asset; QuoteOrderQty is an amount of the quote asset to spend or
	// receive. Binance does not accept QuoteOrderQty for a LIMIT order.
	Quantity      string
	QuoteOrderQty string

	Price       string
	TimeInForce string

	NewClientOrderID string
}

// OrderFill is one execution within an order's fills array.
type OrderFill struct {
	Price           string `json:"price"`
	Qty             string `json:"qty"`
	Commission      string `json:"commission"`
	CommissionAsset string `json:"commissionAsset"`
	TradeID         int64  `json:"tradeId"`
}

// NewOrderResponse is Binance's FULL acknowledgement of a new order.
//
// CummulativeQuoteQty reproduces Binance's own misspelling of "cumulative". The
// struct tag has to match the wire exactly, so the typo is preserved here and
// corrected at the domain boundary.
type NewOrderResponse struct {
	Symbol                  string      `json:"symbol"`
	OrderID                 int64       `json:"orderId"`
	OrderListID             int64       `json:"orderListId"`
	ClientOrderID           string      `json:"clientOrderId"`
	TransactTime            int64       `json:"transactTime"`
	Price                   string      `json:"price"`
	OrigQty                 string      `json:"origQty"`
	ExecutedQty             string      `json:"executedQty"`
	OrigQuoteOrderQty       string      `json:"origQuoteOrderQty"`
	CummulativeQuoteQty     string      `json:"cummulativeQuoteQty"`
	Status                  string      `json:"status"`
	TimeInForce             string      `json:"timeInForce"`
	Type                    string      `json:"type"`
	Side                    string      `json:"side"`
	WorkingTime             int64       `json:"workingTime"`
	SelfTradePreventionMode string      `json:"selfTradePreventionMode"`
	Fills                   []OrderFill `json:"fills"`
}

// NewOrder places an order.
//
// This request is NEVER retried. Binance's response is the only evidence that
// the order was or was not accepted; a timeout leaves the outcome unknown, and
// repeating the call would place a second order. newClientOrderId does not make
// this safe: Binance rejects a reused id only while the previous order is still
// open, and a market order is never still open. Callers recover from an unknown
// outcome by querying the order with QueryOrder using OrigClientOrderID.
func (c *Client) NewOrder(ctx context.Context, req NewOrderRequest) (NewOrderResponse, error) {
	params := url.Values{}
	params.Set("symbol", req.Symbol)
	params.Set("side", req.Side)
	params.Set("type", req.Type)
	// Requested explicitly rather than relying on Binance's per-type default, so
	// a change to that default cannot silently remove the fills array that the
	// stored execution snapshot depends on.
	params.Set("newOrderRespType", "FULL")
	setIfNotEmpty(params, "quantity", req.Quantity)
	setIfNotEmpty(params, "quoteOrderQty", req.QuoteOrderQty)
	setIfNotEmpty(params, "price", req.Price)
	setIfNotEmpty(params, "timeInForce", req.TimeInForce)
	setIfNotEmpty(params, "newClientOrderId", req.NewClientOrderID)

	var out NewOrderResponse
	err := c.do(ctx, request{
		method:  http.MethodPost,
		path:    "/api/v3/order",
		params:  params,
		signed:  true,
		noRetry: true, // see the doc comment above; do not change this
	}, &out)
	return out, err
}
