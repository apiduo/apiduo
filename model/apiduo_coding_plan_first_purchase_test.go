package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func firstPurchaseTestUser(t *testing.T, username string) *User {
	t.Helper()
	user := &User{
		Username:    username,
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AffCode:     username,
		AuthVersion: 1,
	}
	require.NoError(t, DB.Create(user).Error)
	return user
}

func firstPurchaseTestPlan(t *testing.T, title string, firstOnly bool) *SubscriptionPlan {
	t.Helper()
	plan := &SubscriptionPlan{
		Title:                  title,
		PriceAmount:            9.9,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            10000000,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"codex*"}),
		CodingWindow5hQuota:    1000000,
		CodingWindowWeekQuota:  10000000,
		CodingConcurrencyLimit: 2,
		CodingTokenLimit:       2,
		CodingVersion:          "v1",
		FirstPurchaseOnly:      firstOnly,
	}
	require.NoError(t, DB.Create(plan).Error)
	return plan
}

func TestFirstPurchaseOnlyAllowsFirstPurchaseOfThisPlanOnly(t *testing.T) {
	truncateTables(t)

	user := firstPurchaseTestUser(t, "first-purchase-user")
	other := firstPurchaseTestUser(t, "first-purchase-other")
	lite := firstPurchaseTestPlan(t, "Lite", true)
	pro := firstPurchaseTestPlan(t, "Pro", false)

	// 买过其它档位（Pro）不影响 Lite 的首开资格。
	_, err := CreateUserSubscriptionFromPlanTx(DB, user.Id, pro, "order")
	require.NoError(t, err)
	used, err := HasPriorPlanPurchase(user.Id, lite.Id)
	require.NoError(t, err)
	assert.False(t, used, "买过其它计划不算用过本计划首开资格")

	sub, err := CreateUserSubscriptionFromPlanTx(DB, user.Id, lite, "order")
	require.NoError(t, err, "首次购买 Lite 应成功")
	require.NotNil(t, sub)

	used, err = HasPriorPlanPurchase(user.Id, lite.Id)
	require.NoError(t, err)
	assert.True(t, used)

	// 订阅过期/取消后生效计数归零，但本计划首开资格按账号历史判定，不会恢复。
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("status", "cancelled").Error)
	count, err := CountUserSubscriptionsByPlan(user.Id, lite.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 0, count)

	_, err = CreateUserSubscriptionFromPlanTx(DB, user.Id, lite, "order")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Purchase limit for this plan has been reached")

	_, err = CreateUserSubscriptionFromPlanTx(DB, other.Id, lite, "order")
	require.NoError(t, err, "其他账号仍可首开")
}

func TestHasPriorPlanPurchaseCountsSamePlanOrdersAndAnyStatus(t *testing.T) {
	truncateTables(t)

	paidOnly := firstPurchaseTestUser(t, "first-purchase-paid-order")
	pendingOnly := firstPurchaseTestUser(t, "first-purchase-pending-order")
	cancelledSub := firstPurchaseTestUser(t, "first-purchase-cancelled")
	otherPlan := firstPurchaseTestUser(t, "first-purchase-other-plan")
	clean := firstPurchaseTestUser(t, "first-purchase-clean")
	lite := firstPurchaseTestPlan(t, "Lite", true)
	pro := firstPurchaseTestPlan(t, "Pro", false)

	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId: paidOnly.Id, PlanId: lite.Id, Money: 9.9, TradeNo: "fp-paid", Status: common.TopUpStatusSuccess,
	}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId: pendingOnly.Id, PlanId: lite.Id, Money: 9.9, TradeNo: "fp-pending", Status: common.TopUpStatusPending,
	}).Error)
	require.NoError(t, DB.Create(&UserSubscription{
		UserId: cancelledSub.Id, PlanId: lite.Id, Status: "cancelled",
	}).Error)
	require.NoError(t, DB.Create(&UserSubscription{
		UserId: otherPlan.Id, PlanId: pro.Id, Status: "active",
	}).Error)

	for _, tc := range []struct {
		name   string
		userId int
		planId int
		want   bool
	}{
		{"successful Lite order without subscription", paidOnly.Id, lite.Id, true},
		{"successful Lite order does not block Pro", paidOnly.Id, pro.Id, false},
		{"pending Lite order does not count", pendingOnly.Id, lite.Id, false},
		{"cancelled Lite subscription counts", cancelledSub.Id, lite.Id, true},
		{"Pro subscription does not count for Lite", otherPlan.Id, lite.Id, false},
		{"fresh account", clean.Id, lite.Id, false},
		{"anonymous", 0, lite.Id, false},
	} {
		used, err := HasPriorPlanPurchase(tc.userId, tc.planId)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, used, tc.name)
	}
}
