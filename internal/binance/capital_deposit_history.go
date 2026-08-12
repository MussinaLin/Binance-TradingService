package binance

import (
	"context"
	"net/http"
	"net/url"
	"strconv"
)

// DepositHistoryQuery filters GET /sapi/v1/capital/deposit/hisrec. Pointer
// fields are omitted when nil, which matters because status=0 is a real filter
// value meaning "pending".
type DepositHistoryQuery struct {
	Coin string
	TxID string

	Status        *int
	StartTimeMS   *int64
	EndTimeMS     *int64
	Offset        *int
	Limit         *int
	IncludeSource *bool
}

// DepositRecord is one entry from deposit history. Amount stays a string and
// InsertTime stays unix milliseconds; conversion happens at the domain boundary.
type DepositRecord struct {
	ID            string `json:"id"`
	Amount        string `json:"amount"`
	Coin          string `json:"coin"`
	Network       string `json:"network"`
	Status        int    `json:"status"`
	Address       string `json:"address"`
	AddressTag    string `json:"addressTag"`
	TxID          string `json:"txId"`
	InsertTime    int64  `json:"insertTime"`
	TransferType  int    `json:"transferType"`
	ConfirmTimes  string `json:"confirmTimes"`
	UnlockConfirm int    `json:"unlockConfirm"`
	WalletType    int    `json:"walletType"`
}

// DepositHistory lists deposits. Binance defaults the window to the last 90 days
// when startTime and endTime are omitted, and caps the interval at 90 days.
func (c *Client) DepositHistory(ctx context.Context, q DepositHistoryQuery) ([]DepositRecord, error) {
	params := url.Values{}
	setIfNotEmpty(params, "coin", q.Coin)
	setIfNotEmpty(params, "txId", q.TxID)
	setIntPtr(params, "status", q.Status)
	setInt64Ptr(params, "startTime", q.StartTimeMS)
	setInt64Ptr(params, "endTime", q.EndTimeMS)
	setIntPtr(params, "offset", q.Offset)
	setIntPtr(params, "limit", q.Limit)
	if q.IncludeSource != nil {
		params.Set("includeSource", strconv.FormatBool(*q.IncludeSource))
	}

	records := []DepositRecord{}
	if err := c.do(ctx, request{
		method: http.MethodGet,
		path:   "/sapi/v1/capital/deposit/hisrec",
		params: params,
		signed: true,
	}, &records); err != nil {
		return nil, err
	}
	return records, nil
}

func setIntPtr(params url.Values, key string, v *int) {
	if v != nil {
		params.Set(key, strconv.Itoa(*v))
	}
}

func setInt64Ptr(params url.Values, key string, v *int64) {
	if v != nil {
		params.Set(key, strconv.FormatInt(*v, 10))
	}
}
