package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateCatalogFieldsSortOrder(t *testing.T) {
	require.EqualError(t, validateCatalogFields(&Model{SortOrder: -1}), "sort_order must be non-negative")
	require.EqualError(t, validateCatalogFields(&Model{SortOrder: 1000000}), "sort_order must not exceed 999999")
	require.NoError(t, validateCatalogFields(&Model{}))
	require.NoError(t, validateCatalogFields(&Model{SortOrder: 1}))
	require.NoError(t, validateCatalogFields(&Model{SortOrder: 999999}))
}

func TestModelMetaPatchSortOrder(t *testing.T) {
	setupModelMetaGuardDB(t)
	row := Model{ModelName: "demo", Status: 1}
	require.NoError(t, DB.Create(&row).Error)
	require.NoError(t, row.Patch(map[string]any{"sort_order": float64(7)}))
	require.EqualError(t, row.Patch(map[string]any{"sort_order": -1}), "sort_order must be non-negative")
	require.EqualError(t, row.Patch(map[string]any{"sort_order": 1000000}), "sort_order must not exceed 999999")
	require.ErrorContains(t, row.Patch(map[string]any{"sort_order": 1.5}), "expected an integer")
	var saved Model
	require.NoError(t, DB.First(&saved, row.Id).Error)
	assert.Equal(t, 7, saved.SortOrder)
	require.NoError(t, row.Patch(map[string]any{"sort_order": 0}))
	require.NoError(t, DB.First(&saved, row.Id).Error)
	assert.Zero(t, saved.SortOrder)
}

func TestModelCatalogExposesSquareOrderAndListingTime(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{Id: 1, Type: 1, Name: "primary", Models: "demo", Status: common.ChannelStatusEnabled}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "demo", ChannelId: 1, Enabled: true}).Error)
	require.NoError(t, db.Create(&Model{ModelName: "demo", Status: 1, SortOrder: 3, CreatedTime: 1700000000, UpdatedTime: 1800000000, ReleaseDate: "2020-01-01"}).Error)
	catalog, err := GetModelCatalog()
	require.NoError(t, err)
	entry := findCatalogEntry(catalog, "demo")
	require.NotNil(t, entry)
	data, err := common.Marshal(entry)
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, common.Unmarshal(data, &fields))
	assert.EqualValues(t, 3, fields["sort_order"])
	assert.EqualValues(t, 1700000000, fields["listed_at"])
}

func TestModelCatalogAlwaysEmitsZeroOrderingFields(t *testing.T) {
	data, err := common.Marshal(ModelCatalogEntry{ModelName: "bare"})
	require.NoError(t, err)
	var fields map[string]any
	require.NoError(t, common.Unmarshal(data, &fields))
	value, ok := fields["sort_order"]
	assert.True(t, ok, "explicit zero sort_order must be present: %s", string(data))
	assert.EqualValues(t, 0, value)
	value, ok = fields["listed_at"]
	assert.True(t, ok, "explicit zero listed_at must be present: %s", string(data))
	assert.EqualValues(t, 0, value)
}

func TestPricingSnapshotCarriesSquareOrderAndListingTime(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 946, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 946, "ordered-probe")
	require.NoError(t, DB.Create(&Model{ModelName: "ordered-probe", Status: 1, SortOrder: 5, CreatedTime: 1700000123}).Error)
	InvalidatePricingCache()

	entry, ok := pricingByModel(GetPricing())["ordered-probe"]
	require.True(t, ok)
	assert.Equal(t, 5, entry.SortOrder)
	assert.EqualValues(t, 1700000123, entry.ListedAt)
}

func TestPricingSnapshotSkipsInternalAbilitiesAndCarriesAliasOf(t *testing.T) {
	resetPricingEndpointTestTables(t)
	insertPricingEndpointChannel(t, 947, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 947, "@files/upload/batch")
	insertPricingEndpointAbility(t, 947, "alias-demo")
	insertPricingEndpointAbility(t, 947, "main-demo")
	require.NoError(t, DB.Create(&Model{ModelName: "alias-demo", Status: 1, AliasOf: "main-demo", CreatedTime: 1700000200}).Error)
	require.NoError(t, DB.Create(&Model{ModelName: "main-demo", Status: 1, CreatedTime: 1700000100}).Error)
	InvalidatePricingCache()

	priced := pricingByModel(GetPricing())
	_, hasInternal := priced["@files/upload/batch"]
	assert.False(t, hasInternal, "internal @ abilities must not enter the pricing snapshot")
	alias, ok := priced["alias-demo"]
	require.True(t, ok)
	assert.Equal(t, "main-demo", alias.AliasOf)
}
