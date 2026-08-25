package domainerr_test

import (
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/infquant/binance-trading-service/internal/domainerr"
)

func TestValidationErrorUnwrapsToErrInvalidRequest(t *testing.T) {
	err := domainerr.Invalid("symbol", "is required")

	assert.ErrorIs(t, err, domainerr.ErrInvalidRequest)
	assert.Equal(t, "symbol: is required", err.Error())

	var validation domainerr.ValidationError
	assert.True(t, errors.As(err, &validation))
	assert.Equal(t, "symbol", validation.Field)
	assert.Equal(t, "is required", validation.Message)
}

func TestSentinelsAreDistinct(t *testing.T) {
	assert.NotErrorIs(t, domainerr.ErrNotFound, domainerr.ErrInvalidRequest)
	assert.NotErrorIs(t, domainerr.ErrDuplicateClientOrderID, domainerr.ErrNotFound)
}
