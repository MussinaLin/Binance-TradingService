// Package config loads and validates the service's environment-based configuration.
package config

import (
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// Config holds every runtime setting. Values are read once at startup by Load.
type Config struct {
	HTTPPort            string
	BinanceAPIKey       string
	BinanceAPISecret    string
	BinanceBaseURL      string
	BinanceRecvWindowMS int64
	BinanceTimeout      time.Duration
	BinanceTimeSync     bool
	DatabaseURL         string
	LogLevel            string
	ShutdownTimeout     time.Duration

	// TradeSymbolAllowlist is the set of trading pairs this instance may place
	// orders on. Mandatory: a missing allowlist must not silently mean "any
	// pair". Upper-cased and deduplicated by Load.
	TradeSymbolAllowlist []string
}

// Load reads configuration from the environment, applies defaults, and validates
// the result. It returns an error naming the offending variable so a misconfigured
// deployment fails fast with an actionable message.
func Load() (Config, error) {
	cfg := Config{
		HTTPPort:         envOr("HTTP_PORT", "8080"),
		BinanceAPIKey:    os.Getenv("BINANCE_API_KEY"),
		BinanceAPISecret: os.Getenv("BINANCE_API_SECRET"),
		BinanceBaseURL:   envOr("BINANCE_BASE_URL", "https://api.binance.com"),
		DatabaseURL:      os.Getenv("DATABASE_URL"),
		LogLevel:         envOr("LOG_LEVEL", "info"),
	}

	for _, required := range []struct {
		name  string
		value string
	}{
		{"BINANCE_API_KEY", cfg.BinanceAPIKey},
		{"BINANCE_API_SECRET", cfg.BinanceAPISecret},
		{"DATABASE_URL", cfg.DatabaseURL},
	} {
		if required.value == "" {
			return Config{}, fmt.Errorf("%s is required", required.name)
		}
	}

	port, err := strconv.Atoi(cfg.HTTPPort)
	if err != nil {
		return Config{}, fmt.Errorf("HTTP_PORT must be a number: %w", err)
	}
	if port < 1 || port > 65535 {
		return Config{}, fmt.Errorf("HTTP_PORT must be between 1 and 65535, got %d", port)
	}

	recvWindow, err := envInt64("BINANCE_RECV_WINDOW_MS", 5000)
	if err != nil {
		return Config{}, err
	}
	// Binance rejects a recvWindow above 60000.
	if recvWindow < 1 || recvWindow > 60000 {
		return Config{}, fmt.Errorf("BINANCE_RECV_WINDOW_MS must be between 1 and 60000, got %d", recvWindow)
	}
	cfg.BinanceRecvWindowMS = recvWindow

	if cfg.BinanceTimeout, err = envDuration("BINANCE_TIMEOUT", 15*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.ShutdownTimeout, err = envDuration("SHUTDOWN_TIMEOUT", 10*time.Second); err != nil {
		return Config{}, err
	}
	if cfg.BinanceTimeSync, err = envBool("BINANCE_TIME_SYNC", true); err != nil {
		return Config{}, err
	}

	if cfg.TradeSymbolAllowlist, err = envSymbolList("TRADE_SYMBOL_ALLOWLIST"); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

// ListenAddr renders the address for http.Server from the configured port.
func (c Config) ListenAddr() string { return ":" + c.HTTPPort }

// String renders the configuration for logging with credentials redacted. Every
// log site must use this rather than formatting the struct directly.
func (c Config) String() string {
	return fmt.Sprintf(
		"Config{HTTPPort:%s BinanceAPIKey:[REDACTED] BinanceAPISecret:[REDACTED] "+
			"BinanceBaseURL:%s BinanceRecvWindowMS:%d BinanceTimeout:%s BinanceTimeSync:%t "+
			"DatabaseURL:[REDACTED] LogLevel:%s ShutdownTimeout:%s TradeSymbolAllowlist:%v}",
		c.HTTPPort, c.BinanceBaseURL, c.BinanceRecvWindowMS, c.BinanceTimeout,
		c.BinanceTimeSync, c.LogLevel, c.ShutdownTimeout, c.TradeSymbolAllowlist,
	)
}

func envOr(name, fallback string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return fallback
}

func envInt64(name string, fallback int64) (int64, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseInt(raw, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("%s must be an integer: %w", name, err)
	}
	return v, nil
}

func envDuration(name string, fallback time.Duration) (time.Duration, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	v, err := time.ParseDuration(raw)
	if err != nil {
		return 0, fmt.Errorf("%s must be a duration such as 15s: %w", name, err)
	}
	return v, nil
}

func envBool(name string, fallback bool) (bool, error) {
	raw := os.Getenv(name)
	if raw == "" {
		return fallback, nil
	}
	v, err := strconv.ParseBool(raw)
	if err != nil {
		return false, fmt.Errorf("%s must be true or false: %w", name, err)
	}
	return v, nil
}

// envSymbolList reads a comma-separated trading-pair allowlist. It upper-cases
// and deduplicates while preserving order, and treats an empty list or an empty
// entry as a configuration error: this is the guard that stops an order reaching
// an unintended pair, so a silent default of "everything" is not acceptable.
func envSymbolList(name string) ([]string, error) {
	raw := strings.TrimSpace(os.Getenv(name))
	if raw == "" {
		return nil, fmt.Errorf("%s is required and must list at least one trading pair, for example BTCUSDT,ETHUSDT", name)
	}

	seen := map[string]bool{}
	out := make([]string, 0, 4)
	for _, part := range strings.Split(raw, ",") {
		symbol := strings.ToUpper(strings.TrimSpace(part))
		if symbol == "" {
			return nil, fmt.Errorf("%s contains an empty entry; check for a stray comma", name)
		}
		if seen[symbol] {
			continue
		}
		seen[symbol] = true
		out = append(out, symbol)
	}
	return out, nil
}
