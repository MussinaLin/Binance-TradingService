package trade_test

import "github.com/shopspring/decimal"

func decPtrT(s string) *decimal.Decimal {
	d := decimal.RequireFromString(s)
	return &d
}
