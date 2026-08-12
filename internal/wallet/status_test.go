package wallet

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestWithdrawStatusFromCode(t *testing.T) {
	tests := []struct {
		code int
		want WithdrawStatus
	}{
		{0, WithdrawStatusEmailSent},
		{1, WithdrawStatusCancelled},
		{2, WithdrawStatusAwaitingApproval},
		{3, WithdrawStatusRejected},
		{4, WithdrawStatusProcessing},
		{5, WithdrawStatusFailure},
		{6, WithdrawStatusCompleted},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, WithdrawStatusFromCode(tc.code), "code %d", tc.code)
	}
}

// Binance does not document every withdrawal status code. An undocumented code
// must degrade to unknown, never panic and never fail the request.
func TestWithdrawStatusFromCodeFallsBackToUnknown(t *testing.T) {
	for _, code := range []int{-1, 7, 42, 99, 1000} {
		assert.Equal(t, WithdrawStatusUnknown, WithdrawStatusFromCode(code), "code %d", code)
	}
}

func TestWithdrawStatusToCode(t *testing.T) {
	code, ok := WithdrawStatusToCode(WithdrawStatusCompleted)
	assert.True(t, ok)
	assert.Equal(t, 6, code)

	code, ok = WithdrawStatusToCode(WithdrawStatusEmailSent)
	assert.True(t, ok)
	assert.Equal(t, 0, code, "email_sent maps to 0, so a zero code must not be mistaken for absent")
}

func TestWithdrawStatusToCodeRejectsUnmappableValues(t *testing.T) {
	for _, status := range []WithdrawStatus{WithdrawStatusUnknown, WithdrawStatus("nonsense"), WithdrawStatus("")} {
		_, ok := WithdrawStatusToCode(status)
		assert.False(t, ok, "status %q must not be usable as a filter", status)
	}
}

func TestWithdrawStatusRoundTrip(t *testing.T) {
	for _, status := range []WithdrawStatus{
		WithdrawStatusEmailSent, WithdrawStatusCancelled, WithdrawStatusAwaitingApproval,
		WithdrawStatusRejected, WithdrawStatusProcessing, WithdrawStatusFailure,
		WithdrawStatusCompleted,
	} {
		code, ok := WithdrawStatusToCode(status)
		assert.True(t, ok, "status %q", status)
		assert.Equal(t, status, WithdrawStatusFromCode(code), "round trip for %q", status)
	}
}

func TestDepositStatusFromCode(t *testing.T) {
	tests := []struct {
		code int
		want DepositStatus
	}{
		{0, DepositStatusPending},
		{1, DepositStatusSuccess},
		{2, DepositStatusRejected},
		{6, DepositStatusCreditedCannotWithdraw},
		{7, DepositStatusWrongDeposit},
		{8, DepositStatusAwaitingUserConfirm},
	}

	for _, tc := range tests {
		assert.Equal(t, tc.want, DepositStatusFromCode(tc.code), "code %d", tc.code)
	}
}

func TestDepositStatusFromCodeFallsBackToUnknown(t *testing.T) {
	for _, code := range []int{-1, 3, 4, 5, 9, 99} {
		assert.Equal(t, DepositStatusUnknown, DepositStatusFromCode(code), "code %d", code)
	}
}

func TestDepositStatusToCode(t *testing.T) {
	code, ok := DepositStatusToCode(DepositStatusSuccess)
	assert.True(t, ok)
	assert.Equal(t, 1, code)

	code, ok = DepositStatusToCode(DepositStatusPending)
	assert.True(t, ok)
	assert.Equal(t, 0, code)

	_, ok = DepositStatusToCode(DepositStatusUnknown)
	assert.False(t, ok)
}

func TestDepositStatusRoundTrip(t *testing.T) {
	for _, status := range []DepositStatus{
		DepositStatusPending, DepositStatusSuccess, DepositStatusRejected,
		DepositStatusCreditedCannotWithdraw, DepositStatusWrongDeposit,
		DepositStatusAwaitingUserConfirm,
	} {
		code, ok := DepositStatusToCode(status)
		assert.True(t, ok, "status %q", status)
		assert.Equal(t, status, DepositStatusFromCode(code), "round trip for %q", status)
	}
}
