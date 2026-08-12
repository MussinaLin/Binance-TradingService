package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// WithdrawRequest is the parameter set for POST /sapi/v1/capital/withdraw/apply.
// Amount is a decimal string so no precision is lost in transit; pointer fields
// are omitted from the request when nil.
type WithdrawRequest struct {
	Coin            string
	Network         string
	Address         string
	AddressTag      string
	Amount          string
	WithdrawOrderID string
	Name            string

	WalletType         *int
	TransactionFeeFlag *bool
}

// WithdrawResponse is Binance's acknowledgement, carrying the withdrawal id.
type WithdrawResponse struct {
	ID string `json:"id"`
}

// WithdrawApply submits a withdrawal.
//
// This request is NEVER retried. Binance's response is the only evidence that
// the withdrawal was or was not accepted; a timeout leaves the outcome unknown,
// and repeating the call would risk withdrawing twice. Callers recover from an
// unknown outcome by querying withdraw history for the WithdrawOrderID.
func (c *Client) WithdrawApply(ctx context.Context, req WithdrawRequest) (WithdrawResponse, error) {
	params := url.Values{}
	params.Set("coin", req.Coin)
	params.Set("network", req.Network)
	params.Set("address", req.Address)
	params.Set("amount", req.Amount)
	setIfNotEmpty(params, "addressTag", req.AddressTag)
	setIfNotEmpty(params, "withdrawOrderId", req.WithdrawOrderID)
	setIfNotEmpty(params, "name", req.Name)
	if req.WalletType != nil {
		params.Set("walletType", strconv.Itoa(*req.WalletType))
	}
	if req.TransactionFeeFlag != nil {
		params.Set("transactionFeeFlag", strconv.FormatBool(*req.TransactionFeeFlag))
	}

	var out WithdrawResponse
	err := c.do(ctx, request{
		method:  http.MethodPost,
		path:    "/sapi/v1/capital/withdraw/apply",
		params:  params,
		signed:  true,
		noRetry: true, // see the doc comment above; do not change this
	}, &out)
	return out, err
}

func setIfNotEmpty(params url.Values, key, value string) {
	if value != "" {
		params.Set(key, value)
	}
}
