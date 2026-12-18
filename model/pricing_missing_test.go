package model

import (
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPricingMissingOnlyWhenNoPriceSourceExists(t *testing.T) {
	resetPricingEndpointTestTables(t)
	saved := config.GlobalConfig.ExportAllConfigs()
	t.Cleanup(func() { require.NoError(t, config.GlobalConfig.LoadFromDB(saved)) })

	insertPricingEndpointChannel(t, 941, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 941, "plaza-unpriced-probe")
	insertPricingEndpointAbility(t, 941, "plaza-expr-probe")

	require.NoError(t, config.GlobalConfig.LoadFromDB(map[string]string{
		"billing_setting.billing_mode": `{"plaza-expr-probe":"tiered_expr"}`,
		"billing_setting.billing_expr": `{"plaza-expr-probe":"tier(\"base\", u(\"seconds\") * 0.1)"}`,
	}))
	InvalidatePricingCache()

	prices := pricingByModel(GetPricing())
	require.Contains(t, prices, "plaza-unpriced-probe")
	require.Contains(t, prices, "plaza-expr-probe")
	assert.True(t, prices["plaza-unpriced-probe"].PriceMissing)
	assert.Equal(t, 37.5, prices["plaza-unpriced-probe"].ModelRatio)
	assert.False(t, prices["plaza-expr-probe"].PriceMissing)
	assert.Equal(t, "tiered_expr", prices["plaza-expr-probe"].BillingMode)
}

func TestPricingEndpointConflictsAreDeterministic(t *testing.T) {
	for _, order := range []string{"ab", "ba"} {
		t.Run(order, func(t *testing.T) {
			resetPricingEndpointTestTables(t)
			insertPricingEndpointChannel(t, 942, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
			for _, letter := range order {
				name := string(letter)
				insertPricingEndpointAbility(t, 942, name)
				require.NoError(t, DB.Create(&Model{ModelName: name, Endpoints: `{"openai":"/v1/` + name + `"}`}).Error)
			}
			insertPricingEndpointAbility(t, 942, "legacy")
			legacy := Model{ModelName: "legacy", Status: 1, Endpoints: `[" gemini ", "openai"]`}
			require.NoError(t, ValidateModelEndpoints(legacy.Endpoints))
			require.NoError(t, DB.Create(&legacy).Error)
			require.NoError(t, DB.Create(&Model{ModelName: "method", Endpoints: `{"openai":{"path":"/v1/a","method":"GET"}}`}).Error)
			require.ErrorContains(t, ValidateModelEndpoints(`["no-default"]`), "no default path")
			for range 3 {
				InvalidatePricingCache()
				endpoints := GetSupportedEndpointMap()
				assert.Equal(t, "/v1/a", endpoints["openai"].Path)
				assert.Equal(t, "POST", endpoints["openai"].Method)
				assert.Equal(t, "/v1beta/models/{model}:generateContent", endpoints["gemini"].Path)
				assert.Contains(t, pricingByModel(GetPricing())["legacy"].SupportedEndpointTypes, constant.EndpointTypeGemini)
			}
		})
	}
}

func TestPricingSnapshotConcurrentRefresh(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 943, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 943, "snapshot")
	require.NoError(t, DB.Create(&Vendor{Id: 1, Name: "snapshot vendor"}).Error)
	meta := Model{ModelName: "snapshot", VendorID: 1, Endpoints: `{"openai":"/original"}`}
	require.NoError(t, DB.Create(&meta).Error)
	assert.Equal(t, []PricingVendor{{ID: 1, Name: "snapshot vendor"}}, GetVendors())
	previous := GetSupportedEndpointMap()
	require.NoError(t, DB.Model(&meta).Update("endpoints", `{"openai":"/updated"}`).Error)
	RefreshPricing()
	assert.Equal(t, "/original", previous["openai"].Path)
	start := make(chan struct{})
	var wg sync.WaitGroup
	for range 3 {
		wg.Go(func() {
			<-start
			assert.Equal(t, 1, pricingByModel(GetPricing())["snapshot"].VendorID)
			assert.Equal(t, []PricingVendor{{ID: 1, Name: "snapshot vendor"}}, GetVendors())
			assert.Equal(t, "/updated", GetSupportedEndpointMap()["openai"].Path)
		})
	}
	close(start)
	InvalidatePricingCache()
	RefreshPricing()
	wg.Wait()
}
