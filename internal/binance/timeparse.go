package binance

import "time"

// binanceTimeLayout is the format withdraw history uses for applyTime and
// completeTime. Binance documents these values as UTC.
const binanceTimeLayout = "2006-01-02 15:04:05"

// ParseTime converts Binance's zone-less timestamp string into a UTC time.
func ParseTime(s string) (time.Time, error) {
	return time.ParseInLocation(binanceTimeLayout, s, time.UTC)
}

// FromUnixMillis converts Binance's unix-millisecond timestamps into a UTC time.
func FromUnixMillis(ms int64) time.Time {
	return time.UnixMilli(ms).UTC()
}
