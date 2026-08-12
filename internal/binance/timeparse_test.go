package binance

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Withdraw history returns applyTime and completeTime as "2006-01-02 15:04:05"
// with no zone. Binance documents these as UTC.
func TestParseTimeTreatsBinanceStringAsUTC(t *testing.T) {
	got, err := ParseTime("2019-10-12 11:12:02")
	require.NoError(t, err)

	assert.Equal(t, time.Date(2019, 10, 12, 11, 12, 2, 0, time.UTC), got)
	assert.Equal(t, time.UTC, got.Location())
}

func TestParseTimeRejectsOtherFormats(t *testing.T) {
	_, err := ParseTime("2019-10-12T11:12:02Z")
	assert.Error(t, err)
}

func TestParseTimeRejectsEmptyString(t *testing.T) {
	_, err := ParseTime("")
	assert.Error(t, err)
}

func TestFromUnixMillis(t *testing.T) {
	got := FromUnixMillis(1661493146000)

	assert.Equal(t, time.Date(2022, 8, 26, 5, 52, 26, 0, time.UTC), got)
	assert.Equal(t, time.UTC, got.Location())
}
