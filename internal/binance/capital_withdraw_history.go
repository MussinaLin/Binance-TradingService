package binance

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

// MaxIDListSize is Binance's documented cap on the idList parameter.
const MaxIDListSize = 45

// WithdrawHistoryQuery filters GET /sapi/v1/capital/withdraw/history.
//
// Binance's window constraints, which callers must respect:
//   - the interval between StartTimeMS and EndTimeMS must be at most 90 days
//   - when WithdrawOrderID is set the interval must be at most 7 days, and with
//     no dates supplied Binance defaults to the last 7 days
type WithdrawHistoryQuery struct {
	Coin            string
	WithdrawOrderID string

	Status      *int
	Offset      *int
	Limit       *int
	IDList      []string
	StartTimeMS *int64
	EndTimeMS   *int64
}

// WithdrawRecord is one entry from withdraw history. Amount and TransactionFee
// stay strings, and ApplyTime and CompleteTime stay in Binance's
// "2006-01-02 15:04:05" UTC form; use ParseTime to convert them.
type WithdrawRecord struct {
	ID              string `json:"id"`
	Amount          string `json:"amount"`
	TransactionFee  string `json:"transactionFee"`
	Coin            string `json:"coin"`
	Status          int    `json:"status"`
	Address         string `json:"address"`
	TxID            string `json:"txId"`
	ApplyTime       string `json:"applyTime"`
	Network         string `json:"network"`
	TransferType    int    `json:"transferType"`
	WithdrawOrderID string `json:"withdrawOrderId"`
	Info            string `json:"info"`
	ConfirmNo       int    `json:"confirmNo"`
	WalletType      int    `json:"walletType"`
	TxKey           string `json:"txKey"`
	CompleteTime    string `json:"completeTime"`
}

// WithdrawHistory lists withdrawals.
func (c *Client) WithdrawHistory(ctx context.Context, q WithdrawHistoryQuery) ([]WithdrawRecord, error) {
	if len(q.IDList) > MaxIDListSize {
		return nil, fmt.Errorf("binance: idList holds %d ids, Binance accepts at most %d",
			len(q.IDList), MaxIDListSize)
	}

	params := url.Values{}
	setIfNotEmpty(params, "coin", q.Coin)
	setIfNotEmpty(params, "withdrawOrderId", q.WithdrawOrderID)
	setIntPtr(params, "status", q.Status)
	setIntPtr(params, "offset", q.Offset)
	setIntPtr(params, "limit", q.Limit)
	setInt64Ptr(params, "startTime", q.StartTimeMS)
	setInt64Ptr(params, "endTime", q.EndTimeMS)
	if len(q.IDList) > 0 {
		params.Set("idList", strings.Join(q.IDList, ","))
	}

	records := []WithdrawRecord{}
	if err := c.do(ctx, request{
		method: http.MethodGet,
		path:   "/sapi/v1/capital/withdraw/history",
		params: params,
		signed: true,
	}, &records); err != nil {
		return nil, err
	}
	return records, nil
}
