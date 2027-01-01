package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// setupModelCatalogDB installs an in-memory database holding every table the
// catalog reads. SQLite is enough: the logic under test is set arithmetic on
// abilities and a left join onto models, neither of which is dialect specific.
func setupModelCatalogDB(t testing.TB) *gorm.DB {
	t.Helper()
	previous := DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	// Bare ":memory:" gives each pooled connection its own private database; pin to one connection.
	sqlDB.SetMaxOpenConns(1)
	require.NoError(t, db.AutoMigrate(&Ability{}, &Channel{}, &Model{}, &Vendor{}))
	DB = db
	// 目录是进程级缓存：换库必须清一次，否则上一个用例的结果会串进来。
	invalidateModelCatalogCache()
	RefreshPricing()
	t.Cleanup(func() {
		DB = previous
		invalidateModelCatalogCache()
		RefreshPricing()
		_ = sqlDB.Close()
	})
	return db
}

func TestModelCatalogUsesSellableSetAndMergesMetadata(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{
		Id:     1,
		Type:   1,
		Name:   "primary",
		Models: "live-model,hidden-model",
		Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&Vendor{Id: 7, Name: "Acme", Status: 1}).Error)
	require.NoError(t, db.Create(&[]Ability{
		{Group: "default", Model: "live-model", ChannelId: 1, Enabled: true},
		{Group: "vip", Model: "live-model", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "hidden-model", ChannelId: 1, Enabled: true},
	}).Error)
	require.NoError(t, db.Create(&[]Model{
		{ModelName: "live-model", Description: "usable", Tags: "文本, 热门", VendorID: 7, Status: 1},
		// 下架的模型即使渠道还在，也不应该出现在目录里。
		{ModelName: "hidden-model", Description: "off shelf", Status: 2},
		// 有元数据但没有任何渠道：草稿，不可售。
		{ModelName: "draft-model", Description: "not sold yet", Status: 1},
	}).Error)

	catalog, err := GetModelCatalog()
	require.NoError(t, err)

	names := make([]string, 0, len(catalog))
	for _, entry := range catalog {
		names = append(names, entry.ModelName)
	}
	assert.Equal(t, []string{"live-model"}, names)

	entry := catalog[0]
	assert.Equal(t, "usable", entry.Description)
	assert.Equal(t, "文本, 热门", entry.Tags)
	assert.Equal(t, "Acme", entry.VendorName)
	assert.Equal(t, []string{"default", "vip"}, entry.EnableGroups)
	assert.NotNil(t, entry.SupportedEndpointTypes)
}

func TestModelCatalogKeepsModelWithoutMetadata(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{
		Id: 2, Type: 1, Name: "only", Models: "bare-model", Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&Ability{
		Group: "default", Model: "bare-model", ChannelId: 2, Enabled: true,
	}).Error)

	catalog, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, catalog, 1)
	assert.Equal(t, "bare-model", catalog[0].ModelName)
	assert.Empty(t, catalog[0].Description, "缺元数据时留空，由前端降级显示")
	assert.Equal(t, []string{"default"}, catalog[0].EnableGroups)
}

func TestBackfillModelMetaSkipsExistingAndSoftDeleted(t *testing.T) {
	setupModelMetaGuardDB(t)
	db := DB
	require.NoError(t, db.Create(&Model{ModelName: "already-there", Status: 1}).Error)
	deleted := &Model{ModelName: "soft-deleted", Status: 1}
	require.NoError(t, db.Create(deleted).Error)
	require.NoError(t, db.Delete(deleted).Error)

	result, err := BackfillModelMeta([]string{"already-there", "soft-deleted", "brand-new"})
	require.NoError(t, err)
	assert.Equal(t, 1, result.Created)
	assert.Equal(t, 2, result.Skipped)

	var names []string
	require.NoError(t, db.Model(&Model{}).Unscoped().Pluck("model_name", &names).Error)
	assert.ElementsMatch(t, []string{"already-there", "soft-deleted", "brand-new"}, names)
}

func TestListSellableModelNamesDeduplicatesAcrossChannels(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&[]Channel{
		{Id: 3, Type: 1, Name: "a", Models: "shared,only-a", Status: common.ChannelStatusEnabled},
		{Id: 4, Type: 1, Name: "b", Models: "shared,only-b", Status: common.ChannelStatusEnabled},
	}).Error)
	// GORM 会忽略零值字段，直接写 Status:0 会被 default:1 覆盖。
	require.NoError(t, db.Model(&Channel{}).Where("id = ?", 4).Update("status", 0).Error)
	require.NoError(t, db.Create(&[]Ability{
		{Group: "default", Model: "shared", ChannelId: 3, Enabled: true},
		{Group: "default", Model: "shared", ChannelId: 4, Enabled: true},
		{Group: "default", Model: "only-a", ChannelId: 3, Enabled: true},
		{Group: "default", Model: "only-b", ChannelId: 4, Enabled: true},
	}).Error)

	names, err := ListSellableModelNames()
	require.NoError(t, err)
	// 渠道 4 已禁用，它的模型不算可售；shared 只出现一次。
	assert.Equal(t, []string{"only-a", "shared"}, names)
}

func TestBackfillModelMetaStampsTimes(t *testing.T) {
	setupModelMetaGuardDB(t)
	db := DB
	before := common.GetTimestamp()
	_, err := BackfillModelMeta([]string{"fresh"})
	require.NoError(t, err)

	var model Model
	require.NoError(t, db.Where("model_name = ?", "fresh").First(&model).Error)
	assert.GreaterOrEqual(t, model.CreatedTime, before)
	assert.GreaterOrEqual(t, model.UpdatedTime, model.CreatedTime)
	assert.Equal(t, 1, model.Status)
	assert.Equal(t, 1, model.SyncOfficial)
	assert.WithinDuration(t, time.Now(), time.Unix(model.CreatedTime, 0), time.Minute)
}

func TestValidateCatalogFieldsRejectsUnknownValues(t *testing.T) {
	valid := &Model{
		ContextLength:    131072,
		MaxOutputTokens:  8192,
		InputModalities:  "text, image",
		OutputModalities: "text",
		Capabilities:     "vision, reasoning, streaming",
	}
	assert.NoError(t, validateCatalogFields(valid))

	// `tools` 曾是 function_calling 的同义词，已从白名单删除：同一个概念留两个键，
	// 分面里就会同时出现「函数调用」和「工具」两支计数。
	assert.ErrorContains(t, validateCatalogFields(&Model{Capabilities: "streaming, tools"}), "tools")
	// license 只认 open / closed；空表示"没人标过"，UI 不显示徽章。
	assert.NoError(t, validateCatalogFields(&Model{License: "open"}))
	assert.NoError(t, validateCatalogFields(&Model{License: ""}))
	assert.ErrorContains(t, validateCatalogFields(&Model{License: "mit"}), "license")
	assert.ErrorContains(t, validateCatalogFields(&Model{Capabilities: "vision,tool_calling"}), "tool_calling")
	assert.ErrorContains(t, validateCatalogFields(&Model{OutputModalities: "video,3d"}), "3d")
	assert.ErrorContains(t, validateCatalogFields(&Model{ContextLength: -1}), "negative")
}

func TestModelCatalogServesCacheUntilPricingCacheIsDropped(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{
		Id: 11, Type: 1, Name: "primary", Models: "cached-model", Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "cached-model", ChannelId: 11, Enabled: true}).Error)
	require.NoError(t, db.Create(&Model{ModelName: "cached-model", Description: "before", Status: 1}).Error)

	first, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "before", first[0].Description)

	// 绕过定价钩子的写入不会让缓存失效：TTL 内仍回答旧快照，证明没有再次查库。
	require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "cached-model").Update("description", "after").Error)
	cached, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, cached, 1)
	assert.Equal(t, "before", cached[0].Description)

	InvalidatePricingCache()
	rebuilt, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, rebuilt, 1)
	assert.Equal(t, "after", rebuilt[0].Description)
}

func TestRefreshPricingInvalidatesModelCatalogCache(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{
		Id: 12, Type: 1, Name: "primary", Models: "refreshed-model", Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "refreshed-model", ChannelId: 12, Enabled: true}).Error)
	require.NoError(t, db.Create(&Model{ModelName: "refreshed-model", Description: "old", Status: 1}).Error)

	first, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "old", first[0].Description)

	// 模型元数据的写路径保存后会调用 RefreshPricing；这里复现同一步骤。
	require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "refreshed-model").Update("description", "new").Error)
	RefreshPricing()

	rebuilt, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, rebuilt, 1)
	assert.Equal(t, "new", rebuilt[0].Description)
}

func TestModelCatalogCacheExpiresAfterTTL(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{
		Id: 13, Type: 1, Name: "primary", Models: "ttl-model", Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&Ability{Group: "default", Model: "ttl-model", ChannelId: 13, Enabled: true}).Error)
	require.NoError(t, db.Create(&Model{ModelName: "ttl-model", Description: "old", Status: 1}).Error)

	first, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, first, 1)
	assert.Equal(t, "old", first[0].Description)

	require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "ttl-model").Update("description", "new").Error)
	modelCatalogLock.Lock()
	modelCatalogBuiltAt = time.Now().Add(-2 * modelCatalogCacheTTL)
	modelCatalogLock.Unlock()

	expired, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, expired, 1)
	assert.Equal(t, "new", expired[0].Description)
}
