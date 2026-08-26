package httpapi

import "github.com/gin-gonic/gin"

// registerV1Routes mounts the /v1 API onto the engine.
func registerV1Routes(engine *gin.Engine, svc WalletService, tradeSvc TradeService) {
	withdrawals := withdrawHandler{svc: svc}
	deposits := depositHandler{svc: svc}
	orders := orderHandler{svc: tradeSvc}

	v1 := engine.Group("/v1")
	{
		v1.POST("/withdrawals", withdrawals.submit)
		v1.GET("/withdrawals", withdrawals.list)
		v1.GET("/withdrawals/:id", withdrawals.get)
		v1.GET("/withdrawal-requests", withdrawals.listRequests)
		v1.GET("/withdrawal-requests/:client_order_id", withdrawals.getRequest)
		v1.GET("/deposits", deposits.list)

		// Orders get one resource, not the two withdrawals need. Binance
		// requires a symbol on every order query, so an exchange-view list could
		// never answer "what did this service place today"; our own records can.
		v1.POST("/orders", orders.place)
		v1.GET("/orders", orders.list)
		v1.GET("/orders/:client_order_id", orders.get)
	}
}
