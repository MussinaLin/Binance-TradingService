// Command server runs the Binance trading service HTTP API.
package main

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/binance"
	"github.com/infquant/binance-trading-service/internal/config"
	"github.com/infquant/binance-trading-service/internal/httpapi"
	"github.com/infquant/binance-trading-service/internal/store"
	"github.com/infquant/binance-trading-service/internal/store/postgres"
	"github.com/infquant/binance-trading-service/internal/trade"
	"github.com/infquant/binance-trading-service/internal/wallet"
)

func main() {
	if len(os.Args) > 1 && os.Args[1] == "-healthcheck" {
		os.Exit(healthcheck())
	}

	if err := run(); err != nil {
		// The logger may not exist yet, so report to stderr directly.
		slog.Error("startup failed", slog.String("error", err.Error()))
		os.Exit(1)
	}
}

// healthcheck probes the local /healthz endpoint. It exists because the
// distroless runtime image has no shell, curl, or wget for docker-compose to use.
func healthcheck() int {
	port := os.Getenv("HTTP_PORT")
	if port == "" {
		port = "8080"
	}

	client := &http.Client{Timeout: 3 * time.Second}
	resp, err := client.Get("http://127.0.0.1:" + port + "/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}

func run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{
		Level: parseLogLevel(cfg.LogLevel),
	}))
	slog.SetDefault(logger)

	// Config.String redacts the API key, secret, and database URL.
	logger.Info("starting binance trading service", slog.String("config", cfg.String()))

	// A startup context, separate from request contexts.
	startupCtx, cancelStartup := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancelStartup()

	pool, err := postgres.NewPool(startupCtx, cfg.DatabaseURL)
	if err != nil {
		return err
	}
	defer pool.Close()
	logger.Info("connected to postgres")

	// Argument order is (baseURL, apiKey, apiSecret) -- note that the natural
	// reading order of "key, secret, url" would silently sign with the wrong value.
	binanceClient := binance.New(cfg.BinanceBaseURL, cfg.BinanceAPIKey, cfg.BinanceAPISecret,
		binance.WithHTTPClient(&http.Client{Timeout: cfg.BinanceTimeout}),
		binance.WithRecvWindow(cfg.BinanceRecvWindowMS),
		// Traces every Binance request and its outcome, retries included. See the
		// logging note on binance.Client.do for what is deliberately withheld.
		binance.WithLogger(logger),
	)

	if cfg.BinanceTimeSync {
		logger.Info("syncing binance server time")
		if err := binanceClient.SyncTime(startupCtx); err != nil {
			// Not fatal: requests may still succeed if the local clock is close
			// enough. Failing to start over this would be worse than the -1021
			// errors it risks.
			logger.Warn("binance server time sync failed; signed requests will use the local clock",
				slog.String("error", err.Error()))
		} else {
			logger.Info("synced binance server time",
				slog.Int64("offset_ms", binanceClient.TimeOffsetMS()))
		}
	}

	repo := store.NewWithdrawRepository(pool)
	svc := wallet.NewService(binanceClient, repo, wallet.WithLogger(logger))

	orderRepo := store.NewOrderRepository(pool)
	// The allowlist is mandatory configuration, so it is passed positionally
	// rather than as an option: there is no valid way to build this service
	// without one.
	tradeSvc := trade.NewService(binanceClient, orderRepo, cfg.TradeSymbolAllowlist,
		trade.WithLogger(logger))

	gin.SetMode(gin.ReleaseMode)
	router := httpapi.NewRouter(svc, tradeSvc, pool, logger)

	server := &http.Server{
		Addr:              cfg.ListenAddr(),
		Handler:           router,
		ReadHeaderTimeout: 10 * time.Second,
	}

	// Shut down on SIGTERM or SIGINT. Draining matters here more than usual: a
	// withdrawal request killed midway is the worst outcome this service can
	// produce.
	shutdownCtx, stopListening := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stopListening()

	serverErrors := make(chan error, 1)
	go func() {
		logger.Info("listening", slog.String("addr", server.Addr))
		if err := server.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			serverErrors <- err
			return
		}
		serverErrors <- nil
	}()

	select {
	case err := <-serverErrors:
		return err
	case <-shutdownCtx.Done():
		logger.Info("shutdown signal received; draining in-flight requests",
			slog.Duration("grace", cfg.ShutdownTimeout))
	}

	drainCtx, cancelDrain := context.WithTimeout(context.Background(), cfg.ShutdownTimeout)
	defer cancelDrain()

	if err := server.Shutdown(drainCtx); err != nil {
		logger.Error("graceful shutdown timed out; some requests were cut off",
			slog.String("error", err.Error()))
		return err
	}

	logger.Info("shutdown complete")
	return nil
}

// parseLogLevel maps LOG_LEVEL onto a slog level, defaulting to info for an
// empty or unrecognised value rather than failing to start.
func parseLogLevel(raw string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}
