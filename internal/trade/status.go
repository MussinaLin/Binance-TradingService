package trade

// Status tables from Binance's spot API documentation. The reverse map is
// derived from the forward one so the two can never drift apart.
//
// Binance does not promise this list is closed, which is why
// OrderStatusFromBinance falls back to OrderStatusUnknown while callers keep the
// raw string.
var (
	orderStatusByBinance = map[string]OrderStatus{
		"NEW":              OrderStatusNew,
		"PENDING_NEW":      OrderStatusPendingNew,
		"PARTIALLY_FILLED": OrderStatusPartiallyFilled,
		"FILLED":           OrderStatusFilled,
		"CANCELED":         OrderStatusCanceled,
		"PENDING_CANCEL":   OrderStatusPendingCancel,
		"REJECTED":         OrderStatusRejected,
		"EXPIRED":          OrderStatusExpired,
		"EXPIRED_IN_MATCH": OrderStatusExpiredInMatch,
	}
	binanceByOrderStatus = invertOrderStatus(orderStatusByBinance)
)

// OrderStatusFromBinance maps a Binance order status string to its domain value,
// returning OrderStatusUnknown for anything undocumented.
func OrderStatusFromBinance(raw string) OrderStatus {
	if status, ok := orderStatusByBinance[raw]; ok {
		return status
	}
	return OrderStatusUnknown
}

// OrderStatusToBinance maps a domain value back to Binance's string. The boolean
// is false for values with no Binance equivalent, including OrderStatusUnknown,
// which therefore cannot be used as a query filter.
func OrderStatusToBinance(s OrderStatus) (string, bool) {
	raw, ok := binanceByOrderStatus[s]
	return raw, ok
}

func invertOrderStatus(m map[string]OrderStatus) map[OrderStatus]string {
	out := make(map[OrderStatus]string, len(m))
	for raw, status := range m {
		out[status] = raw
	}
	return out
}
