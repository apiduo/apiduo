package controller

import (
	"github.com/shopspring/decimal"
)

// canonicalTopUpPayMoney rounds a computed top-up price to an exact two-decimal fen
// amount using decimal RoundHalfUp, identical to shopspring StringFixed(2) used by
// official Alipay/WeChat checkout and model.verifyOrderPaidMoney's canonical fen
// comparison once Money is stored at exact fen precision.
func canonicalTopUpPayMoney(payMoney float64) float64 {
	return decimal.NewFromFloat(payMoney).Round(2).InexactFloat64()
}
