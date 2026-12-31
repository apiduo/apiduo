package model

import "github.com/shopspring/decimal"

// verifyOrderPaidMoney enforces paidMoney == orderMoney (2-decimal currency precision)
// when a callback supplies paidMoney. Callers that omit paidMoney already verified
// amounts with their provider.
func verifyOrderPaidMoney(orderMoney float64, paidMoney []decimal.Decimal) error {
	if len(paidMoney) == 0 {
		return nil
	}
	paid := paidMoney[0]
	if paid.LessThanOrEqual(decimal.Zero) || !paid.Equal(decimal.NewFromFloat(orderMoney).Round(2)) {
		return ErrTopUpAmountMismatch
	}
	return nil
}
