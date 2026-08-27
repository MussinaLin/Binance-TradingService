package trade

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// GetOrder fetches one order by the client order id, then overlays Binance's
// live status.
//
// The client order id is the key rather than Binance's order id because it is
// the handle that always exists: the service generates one when the caller does
// not supply it, and it is present even on a row whose submission outcome is
// unknown -- precisely the row that most needs looking up. It also gives us the
// symbol, which Binance requires on every order query.
//
// This is the recovery path for a placement whose outcome we never learned. A
// failed live query is swallowed: enrichment is additive, and during a Binance
// outage our own record is exactly what a reconciliation caller needs.
func (s *Service) GetOrder(ctx context.Context, clientOrderID string) (Order, error) {
	clientOrderID = strings.TrimSpace(clientOrderID)
	if clientOrderID == "" {
		return Order{}, invalid("client_order_id", "is required")
	}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		// store.ErrNotFound is our own repository's sentinel, distinct from
		// this package's ErrNotFound; internal/wallet's GetWithdrawalRequest
		// translates the same way, for the same reason: internal/httpapi maps
		// failures through this package's ErrNotFound, not the store's.
		if errors.Is(err, store.ErrNotFound) {
			return Order{}, fmt.Errorf("%w: client order id %s", ErrNotFound, clientOrderID)
		}
		return Order{}, fmt.Errorf("get order: %w", err)
	}

	order := s.orderFromRecord(rec)
	s.overlayLiveStatus(ctx, &order)
	return order, nil
}

// overlayLiveStatus replaces the stored snapshot with Binance's current view.
// Any failure leaves the order exactly as our records have it.
func (s *Service) overlayLiveStatus(ctx context.Context, order *Order) {
	s.logger.Info("querying binance for live order status",
		slog.String("client_order_id", order.ClientOrderID),
		slog.String("symbol", order.Symbol))

	live, err := s.client.QueryOrder(ctx, binance.QueryOrderRequest{
		Symbol:            order.Symbol,
		OrigClientOrderID: order.ClientOrderID,
	})
	if err != nil {
		s.warnEnrichmentSwallowed(order.ClientOrderID, "live order status unavailable; returning our own record only", err)
		return
	}

	executedQty, err := parseBinanceAmount("executedQty", live.ExecutedQty)
	if err != nil {
		s.warnEnrichmentSwallowed(order.ClientOrderID, "live order status could not be parsed; returning our own record only", err)
		return
	}
	cumulativeQuoteQty, err := parseBinanceAmount("cummulativeQuoteQty", live.CummulativeQuoteQty)
	if err != nil {
		s.warnEnrichmentSwallowed(order.ClientOrderID, "live order status could not be parsed; returning our own record only", err)
		return
	}

	// Guard against the same hole as PlaceOrder's (Finding 1 of the cross-
	// boundary review): a 2xx body that decodes to an all-zero OrderStatusRecord
	// -- or one that names a different order entirely -- must not overwrite a
	// good stored snapshot. Without this, a stored FILLED/0.00231/99.98 snapshot
	// would become status "unknown", zeroed amounts, and StatusSource "live" --
	// labelled as fresher than the truth it just replaced, on the endpoint whose
	// entire purpose is reconciliation. wallet.mergeLiveStatus cannot make this
	// mistake because it keys a map by Binance id and `continue`s on no match;
	// this is the equivalent check for a single-record overlay.
	if live.OrderID == 0 || live.Status == "" {
		s.warnEnrichmentSwallowed(order.ClientOrderID, "live order status did not identify an order; returning our own record only",
			fmt.Errorf("order id %d, status %q", live.OrderID, live.Status))
		return
	}
	if live.ClientOrderID != "" && live.ClientOrderID != order.ClientOrderID {
		s.warnEnrichmentSwallowed(order.ClientOrderID, "live order status was for a different order; returning our own record only",
			fmt.Errorf("response client order id %q", live.ClientOrderID))
		return
	}

	// A pending row has no order id of its own; Binance's answer is the first
	// evidence the order exists at all.
	if order.BinanceOrderID == nil && live.OrderID != 0 {
		orderID := live.OrderID
		order.BinanceOrderID = &orderID
	}

	// Binance's order query returns no fills array, so the fills field is
	// omitted here rather than carried through: applySnapshot never reads it,
	// and passing order.Fills back to itself would read as though the fills
	// were being refreshed when nothing downstream consumes them. Whatever was
	// recorded at placement is left untouched.
	applySnapshot(order, live.Status, executionSnapshot{
		executedQty:        executedQty,
		cumulativeQuoteQty: cumulativeQuoteQty,
		transactTime:       liveTransactTime(live),
	})

	// applySnapshot sets StatusSource to StatusSourceSnapshot; this corrects it
	// to StatusSourceLive immediately afterwards, before overlayLiveStatus
	// returns. The status trio is therefore never observable in a state where
	// StatusSource disagrees with Status/StatusRaw -- this is not a bug to be
	// "fixed" by splitting the trio's assignment across the two functions.
	source := StatusSourceLive
	order.StatusSource = &source

	s.logger.Info("applied live order status",
		slog.String("client_order_id", order.ClientOrderID),
		slog.String("symbol", order.Symbol),
		slog.Int64("binance_order_id", live.OrderID),
		slog.String("order_status", live.Status),
		slog.String("executed_qty", live.ExecutedQty),
		slog.String("cumulative_quote_qty", live.CummulativeQuoteQty))
}

// warnEnrichmentSwallowed logs the point at which overlayLiveStatus gives up and
// returns our own record untouched. It exists only to keep the three swallow
// sites' log calls identical in shape; the message argument still names which
// of the three fired, and err.Error() carries the field name on the two parse
// failures, so nothing about which check failed is lost.
func (s *Service) warnEnrichmentSwallowed(clientOrderID, message string, err error) {
	s.logger.Warn(message,
		slog.String("client_order_id", clientOrderID),
		slog.String("error", err.Error()))
}

// liveTransactTime prefers the order's own creation time and falls back to the
// last update, which is all Binance offers on some responses.
func liveTransactTime(live binance.OrderStatusRecord) time.Time {
	switch {
	case live.Time != 0:
		return time.UnixMilli(live.Time).UTC()
	case live.UpdateTime != 0:
		return time.UnixMilli(live.UpdateTime).UTC()
	default:
		return time.Time{}
	}
}

// ListOrders reads our own order records, newest first.
//
// It deliberately does not enrich from Binance: N records would mean N Binance
// calls. It also has no exchange-view counterpart, because Binance requires a
// symbol on every order query and so cannot answer "what did this service place
// today". Orders placed outside this service are therefore not visible here.
func (s *Service) ListOrders(ctx context.Context, q OrderQuery) ([]Order, error) {
	if err := validateWindow(q.StartTime, q.EndTime, MaxWindowDays); err != nil {
		return nil, err
	}
	limit, err := validatePaging(q.Offset, q.Limit)
	if err != nil {
		return nil, err
	}

	filter := store.OrderListFilter{
		BinanceOrderID: q.BinanceOrderID,
		StartTime:      q.StartTime,
		EndTime:        q.EndTime,
		Offset:         q.Offset,
		Limit:          limit,
	}

	if symbol := strings.ToUpper(strings.TrimSpace(q.Symbol)); symbol != "" {
		filter.Symbol = &symbol
	}
	if q.Side != nil {
		side := strings.ToUpper(string(*q.Side))
		filter.Side = &side
	}
	if q.Type != nil {
		orderType := strings.ToUpper(string(*q.Type))
		filter.OrderType = &orderType
	}
	if q.SubmitState != nil {
		state := string(*q.SubmitState)
		filter.SubmitState = &state
	}
	if q.Status != nil {
		raw, ok := OrderStatusToBinance(*q.Status)
		if !ok {
			return nil, invalid("status", fmt.Sprintf(
				"%q is not an order status that can be filtered on", *q.Status))
		}
		// The column stores Binance's own string, so the filter uses it too.
		filter.OrderStatus = &raw
	}

	records, err := s.repo.List(ctx, filter)
	if err != nil {
		return nil, err
	}

	out := make([]Order, 0, len(records))
	for _, rec := range records {
		out = append(out, s.orderFromRecord(rec))
	}
	return out, nil
}
