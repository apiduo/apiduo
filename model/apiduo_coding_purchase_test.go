package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMaxPurchasePerUserIgnoresExpiredSubscriptions(t *testing.T) {
	truncateTables(t)

	user := &User{
		Username:    "coding-limit-user",
		Password:    "unused-password-hash",
		Role:        common.RoleCommonUser,
		Status:      common.UserStatusEnabled,
		Group:       "default",
		AuthVersion: 1,
	}
	require.NoError(t, DB.Create(user).Error)

	plan := &SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		MaxPurchasePerUser:     1,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, DB.Create(plan).Error)

	now := GetDBTimestamp()
	expired := &UserSubscription{
		UserId:      user.Id,
		PlanId:      plan.Id,
		AmountTotal: 120,
		StartTime:   now - 40*24*3600,
		EndTime:     now - 24*3600,
		Status:      "active",
	}
	require.NoError(t, DB.Create(expired).Error)

	count, err := CountUserSubscriptionsByPlan(user.Id, plan.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 0, count, "已过期的订阅不计入限购")

	sub, err := CreateUserSubscriptionFromPlanTx(DB, user.Id, plan, "order")
	require.NoError(t, err, "过期订阅不应阻止再次购买")
	require.NotNil(t, sub)

	_, err = CreateUserSubscriptionFromPlanTx(DB, user.Id, plan, "order")
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Purchase limit for this plan has been reached")

	count, err = CountUserSubscriptionsByPlan(user.Id, plan.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 1, count, "只统计生效且未过期的一条")
}
