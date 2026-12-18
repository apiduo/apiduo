package model

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanCNYChargeFollowsDisplayCurrency(t *testing.T) {
	require.NoError(t, DB.AutoMigrate(&Option{}))
	plan := &SubscriptionPlan{Id: 1, PriceAmount: 99}

	gs := operation_setting.GetGeneralSetting()
	prevDisplay := gs.QuotaDisplayType
	prevRate := operation_setting.USDExchangeRate
	t.Cleanup(func() {
		gs.QuotaDisplayType = prevDisplay
		operation_setting.USDExchangeRate = prevRate
		_ = DB.Where("`key` = ?", CodingPlanCurrencyOptionKey).Delete(&Option{}).Error
	})
	operation_setting.USDExchangeRate = 7.3
	gs.QuotaDisplayType = operation_setting.QuotaDisplayTypeUSD

	// inherit + 站点 USD：页面不是人民币报价 → 拒绝。
	_, err := CodingPlanCNYCharge(plan)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "display currency")

	// inherit + 站点 CNY：按站点 USD 汇率换算。
	gs.QuotaDisplayType = operation_setting.QuotaDisplayTypeCNY
	money, err := CodingPlanCNYCharge(plan)
	require.NoError(t, err)
	assert.Equal(t, "722.70", money.StringFixed(2))

	// 覆盖为 USD / CUSTOM：拒绝。
	_, setErr := SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: CodingPlanCurrencyUSD})
	require.NoError(t, setErr)
	_, err = CodingPlanCNYCharge(plan)
	require.Error(t, err)
	_, setErr = SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: CodingPlanCurrencyCustom, Symbol: "HK$", Rate: 8})
	require.NoError(t, setErr)
	_, err = CodingPlanCNYCharge(plan)
	require.Error(t, err)

	// 覆盖为 CNY rate=1（生产口径）：实收等于 price_amount。
	_, setErr = SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: CodingPlanCurrencyCNY, Rate: 1})
	require.NoError(t, setErr)
	money, err = CodingPlanCNYCharge(plan)
	require.NoError(t, err)
	assert.Equal(t, "99.00", money.StringFixed(2))

	// CNY rate=0 沿用站点 USD 汇率；非整分金额四舍五入到分。
	_, setErr = SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: CodingPlanCurrencyCNY})
	require.NoError(t, setErr)
	plan.PriceAmount = 9.9
	money, err = CodingPlanCNYCharge(plan)
	require.NoError(t, err)
	assert.Equal(t, "72.27", money.StringFixed(2))
}
