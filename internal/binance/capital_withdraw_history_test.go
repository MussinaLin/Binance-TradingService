package binance

import (
	"context"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestWithdrawHistoryDecodesRecords(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write([]byte(`[
		  {
		    "id": "b6ae22b3aa844210a7041aee7589627c",
		    "amount": "8.91000000",
		    "transactionFee": "0.004",
		    "coin": "USDT",
		    "status": 6,
		    "address": "0x94df8b352de7f46f64b01d3666bf6e936e44ce60",
		    "txId": "0xb5ef8c13b968a406cc62a93a8bd80f9e9a906ef1b3fcf20a2e48573c17659268",
		    "applyTime": "2019-10-12 11:12:02",
		    "network": "ETH",
		    "transferType": 0,
		    "withdrawOrderId": "WITHDRAWtest123",
		    "info": "",
		    "confirmNo": 3,
		    "walletType": 1,
		    "txKey": "",
		    "completeTime": "2023-03-23 16:52:41"
		  }
		]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)

	assert.Equal(t, "/sapi/v1/capital/withdraw/history", gotPath)
	rec := records[0]
	assert.Equal(t, "b6ae22b3aa844210a7041aee7589627c", rec.ID)
	assert.Equal(t, "8.91000000", rec.Amount)
	assert.Equal(t, "0.004", rec.TransactionFee)
	assert.Equal(t, 6, rec.Status)
	assert.Equal(t, "2019-10-12 11:12:02", rec.ApplyTime)
	assert.Equal(t, "2023-03-23 16:52:41", rec.CompleteTime)
	assert.Equal(t, "WITHDRAWtest123", rec.WithdrawOrderID)
	assert.Equal(t, 3, rec.ConfirmNo)
}

// Binance omits `network` on older withdrawal records; decoding must not fail.
func TestWithdrawHistoryToleratesMissingFields(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"abc","amount":"1.0","coin":"BTC","status":6,"applyTime":"2019-10-12 11:12:02"}]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)

	assert.Empty(t, records[0].Network)
	assert.Empty(t, records[0].CompleteTime)
}

// An unrecognised status code must decode cleanly. Binance does not document
// every code, so a new one must never break a request.
func TestWithdrawHistoryAcceptsUnknownStatusCode(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[{"id":"abc","amount":"1.0","coin":"BTC","status":99}]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)
	assert.Equal(t, 99, records[0].Status)
}

func TestWithdrawHistorySendsFiltersAndJoinsIDList(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{
		Coin:            "USDT",
		Status:          intPtr(6),
		WithdrawOrderID: "abc123",
		Offset:          intPtr(10),
		Limit:           intPtr(50),
		IDList:          []string{"id-a", "id-b", "id-c"},
		StartTimeMS:     int64Ptr(1700000000000),
		EndTimeMS:       int64Ptr(1700086400000),
	})
	require.NoError(t, err)

	assert.Equal(t, "USDT", gotQuery.Get("coin"))
	assert.Equal(t, "6", gotQuery.Get("status"))
	assert.Equal(t, "abc123", gotQuery.Get("withdrawOrderId"))
	assert.Equal(t, "10", gotQuery.Get("offset"))
	assert.Equal(t, "50", gotQuery.Get("limit"))
	assert.Equal(t, "id-a,id-b,id-c", gotQuery.Get("idList"))
	assert.Equal(t, "1700000000000", gotQuery.Get("startTime"))
	assert.Equal(t, "1700086400000", gotQuery.Get("endTime"))
}

func TestWithdrawHistoryRejectsOversizedIDList(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Fatal("must not reach Binance with an oversized idList")
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	ids := make([]string, MaxIDListSize+1)
	for i := range ids {
		ids[i] = "id"
	}

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{IDList: ids})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "45")
}

func TestWithdrawHistoryOmitsUnsetFilters(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.WithdrawHistory(context.Background(), WithdrawHistoryQuery{})
	require.NoError(t, err)

	for _, key := range []string{"coin", "status", "withdrawOrderId", "offset", "limit", "idList", "startTime", "endTime"} {
		_, present := gotQuery[key]
		assert.False(t, present, "expected %s to be absent", key)
	}
}
