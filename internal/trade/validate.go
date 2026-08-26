package trade

import (
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/shopspring/decimal"
)

const (
	// MaxLimit is Binance's cap on the limit parameter.
	MaxLimit = 1000
	// DefaultLimit is this service's default page size, deliberately well below
	// MaxLimit so a caller that forgets to paginate does not pull a thousand
	// records.
	DefaultLimit = 100
	// MaxWindowDays bounds a history query's interval.
	MaxWindowDays = 90
	// maxClientOrderIDLen bounds the client order id. Binance documents no limit
	// for newClientOrderId, so this is our own conservative ceiling.
	maxClientOrderIDLen = 64
)

// decimalZero avoids reallocating a zero decimal on every comparison.
var decimalZero = decimal.Zero

// validatePlaceOrder enforces the rules. Malformed values -- a quantity that is
// not a decimal at all, a side that is not a string -- are the handler's problem
// and have already been rejected by the time this runs.
//
// The switch on Type is the extension point for limit orders: each type states
// its own required and forbidden fields, so enabling LIMIT touches one case.
func validatePlaceOrder(in PlaceOrder, allowed map[string]bool) error {
	symbol := strings.ToUpper(strings.TrimSpace(in.Symbol))
	if symbol == "" {
		return invalid("symbol", "is required")
	}
	if !allowed[symbol] {
		// Naming the permitted set makes it obvious this is our guard rather
		// than a Binance rejection.
		return invalid("symbol", fmt.Sprintf(
			"%q is not in this service's trading allowlist; permitted symbols are %s",
			symbol, strings.Join(sortedKeys(allowed), ", ")))
	}

	switch in.Side {
	case SideBuy, SideSell:
	default:
		return invalid("side", "must be BUY or SELL")
	}

	if in.ClientOrderID != "" {
		if len(in.ClientOrderID) > maxClientOrderIDLen {
			return invalid("client_order_id",
				fmt.Sprintf("must be at most %d characters", maxClientOrderIDLen))
		}
		if !isSafeClientOrderID(in.ClientOrderID) {
			// Whitespace round-trips unreliably through form encoding, and a
			// comma would break any comma-separated Binance parameter.
			return invalid("client_order_id",
				"may contain only letters, digits, hyphens, and underscores")
		}
	}

	switch in.Type {
	case OrderTypeMarket:
		return validateMarketFields(in)
	case OrderTypeLimit:
		// The type, the database column, and this branch all exist already.
		// Enabling limit orders means replacing this line with a
		// validateLimitFields(in) that requires price and time_in_force and
		// forbids quote_order_qty -- Binance does not accept it for a LIMIT
		// order. Nothing outside this switch has to change.
		return invalid("type", "LIMIT orders are not supported yet; only MARKET is accepted")
	default:
		return invalid("type", "must be MARKET")
	}
}

// validateMarketFields enforces the market-order rules: exactly one quantity
// mode, and none of the limit-only fields.
func validateMarketFields(in PlaceOrder) error {
	switch {
	case in.Quantity != nil && in.QuoteOrderQty != nil:
		return invalid("quantity",
			"give either quantity or quote_order_qty, not both")
	case in.Quantity == nil && in.QuoteOrderQty == nil:
		return invalid("quantity",
			"one of quantity or quote_order_qty is required: quantity is an amount of the base asset, quote_order_qty an amount of the quote asset")
	}

	if in.Quantity != nil && in.Quantity.LessThanOrEqual(decimalZero) {
		return invalid("quantity", "must be greater than zero")
	}
	if in.QuoteOrderQty != nil && in.QuoteOrderQty.LessThanOrEqual(decimalZero) {
		return invalid("quote_order_qty", "must be greater than zero")
	}

	// Binance rejects a MARKET order that carries either of these, so refusing
	// them here gives the caller a message that says why.
	if in.Price != nil {
		return invalid("price", "is not accepted for a MARKET order")
	}
	if in.TimeInForce != nil {
		return invalid("time_in_force", "is not accepted for a MARKET order")
	}
	return nil
}

// validateWindow enforces the interval rules. Both bounds must be given
// together: a half-specified window would combine with a default and produce a
// range the caller did not ask for.
func validateWindow(start, end *time.Time, maxDays int) error {
	if start == nil && end == nil {
		return nil
	}
	if start == nil {
		return invalid("start_time", "must be supplied together with end_time")
	}
	if end == nil {
		return invalid("end_time", "must be supplied together with start_time")
	}
	if end.Before(*start) {
		return invalid("end_time", "must not be earlier than start_time")
	}
	if end.Sub(*start) > time.Duration(maxDays)*24*time.Hour {
		return invalid("start_time",
			fmt.Sprintf("the interval must be at most %d days", maxDays))
	}
	return nil
}

// validatePaging checks offset and limit and resolves the effective limit.
func validatePaging(offset int, limit *int) (int, error) {
	if offset < 0 {
		return 0, invalid("offset", "must not be negative")
	}
	if limit == nil {
		return DefaultLimit, nil
	}
	if *limit < 1 {
		return 0, invalid("limit", "must be at least 1")
	}
	if *limit > MaxLimit {
		return 0, invalid("limit", fmt.Sprintf("must be at most %d", MaxLimit))
	}
	return *limit, nil
}

func isSafeClientOrderID(s string) bool {
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '-', r == '_':
		default:
			return false
		}
	}
	return true
}

// sortedKeys renders the allowlist deterministically, so the error message a
// caller sees does not change between requests.
func sortedKeys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}
