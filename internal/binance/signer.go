// Package binance is a client for the Binance REST API. It is split into a
// transport layer (this file, errors.go, client.go) and one small file per
// endpoint, so adding an endpoint does not touch transport logic.
package binance

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
)

// Sign returns the hex-encoded HMAC-SHA256 of payload keyed by secret, which is
// what Binance's SIGNED endpoints expect in the `signature` parameter.
func Sign(secret, payload string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	mac.Write([]byte(payload))
	return hex.EncodeToString(mac.Sum(nil))
}
