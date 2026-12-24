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

func TestFirstPurchaseOnlyBlocksSecondPurchaseAfterExpiry(t *testing.T) {
	truncateTables(t)

	user := firstPurchaseTestUser(t, "first-purchase-user")
	other := firstPurchaseTestUser(t, "first-purchase-other")
	plan := firstPurchaseTestPlan(t, "Lite", true)

	used, err := HasPriorSubscriptionPurchase(user.Id)
	require.NoError(t, err)
	assert.False(t, used)

	sub, err := CreateUserSubscriptionFromPlanTx(DB, user.Id, plan, "order")
	require.NoError(t, err, "首次购买应成功")
	require.NotNil(t, sub)

	used, err = HasPriorSubscriptionPurchase(user.Id)
	require.NoError(t, err)
	assert.True(t, used)

	// 订阅过期/取消后生效计数归零，但首开资格按账号历史判定，不会恢复。
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", sub.Id).Update("status", "cancelled").Error)
	count, err := CountUserSubscriptionsByPlan(user.Id, plan.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 0, count)

	_, err = CreateUserSubscriptionFromPlanTx(DB, user.Id, plan, "order")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Purchase limit for this plan has been reached")

	_, err = CreateUserSubscriptionFromPlanTx(DB, other.Id, plan, "order")
	require.NoError(t, err, "其他账号仍可首开")
}

func TestHasPriorSubscriptionPurchaseCountsOrdersAndAnyPlan(t *testing.T) {
	truncateTables(t)

	paidOnly := firstPurchaseTestUser(t, "first-purchase-paid-order")
	pendingOnly := firstPurchaseTestUser(t, "first-purchase-pending-order")
	cancelledSub := firstPurchaseTestUser(t, "first-purchase-cancelled")
	clean := firstPurchaseTestUser(t, "first-purchase-clean")
	plan := firstPurchaseTestPlan(t, "Lite", true)

	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId: paidOnly.Id, PlanId: plan.Id, Money: 9.9, TradeNo: "fp-paid", Status: common.TopUpStatusSuccess,
	}).Error)
	require.NoError(t, DB.Create(&SubscriptionOrder{
		UserId: pendingOnly.Id, PlanId: plan.Id, Money: 9.9, TradeNo: "fp-pending", Status: common.TopUpStatusPending,
	}).Error)
	require.NoError(t, DB.Create(&UserSubscription{
		UserId: cancelledSub.Id, PlanId: plan.Id, Status: "cancelled",
	}).Error)

	for _, tc := range []struct {
		name   string
		userId int
		want   bool
	}{
		{"successful order without subscription", paidOnly.Id, true},
		{"pending order does not count", pendingOnly.Id, false},
		{"cancelled subscription counts", cancelledSub.Id, true},
		{"fresh account", clean.Id, false},
		{"anonymous", 0, false},
	} {
		used, err := HasPriorSubscriptionPurchase(tc.userId)
		require.NoError(t, err, tc.name)
		assert.Equal(t, tc.want, used, tc.name)
	}
}
