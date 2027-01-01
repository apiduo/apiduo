package model

import (
	"strconv"

	"github.com/shopspring/decimal"
)

// CanonicalOrderPaidMoney returns the exact two-decimal amount an order's Money
// represents at the checkout cashier (strconv.FormatFloat 'f', 2). All providers
// compare paid callbacks against this single canonical order amount so Epay and
// official Alipay/WeChat never diverge on a given order. New orders round to fen
// (RoundHalfUp) at getPayMoney / checkout creation before Money is persisted, so
// official and Epay checkouts emit the exact same fen string; legacy in-flight
// orders persisted before that normalization keep their original cashier value.
func CanonicalOrderPaidMoney(orderMoney float64) decimal.Decimal {
	v, err := decimal.NewFromString(strconv.FormatFloat(orderMoney, 'f', 2, 64))
	if err != nil {
		return decimal.Zero
	}
	return v
}

// verifyOrderPaidMoney enforces that paidMoney equals the order's canonical
// two-decimal amount with NO sub-cent rounding allowed on either side.
// Previously Epay used exact FormatFloat comparison while official gateways
// applied paidMoney.Round(2), silently accepting 10.001 or 9.999 on official
// callbacks while rejecting them on Epay. All gateways now require an exact
// positive fen amount equal to CanonicalOrderPaidMoney(orderMoney).
// Callers that omit paidMoney already verified amounts with their provider.
func verifyOrderPaidMoney(orderMoney float64, paidMoney []decimal.Decimal) error {
	if len(paidMoney) == 0 {
		return nil
	}
	paid := paidMoney[0]
	if paid.LessThanOrEqual(decimal.Zero) || !paid.Equal(paid.Round(2)) {
		return ErrTopUpAmountMismatch
	}
	if !paid.Equal(CanonicalOrderPaidMoney(orderMoney)) {
		return ErrTopUpAmountMismatch
	}
	return nil
}
