package wallet

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func validSubmit() SubmitWithdrawal {
	return SubmitWithdrawal{
		Coin:    "USDT",
		Network: "ETH",
		Address: "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		Amount:  decimal.RequireFromString("8.91"),
	}
}

func TestValidateSubmitWithdrawalAcceptsValidRequest(t *testing.T) {
	assert.NoError(t, validateSubmitWithdrawal(validSubmit()))
}

func TestValidateSubmitWithdrawalRejectsMissingAndBadFields(t *testing.T) {
	tests := []struct {
		name      string
		mutate    func(*SubmitWithdrawal)
		wantField string
	}{
		{"missing coin", func(s *SubmitWithdrawal) { s.Coin = "" }, "coin"},
		{"blank coin", func(s *SubmitWithdrawal) { s.Coin = "   " }, "coin"},
		{"missing network", func(s *SubmitWithdrawal) { s.Network = "" }, "network"},
		{"missing address", func(s *SubmitWithdrawal) { s.Address = "" }, "address"},
		{"zero amount", func(s *SubmitWithdrawal) { s.Amount = decimal.Zero }, "amount"},
		{"negative amount", func(s *SubmitWithdrawal) { s.Amount = decimal.RequireFromString("-1") }, "amount"},
		{"wallet type too low", func(s *SubmitWithdrawal) { v := -1; s.WalletType = &v }, "wallet_type"},
		{"wallet type too high", func(s *SubmitWithdrawal) { v := 2; s.WalletType = &v }, "wallet_type"},
		{"client order id too long", func(s *SubmitWithdrawal) { s.ClientOrderID = strings.Repeat("a", 65) }, "client_order_id"},
		{"client order id has illegal characters", func(s *SubmitWithdrawal) { s.ClientOrderID = "has spaces" }, "client_order_id"},
		{"client order id has a comma", func(s *SubmitWithdrawal) { s.ClientOrderID = "a,b" }, "client_order_id"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			in := validSubmit()
			tc.mutate(&in)

			err := validateSubmitWithdrawal(in)
			require.Error(t, err)
			assert.True(t, errors.Is(err, ErrInvalidRequest), "must unwrap to ErrInvalidRequest, got %v", err)

			var verr ValidationError
			require.True(t, errors.As(err, &verr))
			assert.Equal(t, tc.wantField, verr.Field)
		})
	}
}

func TestValidateSubmitWithdrawalAcceptsBoundaryValues(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*SubmitWithdrawal)
	}{
		{"wallet type spot", func(s *SubmitWithdrawal) { v := 0; s.WalletType = &v }},
		{"wallet type funding", func(s *SubmitWithdrawal) { v := 1; s.WalletType = &v }},
		{"client order id at the length limit", func(s *SubmitWithdrawal) { s.ClientOrderID = strings.Repeat("a", 64) }},
		{"client order id with dashes and underscores", func(s *SubmitWithdrawal) { s.ClientOrderID = "order_2026-08-12" }},
		{"very small amount", func(s *SubmitWithdrawal) { s.Amount = decimal.RequireFromString("0.000000000000000001") }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := validSubmit()
			tc.mutate(&in)
			assert.NoError(t, validateSubmitWithdrawal(in))
		})
	}
}

func TestValidateWindowAcceptsAbsentAndValidWindows(t *testing.T) {
	assert.NoError(t, validateWindow(nil, nil, MaxWindowDays))

	start := time.Now().UTC().Add(-24 * time.Hour)
	end := time.Now().UTC()
	assert.NoError(t, validateWindow(&start, &end, MaxWindowDays))

	// Exactly at the limit is allowed.
	start = end.Add(-MaxWindowDays * 24 * time.Hour)
	assert.NoError(t, validateWindow(&start, &end, MaxWindowDays))
}

// A half-specified window would silently combine with a Binance default and
// produce a range the caller did not intend, so it is rejected.
func TestValidateWindowRejectsHalfSpecifiedWindow(t *testing.T) {
	now := time.Now().UTC()

	err := validateWindow(&now, nil, MaxWindowDays)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))

	err = validateWindow(nil, &now, MaxWindowDays)
	require.Error(t, err)
	assert.True(t, errors.Is(err, ErrInvalidRequest))
}

func TestValidateWindowRejectsInvertedWindow(t *testing.T) {
	end := time.Now().UTC().Add(-time.Hour)
	start := time.Now().UTC()

	err := validateWindow(&start, &end, MaxWindowDays)
	require.Error(t, err)

	var verr ValidationError
	require.True(t, errors.As(err, &verr))
	assert.Equal(t, "end_time", verr.Field)
}

func TestValidateWindowRejectsOverlongWindow(t *testing.T) {
	end := time.Now().UTC()
	start := end.Add(-(MaxWindowDays*24*time.Hour + time.Second))

	err := validateWindow(&start, &end, MaxWindowDays)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "90")
}

// Binance caps the window at 7 days once withdrawOrderId is in play.
func TestValidateWindowEnforcesSevenDayLimit(t *testing.T) {
	end := time.Now().UTC()

	ok := end.Add(-MaxClientOrderIDWindowDays * 24 * time.Hour)
	assert.NoError(t, validateWindow(&ok, &end, MaxClientOrderIDWindowDays))

	tooWide := end.Add(-(MaxClientOrderIDWindowDays*24*time.Hour + time.Second))
	err := validateWindow(&tooWide, &end, MaxClientOrderIDWindowDays)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "7")
}

func TestValidatePaging(t *testing.T) {
	limit, err := validatePaging(0, nil)
	require.NoError(t, err)
	assert.Equal(t, DefaultLimit, limit, "an omitted limit defaults below Binance's 1000")

	requested := 250
	limit, err = validatePaging(10, &requested)
	require.NoError(t, err)
	assert.Equal(t, 250, limit)

	atMax := MaxLimit
	limit, err = validatePaging(0, &atMax)
	require.NoError(t, err)
	assert.Equal(t, MaxLimit, limit)
}

func TestValidatePagingRejectsBadValues(t *testing.T) {
	tests := []struct {
		name      string
		offset    int
		limit     *int
		wantField string
	}{
		{"negative offset", -1, nil, "offset"},
		{"limit above the maximum", 0, intPtr(MaxLimit + 1), "limit"},
		{"zero limit", 0, intPtr(0), "limit"},
		{"negative limit", 0, intPtr(-5), "limit"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			_, err := validatePaging(tc.offset, tc.limit)
			require.Error(t, err)

			var verr ValidationError
			require.True(t, errors.As(err, &verr))
			assert.Equal(t, tc.wantField, verr.Field)
		})
	}
}

func intPtr(v int) *int { return &v }
