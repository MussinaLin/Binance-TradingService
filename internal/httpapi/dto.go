package httpapi

import (
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/trade"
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

// placeOrderRequest is the POST /v1/orders body.
//
// Every amount is a string because a JSON number cannot represent a crypto
// amount exactly. Type is mandatory even though only MARKET is accepted today:
// an implicit default on a money-moving endpoint is the wrong default, and
// requiring it now means enabling LIMIT changes no caller.
//
// Price and TimeInForce are declared here rather than left as unknown fields so
// a MARKET order that carries them gets "not accepted for a MARKET order"
// instead of "unknown field".
type placeOrderRequest struct {
	Symbol string `json:"symbol" binding:"required"`
	Side   string `json:"side" binding:"required"`
	Type   string `json:"type" binding:"required"`

	Quantity      string `json:"quantity"`
	QuoteOrderQty string `json:"quote_order_qty"`

	Price       string `json:"price"`
	TimeInForce string `json:"time_in_force"`

	ClientOrderID string `json:"client_order_id"`
}

// fillResponse is one execution within an order.
type fillResponse struct {
	Price           string `json:"price"`
	Qty             string `json:"qty"`
	Commission      string `json:"commission"`
	CommissionAsset string `json:"commission_asset"`
	TradeID         int64  `json:"trade_id"`
}

// orderResponse is the wire form of an order. Nil pointers marshal as null, which
// is meaningful here: a null status on a pending order means the outcome is
// unknown, not that the status is zero.
type orderResponse struct {
	ClientOrderID  string `json:"client_order_id"`
	BinanceOrderID *int64 `json:"binance_order_id"`
	SubmitState    string `json:"submit_state"`

	Symbol string `json:"symbol"`
	Side   string `json:"side"`
	Type   string `json:"type"`

	Quantity      *string `json:"quantity"`
	QuoteOrderQty *string `json:"quote_order_qty"`
	Price         *string `json:"price"`
	TimeInForce   *string `json:"time_in_force"`

	// Status is the domain value, StatusRaw is Binance's exact string -- kept
	// even when Status is "unknown" -- and StatusSource says how fresh it is.
	// All three are null together or set together.
	Status       *string `json:"status"`
	StatusRaw    *string `json:"status_raw"`
	StatusSource *string `json:"status_source"`

	ExecutedQty        *string `json:"executed_qty"`
	CumulativeQuoteQty *string `json:"cumulative_quote_qty"`
	// AveragePrice is derived from the two figures above. Null when nothing
	// executed: zero would read as a price of zero.
	AveragePrice *string `json:"average_price"`

	Fills []fillResponse `json:"fills"`

	TransactTime *string `json:"transact_time"`
	CreatedAt    *string `json:"created_at"`
	Info         *string `json:"info"`
}

func toOrderResponse(o trade.Order) orderResponse {
	out := orderResponse{
		ClientOrderID:      o.ClientOrderID,
		BinanceOrderID:     o.BinanceOrderID,
		SubmitState:        string(o.SubmitState),
		Symbol:             o.Symbol,
		Side:               string(o.Side),
		Type:               string(o.Type),
		Quantity:           amountPtr(o.Quantity),
		QuoteOrderQty:      amountPtr(o.QuoteOrderQty),
		Price:              amountPtr(o.Price),
		StatusRaw:          o.StatusRaw,
		ExecutedQty:        amountPtr(o.ExecutedQty),
		CumulativeQuoteQty: amountPtr(o.CumulativeQuoteQty),
		AveragePrice:       amountPtr(o.AveragePrice()),
		TransactTime:       formatTimePtr(o.TransactTime),
		Info:               o.Info,
	}

	if !o.CreatedAt.IsZero() {
		out.CreatedAt = formatTimePtr(&o.CreatedAt)
	}
	if o.TimeInForce != nil {
		tif := string(*o.TimeInForce)
		out.TimeInForce = &tif
	}
	if o.Status != nil {
		status := string(*o.Status)
		out.Status = &status
	}
	if o.StatusSource != nil {
		source := string(*o.StatusSource)
		out.StatusSource = &source
	}

	// Built with a non-nil backing array so an order with no recorded fills
	// marshals as [] and not null.
	out.Fills = make([]fillResponse, 0, len(o.Fills))
	for _, fill := range o.Fills {
		out.Fills = append(out.Fills, fillResponse{
			Price:           fill.Price.String(),
			Qty:             fill.Qty.String(),
			Commission:      fill.Commission.String(),
			CommissionAsset: fill.CommissionAsset,
			TradeID:         fill.TradeID,
		})
	}

	return out
}

// amountPtr renders an optional decimal as an optional string, keeping absent
// distinct from zero.
func amountPtr(d *decimal.Decimal) *string {
	if d == nil {
		return nil
	}
	s := d.String()
	return &s
}

// parseOptionalAmount converts an optional wire amount into an exact decimal. An
// empty string means the field was not supplied, which the domain distinguishes
// from zero.
func parseOptionalAmount(field, raw string) (*decimal.Decimal, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return nil, trade.ValidationError{
			Field:   field,
			Message: "must be a decimal string such as \"0.001\"",
		}
	}
	return &d, nil
}
