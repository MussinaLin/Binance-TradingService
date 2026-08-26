package trade

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/shopspring/decimal"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
)

// bookkeepingWriteTimeout bounds the post-answer writes (MarkSubmitted,
// MarkFailed). They run on a context detached from the caller's, so this is the
// only thing that can still bound them.
const bookkeepingWriteTimeout = 5 * time.Second

// PlaceOrder places an order on Binance using a write-then-call flow.
//
//  1. validate, so a bad request creates nothing and reaches nothing
//  2. write a row in 'pending' state, which also enforces idempotency
//  3. call Binance exactly once, never retried
//  4. on success, record the order id and the execution snapshot
//  5. on an answer from Binance declining the request, move to 'failed'
//  6. on a network failure or a 5xx, LEAVE THE ROW PENDING
//
// Step 6 is the reason this table exists. A timeout does not tell us whether the
// order was delivered, and 'pending' is the durable record of that uncertainty.
// Binance's newClientOrderId does not rescue us here: it rejects a reused id only
// while the previous order is still open, and a market order is never still open,
// so a retry would place a second order. Resolve an unknown outcome by querying
// the order, which GetOrder does.
func (s *Service) PlaceOrder(ctx context.Context, in PlaceOrder) (Order, error) {
	if err := validatePlaceOrder(in, s.allowedSymbols); err != nil {
		return Order{}, err
	}

	// Binance expects an upper-case symbol. Side and Type need no equivalent
	// normalisation here: validatePlaceOrder has already matched them, unmodified,
	// against the exact (already upper-case) SideBuy/SideSell/OrderTypeMarket
	// constants, so anything that reached this point is already in the right case.
	in.Symbol = strings.ToUpper(strings.TrimSpace(in.Symbol))

	clientOrderID := in.ClientOrderID
	if clientOrderID == "" {
		clientOrderID = s.newID()
	}

	// Amounts cross every boundary as exact decimal strings.
	quantity := amountString(in.Quantity)
	quoteOrderQty := amountString(in.QuoteOrderQty)
	price := amountString(in.Price)
	timeInForce := timeInForceString(in.TimeInForce)

	payload, err := auditPayload(in, clientOrderID, quantity, quoteOrderQty, price, timeInForce)
	if err != nil {
		return Order{}, err
	}

	rec, err := s.repo.Create(ctx, store.CreateOrderParams{
		AccountID:      s.accountID,
		ClientOrderID:  clientOrderID,
		Symbol:         in.Symbol,
		Side:           string(in.Side),
		OrderType:      string(in.Type),
		Quantity:       in.Quantity,
		QuoteOrderQty:  in.QuoteOrderQty,
		Price:          in.Price,
		TimeInForce:    optionalString(timeInForce),
		RequestPayload: payload,
	})
	if err != nil {
		if errors.Is(err, store.ErrDuplicateClientOrderID) {
			return Order{}, s.duplicateSubmissionError(ctx, clientOrderID)
		}
		return Order{}, fmt.Errorf("record order: %w", err)
	}

	s.logger.Info("placing order",
		slog.String("client_order_id", clientOrderID),
		slog.String("symbol", in.Symbol),
		slog.String("side", string(in.Side)),
		slog.String("type", string(in.Type)),
		slog.String("quantity", quantity),
		slog.String("quote_order_qty", quoteOrderQty))

	// Exactly one attempt. NewOrder is marked noRetry inside the client.
	resp, submitErr := s.client.NewOrder(ctx, binance.NewOrderRequest{
		Symbol:           in.Symbol,
		Side:             string(in.Side),
		Type:             string(in.Type),
		Quantity:         quantity,
		QuoteOrderQty:    quoteOrderQty,
		Price:            price,
		TimeInForce:      timeInForce,
		NewClientOrderID: clientOrderID,
	})
	if submitErr != nil {
		s.recordSubmitFailure(ctx, clientOrderID, submitErr)
		return Order{}, &SubmitFailure{ClientOrderID: clientOrderID, Err: submitErr}
	}

	// internal/binance/client.go treats any HTTP status below 400 as success and
	// unmarshals the body without checking for a Binance `code` field.
	// encoding/json silently ignores unknown keys, so a 2xx body that is actually
	// an error envelope -- {"code":-1121,"msg":"..."} , whether from Binance
	// itself or an intercepting proxy -- decodes into an all-zero
	// NewOrderResponse and comes back here as submitErr == nil. Without this
	// guard PlaceOrder would take the success path and write submit_state =
	// 'submitted' for an order that was never placed: the inverse of the
	// failure 'pending' exists to prevent, and the one direction reconciliation
	// cannot recover from, because the row no longer looks unresolved.
	//
	// This is deliberately NOT reported via binance.APIError/Classify: Classify's
	// default case is ErrKindRejected, which recordSubmitFailure routes to
	// 'failed' -- asserting the order definitively did NOT happen. We do not
	// know that. The order may exist under an id Binance's malformed response
	// never told us. So the row is left pending (the same as a network/5xx
	// failure) and the caller is pointed at GetOrder to resolve it.
	if resp.OrderID == 0 || resp.Status == "" {
		s.logger.Warn("order response did not identify an order; row left pending for reconciliation",
			slog.String("client_order_id", clientOrderID),
			slog.Int64("binance_order_id", resp.OrderID),
			slog.String("order_status", resp.Status))
		return Order{}, &SubmitFailure{
			ClientOrderID: clientOrderID,
			Err: fmt.Errorf(
				"binance returned a successful-looking response for client order id %s "+
					"that did not identify an order (order id %d, status %q); "+
					"whether the order was placed is unknown and must be resolved by querying it",
				clientOrderID, resp.OrderID, resp.Status),
		}
	}

	snapshot, err := snapshotFromResponse(resp)
	if err != nil {
		// Binance accepted the order; we cannot parse its own figures back. The
		// order exists, so this must be reported as such, never as a failure to
		// place it.
		return Order{}, reconciliationFailure(clientOrderID, resp, causeParse, err)
	}

	rawResponse, err := json.Marshal(resp)
	if err != nil {
		return Order{}, reconciliationFailure(clientOrderID, resp, causeEncode, err)
	}

	// From here on Binance has already answered, so this write must not be at the
	// mercy of a caller who has already given up: a client-side timeout must not
	// turn a placed order into an unrecorded one.
	writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingWriteTimeout)
	defer cancel()
	if err := s.repo.MarkSubmitted(writeCtx, store.MarkOrderSubmittedParams{
		ClientOrderID:      clientOrderID,
		BinanceOrderID:     resp.OrderID,
		OrderStatus:        resp.Status,
		ExecutedQty:        snapshot.executedQty,
		CumulativeQuoteQty: snapshot.cumulativeQuoteQty,
		TransactTime:       snapshot.transactTime,
		ResponsePayload:    rawResponse,
	}); err != nil {
		// The order IS placed; only our bookkeeping failed. Report the error so
		// the caller knows the record may be stale, but never imply the order did
		// not happen.
		return Order{}, reconciliationFailure(clientOrderID, resp, causeRecord, err)
	}

	s.logger.Info("order placed",
		slog.String("client_order_id", clientOrderID),
		slog.Int64("binance_order_id", resp.OrderID),
		slog.String("order_status", resp.Status),
		slog.String("executed_qty", snapshot.executedQty.String()),
		slog.String("cumulative_quote_qty", snapshot.cumulativeQuoteQty.String()))

	order := s.orderFromRecord(rec)
	order.SubmitState = SubmitStateSubmitted
	order.BinanceOrderID = &resp.OrderID
	applySnapshot(&order, resp.Status, snapshot)
	order.Fills = snapshot.fills

	return order, nil
}

// The only permitted causes. reconciliationFailure's message asserts the order
// WAS placed, so a cause that reads as a placement failure would contradict it.
const (
	causeParse  = "its response could not be parsed"
	causeEncode = "encoding its response failed"
	causeRecord = "recording it failed"
)

// reconciliationFailure builds the error for a path where Binance HAS accepted
// the order and something afterwards failed. Taking the response rather than a
// bare id is deliberate: the signature demands the thing that proves Binance
// answered, so this cannot be called from a pre-answer path by mistake. The
// message must say the order was placed and must carry the Binance order id,
// never read as though placement itself failed.
func reconciliationFailure(clientOrderID string, resp binance.NewOrderResponse, cause string, err error) *SubmitFailure {
	orderID := resp.OrderID
	return &SubmitFailure{
		ClientOrderID:  clientOrderID,
		BinanceOrderID: &orderID,
		Err: fmt.Errorf("order was placed on binance as %d but %s, "+
			"client order id %s needs reconciliation: %w", orderID, cause, clientOrderID, err),
	}
}

// recordSubmitFailure decides what a failed Binance call means for the row.
//
// If Binance answered and declined -- a business rejection, an auth failure, or a
// rate limit -- the order definitively did not execute, so the row is 'failed'.
// If the call never got a well-formed answer, or Binance returned 5xx, the
// outcome is unknown and the row stays 'pending'.
func (s *Service) recordSubmitFailure(ctx context.Context, clientOrderID string, submitErr error) {
	var apiErr *binance.APIError
	if !errors.As(submitErr, &apiErr) {
		s.logger.Warn("order submission failed with an unrecognised error; row left pending",
			slog.String("client_order_id", clientOrderID),
			slog.String("error", submitErr.Error()))
		return // unknown shape; treat as unknown outcome
	}

	switch apiErr.Kind {
	case binance.ErrKindRejected, binance.ErrKindAuth, binance.ErrKindRateLimit:
		s.logger.Info("order declined by binance",
			slog.String("client_order_id", clientOrderID),
			slog.Int("binance_code", apiErr.Code),
			slog.String("kind", apiErr.Kind.String()))

		// Best effort: the caller already has the real error, and losing this
		// bookkeeping update is less bad than masking the Binance failure. It
		// must not be silent, though, so a stuck-pending row can still be
		// diagnosed. This write runs after Binance has already answered, so it
		// must not inherit a caller context that may already be cancelled.
		writeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), bookkeepingWriteTimeout)
		defer cancel()
		if err := s.repo.MarkFailed(writeCtx, clientOrderID, apiErr.Code, apiErr.Msg); err != nil {
			s.logger.Warn("failed to record order failure; row may be left pending",
				slog.String("client_order_id", clientOrderID),
				slog.Int("binance_code", apiErr.Code),
				slog.String("error", err.Error()))
		}
	case binance.ErrKindNetwork, binance.ErrKindServer:
		// Deliberately leave the row pending: we do not know whether the order
		// was placed. Do not "tidy up" this branch.
		s.logger.Warn("order outcome unknown; row left pending for reconciliation",
			slog.String("client_order_id", clientOrderID),
			slog.String("kind", apiErr.Kind.String()),
			slog.Int("http_status", apiErr.HTTPStatus))
	default:
		// A future ErrKind that reaches here is, by construction, one this
		// function has not been taught about. Leaving the row untouched (pending)
		// is the safe default -- same as the network/server case -- but silence
		// is not: this function elsewhere insists a stuck-pending row must always
		// be diagnosable, so an unrecognised kind must log just as loudly as an
		// unrecognised error shape does above.
		s.logger.Warn("order submission failed with an unrecognised binance error kind; row left pending",
			slog.String("client_order_id", clientOrderID),
			slog.String("kind", apiErr.Kind.String()),
			slog.Int("http_status", apiErr.HTTPStatus))
	}
}

// duplicateSubmissionError builds the error returned for a repeat
// client_order_id, fetching the original record so the caller can learn what
// happened the first time. If the fetch fails, the conflict is still returned
// rather than masked -- only the enrichment is lost.
func (s *Service) duplicateSubmissionError(ctx context.Context, clientOrderID string) error {
	dup := &DuplicateSubmission{ClientOrderID: clientOrderID}

	rec, err := s.repo.GetByClientOrderID(ctx, clientOrderID)
	if err != nil {
		return dup
	}
	order := s.orderFromRecord(rec)
	dup.Existing = &order
	return dup
}

// executionSnapshot is the parsed execution detail from a placement response.
type executionSnapshot struct {
	executedQty        decimal.Decimal
	cumulativeQuoteQty decimal.Decimal
	transactTime       time.Time
	fills              []Fill
}

// snapshotFromResponse parses Binance's own figures. Binance sends every amount
// as a string precisely so no precision is lost; it is parsed here, never
// through a float.
func snapshotFromResponse(resp binance.NewOrderResponse) (executionSnapshot, error) {
	executedQty, err := parseBinanceAmount("executedQty", resp.ExecutedQty)
	if err != nil {
		return executionSnapshot{}, err
	}
	cumulativeQuoteQty, err := parseBinanceAmount("cummulativeQuoteQty", resp.CummulativeQuoteQty)
	if err != nil {
		return executionSnapshot{}, err
	}

	fills, err := parseFills(resp.Fills)
	if err != nil {
		return executionSnapshot{}, err
	}

	return executionSnapshot{
		executedQty:        executedQty,
		cumulativeQuoteQty: cumulativeQuoteQty,
		// Unlike the amounts above, this has no absent-value guard: a zero or
		// missing resp.TransactTime parses to the Unix epoch rather than being
		// caught. Considered and accepted rather than fixed, because there is
		// nowhere for "absent" to go downstream -- MarkOrderSubmittedParams.
		// TransactTime is a non-pointer time.Time -- and Binance always sends a
		// real transactTime on a genuine order-placement response.
		transactTime: time.UnixMilli(resp.TransactTime).UTC(),
		fills:        fills,
	}, nil
}

// parseFills converts Binance's fills array to the domain type. Shared by
// snapshotFromResponse (parsing a fresh placement response) and
// fillsFromResponsePayload (parsing response_payload back out of storage) so
// the two can never disagree about how a fill decodes.
func parseFills(raws []binance.OrderFill) ([]Fill, error) {
	fills := make([]Fill, 0, len(raws))
	for i, raw := range raws {
		price, err := parseBinanceAmount(fmt.Sprintf("fills[%d].price", i), raw.Price)
		if err != nil {
			return nil, err
		}
		qty, err := parseBinanceAmount(fmt.Sprintf("fills[%d].qty", i), raw.Qty)
		if err != nil {
			return nil, err
		}
		commission, err := parseBinanceAmount(fmt.Sprintf("fills[%d].commission", i), raw.Commission)
		if err != nil {
			return nil, err
		}
		fills = append(fills, Fill{
			Price:           price,
			Qty:             qty,
			Commission:      commission,
			CommissionAsset: raw.CommissionAsset,
			TradeID:         raw.TradeID,
		})
	}
	return fills, nil
}

// applySnapshot fills in an Order's status trio and execution figures. Status,
// StatusRaw, and StatusSource are set together so they can never disagree.
func applySnapshot(order *Order, rawStatus string, snapshot executionSnapshot) {
	status := OrderStatusFromBinance(rawStatus)
	raw := rawStatus
	source := StatusSourceSnapshot

	order.Status = &status
	order.StatusRaw = &raw
	order.StatusSource = &source

	executedQty := snapshot.executedQty
	cumulativeQuoteQty := snapshot.cumulativeQuoteQty
	transactTime := snapshot.transactTime

	order.ExecutedQty = &executedQty
	order.CumulativeQuoteQty = &cumulativeQuoteQty
	order.TransactTime = &transactTime
}

// auditPayload records exactly what was sent, for audit, and gives future Binance
// parameters somewhere to land without a schema change. It must never contain
// credentials.
func auditPayload(in PlaceOrder, clientOrderID, quantity, quoteOrderQty, price, timeInForce string) ([]byte, error) {
	payload := map[string]any{
		"symbol":          in.Symbol,
		"side":            string(in.Side),
		"type":            string(in.Type),
		"client_order_id": clientOrderID,
	}
	for key, value := range map[string]string{
		"quantity":        quantity,
		"quote_order_qty": quoteOrderQty,
		"price":           price,
		"time_in_force":   timeInForce,
	} {
		if value != "" {
			payload[key] = value
		}
	}

	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("encode audit payload: %w", err)
	}
	return encoded, nil
}

// orderFromRecord converts a stored row into the domain view. The status trio
// is populated only when the row carries a snapshot.
//
// It is a method, not a free function, purely so Fills has a logger to report
// through if response_payload cannot be decoded -- see fillsFromResponsePayload.
func (s *Service) orderFromRecord(rec store.OrderRecord) Order {
	out := Order{
		ClientOrderID:      rec.ClientOrderID,
		SubmitState:        SubmitState(rec.SubmitState),
		CreatedAt:          rec.CreatedAt,
		Symbol:             rec.Symbol,
		Side:               Side(rec.Side),
		Type:               OrderType(rec.OrderType),
		Quantity:           rec.Quantity,
		QuoteOrderQty:      rec.QuoteOrderQty,
		Price:              rec.Price,
		BinanceOrderID:     rec.BinanceOrderID,
		ExecutedQty:        rec.ExecutedQty,
		CumulativeQuoteQty: rec.CumulativeQuoteQty,
		TransactTime:       rec.TransactTime,
		Fills:              s.fillsFromResponsePayload(rec.ClientOrderID, rec.ResponsePayload),
		Info:               rec.BinanceErrorMsg,
	}

	if rec.TimeInForce != nil {
		tif := TimeInForce(*rec.TimeInForce)
		out.TimeInForce = &tif
	}

	if rec.OrderStatus != nil {
		status := OrderStatusFromBinance(*rec.OrderStatus)
		raw := *rec.OrderStatus
		source := StatusSourceSnapshot
		out.Status = &status
		out.StatusRaw = &raw
		out.StatusSource = &source
	}

	return out
}

// fillsFromResponsePayload decodes the fills back out of the stored
// response_payload, which is exactly a marshalled binance.NewOrderResponse
// (see MarkSubmitted). response_payload is the only durable record of
// commission and fill prices -- Binance discards them after its own retention
// window (see db/schema.sql) -- so this is what gives GET /v1/orders a read
// path to them at all; without it, Fills was write-only.
//
// A NULL/empty payload (a pending or failed row was never submitted) and a
// payload that fails to decode are both treated as absent fills rather than
// as a reason to fail the read: this is the same "enrichment is additive"
// principle that governs overlayLiveStatus -- a corrupt audit blob must not
// make an order unreadable. The decode failure is not silent, though; it is
// logged at Warn so a corrupt payload can still be found and investigated.
func (s *Service) fillsFromResponsePayload(clientOrderID string, payload []byte) []Fill {
	if len(payload) == 0 {
		return []Fill{}
	}

	var resp binance.NewOrderResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		s.logger.Warn("stored response_payload could not be decoded; returning empty fills",
			slog.String("client_order_id", clientOrderID),
			slog.String("error", err.Error()))
		return []Fill{}
	}

	fills, err := parseFills(resp.Fills)
	if err != nil {
		s.logger.Warn("stored response_payload fills could not be parsed; returning empty fills",
			slog.String("client_order_id", clientOrderID),
			slog.String("error", err.Error()))
		return []Fill{}
	}
	return fills
}

// parseBinanceAmount converts one of Binance's string amounts to a decimal,
// treating an absent value as zero. Binance omits some figures entirely on an
// unfilled order rather than sending "0".
func parseBinanceAmount(field, raw string) (decimal.Decimal, error) {
	if strings.TrimSpace(raw) == "" {
		return decimal.Zero, nil
	}
	d, err := decimal.NewFromString(raw)
	if err != nil {
		return decimal.Decimal{}, fmt.Errorf("parse binance %s %q: %w", field, raw, err)
	}
	return d, nil
}

func amountString(d *decimal.Decimal) string {
	if d == nil {
		return ""
	}
	return d.String()
}

func timeInForceString(t *TimeInForce) string {
	if t == nil {
		return ""
	}
	return string(*t)
}

func optionalString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}
