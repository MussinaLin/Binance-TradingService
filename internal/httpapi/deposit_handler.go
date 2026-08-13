package httpapi

import (
	"strconv"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

type depositHandler struct{ svc WalletService }

// list handles GET /v1/deposits.
func (h depositHandler) list(c *gin.Context) {
	offset, limit, err := parsePaging(c)
	if err != nil {
		respondError(c, err)
		return
	}
	start, end, err := parseWindow(c)
	if err != nil {
		respondError(c, err)
		return
	}

	var status *wallet.DepositStatus
	if raw := c.Query("status"); raw != "" {
		parsed := wallet.DepositStatus(raw)
		if _, ok := wallet.DepositStatusToCode(parsed); !ok {
			respondError(c, wallet.ValidationError{
				Field:   "status",
				Message: "must be one of pending, success, rejected, credited_cannot_withdraw, wrong_deposit, awaiting_user_confirm",
			})
			return
		}
		status = &parsed
	}

	var includeSource *bool
	if raw := c.Query("include_source"); raw != "" {
		parsed, convErr := strconv.ParseBool(raw)
		if convErr != nil {
			respondError(c, wallet.ValidationError{Field: "include_source", Message: "must be true or false"})
			return
		}
		includeSource = &parsed
	}

	results, err := h.svc.ListDeposits(c.Request.Context(), wallet.DepositQuery{
		Coin:          c.Query("coin"),
		TxID:          c.Query("tx_id"),
		Status:        status,
		StartTime:     start,
		EndTime:       end,
		Offset:        offset,
		Limit:         limit,
		IncludeSource: includeSource,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toDepositResponse, offset, limit)
}
