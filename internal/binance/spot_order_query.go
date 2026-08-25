package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// QueryOrderRequest is the parameter set for GET /api/v3/order. Symbol is
// mandatory -- Binance has no account-wide order lookup -- and exactly one of
// OrderID or OrigClientOrderID must be supplied.
type QueryOrderRequest struct {
	Symbol            string
	OrderID           *int64
	OrigClientOrderID string
}

// OrderStatusRecord is one order as Binance reports it on a query.
//
// There is no fills array here: Binance returns execution detail only in the
// placement response, which is why internal/trade stores that response rather
// than relying on being able to fetch it again.
type OrderStatusRecord struct {
	Symbol                  string `json:"symbol"`
	OrderID                 int64  `json:"orderId"`
	OrderListID             int64  `json:"orderListId"`
	ClientOrderID           string `json:"clientOrderId"`
	Price                   string `json:"price"`
	OrigQty                 string `json:"origQty"`
	ExecutedQty             string `json:"executedQty"`
	CummulativeQuoteQty     string `json:"cummulativeQuoteQty"`
	OrigQuoteOrderQty       string `json:"origQuoteOrderQty"`
	Status                  string `json:"status"`
	TimeInForce             string `json:"timeInForce"`
	Type                    string `json:"type"`
	Side                    string `json:"side"`
	Time                    int64  `json:"time"`
	UpdateTime              int64  `json:"updateTime"`
	IsWorking               bool   `json:"isWorking"`
	WorkingTime             int64  `json:"workingTime"`
	SelfTradePreventionMode string `json:"selfTradePreventionMode"`
}

// QueryOrder looks one order up. Unlike NewOrder this is safe to repeat, and it
// is the call that resolves an order whose submission outcome is unknown, so it
// uses the client's normal retry policy.
func (c *Client) QueryOrder(ctx context.Context, req QueryOrderRequest) (OrderStatusRecord, error) {
	params := url.Values{}
	params.Set("symbol", req.Symbol)
	if req.OrderID != nil {
		params.Set("orderId", strconv.FormatInt(*req.OrderID, 10))
	}
	setIfNotEmpty(params, "origClientOrderId", req.OrigClientOrderID)

	var out OrderStatusRecord
	err := c.do(ctx, request{
		method: http.MethodGet,
		path:   "/api/v3/order",
		params: params,
		signed: true,
	}, &out)
	return out, err
}
