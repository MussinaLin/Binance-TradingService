package binance

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// The key, payload, and expected signature are Binance's own documented
// SIGNED-endpoint example, so this test pins our HMAC against the vendor's
// reference rather than against our own implementation.
func TestSignMatchesBinanceDocumentedVector(t *testing.T) {
	const (
		secret  = "NhqPtmdSJYdKjVHjA7PZj4Mge3R5YNiP1e3UZjInClVN65XAbvqqM6A7H5fATj0j"
		payload = "symbol=LTCBTC&side=BUY&type=LIMIT&timeInForce=GTC&quantity=1&price=0.1&recvWindow=5000&timestamp=1499827319559"
		want    = "c8db56825ae71d6d79447849e617115f4a920fa2acdcab2b053c4b2838bd6b71"
	)

	assert.Equal(t, want, Sign(secret, payload))
}

func TestSignIsDeterministicAndKeyDependent(t *testing.T) {
	a := Sign("secret-one", "a=1&b=2")
	b := Sign("secret-one", "a=1&b=2")
	c := Sign("secret-two", "a=1&b=2")

	assert.Equal(t, a, b)
	assert.NotEqual(t, a, c)
	assert.Len(t, a, 64) // hex-encoded SHA-256
}
