package controller

import (
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
)

func TestCanonicalTopUpPayMoneyMatchesOfficialAndEpayStrings(t *testing.T) {
	// At .xx5 boundaries, decimal RoundHalfUp (official) must equal FormatFloat after canonicalization (epay).
	cases := []struct {
		in   float64
		want string
	}{
		{2.675, "2.68"},
		{12.305, "12.31"},
		{49.995, "50.00"},
		{10.004, "10.00"},
		{10.006, "10.01"},
		{0.001, "0.00"},
		{99.99, "99.99"},
	}
	for _, tc := range cases {
		gotF := canonicalTopUpPayMoney(tc.in)
		// Epay checkout string after canonicalization:
		gotEpay := strconv.FormatFloat(gotF, 'f', 2, 64)
		// Official checkout string:
		gotOfficial := decimal.NewFromFloat(gotF).Round(2).StringFixed(2)
		assert.Equal(t, tc.want, gotEpay, "in=%v epay string", tc.in)
		assert.Equal(t, tc.want, gotOfficial, "in=%v official string", tc.in)
		assert.Equal(t, gotEpay, gotOfficial, "in=%v epay and official must emit identical money strings", tc.in)
	}
}

func TestGetPayMoneyRoundsOnceForAllChannels(t *testing.T) {
	prevPrice := operation_setting.Price
	prevDiscount := operation_setting.GetPaymentSetting().AmountDiscount
	prevGeneral := *operation_setting.GetGeneralSetting()
	t.Cleanup(func() {
		operation_setting.Price = prevPrice
		operation_setting.GetPaymentSetting().AmountDiscount = prevDiscount
		*operation_setting.GetGeneralSetting() = prevGeneral
	})

	operation_setting.GetGeneralSetting().QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD
	operation_setting.Price = 49.995
	operation_setting.GetPaymentSetting().AmountDiscount = map[int]float64{}

	got := getPayMoney(1, "default")
	wantStr := "50.00"
	assert.Equal(t, wantStr, strconv.FormatFloat(got, 'f', 2, 64), "Epay string must be 50.00")
	assert.Equal(t, wantStr, decimal.NewFromFloat(got).Round(2).StringFixed(2), "Official string must be 50.00")
}
