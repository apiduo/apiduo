package model

import (
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestPriceSnapshotSeesJustSavedRatio pins the reason RecordModelPriceSnapshot
// calls RefreshPricing first.
//
// GetPricing serves a one-minute cache. Saving a price updates the option map
// immediately but leaves pricingMap alone, so a snapshot taken without the
// refresh compares the new price against itself, records nothing, and leaves
// the next change to report a delta against the wrong baseline.
func TestPriceSnapshotSeesJustSavedRatio(t *testing.T) {
	resetPricingEndpointTestTables(t)
	require.NoError(t, DB.AutoMigrate(&ModelPriceHistory{}))
	require.NoError(t, DB.Exec("DELETE FROM model_price_histories").Error)
	t.Cleanup(func() {
		require.NoError(t, DB.Exec("DELETE FROM model_price_histories").Error)
	})

	const modelName = "snapshot-refresh-model"
	insertPricingEndpointChannel(t, 950, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 950, modelName)

	// 倍率不是直接读 OptionMap：它走过 ratio_setting 的模型名匹配表。
	originalRatios := ratio_setting.ModelRatio2JSONString()
	t.Cleanup(func() {
		require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(originalRatios))
	})
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+modelName+`":1}`))

	// 先让缓存装上 ratio=1 的定价。
	initial := pricingByName(GetPricing())
	require.Contains(t, initial, modelName)
	require.InDelta(t, 1.0, initial[modelName].ModelRatio, 1e-9)

	RecordModelPriceSnapshot()
	rows := priceHistoryRows(t, modelName)
	require.Len(t, rows, 1, "第一次快照应写入基线行")
	assert.InDelta(t, 2.0, rows[0].Comparable, 1e-9)

	// 保存新价格：option 立即变，pricingMap 仍是一分钟内的旧副本。
	require.NoError(t, ratio_setting.UpdateModelRatioByJSONString(`{"`+modelName+`":2}`))

	RecordModelPriceSnapshot()

	rows = priceHistoryRows(t, modelName)
	require.Len(t, rows, 2, "保存后的快照必须看到新价，否则这笔改动被漏记")
	assert.InDelta(t, 4.0, rows[0].Comparable, 1e-9, "新行应记录新价 2×2")
	assert.InDelta(t, 2.0, rows[1].Comparable, 1e-9)
}

func pricingByName(pricings []Pricing) map[string]Pricing {
	out := make(map[string]Pricing, len(pricings))
	for _, pricing := range pricings {
		out[pricing.ModelName] = pricing
	}
	return out
}

// priceHistoryRows returns the model's rows newest first.
func priceHistoryRows(t *testing.T, modelName string) []ModelPriceHistory {
	t.Helper()
	var rows []ModelPriceHistory
	require.NoError(t, DB.
		Where("model_name = ?", modelName).
		Order("effective_at DESC, id DESC").
		Find(&rows).Error)
	return rows
}
