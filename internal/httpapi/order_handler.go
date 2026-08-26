package httpapi

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/trade"
)

type orderHandler struct{ svc TradeService }

// place handles POST /v1/orders.
func (h orderHandler) place(c *gin.Context) {
	var req placeOrderRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, trade.ValidationError{Field: "body", Message: err.Error()})
		return
	}

	// A JSON number here would already have lost precision, so amounts arrive as
	// strings and are parsed exactly. Absent stays distinct from zero.
	quantity, err := parseOptionalAmount("quantity", req.Quantity)
	if err != nil {
		respondError(c, err)
		return
	}
	quoteOrderQty, err := parseOptionalAmount("quote_order_qty", req.QuoteOrderQty)
	if err != nil {
		respondError(c, err)
		return
	}
	price, err := parseOptionalAmount("price", req.Price)
	if err != nil {
		respondError(c, err)
		return
	}

	var timeInForce *trade.TimeInForce
	if raw := strings.TrimSpace(req.TimeInForce); raw != "" {
		parsed := trade.TimeInForce(strings.ToUpper(raw))
		switch parsed {
		case trade.TimeInForceGTC, trade.TimeInForceIOC, trade.TimeInForceFOK:
			timeInForce = &parsed
		default:
			respondError(c, trade.ValidationError{
				Field:   "time_in_force",
				Message: "must be GTC, IOC, or FOK",
			})
			return
		}
	}

	result, err := h.svc.PlaceOrder(c.Request.Context(), trade.PlaceOrder{
		Symbol: req.Symbol,
		// Upper-cased here so the domain's enum comparison is not case
		// sensitivity dressed up as a rule.
		Side:          trade.Side(strings.ToUpper(strings.TrimSpace(req.Side))),
		Type:          trade.OrderType(strings.ToUpper(strings.TrimSpace(req.Type))),
		Quantity:      quantity,
		QuoteOrderQty: quoteOrderQty,
		Price:         price,
		TimeInForce:   timeInForce,
		ClientOrderID: req.ClientOrderID,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	c.JSON(http.StatusCreated, toOrderResponse(result))
}

// get handles GET /v1/orders/:client_order_id.
//
// The path key is our own client order id, not Binance's order id: it is the
// handle that always exists, including on a row whose submission outcome is
// unknown -- which is the row this endpoint most needs to serve. Binance's order
// id is reachable through the list filter.
func (h orderHandler) get(c *gin.Context) {
	result, err := h.svc.GetOrder(c.Request.Context(), c.Param("client_order_id"))
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, toOrderResponse(result))
}

// list handles GET /v1/orders.
func (h orderHandler) list(c *gin.Context) {
	offset, limit, err := parsePaging(c)
	if err != nil {
		respondError(c, err)
		return
	}
	start, end, err := parseWindow(c)
	if err != nil {
		respondError(c, err)
		return
	}

	var side *trade.Side
	if raw := c.Query("side"); raw != "" {
		parsed := trade.Side(strings.ToUpper(raw))
		switch parsed {
		case trade.SideBuy, trade.SideSell:
			side = &parsed
		default:
			respondError(c, trade.ValidationError{Field: "side", Message: "must be BUY or SELL"})
			return
		}
	}

	var orderType *trade.OrderType
	if raw := c.Query("type"); raw != "" {
		parsed := trade.OrderType(strings.ToUpper(raw))
		switch parsed {
		case trade.OrderTypeMarket, trade.OrderTypeLimit:
			orderType = &parsed
		default:
			respondError(c, trade.ValidationError{Field: "type", Message: "must be MARKET or LIMIT"})
			return
		}
	}

	var status *trade.OrderStatus
	if raw := c.Query("status"); raw != "" {
		parsed := trade.OrderStatus(raw)
		if _, ok := trade.OrderStatusToBinance(parsed); !ok {
			respondError(c, trade.ValidationError{
				Field:   "status",
				Message: "must be one of new, pending_new, partially_filled, filled, canceled, pending_cancel, rejected, expired, expired_in_match",
			})
			return
		}
		status = &parsed
	}

	var submitState *trade.SubmitState
	if raw := c.Query("submit_state"); raw != "" {
		parsed := trade.SubmitState(raw)
		switch parsed {
		case trade.SubmitStatePending, trade.SubmitStateSubmitted, trade.SubmitStateFailed:
			submitState = &parsed
		default:
			respondError(c, trade.ValidationError{
				Field:   "submit_state",
				Message: "must be pending, submitted, or failed",
			})
			return
		}
	}

	var binanceOrderID *int64
	if raw := c.Query("binance_order_id"); raw != "" {
		parsed, convErr := strconv.ParseInt(raw, 10, 64)
		if convErr != nil {
			respondError(c, trade.ValidationError{
				Field:   "binance_order_id",
				Message: "must be an integer",
			})
			return
		}
		binanceOrderID = &parsed
	}

	results, err := h.svc.ListOrders(c.Request.Context(), trade.OrderQuery{
		Symbol:         c.Query("symbol"),
		Side:           side,
		Type:           orderType,
		Status:         status,
		SubmitState:    submitState,
		BinanceOrderID: binanceOrderID,
		StartTime:      start,
		EndTime:        end,
		Offset:         offset,
		Limit:          limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toOrderResponse, offset, limit)
}
