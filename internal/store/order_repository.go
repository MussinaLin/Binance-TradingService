package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/store/postgres/gen"
)

// OrderRecord is an order row. Every amount is a decimal; no pgx or sqlc type
// leaves this package.
type OrderRecord struct {
	ID             int64
	AccountID      string
	ClientOrderID  string
	BinanceOrderID *int64

	Symbol    string
	Side      string
	OrderType string

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal
	Price         *decimal.Decimal
	TimeInForce   *string

	SubmitState string

	// The snapshot taken at submission. Not kept up to date.
	OrderStatus        *string
	ExecutedQty        *decimal.Decimal
	CumulativeQuoteQty *decimal.Decimal
	TransactTime       *time.Time

	BinanceErrorCode *int
	BinanceErrorMsg  *string

	ResponsePayload []byte

	CreatedAt time.Time
	UpdatedAt time.Time
}

// CreateOrderParams is the input for a new order row. SubmitState is not a field
// because Create always writes 'pending'.
type CreateOrderParams struct {
	AccountID     string
	ClientOrderID string
	Symbol        string
	Side          string
	OrderType     string

	Quantity      *decimal.Decimal
	QuoteOrderQty *decimal.Decimal
	Price         *decimal.Decimal
	TimeInForce   *string

	RequestPayload []byte
}

// MarkOrderSubmittedParams records Binance's acceptance together with the
// execution snapshot from the same response. They are written in one statement
// because they come from one answer.
type MarkOrderSubmittedParams struct {
	ClientOrderID      string
	BinanceOrderID     int64
	OrderStatus        string
	ExecutedQty        decimal.Decimal
	CumulativeQuoteQty decimal.Decimal
	TransactTime       time.Time
	ResponsePayload    []byte
}

// OrderListFilter selects order rows. Nil pointers mean "do not filter".
type OrderListFilter struct {
	Symbol         *string
	Side           *string
	OrderType      *string
	OrderStatus    *string
	SubmitState    *string
	BinanceOrderID *int64
	StartTime      *time.Time
	EndTime        *time.Time
	Offset         int
	Limit          int
}

// OrderRepository reads and writes order rows.
type OrderRepository struct {
	q *gen.Queries
}

// NewOrderRepository builds a repository over a pgx pool.
func NewOrderRepository(pool *pgxpool.Pool) *OrderRepository {
	return &OrderRepository{q: gen.New(pool)}
}

// Create inserts an order row in 'pending' state. It returns
// ErrDuplicateClientOrderID when the client order id is already taken.
func (r *OrderRepository) Create(ctx context.Context, p CreateOrderParams) (OrderRecord, error) {
	quantity, err := toOptionalNumeric(p.Quantity)
	if err != nil {
		return OrderRecord{}, err
	}
	quoteOrderQty, err := toOptionalNumeric(p.QuoteOrderQty)
	if err != nil {
		return OrderRecord{}, err
	}
	price, err := toOptionalNumeric(p.Price)
	if err != nil {
		return OrderRecord{}, err
	}

	row, err := r.q.CreateOrder(ctx, gen.CreateOrderParams{
		AccountID:      p.AccountID,
		ClientOrderID:  p.ClientOrderID,
		Symbol:         p.Symbol,
		Side:           p.Side,
		OrderType:      p.OrderType,
		Quantity:       quantity,
		QuoteOrderQty:  quoteOrderQty,
		Price:          price,
		TimeInForce:    p.TimeInForce,
		RequestPayload: p.RequestPayload,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return OrderRecord{}, fmt.Errorf("%w: %s", ErrDuplicateClientOrderID, p.ClientOrderID)
		}
		return OrderRecord{}, fmt.Errorf("create order: %w", err)
	}

	return orderRecordFromCreateRow(row)
}

// MarkSubmitted records Binance's order id and the execution snapshot, and moves
// the row to 'submitted'.
func (r *OrderRepository) MarkSubmitted(ctx context.Context, p MarkOrderSubmittedParams) error {
	executedQty, err := toNumeric(p.ExecutedQty)
	if err != nil {
		return err
	}
	cumulativeQuoteQty, err := toNumeric(p.CumulativeQuoteQty)
	if err != nil {
		return err
	}

	binanceOrderID := p.BinanceOrderID
	orderStatus := p.OrderStatus

	affected, err := r.q.MarkOrderSubmitted(ctx, gen.MarkOrderSubmittedParams{
		BinanceOrderID:     &binanceOrderID,
		OrderStatus:        &orderStatus,
		ExecutedQty:        executedQty,
		CumulativeQuoteQty: cumulativeQuoteQty,
		TransactTime:       pgtype.Timestamptz{Time: p.TransactTime, Valid: true},
		ResponsePayload:    p.ResponsePayload,
		ClientOrderID:      p.ClientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark order submitted: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, p.ClientOrderID)
	}
	return nil
}

// MarkFailed records Binance's rejection and moves the row to 'failed'.
func (r *OrderRepository) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
	code32 := int32(code)
	affected, err := r.q.MarkOrderFailed(ctx, gen.MarkOrderFailedParams{
		BinanceErrorCode: &code32,
		BinanceErrorMsg:  &msg,
		ClientOrderID:    clientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark order failed: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
	}
	return nil
}

// GetByClientOrderID fetches one order row, returning ErrNotFound when there is
// none.
func (r *OrderRepository) GetByClientOrderID(ctx context.Context, clientOrderID string) (OrderRecord, error) {
	row, err := r.q.GetOrderByClientOrderID(ctx, clientOrderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return OrderRecord{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return OrderRecord{}, fmt.Errorf("get order: %w", err)
	}
	return orderRecordFromCreateRow(gen.CreateOrderRow(row))
}

// List selects order rows newest-first.
func (r *OrderRepository) List(ctx context.Context, f OrderListFilter) ([]OrderRecord, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}

	rows, err := r.q.ListOrders(ctx, gen.ListOrdersParams{
		Symbol:         f.Symbol,
		Side:           f.Side,
		OrderType:      f.OrderType,
		OrderStatus:    f.OrderStatus,
		SubmitState:    f.SubmitState,
		BinanceOrderID: f.BinanceOrderID,
		StartTime:      toTimestamptz(f.StartTime),
		EndTime:        toTimestamptz(f.EndTime),
		RowLimit:       int32(limit),
		RowOffset:      int32(f.Offset),
	})
	if err != nil {
		return nil, fmt.Errorf("list orders: %w", err)
	}

	records := make([]OrderRecord, 0, len(rows))
	for _, row := range rows {
		rec, err := orderRecordFromCreateRow(gen.CreateOrderRow(row))
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

// toOptionalNumeric converts an optional decimal, leaving the value SQL NULL
// when the pointer is nil.
func toOptionalNumeric(d *decimal.Decimal) (pgtype.Numeric, error) {
	if d == nil {
		return pgtype.Numeric{}, nil
	}
	return toNumeric(*d)
}

// parseOptionalAmount converts the text form returned by
// COALESCE(column::text, '')::text back to a decimal. The empty string is SQL
// NULL -- see the comment in orders.sql -- and stays absent rather than
// becoming zero, because zero would read as a real amount of zero.
func parseOptionalAmount(s string) (*decimal.Decimal, error) {
	if s == "" {
		return nil, nil
	}
	d, err := parseAmount(s)
	if err != nil {
		return nil, err
	}
	return &d, nil
}

func optionalTime(t pgtype.Timestamptz) *time.Time {
	if !t.Valid {
		return nil
	}
	utc := t.Time.UTC()
	return &utc
}

func orderRecordFromCreateRow(row gen.CreateOrderRow) (OrderRecord, error) {
	quantity, err := parseOptionalAmount(row.Quantity)
	if err != nil {
		return OrderRecord{}, err
	}
	quoteOrderQty, err := parseOptionalAmount(row.QuoteOrderQty)
	if err != nil {
		return OrderRecord{}, err
	}
	price, err := parseOptionalAmount(row.Price)
	if err != nil {
		return OrderRecord{}, err
	}
	executedQty, err := parseOptionalAmount(row.ExecutedQty)
	if err != nil {
		return OrderRecord{}, err
	}
	cumulativeQuoteQty, err := parseOptionalAmount(row.CumulativeQuoteQty)
	if err != nil {
		return OrderRecord{}, err
	}

	return OrderRecord{
		ID:                 row.ID,
		AccountID:          row.AccountID,
		ClientOrderID:      row.ClientOrderID,
		BinanceOrderID:     row.BinanceOrderID,
		Symbol:             row.Symbol,
		Side:               row.Side,
		OrderType:          row.OrderType,
		Quantity:           quantity,
		QuoteOrderQty:      quoteOrderQty,
		Price:              price,
		TimeInForce:        row.TimeInForce,
		SubmitState:        row.SubmitState,
		OrderStatus:        row.OrderStatus,
		ExecutedQty:        executedQty,
		CumulativeQuoteQty: cumulativeQuoteQty,
		TransactTime:       optionalTime(row.TransactTime),
		BinanceErrorCode:   toIntPtr32(row.BinanceErrorCode),
		BinanceErrorMsg:    row.BinanceErrorMsg,
		ResponsePayload:    row.ResponsePayload,
		CreatedAt:          fromTimestamptz(row.CreatedAt),
		UpdatedAt:          fromTimestamptz(row.UpdatedAt),
	}, nil
}
