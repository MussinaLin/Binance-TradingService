package httpapi

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/gin-gonic/gin/binding"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

// WalletService is the slice of the domain service the HTTP layer uses. Declaring
// it here lets handler tests run against a fake without a database or Binance.
type WalletService interface {
	SubmitWithdrawal(ctx context.Context, in wallet.SubmitWithdrawal) (wallet.Withdrawal, error)
	ListWithdrawals(ctx context.Context, q wallet.WithdrawalQuery) ([]wallet.Withdrawal, error)
	GetWithdrawal(ctx context.Context, binanceID string) (wallet.Withdrawal, error)
	ListWithdrawalRequests(ctx context.Context, q wallet.WithdrawalRequestQuery) ([]wallet.Withdrawal, error)
	GetWithdrawalRequest(ctx context.Context, clientOrderID string) (wallet.Withdrawal, error)
	ListDeposits(ctx context.Context, q wallet.DepositQuery) ([]wallet.Deposit, error)
}

// NewRouter builds the gin engine with every route and middleware registered.
//
// There is deliberately no authentication middleware: this service is protected
// by network isolation, and its port must never be exposed outside the internal
// network. Adding an API-key or mTLS layer means inserting one handler into the
// chain below.
func NewRouter(svc WalletService, pinger Pinger, logger *slog.Logger) *gin.Engine {
	// A caller sending addressTag or memo instead of address_tag must not get a
	// silent 201 with the field dropped: on XRP, XLM, EOS, ATOM and BNB-BEP2 a
	// missing destination tag is routinely unrecoverable fund loss. gin's default
	// JSON decoder silently ignores fields it does not recognise; this rejects
	// them with a 400 instead.
	binding.EnableDecoderDisallowUnknownFields = true

	engine := gin.New()
	engine.Use(
		requestIDMiddleware(),
		loggingMiddleware(logger),
		recoveryMiddleware(logger),
	)

	// Unmatched routes and methods use the same error envelope as everything else.
	engine.NoRoute(func(c *gin.Context) {
		respondError(c, fmt.Errorf("%w: no such route %s %s", wallet.ErrNotFound, c.Request.Method, c.Request.URL.Path))
	})
	engine.NoMethod(func(c *gin.Context) {
		c.AbortWithStatusJSON(http.StatusMethodNotAllowed, errorBody{Error: errorDetail{
			Code:    "method_not_allowed",
			Message: fmt.Sprintf("%s is not allowed on %s", c.Request.Method, c.Request.URL.Path),
		}})
	})
	engine.HandleMethodNotAllowed = true

	health := healthHandler{pinger: pinger, logger: logger}
	engine.GET("/healthz", health.healthz)
	engine.GET("/readyz", health.readyz)

	// Task 10 registers the /v1 routes here. Until then the service exposes only
	// health endpoints, and /v1/* correctly falls through to NoRoute.
	registerV1Routes(engine, svc)

	return engine
}
