package wallet

import (
	"fmt"
	"strings"
	"time"
)

const (
	// MaxLimit is Binance's cap on the limit parameter.
	MaxLimit = 1000
	// DefaultLimit is this service's default page size. It is deliberately well
	// below MaxLimit so a caller that forgets to paginate does not pull a
	// thousand records.
	DefaultLimit = 100
	// MaxWindowDays is Binance's cap on a history query's interval.
	MaxWindowDays = 90
	// MaxClientOrderIDWindowDays is Binance's tighter cap once withdrawOrderId
	// is supplied.
	MaxClientOrderIDWindowDays = 7
	// maxClientOrderIDLen bounds the client order id. Binance does not document a
	// limit, so this is our own conservative ceiling.
	maxClientOrderIDLen = 64
)

func validateSubmitWithdrawal(in SubmitWithdrawal) error {
	if strings.TrimSpace(in.Coin) == "" {
		return invalid("coin", "is required")
	}
	if strings.TrimSpace(in.Network) == "" {
		// Required by this service even though Binance defaults it: sending a
		// withdrawal down an unintended chain loses the funds.
		return invalid("network", "is required")
	}
	if strings.TrimSpace(in.Address) == "" {
		return invalid("address", "is required")
	}
	if in.Amount.LessThanOrEqual(decimalZero) {
		return invalid("amount", "must be greater than zero")
	}
	if in.WalletType != nil && *in.WalletType != 0 && *in.WalletType != 1 {
		return invalid("wallet_type", "must be 0 for spot or 1 for funding")
	}
	if in.ClientOrderID != "" {
		if len(in.ClientOrderID) > maxClientOrderIDLen {
			return invalid("client_order_id",
				fmt.Sprintf("must be at most %d characters", maxClientOrderIDLen))
		}
		if !isSafeClientOrderID(in.ClientOrderID) {
			// A comma would break Binance's comma-separated idList parameter, and
			// whitespace round-trips unreliably through form encoding.
			return invalid("client_order_id",
				"may contain only letters, digits, hyphens, and underscores")
		}
	}
	return nil
}

// validateWindow enforces Binance's interval rules. Both bounds must be given
// together: a half-specified window would combine with a Binance default and
// produce a range the caller did not ask for.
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
	maxSpan := time.Duration(maxDays) * 24 * time.Hour
	if end.Sub(*start) > maxSpan {
		return invalid("start_time",
			fmt.Sprintf("the interval must be at most %d days, which is Binance's limit", maxDays))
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
		return 0, invalid("limit", fmt.Sprintf("must be at most %d, which is Binance's limit", MaxLimit))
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
