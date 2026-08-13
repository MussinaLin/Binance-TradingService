package httpapi

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

type withdrawHandler struct{ svc WalletService }

// submit handles POST /v1/withdrawals.
func (h withdrawHandler) submit(c *gin.Context) {
	var req submitWithdrawalRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		respondError(c, wallet.ValidationError{Field: "body", Message: err.Error()})
		return
	}

	// A JSON number here would already have lost precision, so amount arrives as
	// a string and is parsed exactly.
	amount, err := parseAmount(req.Amount)
	if err != nil {
		respondError(c, wallet.ValidationError{
			Field:   "amount",
			Message: "must be a decimal string such as \"8.91\"",
		})
		return
	}

	result, err := h.svc.SubmitWithdrawal(c.Request.Context(), wallet.SubmitWithdrawal{
		Coin:               req.Coin,
		Network:            req.Network,
		Address:            req.Address,
		Amount:             amount,
		AddressTag:         req.AddressTag,
		ClientOrderID:      req.ClientOrderID,
		Name:               req.Name,
		WalletType:         req.WalletType,
		TransactionFeeFlag: req.TransactionFeeFlag,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	c.JSON(http.StatusCreated, toWithdrawalResponse(result))
}

// list handles GET /v1/withdrawals.
func (h withdrawHandler) list(c *gin.Context) {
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

	var status *wallet.WithdrawStatus
	if raw := c.Query("status"); raw != "" {
		parsed := wallet.WithdrawStatus(raw)
		if _, ok := wallet.WithdrawStatusToCode(parsed); !ok {
			respondError(c, wallet.ValidationError{
				Field:   "status",
				Message: "must be one of email_sent, cancelled, awaiting_approval, rejected, processing, failure, completed",
			})
			return
		}
		status = &parsed
	}

	results, err := h.svc.ListWithdrawals(c.Request.Context(), wallet.WithdrawalQuery{
		Coin:          c.Query("coin"),
		ClientOrderID: c.Query("client_order_id"),
		Status:        status,
		StartTime:     start,
		EndTime:       end,
		Offset:        offset,
		Limit:         limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toWithdrawalResponse, offset, limit)
}

// get handles GET /v1/withdrawals/:id, where :id is Binance's withdrawal id.
func (h withdrawHandler) get(c *gin.Context) {
	result, err := h.svc.GetWithdrawal(c.Request.Context(), c.Param("id"))
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, toWithdrawalResponse(result))
}

// listRequests handles GET /v1/withdrawal-requests, our own submission records.
func (h withdrawHandler) listRequests(c *gin.Context) {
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

	var submitState *wallet.SubmitState
	if raw := c.Query("submit_state"); raw != "" {
		parsed := wallet.SubmitState(raw)
		switch parsed {
		case wallet.SubmitStatePending, wallet.SubmitStateSubmitted, wallet.SubmitStateFailed:
			submitState = &parsed
		default:
			respondError(c, wallet.ValidationError{
				Field:   "submit_state",
				Message: "must be pending, submitted, or failed",
			})
			return
		}
	}

	results, err := h.svc.ListWithdrawalRequests(c.Request.Context(), wallet.WithdrawalRequestQuery{
		Coin:        c.Query("coin"),
		SubmitState: submitState,
		StartTime:   start,
		EndTime:     end,
		Offset:      offset,
		Limit:       limit,
	})
	if err != nil {
		respondError(c, err)
		return
	}

	respondList(c, results, toWithdrawalResponse, offset, limit)
}

// getRequest handles GET /v1/withdrawal-requests/:client_order_id.
func (h withdrawHandler) getRequest(c *gin.Context) {
	result, err := h.svc.GetWithdrawalRequest(c.Request.Context(), c.Param("client_order_id"))
	if err != nil {
		respondError(c, err)
		return
	}
	c.JSON(http.StatusOK, toWithdrawalResponse(result))
}

// parsePaging reads offset and limit. Range checking belongs to the domain; this
// only rejects values that are not numbers at all.
func parsePaging(c *gin.Context) (offset int, limit *int, err error) {
	if raw := c.Query("offset"); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return 0, nil, wallet.ValidationError{Field: "offset", Message: "must be an integer"}
		}
		offset = parsed
	}
	if raw := c.Query("limit"); raw != "" {
		parsed, convErr := strconv.Atoi(raw)
		if convErr != nil {
			return 0, nil, wallet.ValidationError{Field: "limit", Message: "must be an integer"}
		}
		limit = &parsed
	}
	return offset, limit, nil
}

// parseWindow reads start_time and end_time as RFC3339. Whether both must be
// present is the domain's rule, not this function's.
func parseWindow(c *gin.Context) (start, end *time.Time, err error) {
	if start, err = parseRFC3339Query(c, "start_time"); err != nil {
		return nil, nil, err
	}
	if end, err = parseRFC3339Query(c, "end_time"); err != nil {
		return nil, nil, err
	}
	return start, end, nil
}

func parseRFC3339Query(c *gin.Context, name string) (*time.Time, error) {
	raw := strings.TrimSpace(c.Query(name))
	if raw == "" {
		return nil, nil
	}
	parsed, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return nil, wallet.ValidationError{
			Field:   name,
			Message: "must be an RFC3339 timestamp such as 2026-08-12T09:14:00Z",
		}
	}
	utc := parsed.UTC()
	return &utc, nil
}

// respondList renders a collection through its wire mapper. The slice is built
// with a non-nil backing array so an empty result marshals as [] and not null.
func respondList[T any, R any](c *gin.Context, items []T, convert func(T) R, offset int, limit *int) {
	rendered := make([]R, 0, len(items))
	for _, item := range items {
		rendered = append(rendered, convert(item))
	}

	effectiveLimit := wallet.DefaultLimit
	if limit != nil {
		effectiveLimit = *limit
	}

	c.JSON(http.StatusOK, listResponse{Items: rendered, Offset: offset, Limit: effectiveLimit})
}
