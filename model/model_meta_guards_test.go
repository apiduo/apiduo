package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setupModelMetaGuardDB installs the tables Insert/Update touch on top of the
// catalog fixture: metadataTransaction locks an option anchor and BumpSyncTopic
// appends a system task.
func setupModelMetaGuardDB(t testing.TB) {
	t.Helper()
	db := setupModelCatalogDB(t)
	require.NoError(t, db.AutoMigrate(&Option{}, &SystemTask{}))
}

func findCatalogEntry(entries []ModelCatalogEntry, name string) *ModelCatalogEntry {
	for i := range entries {
		if entries[i].ModelName == name {
			return &entries[i]
		}
	}
	return nil
}

func TestModelCatalogResolvesNameRuleMetadata(t *testing.T) {
	db := setupModelCatalogDB(t)
	require.NoError(t, db.Create(&Channel{
		Id:     1,
		Type:   1,
		Name:   "primary",
		Models: "acme-pro,acme-max,hidden-child",
		Status: common.ChannelStatusEnabled,
	}).Error)
	require.NoError(t, db.Create(&[]Ability{
		{Group: "default", Model: "acme-pro", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "acme-max", ChannelId: 1, Enabled: true},
		{Group: "default", Model: "hidden-child", ChannelId: 1, Enabled: true},
	}).Error)
	require.NoError(t, db.Create(&[]Model{
		{ModelName: "acme-", NameRule: NameRulePrefix, Status: 1, Description: "family", Capabilities: "vision, reasoning", InputModalities: "text, image", ContextLength: 128000, License: "open"},
		{ModelName: "acme-pro", NameRule: NameRuleExact, Status: 1, Description: "exact pro"},
		{ModelName: "hidden-", NameRule: NameRulePrefix, Status: 1},
	}).Error)
	// GORM 会忽略零值，显式把规则行设为禁用，模拟隐藏规则。
	require.NoError(t, db.Model(&Model{}).Where("model_name = ?", "hidden-").Update("status", 0).Error)

	catalog, err := GetModelCatalog()
	require.NoError(t, err)
	require.Len(t, catalog, 2)
	assert.Nil(t, findCatalogEntry(catalog, "hidden-child"), "禁用规则行必须隐藏被匹配的可售模型")

	maxEntry := findCatalogEntry(catalog, "acme-max")
	require.NotNil(t, maxEntry)
	assert.Equal(t, "family", maxEntry.Description)
	assert.Equal(t, []string{"vision", "reasoning"}, maxEntry.Capabilities)
	assert.Equal(t, []string{"text", "image"}, maxEntry.InputModalities)
	assert.Equal(t, 128000, maxEntry.ContextLength)
	assert.Equal(t, "open", maxEntry.License)

	proEntry := findCatalogEntry(catalog, "acme-pro")
	require.NotNil(t, proEntry)
	assert.Equal(t, "exact pro", proEntry.Description, "exact 行覆盖 prefix 规则")
	assert.Empty(t, proEntry.Capabilities, "解析到 exact 行后只应用该行字段")
}

func TestResolveModelMetadataExactFirstWins(t *testing.T) {
	records := []Model{
		{ModelName: "dup-model", NameRule: NameRuleExact, Description: "first"},
		{ModelName: "dup-model", NameRule: NameRuleExact, Description: "second"},
	}
	resolved := resolveModelMetadata(records, []string{"dup-model"})
	require.Contains(t, resolved, "dup-model")
	assert.Equal(t, "first", resolved["dup-model"].Description)
}

func TestValidateCatalogFieldsReleaseDate(t *testing.T) {
	for _, value := range []string{"", "2025-01-15", "2024-02-29"} {
		assert.NoError(t, validateCatalogFields(&Model{ReleaseDate: value}), value)
	}
	for _, value := range []string{"2025-02-30", "2025/01/15", "2025-1-5", "2025-01-15T00:00:00Z", "2025-13-01"} {
		err := validateCatalogFields(&Model{ReleaseDate: value})
		require.Error(t, err, value)
		assert.Contains(t, err.Error(), "release_date")
	}
}

func TestModelUpdateEnforcesMetadataValues(t *testing.T) {
	setupModelMetaGuardDB(t)
	row := &Model{ModelName: "guarded-model", Status: 1}
	require.NoError(t, row.Insert())

	cases := []struct {
		name  string
		patch map[string]any
		want  string
	}{
		{"name rule range", map[string]any{"name_rule": float64(9)}, "invalid metadata matching rule"},
		{"status enum", map[string]any{"status": float64(2)}, "invalid catalog visibility"},
		{"endpoints shape", map[string]any{"endpoints": "openai"}, "invalid endpoints"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var current Model
			require.NoError(t, DB.Where("id = ?", row.Id).First(&current).Error)
			require.NoError(t, current.ApplyPatch(tc.patch))
			err := current.Update()
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
		})
	}
}

func TestModelAliasRejectsReverseReferenceChain(t *testing.T) {
	setupModelMetaGuardDB(t)
	main := &Model{ModelName: "chain-main", Status: 1}
	require.NoError(t, main.Insert())
	alias := &Model{ModelName: "chain-alias", AliasOf: "chain-main", Status: 1}
	require.NoError(t, alias.Insert())

	main.AliasOf = "chain-other"
	err := main.Update()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot become an alias")

	// 先建指向尚不存在主模型的别名，再把主模型建成别名，同样必须被拒。
	orphan := &Model{ModelName: "orphan-alias", AliasOf: "future-main", Status: 1}
	require.NoError(t, orphan.Insert())
	late := &Model{ModelName: "future-main", AliasOf: "chain-other", Status: 1}
	err = late.Insert()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "cannot become an alias")
}

func TestModelAliasNormalizesTrimAndMigratesOnRename(t *testing.T) {
	setupModelMetaGuardDB(t)
	main := &Model{ModelName: "old-main", Status: 1}
	require.NoError(t, main.Insert())
	alias := &Model{ModelName: "trimmed-alias", AliasOf: "  old-main  ", Status: 1}
	require.NoError(t, alias.Insert())

	var stored Model
	require.NoError(t, DB.Where("id = ?", alias.Id).First(&stored).Error)
	assert.Equal(t, "old-main", stored.AliasOf)

	main.ModelName = "new-main"
	require.NoError(t, main.Update())

	require.NoError(t, DB.Where("id = ?", alias.Id).First(&stored).Error)
	assert.Equal(t, "new-main", stored.AliasOf)
}

func TestDeleteModelClearsAliasReferences(t *testing.T) {
	setupModelMetaGuardDB(t)
	main := &Model{ModelName: "delete-main", Status: 1}
	require.NoError(t, main.Insert())
	alias := &Model{ModelName: "delete-alias", AliasOf: "delete-main", Status: 1}
	require.NoError(t, alias.Insert())

	_, err := DeleteModelMetadata([]int{main.Id}, false, false)
	require.NoError(t, err)
	var stored Model
	require.NoError(t, DB.Where("id = ?", alias.Id).First(&stored).Error)
	assert.Empty(t, stored.AliasOf)
}
