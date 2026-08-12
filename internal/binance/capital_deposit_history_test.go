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

func int64Ptr(v int64) *int64 { return &v }

func TestDepositHistoryDecodesRecords(t *testing.T) {
	var gotPath string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		w.Write([]byte(`[
		  {
		    "id": "769800519366885376",
		    "amount": "0.00100000",
		    "coin": "BNB",
		    "network": "BNB",
		    "status": 1,
		    "address": "bnb136ns6lfw4zs5hg4n85vdthaad7hq5m4gtkgf23",
		    "addressTag": "101764890",
		    "txId": "98A3EA560C6B3336D348B6C83F0F95ECE4F1F5919E94BD006E5BF3BF264FACFC",
		    "insertTime": 1661493146000,
		    "transferType": 0,
		    "confirmTimes": "1/1",
		    "unlockConfirm": 0,
		    "walletType": 0
		  }
		]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.DepositHistory(context.Background(), DepositHistoryQuery{})
	require.NoError(t, err)
	require.Len(t, records, 1)

	assert.Equal(t, "/sapi/v1/capital/deposit/hisrec", gotPath)
	rec := records[0]
	assert.Equal(t, "769800519366885376", rec.ID)
	assert.Equal(t, "0.00100000", rec.Amount, "amount stays a string so precision survives")
	assert.Equal(t, "BNB", rec.Coin)
	assert.Equal(t, "BNB", rec.Network)
	assert.Equal(t, 1, rec.Status)
	assert.Equal(t, "101764890", rec.AddressTag)
	assert.Equal(t, int64(1661493146000), rec.InsertTime)
	assert.Equal(t, "1/1", rec.ConfirmTimes)
}

func TestDepositHistorySendsFilters(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.DepositHistory(context.Background(), DepositHistoryQuery{
		Coin:          "USDT",
		Status:        intPtr(1),
		TxID:          "0xdeadbeef",
		StartTimeMS:   int64Ptr(1700000000000),
		EndTimeMS:     int64Ptr(1700086400000),
		Offset:        intPtr(20),
		Limit:         intPtr(100),
		IncludeSource: boolPtr(true),
	})
	require.NoError(t, err)

	assert.Equal(t, "USDT", gotQuery.Get("coin"))
	assert.Equal(t, "1", gotQuery.Get("status"))
	assert.Equal(t, "0xdeadbeef", gotQuery.Get("txId"))
	assert.Equal(t, "1700000000000", gotQuery.Get("startTime"))
	assert.Equal(t, "1700086400000", gotQuery.Get("endTime"))
	assert.Equal(t, "20", gotQuery.Get("offset"))
	assert.Equal(t, "100", gotQuery.Get("limit"))
	assert.Equal(t, "true", gotQuery.Get("includeSource"))
}

func TestDepositHistoryOmitsUnsetFilters(t *testing.T) {
	var gotQuery url.Values
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotQuery = r.URL.Query()
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	_, err := c.DepositHistory(context.Background(), DepositHistoryQuery{})
	require.NoError(t, err)

	// Sending status=0 would filter to pending deposits only, so an unset
	// status must be absent rather than zero.
	for _, key := range []string{"coin", "status", "txId", "startTime", "endTime", "offset", "limit", "includeSource"} {
		_, present := gotQuery[key]
		assert.False(t, present, "expected %s to be absent", key)
	}
}

func TestDepositHistoryReturnsEmptySliceNotNil(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte(`[]`))
	}))
	defer srv.Close()

	c := newTestClient(t, srv)

	records, err := c.DepositHistory(context.Background(), DepositHistoryQuery{})
	require.NoError(t, err)
	assert.NotNil(t, records)
	assert.Empty(t, records)
}
