package model

import (
	"strconv"

	"github.com/shopspring/decimal"
)

// verifyOrderPaidMoney enforces paidMoney equals the order's charged two-decimal
// amount. Order Money is compared after the same strconv.FormatFloat('f', 2)
// rounding used by the Epay checkout request so existing orders whose float64 Money
// (e.g. 2.675 -> checkout "2.67") are paid exactly what the gateway charged.
// Callers that omit paidMoney already verified amounts with their provider.
func verifyOrderPaidMoney(orderMoney float64, paidMoney []decimal.Decimal) error {
	if len(paidMoney) == 0 {
		return nil
	}
	expected, err := decimal.NewFromString(strconv.FormatFloat(orderMoney, 'f', 2, 64))
	if err != nil {
		return ErrTopUpAmountMismatch
	}
	paid := paidMoney[0]
	if paid.LessThanOrEqual(decimal.Zero) || !paid.Equal(expected) {
		return ErrTopUpAmountMismatch
	}
	return nil
}
