package httpapi

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/infquant/binance-trading-service/internal/wallet"
)

func TestListDepositsTranslatesAndRenders(t *testing.T) {
	tag := "101764890"
	svc := &fakeWalletService{listDepositsResp: []wallet.Deposit{{
		ID:            "769800519366885376",
		Coin:          "BNB",
		Network:       "BNB",
		Status:        wallet.DepositStatusSuccess,
		StatusCode:    1,
		Address:       "bnb136ns",
		AddressTag:    &tag,
		TxID:          "98A3EA56",
		Amount:        decimal.RequireFromString("0.001"),
		InsertTime:    time.Date(2022, 8, 26, 5, 52, 26, 0, time.UTC),
		ConfirmTimes:  "1/1",
		UnlockConfirm: 0,
		WalletType:    0,
	}}}

	rec := doJSON(t, svc, http.MethodGet,
		"/v1/deposits?coin=bnb&status=success&tx_id=98A3EA56&offset=5&limit=20&include_source=true", "")

	require.Equal(t, http.StatusOK, rec.Code, rec.Body.String())

	require.Len(t, svc.listDepositsCalls, 1)
	q := svc.listDepositsCalls[0]
	assert.Equal(t, "bnb", q.Coin)
	require.NotNil(t, q.Status)
	assert.Equal(t, wallet.DepositStatusSuccess, *q.Status)
	assert.Equal(t, "98A3EA56", q.TxID)
	assert.Equal(t, 5, q.Offset)
	require.NotNil(t, q.Limit)
	assert.Equal(t, 20, *q.Limit)
	require.NotNil(t, q.IncludeSource)
	assert.True(t, *q.IncludeSource)

	var body struct {
		Items []depositResponse `json:"items"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &body))
	require.Len(t, body.Items, 1)

	dep := body.Items[0]
	assert.Equal(t, "0.001", dep.Amount)
	assert.Equal(t, "success", dep.Status)
	assert.Equal(t, 1, dep.StatusCode)
	require.NotNil(t, dep.InsertTime)
	assert.Equal(t, "2022-08-26T05:52:26Z", *dep.InsertTime)
	require.NotNil(t, dep.AddressTag)
	assert.Equal(t, "101764890", *dep.AddressTag)
}

func TestListDepositsRejectsUnknownStatus(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodGet, "/v1/deposits?status=teleported", "")

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Contains(t, rec.Body.String(), "invalid_request")
	assert.Empty(t, svc.listDepositsCalls)
}

func TestListDepositsRejectsMalformedIncludeSource(t *testing.T) {
	svc := &fakeWalletService{}

	rec := doJSON(t, svc, http.MethodGet, "/v1/deposits?include_source=perhaps", "")

	require.Equal(t, http.StatusBadRequest, rec.Code)
	assert.Empty(t, svc.listDepositsCalls)
}

func TestListDepositsReturnsEmptyArray(t *testing.T) {
	svc := &fakeWalletService{listDepositsResp: []wallet.Deposit{}}

	rec := doJSON(t, svc, http.MethodGet, "/v1/deposits", "")

	require.Equal(t, http.StatusOK, rec.Code)
	assert.Contains(t, rec.Body.String(), `"items":[]`)
}
