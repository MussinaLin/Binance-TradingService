package wallet_test

import (
	"testing"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/store"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

// Compile-time proof that the real implementations satisfy the domain's ports.
// If either drifts, this fails at build time rather than at wiring time in main.
func TestRealImplementationsSatisfyPorts(t *testing.T) {
	var _ wallet.CapitalClient = (*binance.Client)(nil)
	var _ wallet.WithdrawRepository = (*store.WithdrawRepository)(nil)
}
