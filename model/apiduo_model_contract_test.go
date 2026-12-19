package model

import (
	"path/filepath"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func modelContractDB(t *testing.T) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "contracts.db")), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	previous, previousMain := DB, common.MainDatabaseType()
	snapshot, types, groups, quotas := pricingCache.Load(), modelSupportEndpointTypes, modelEnableGroups, modelQuotaTypeMap
	t.Cleanup(func() {
		InvalidatePricingCache()
		DB = previous
		common.SetMainDatabaseType(previousMain)
		initCol()
		pricingCache.Store(snapshot)
		modelSupportEndpointTypes, modelEnableGroups, modelQuotaTypeMap = types, groups, quotas
		require.NoError(t, pool.Close())
	})
	DB = nil
	require.Error(t, EnsureModelContractSchema())
	DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	initCol()
	InvalidatePricingCache()
	require.NoError(t, db.AutoMigrate(&Model{}, &Option{}, &SystemTask{}, &Ability{}, &Vendor{}, &Channel{}))
	require.NoError(t, EnsureModelContractSchema())
	return db
}

func TestModelContractRevision(t *testing.T) {
	db := modelContractDB(t)
	m := Model{ModelName: "image", Status: 1, Endpoints: `{"image-generation":"/v1/images/generations"}`}
	require.NoError(t, m.Insert())
	insertPricingEndpointChannel(t, 31, constant.ChannelTypeOpenAI, dto.ChannelOtherSettings{})
	insertPricingEndpointAbility(t, 31, m.ModelName)
	const tpl = "images.generate@1"
	empty, err := GetModelContract(m.Id)
	require.NoError(t, err)
	assert.Nil(t, empty)
	var conflict *ModelContractConflictError
	_, err = SaveModelContract(m.Id, 1, tpl, "{}")
	require.ErrorAs(t, err, &conflict)
	assert.Zero(t, conflict.CurrentRevision)
	first, err := SaveModelContract(m.Id, 0, tpl, `{ "params": { "n": { "max":4 } }, "async":true }`)
	require.NoError(t, err)
	assert.EqualValues(t, 1, first.Revision)
	assert.Equal(t, `{"params":{"n":{"max":4}},"async":true}`, first.Delta)
	prices := pricingByModel(GetPricing())
	require.Len(t, prices["image"].OperationContracts, 1)
	assert.True(t, prices["image"].OperationContracts[0].Async)
	require.NoError(t, EnsureModelContractSchema())
	row, err := GetModelContract(m.Id)
	require.NoError(t, err)
	assert.Equal(t, first, row)
	require.Error(t, db.Create(&ModelContract{ModelId: m.Id}).Error)
	second, err := SaveModelContract(m.Id, 1, tpl, "null")
	require.NoError(t, err)
	assert.EqualValues(t, 2, second.Revision)
	assert.Equal(t, "{}", second.Delta)
	assert.Equal(t, first.CreatedAt, second.CreatedAt)
	assert.False(t, pricingByModel(GetPricing())["image"].OperationContracts[0].Async)
	for _, rev := range []int64{0, 1} {
		_, err = SaveModelContract(m.Id, rev, tpl, "{}")
		require.ErrorAs(t, err, &conflict)
		assert.EqualValues(t, 2, conflict.CurrentRevision)
	}
	require.ErrorAs(t, DeleteModelContract(m.Id, 1), &conflict)
	assert.EqualValues(t, 2, conflict.CurrentRevision)
	require.NoError(t, DeleteModelContract(m.Id, 2))
	require.NoError(t, DeleteModelContract(m.Id, 2))
	assert.Equal(t, "template", pricingByModel(GetPricing())["image"].OperationContracts[0].Source)

	for _, tc := range []struct{ id, delta, code string }{
		{"missing", "{}", "TEMPLATE_NOT_FOUND"}, {tpl, `{"params":{"n":{"min":0}}}`, "RANGE_LOOSENS"}, {tpl, `{"price":1}`, "DELTA_UNKNOWN_FIELD"},
	} {
		_, err := SaveModelContract(m.Id, 0, tc.id, tc.delta)
		var invalid *ModelContractInvalidError
		require.ErrorAs(t, err, &invalid)
		require.NotEmpty(t, invalid.Issues)
		assert.Equal(t, tc.code, invalid.Issues[0].Code)
	}
	rule := Model{ModelName: "rule", NameRule: NameRulePrefix, Status: 1, Endpoints: m.Endpoints}
	require.NoError(t, rule.Insert())
	_, err = SaveModelContract(rule.Id, 0, tpl, "{}")
	assert.ErrorIs(t, err, ErrModelContractModelNotConcrete)
	v, err := ResolveModelContract(rule.Id)
	require.NoError(t, err)
	assert.Nil(t, v.Contract)
	assert.Equal(t, "template", v.TemplateSource)
	require.NoError(t, db.Delete(&m).Error)
	_, err = SaveModelContract(m.Id, 0, tpl, "{}")
	assert.ErrorIs(t, err, ErrModelContractModelNotFound)
	assert.ErrorIs(t, DeleteModelContract(m.Id, 0), ErrModelContractModelNotFound)
}

func TestModelContractAliasAndEndpoints(t *testing.T) {
	db := modelContractDB(t)
	main := Model{ModelName: "main", Status: 1, Endpoints: `{"image-generation":"/custom"}`}
	alias := Model{ModelName: "secondary", AliasOf: "main", Status: 1}
	require.NoError(t, main.Insert())
	require.NoError(t, alias.Insert())
	entries := []Pricing{{ModelName: "main", SupportedEndpointTypes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo, constant.EndpointTypeImageGeneration}}, {ModelName: "secondary"}, {ModelName: "unmapped"}}
	meta := map[string]*Model{"main": &main, "secondary": &alias}
	AttachModelContracts(entries, meta)
	require.Len(t, entries[0].OperationContracts, 2)
	assert.Equal(t, "images.generate", entries[0].OperationContracts[0].Operation)
	assert.Equal(t, "openai-video", entries[0].OperationContracts[1].EndpointType)
	assert.Nil(t, entries[1].OperationContracts)
	assert.Nil(t, entries[2].OperationContracts)
	_, err := SaveModelContract(main.Id, 0, "images.generate@1", `{"params":{"n":{"max":4}}}`)
	require.NoError(t, err)
	AttachModelContracts(entries, meta)
	require.Len(t, entries[0].OperationContracts, 1)
	assert.Equal(t, "contract", entries[0].OperationContracts[0].Source)
	require.Len(t, entries[1].OperationContracts, 1)
	inherited := entries[1].OperationContracts[0]
	assert.Equal(t, "alias", inherited.Source)
	assert.Empty(t, inherited.EndpointType)
	assert.Equal(t, "secondary", inherited.Example["model"])
	main.ModelName = "renamed"
	require.NoError(t, main.Update())
	rows, err := ListModelContracts()
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, main.ModelName, rows[0].ModelName)
	v, err := ResolveModelContract(alias.Id)
	require.NoError(t, err)
	assert.Nil(t, v.Contract)
	assert.Equal(t, "renamed", v.InheritedFrom)
	assert.Equal(t, "alias", v.TemplateSource)
	assert.Equal(t, "secondary", v.Example["model"])
	assert.False(t, v.Outdated)
	_, err = SaveModelContract(alias.Id, 0, "audio.speech@1", "")
	require.NoError(t, err)
	v, err = ResolveModelContract(alias.Id)
	require.NoError(t, err)
	require.NotNil(t, v.Contract)
	assert.Empty(t, v.InheritedFrom)
	assert.Equal(t, "audio.speech@1", v.TemplateID)
	require.NoError(t, DeleteModelContract(alias.Id, 0))
	require.NoError(t, db.Delete(&main).Error)
	v, err = ResolveModelContract(alias.Id)
	require.NoError(t, err)
	assert.Nil(t, v.Effective)
	assert.Empty(t, v.TemplateID)
}

func TestAttachModelContractsBeforeTableExists(t *testing.T) {
	db := modelContractDB(t)
	require.NoError(t, db.Migrator().DropTable(&ModelContract{}))
	m := Model{ModelName: "pre-migrate", Status: 1, Endpoints: `{"image-generation":"/v1/images/generations"}`}
	require.NoError(t, m.Insert())
	entries := []Pricing{{ModelName: m.ModelName}}
	meta := map[string]*Model{m.ModelName: &m}
	AttachModelContracts(entries, meta)
	assert.Nil(t, entries[0].OperationContracts)
	require.NoError(t, EnsureModelContractSchema())
	AttachModelContracts(entries, meta)
	require.Len(t, entries[0].OperationContracts, 1)
	assert.Equal(t, "images.generate@1", entries[0].OperationContracts[0].TemplateID)
}

func TestModelContractConcurrentSave(t *testing.T) {
	modelContractDB(t)
	m := Model{ModelName: "concurrent"}
	require.NoError(t, m.Insert())
	for _, expected := range []int64{0, 1} {
		var results [2]error
		var wg sync.WaitGroup
		start := make(chan struct{})
		for i := range results {
			wg.Go(func() {
				<-start
				_, results[i] = SaveModelContract(m.Id, expected, "images.generate@1", "{}")
			})
		}
		close(start)
		wg.Wait()
		if results[0] != nil {
			results[0], results[1] = results[1], results[0]
		}
		require.NoError(t, results[0])
		var conflict *ModelContractConflictError
		require.ErrorAs(t, results[1], &conflict)
		assert.Equal(t, expected+1, conflict.CurrentRevision)
	}
}
