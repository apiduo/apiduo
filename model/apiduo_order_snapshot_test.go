package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func snapshotTestOrder(tradeNo string, userID int, plan *SubscriptionPlan) *SubscriptionOrder {
	return &SubscriptionOrder{
		UserId:          userID,
		PlanId:          plan.Id,
		Money:           plan.PriceAmount,
		TradeNo:         tradeNo,
		PaymentMethod:   "alipay",
		PaymentProvider: PaymentProviderAlipay,
		Status:          common.TopUpStatusPending,
	}
}

// 下单后管理员修改或删除计划，都不影响在途订单按冻结快照交付。
func TestCompleteSubscriptionOrderUsesFrozenPlanSnapshot(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	user := createCodingPlanMatrixUser(t, "snapshot-user", 0)
	plan := &SubscriptionPlan{
		Title:                  "Snapshot Plan",
		PriceAmount:            10,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		Enabled:                true,
		CodingEnabled:          true,
		TotalAmount:            1000,
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  200,
		CodingConcurrencyLimit: 2,
		CodingTokenLimit:       2,
		CodingVersion:          "v-snapshot",
	}
	require.NoError(t, db.Create(plan).Error)

	order := snapshotTestOrder("snapshot-edit-1", user.Id, plan)
	require.NoError(t, order.InsertWithPlanSnapshot(plan))
	require.NotEmpty(t, order.PlanSnapshot, "下单必须冻结权益快照")

	// 付款前管理员改价、改额度、关闭 Coding：在途订单仍按快照交付。
	require.NoError(t, db.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Updates(map[string]any{
		"title":                       "Changed Plan",
		"total_amount":                int64(9999),
		"coding_window_5h_quota":      int64(1),
		"coding_window_week_quota":    int64(2),
		"coding_enabled":              false,
		"coding_concurrency_limit":    9,
		"coding_model_prefixes":       EncodeCodingStringList([]string{"other-*"}),
		"coding_window_short_seconds": int64(60),
	}).Error)

	require.NoError(t, CompleteSubscriptionOrder(order.TradeNo, `{}`, PaymentProviderAlipay, "alipay"))
	var subs []UserSubscription
	require.NoError(t, db.Where("user_id = ? AND plan_id = ?", user.Id, plan.Id).Find(&subs).Error)
	require.Len(t, subs, 1)
	assert.EqualValues(t, 1000, subs[0].AmountTotal, "额度按快照交付，不按改后的新值")
	assert.True(t, subs[0].CodingEnabled)
	assert.EqualValues(t, 100, subs[0].CodingWindow5hQuota)
	assert.Equal(t, 2, subs[0].CodingConcurrencyLimit)
	assert.Equal(t, "v-snapshot", subs[0].CodingVersion)
	assert.Equal(t, EncodeCodingStringList([]string{}), subs[0].CodingModelPrefixes, "前缀快照的是下单时的空列表，不继承改后的 other-*")
	assert.EqualValues(t, 0, subs[0].CodingWindowShortSeconds, "下单时未覆盖窗口时长，快照不继承改后的 60 秒")
	assert.False(t, subs[0].AllowWalletOverflow, "Coding 快照固定不回退钱包")

	// 计划在付款前被删除（绕过删除守卫的遗留/手工场景）：只要订单带快照，仍可交付。
	plan2 := &SubscriptionPlan{Title: "Deleted Plan", PriceAmount: 5, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, Enabled: true, CodingEnabled: true, TotalAmount: 500}
	require.NoError(t, db.Create(plan2).Error)
	order2 := snapshotTestOrder("snapshot-delete-1", user.Id, plan2)
	require.NoError(t, order2.InsertWithPlanSnapshot(plan2))
	require.NoError(t, db.Where("id = ?", plan2.Id).Delete(&SubscriptionPlan{}).Error)
	require.NoError(t, CompleteSubscriptionOrder(order2.TradeNo, `{}`, PaymentProviderAlipay, "alipay"))
	var sub2 UserSubscription
	require.NoError(t, db.Where("user_id = ? AND plan_id = ?", user.Id, plan2.Id).First(&sub2).Error)
	assert.EqualValues(t, 500, sub2.AmountTotal)
}

func TestSubscriptionOrderInsertAndPlanDeleteSerialise(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	user := createCodingPlanMatrixUser(t, "delete-race-user", 0)

	// 未引用的计划可以删除；删除后再下单会被拒绝（不会产生计划已删的订单）。
	unused := &SubscriptionPlan{Title: "Unused", PriceAmount: 1, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, Enabled: true}
	require.NoError(t, db.Create(unused).Error)
	deleted, err := DeleteSubscriptionPlanIfUnreferenced(unused.Id)
	require.NoError(t, err)
	assert.Equal(t, unused.Id, deleted.Id)
	var remaining int64
	require.NoError(t, db.Model(&SubscriptionPlan{}).Where("id = ?", unused.Id).Count(&remaining).Error)
	assert.Zero(t, remaining)
	err = snapshotTestOrder("order-after-delete", user.Id, unused).InsertWithPlanSnapshot(unused)
	assert.ErrorIs(t, err, ErrSubscriptionPlanNotFound)

	// 有在途订单的计划不能删除；订单写入路径与删除路径锁同一计划行。
	plan := &SubscriptionPlan{Title: "In Use", PriceAmount: 2, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, Enabled: true}
	require.NoError(t, db.Create(plan).Error)
	order := snapshotTestOrder("order-pending-1", user.Id, plan)
	require.NoError(t, order.InsertWithPlanSnapshot(plan))
	_, err = DeleteSubscriptionPlanIfUnreferenced(plan.Id)
	assert.ErrorIs(t, err, ErrSubscriptionPlanReferenced)
	require.NoError(t, db.Where("id = ?", plan.Id).First(&SubscriptionPlan{}).Error)

	// 删除不存在的计划返回 not found。
	_, err = DeleteSubscriptionPlanIfUnreferenced(99999)
	assert.ErrorIs(t, err, ErrSubscriptionPlanNotFound)
}
