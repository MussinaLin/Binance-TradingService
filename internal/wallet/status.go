package wallet

// Status code tables from Binance's capital API documentation. The reverse maps
// are derived from the forward ones so the two can never drift apart.
//
// Binance does not enumerate every withdrawal status code, which is why
// *FromCode falls back to the unknown value while callers keep the raw integer.
var (
	withdrawStatusByCode = map[int]WithdrawStatus{
		0: WithdrawStatusEmailSent,
		1: WithdrawStatusCancelled,
		2: WithdrawStatusAwaitingApproval,
		3: WithdrawStatusRejected,
		4: WithdrawStatusProcessing,
		5: WithdrawStatusFailure,
		6: WithdrawStatusCompleted,
	}
	withdrawCodeByStatus = invertWithdraw(withdrawStatusByCode)

	depositStatusByCode = map[int]DepositStatus{
		0: DepositStatusPending,
		1: DepositStatusSuccess,
		2: DepositStatusRejected,
		6: DepositStatusCreditedCannotWithdraw,
		7: DepositStatusWrongDeposit,
		8: DepositStatusAwaitingUserConfirm,
	}
	depositCodeByStatus = invertDeposit(depositStatusByCode)
)

// WithdrawStatusFromCode maps a Binance withdrawal status code to its domain
// value, returning WithdrawStatusUnknown for anything undocumented.
func WithdrawStatusFromCode(code int) WithdrawStatus {
	if status, ok := withdrawStatusByCode[code]; ok {
		return status
	}
	return WithdrawStatusUnknown
}

// WithdrawStatusToCode maps a domain value back to Binance's code. The boolean
// is false for values with no code, including WithdrawStatusUnknown, which
// therefore cannot be used as a query filter.
func WithdrawStatusToCode(s WithdrawStatus) (int, bool) {
	code, ok := withdrawCodeByStatus[s]
	return code, ok
}

// DepositStatusFromCode maps a Binance deposit status code to its domain value,
// returning DepositStatusUnknown for anything undocumented.
func DepositStatusFromCode(code int) DepositStatus {
	if status, ok := depositStatusByCode[code]; ok {
		return status
	}
	return DepositStatusUnknown
}

// DepositStatusToCode maps a domain value back to Binance's code.
func DepositStatusToCode(s DepositStatus) (int, bool) {
	code, ok := depositCodeByStatus[s]
	return code, ok
}

func invertWithdraw(m map[int]WithdrawStatus) map[WithdrawStatus]int {
	out := make(map[WithdrawStatus]int, len(m))
	for code, status := range m {
		out[status] = code
	}
	return out
}

func invertDeposit(m map[int]DepositStatus) map[DepositStatus]int {
	out := make(map[DepositStatus]int, len(m))
	for code, status := range m {
		out[status] = code
	}
	return out
}
