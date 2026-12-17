package model

import (
	"testing"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCodingPlanSnapshotIsCopiedAndFrozenOnPurchase(t *testing.T) {
	truncateTables(t)

	allowOverflow := true
	plan := &SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		AllowWalletOverflow:    &allowOverflow,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1700000000",
	}
	require.NoError(t, DB.Create(plan).Error)

	sub, err := CreateUserSubscriptionFromPlanTx(DB, 501, plan, "order")
	require.NoError(t, err)

	// Coding Plan 实例必须钉死 AllowWalletOverflow=false，不跟随计划行的历史值。
	assert.False(t, sub.AllowWalletOverflow)
	assert.True(t, sub.CodingEnabled)
	assert.Equal(t, plan.CodingProtocols, sub.CodingProtocols)
	assert.Equal(t, plan.CodingModelPrefixes, sub.CodingModelPrefixes)
	assert.EqualValues(t, 12, sub.CodingWindow5hQuota)
	assert.EqualValues(t, 45, sub.CodingWindowWeekQuota)
	assert.EqualValues(t, 4, sub.CodingConcurrencyLimit)
	assert.EqualValues(t, 4, sub.CodingTokenLimit)
	assert.Equal(t, "v1700000000", sub.CodingVersion)

	// 改计划不得改变已购订阅快照。
	require.NoError(t, DB.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Updates(map[string]any{
		"coding_model_prefixes":    EncodeCodingStringList([]string{"deepseek-*"}),
		"coding_window_5h_quota":   99,
		"coding_window_week_quota": 199,
		"coding_concurrency_limit": 8,
		"coding_version":           "v1700000100",
	}).Error)

	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, sub.Id).Error)
	assert.Equal(t, EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}), reloaded.CodingModelPrefixes)
	assert.EqualValues(t, 12, reloaded.CodingWindow5hQuota)
	assert.EqualValues(t, 45, reloaded.CodingWindowWeekQuota)
	assert.EqualValues(t, 4, reloaded.CodingConcurrencyLimit)
	assert.Equal(t, "v1700000000", reloaded.CodingVersion)
}

func TestStandardSubscriptionDoesNotGetCodingPlanForcedWalletFlag(t *testing.T) {
	truncateTables(t)

	allowOverflow := true
	plan := &SubscriptionPlan{
		Title:               "Standard",
		PriceAmount:         10,
		DurationUnit:        SubscriptionDurationMonth,
		DurationValue:       1,
		TotalAmount:         100,
		Enabled:             true,
		AllowWalletOverflow: &allowOverflow,
	}
	require.NoError(t, DB.Create(plan).Error)

	sub, err := CreateUserSubscriptionFromPlanTx(DB, 502, plan, "order")
	require.NoError(t, err)
	assert.False(t, sub.CodingEnabled)
	assert.True(t, sub.AllowWalletOverflow, "关闭态不得改变普通订阅的钱包回退语义")
	assert.Empty(t, sub.CodingVersion)
}

func TestCodingPlanEnabledSwitchDefaultsToOff(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&Option{}))
	t.Cleanup(func() { DB.Exec("DELETE FROM options") })

	assert.False(t, IsCodingPlanEnabled(), "从未写入过开关时应按关闭处理")

	require.NoError(t, SetCodingPlanEnabled(true))
	assert.True(t, IsCodingPlanEnabled())

	require.NoError(t, SetCodingPlanEnabled(false))
	assert.False(t, IsCodingPlanEnabled())
}

func TestCodingStringListEncodeDecode(t *testing.T) {
	assert.Equal(t, "[]", EncodeCodingStringList(nil))
	assert.Equal(t, "[]", EncodeCodingStringList([]string{}))
	assert.Equal(t, []string{}, DecodeCodingStringList(""))
	assert.Equal(t, []string{}, DecodeCodingStringList("not-json"))
	assert.Equal(t, []string{"a", "b"}, DecodeCodingStringList(EncodeCodingStringList([]string{"a", "b"})))
}

func TestEnsureCodingPlanSchemaAddsMissingColumnsOnSQLite(t *testing.T) {
	previousDB := DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	t.Cleanup(func() { DB = previousDB })

	// 旧表：没有任何 coding_* 列，模拟升级前的库。
	require.NoError(t, db.Exec("CREATE TABLE subscription_plans (id integer, title varchar(128) NOT NULL, PRIMARY KEY (id))").Error)
	require.NoError(t, db.Exec("CREATE TABLE user_subscriptions (id integer, user_id integer, PRIMARY KEY (id))").Error)

	require.NoError(t, EnsureCodingPlanSchema())

	columns := []string{
		"coding_enabled", "coding_protocols", "coding_model_prefixes",
		"coding_window_5h_quota", "coding_window_week_quota",
		"coding_concurrency_limit", "coding_token_limit",
		"coding_allow_closing_buffer", "coding_closing_buffer_quota", "coding_version",
	}
	for _, table := range []string{"subscription_plans", "user_subscriptions"} {
		for _, column := range columns {
			assert.True(t, db.Migrator().HasColumn(table, column), "%s 缺列 %s", table, column)
		}
	}

	// 重复执行必须幂等（新库每次启动都会走到这里）。
	require.NoError(t, EnsureCodingPlanSchema())
}

func TestEnsureCodingPlanSchemaSkipsMissingTables(t *testing.T) {
	previousDB := DB
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	DB = db
	t.Cleanup(func() { DB = previousDB })

	require.NoError(t, EnsureCodingPlanSchema())
	assert.False(t, db.Migrator().HasTable("subscription_plans"))
}
