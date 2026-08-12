// Package store adapts the sqlc-generated queries to the domain's repository
// interface. Every pgx and sqlc type stays inside this package: callers see
// decimal.Decimal and time.Time.
package store

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/store/postgres/gen"
)

var (
	// ErrDuplicateClientOrderID means a row with this client_order_id already
	// exists for the account, so the submission is a repeat.
	ErrDuplicateClientOrderID = errors.New("store: duplicate client order id")
	// ErrNotFound means no row matched.
	ErrNotFound = errors.New("store: record not found")
)

// pgUniqueViolation is Postgres's SQLSTATE for a unique constraint breach.
const pgUniqueViolation = "23505"

// Record is a withdrawal submission row.
type Record struct {
	ID                int64
	AccountID         string
	ClientOrderID     string
	BinanceWithdrawID *string
	Coin              string
	Network           string
	Address           string
	AddressTag        *string
	Amount            decimal.Decimal
	WalletType        *int
	SubmitState       string
	BinanceErrorCode  *int
	BinanceErrorMsg   *string
	CreatedAt         time.Time
	UpdatedAt         time.Time
}

// CreateParams is the input for a new submission row. SubmitState is not a field
// because Create always writes 'pending'.
type CreateParams struct {
	AccountID      string
	ClientOrderID  string
	Coin           string
	Network        string
	Address        string
	AddressTag     *string
	Amount         decimal.Decimal
	WalletType     *int
	RequestPayload []byte
}

// ListFilter selects submission rows. Nil pointers mean "do not filter".
type ListFilter struct {
	SubmitState *string
	Coin        *string
	StartTime   *time.Time
	EndTime     *time.Time
	Offset      int
	Limit       int
}

// WithdrawRepository reads and writes withdrawal submission rows.
type WithdrawRepository struct {
	q *gen.Queries
}

// NewWithdrawRepository builds a repository over a pgx pool.
func NewWithdrawRepository(pool *pgxpool.Pool) *WithdrawRepository {
	return &WithdrawRepository{q: gen.New(pool)}
}

// Create inserts a submission row in 'pending' state. It returns
// ErrDuplicateClientOrderID when the client order id is already taken.
func (r *WithdrawRepository) Create(ctx context.Context, p CreateParams) (Record, error) {
	amount, err := toNumeric(p.Amount)
	if err != nil {
		return Record{}, err
	}

	row, err := r.q.CreateWithdrawal(ctx, gen.CreateWithdrawalParams{
		AccountID:      p.AccountID,
		ClientOrderID:  p.ClientOrderID,
		Coin:           p.Coin,
		Network:        p.Network,
		Address:        p.Address,
		AddressTag:     p.AddressTag,
		Amount:         amount,
		WalletType:     toInt16Ptr(p.WalletType),
		RequestPayload: p.RequestPayload,
	})
	if err != nil {
		if isUniqueViolation(err) {
			return Record{}, fmt.Errorf("%w: %s", ErrDuplicateClientOrderID, p.ClientOrderID)
		}
		return Record{}, fmt.Errorf("create withdrawal: %w", err)
	}

	return recordFromCreateRow(row)
}

// MarkSubmitted records Binance's withdrawal id and moves the row to
// 'submitted'.
func (r *WithdrawRepository) MarkSubmitted(ctx context.Context, clientOrderID, binanceWithdrawID string) error {
	affected, err := r.q.MarkWithdrawalSubmitted(ctx, gen.MarkWithdrawalSubmittedParams{
		BinanceWithdrawID: &binanceWithdrawID,
		ClientOrderID:     clientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark withdrawal submitted: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
	}
	return nil
}

// MarkFailed records Binance's rejection and moves the row to 'failed'.
func (r *WithdrawRepository) MarkFailed(ctx context.Context, clientOrderID string, code int, msg string) error {
	code32 := int32(code)
	affected, err := r.q.MarkWithdrawalFailed(ctx, gen.MarkWithdrawalFailedParams{
		BinanceErrorCode: &code32,
		BinanceErrorMsg:  &msg,
		ClientOrderID:    clientOrderID,
	})
	if err != nil {
		return fmt.Errorf("mark withdrawal failed: %w", err)
	}
	if affected == 0 {
		return fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
	}
	return nil
}

// GetByClientOrderID fetches one submission row, returning ErrNotFound when
// there is none.
func (r *WithdrawRepository) GetByClientOrderID(ctx context.Context, clientOrderID string) (Record, error) {
	row, err := r.q.GetWithdrawalByClientOrderID(ctx, clientOrderID)
	if err != nil {
		if errors.Is(err, pgx.ErrNoRows) {
			return Record{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return Record{}, fmt.Errorf("get withdrawal: %w", err)
	}
	return recordFromGetRow(row)
}

// GetByBinanceIDs fetches submission rows for the given Binance withdrawal ids.
// It is the enrichment lookup behind the exchange-view read endpoints.
func (r *WithdrawRepository) GetByBinanceIDs(ctx context.Context, ids []string) ([]Record, error) {
	if len(ids) == 0 {
		return []Record{}, nil
	}

	rows, err := r.q.GetWithdrawalsByBinanceIDs(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("get withdrawals by binance ids: %w", err)
	}

	records := make([]Record, 0, len(rows))
	for _, row := range rows {
		rec, err := recordFromByBinanceIDsRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

// List selects submission rows newest-first.
func (r *WithdrawRepository) List(ctx context.Context, f ListFilter) ([]Record, error) {
	limit := f.Limit
	if limit <= 0 {
		limit = 100
	}

	rows, err := r.q.ListWithdrawals(ctx, gen.ListWithdrawalsParams{
		SubmitState: f.SubmitState,
		Coin:        f.Coin,
		StartTime:   toTimestamptz(f.StartTime),
		EndTime:     toTimestamptz(f.EndTime),
		RowLimit:    int32(limit),
		RowOffset:   int32(f.Offset),
	})
	if err != nil {
		return nil, fmt.Errorf("list withdrawals: %w", err)
	}

	records := make([]Record, 0, len(rows))
	for _, row := range rows {
		rec, err := recordFromListRow(row)
		if err != nil {
			return nil, err
		}
		records = append(records, rec)
	}
	return records, nil
}

// toNumeric converts a decimal to pgtype.Numeric through its text form. Scan
// parses the digits with big.Int, so no float is involved and no precision is
// lost. Encoding a Go string directly would fail: NumericCodec accepts only
// NumericValuer, Float64Valuer, and Int64Valuer.
func toNumeric(d decimal.Decimal) (pgtype.Numeric, error) {
	var n pgtype.Numeric
	if err := n.Scan(d.String()); err != nil {
		return pgtype.Numeric{}, fmt.Errorf("convert amount %s to numeric: %w", d, err)
	}
	return n, nil
}

// parseAmount converts the text form returned by `amount::text` back to a
// decimal.
func parseAmount(s string) (decimal.Decimal, error) {
	d, err := decimal.NewFromString(s)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("parse amount %q: %w", s, err)
	}
	return d, nil
}

func toInt16Ptr(v *int) *int16 {
	if v == nil {
		return nil
	}
	converted := int16(*v)
	return &converted
}

func toIntPtr(v *int16) *int {
	if v == nil {
		return nil
	}
	converted := int(*v)
	return &converted
}

func toIntPtr32(v *int32) *int {
	if v == nil {
		return nil
	}
	converted := int(*v)
	return &converted
}

func toTimestamptz(t *time.Time) pgtype.Timestamptz {
	if t == nil {
		return pgtype.Timestamptz{}
	}
	return pgtype.Timestamptz{Time: *t, Valid: true}
}

func fromTimestamptz(t pgtype.Timestamptz) time.Time {
	if !t.Valid {
		return time.Time{}
	}
	return t.Time.UTC()
}

func recordFromCreateRow(row gen.CreateWithdrawalRow) (Record, error) {
	amount, err := parseAmount(row.Amount)
	if err != nil {
		return Record{}, err
	}
	return Record{
		ID:                row.ID,
		AccountID:         row.AccountID,
		ClientOrderID:     row.ClientOrderID,
		BinanceWithdrawID: row.BinanceWithdrawID,
		Coin:              row.Coin,
		Network:           row.Network,
		Address:           row.Address,
		AddressTag:        row.AddressTag,
		Amount:            amount,
		WalletType:        toIntPtr(row.WalletType),
		SubmitState:       row.SubmitState,
		BinanceErrorCode:  toIntPtr32(row.BinanceErrorCode),
		BinanceErrorMsg:   row.BinanceErrorMsg,
		CreatedAt:         fromTimestamptz(row.CreatedAt),
		UpdatedAt:         fromTimestamptz(row.UpdatedAt),
	}, nil
}

func recordFromGetRow(row gen.GetWithdrawalByClientOrderIDRow) (Record, error) {
	return recordFromCreateRow(gen.CreateWithdrawalRow(row))
}

func recordFromByBinanceIDsRow(row gen.GetWithdrawalsByBinanceIDsRow) (Record, error) {
	return recordFromCreateRow(gen.CreateWithdrawalRow(row))
}

func recordFromListRow(row gen.ListWithdrawalsRow) (Record, error) {
	return recordFromCreateRow(gen.CreateWithdrawalRow(row))
}

func isUniqueViolation(err error) bool {
	var pgErr *pgconn.PgError
	return errors.As(err, &pgErr) && pgErr.Code == pgUniqueViolation
}
