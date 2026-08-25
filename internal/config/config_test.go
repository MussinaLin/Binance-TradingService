package config

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setRequired(t *testing.T) {
	t.Setenv("BINANCE_API_KEY", "test-key")
	t.Setenv("BINANCE_API_SECRET", "test-secret")
	t.Setenv("DATABASE_URL", "postgres://localhost:5432/db")
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "BTCUSDT,ETHUSDT")
}

func TestLoadAppliesDefaults(t *testing.T) {
	setRequired(t)

	cfg, err := Load()
	require.NoError(t, err)

	assert.Equal(t, "8080", cfg.HTTPPort)
	assert.Equal(t, ":8080", cfg.ListenAddr())
	assert.Equal(t, "https://api.binance.com", cfg.BinanceBaseURL)
	assert.Equal(t, int64(5000), cfg.BinanceRecvWindowMS)
	assert.Equal(t, 15*time.Second, cfg.BinanceTimeout)
	assert.True(t, cfg.BinanceTimeSync)
	assert.Equal(t, "info", cfg.LogLevel)
	assert.Equal(t, 10*time.Second, cfg.ShutdownTimeout)
}

func TestLoadReadsOverrides(t *testing.T) {
	setRequired(t)
	t.Setenv("HTTP_PORT", "9000")
	t.Setenv("BINANCE_BASE_URL", "http://127.0.0.1:1234")
	t.Setenv("BINANCE_RECV_WINDOW_MS", "60000")
	t.Setenv("BINANCE_TIMEOUT", "3s")
	t.Setenv("BINANCE_TIME_SYNC", "false")
	t.Setenv("LOG_LEVEL", "debug")
	t.Setenv("SHUTDOWN_TIMEOUT", "30s")

	cfg, err := Load()
	require.NoError(t, err)

	assert.Equal(t, ":9000", cfg.ListenAddr())
	assert.Equal(t, "http://127.0.0.1:1234", cfg.BinanceBaseURL)
	assert.Equal(t, int64(60000), cfg.BinanceRecvWindowMS)
	assert.Equal(t, 3*time.Second, cfg.BinanceTimeout)
	assert.False(t, cfg.BinanceTimeSync)
	assert.Equal(t, "debug", cfg.LogLevel)
	assert.Equal(t, 30*time.Second, cfg.ShutdownTimeout)
}

func TestLoadRejectsMissingAndInvalidValues(t *testing.T) {
	tests := []struct {
		name    string
		env     map[string]string
		wantErr string
	}{
		{
			name:    "missing api key",
			env:     map[string]string{"BINANCE_API_KEY": ""},
			wantErr: "BINANCE_API_KEY",
		},
		{
			name:    "missing api secret",
			env:     map[string]string{"BINANCE_API_SECRET": ""},
			wantErr: "BINANCE_API_SECRET",
		},
		{
			name:    "missing database url",
			env:     map[string]string{"DATABASE_URL": ""},
			wantErr: "DATABASE_URL",
		},
		{
			name:    "recv window above binance maximum",
			env:     map[string]string{"BINANCE_RECV_WINDOW_MS": "60001"},
			wantErr: "BINANCE_RECV_WINDOW_MS",
		},
		{
			name:    "recv window not positive",
			env:     map[string]string{"BINANCE_RECV_WINDOW_MS": "0"},
			wantErr: "BINANCE_RECV_WINDOW_MS",
		},
		{
			name:    "port not a number",
			env:     map[string]string{"HTTP_PORT": "http"},
			wantErr: "HTTP_PORT",
		},
		{
			name:    "port out of range",
			env:     map[string]string{"HTTP_PORT": "70000"},
			wantErr: "HTTP_PORT",
		},
		{
			name:    "timeout not a duration",
			env:     map[string]string{"BINANCE_TIMEOUT": "soon"},
			wantErr: "BINANCE_TIMEOUT",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setRequired(t)
			for k, v := range tc.env {
				t.Setenv(k, v)
			}

			_, err := Load()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.wantErr)
		})
	}
}

func TestStringRedactsCredentials(t *testing.T) {
	setRequired(t)
	t.Setenv("BINANCE_API_KEY", "super-secret-key")
	t.Setenv("BINANCE_API_SECRET", "super-secret-secret")

	cfg, err := Load()
	require.NoError(t, err)

	rendered := cfg.String()
	assert.NotContains(t, rendered, "super-secret-key")
	assert.NotContains(t, rendered, "super-secret-secret")
	assert.Contains(t, rendered, "[REDACTED]")
	assert.Contains(t, rendered, "8080")
}

func TestLoadRequiresTradeSymbolAllowlist(t *testing.T) {
	setRequired(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "")

	_, err := Load()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "TRADE_SYMBOL_ALLOWLIST")
}

func TestLoadNormalisesTradeSymbolAllowlist(t *testing.T) {
	setRequired(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", " btcusdt , ETHUSDT ,btcusdt ")

	cfg, err := Load()

	require.NoError(t, err)
	assert.Equal(t, []string{"BTCUSDT", "ETHUSDT"}, cfg.TradeSymbolAllowlist)
}

func TestLoadRejectsEmptyEntryInTradeSymbolAllowlist(t *testing.T) {
	setRequired(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "BTCUSDT,,ETHUSDT")

	_, err := Load()

	require.Error(t, err)
	assert.Contains(t, err.Error(), "TRADE_SYMBOL_ALLOWLIST")
}

func TestStringShowsTradeSymbolAllowlist(t *testing.T) {
	setRequired(t)
	t.Setenv("TRADE_SYMBOL_ALLOWLIST", "BTCUSDT")

	cfg, err := Load()
	require.NoError(t, err)

	// Not a secret: an operator reading the startup log must be able to see
	// what this instance is permitted to trade.
	assert.Contains(t, cfg.String(), "BTCUSDT")
}
