package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPurchaseSubscriptionWithBalanceRejectsLegacyAndZeroPricePlan(t *testing.T) {
	truncateTables(t)
	require.NoError(t, SetCodingPlanEnabled(true))

	ordinary := &SubscriptionPlan{
		Title:         "Legacy",
		PriceAmount:   9.9,
		Currency:      "USD",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   1000,
		Enabled:       true,
	}
	require.NoError(t, DB.Create(ordinary).Error)
	err := PurchaseSubscriptionWithBalance(1, ordinary.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Only Coding Plan plans can be purchased")

	freeCoding := &SubscriptionPlan{
		Title:         "Free coding",
		PriceAmount:   0,
		Currency:      "USD",
		DurationUnit:  SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   100,
		Enabled:       true,
		CodingEnabled: true,
	}
	require.NoError(t, DB.Create(freeCoding).Error)
	err = PurchaseSubscriptionWithBalance(1, freeCoding.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Coding Plan price must be greater than 0")
}

func TestCreateCodingSubscriptionDoesNotChangeUserGroup(t *testing.T) {
	truncateTables(t)

	user := &User{
		Username:    "coding-retire-user",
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
		UpgradeGroup:           "pro",
		DowngradeGroup:         "default",
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, DB.Create(plan).Error)

	sub, err := CreateUserSubscriptionFromPlanTx(DB, user.Id, plan, "order")
	require.NoError(t, err)
	assert.True(t, sub.CodingEnabled)
	assert.Equal(t, "", sub.UpgradeGroup, "Coding 计划不得使用 UpgradeGroup")
	assert.Equal(t, "", sub.PrevUserGroup)
	assert.Equal(t, "", sub.DowngradeGroup, "Coding 计划不得保留降级分组")
	assert.False(t, sub.AllowWalletOverflow)

	var reloaded User
	require.NoError(t, DB.First(&reloaded, user.Id).Error)
	assert.Equal(t, "default", reloaded.Group, "Coding 计划购买不得修改用户全局分组")
}

func TestPurchaseSubscriptionWithBalanceRejectsWhenCodingPlanDisabled(t *testing.T) {
	truncateTables(t)
	require.NoError(t, SetCodingPlanEnabled(false))

	plan := &SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		Currency:               "USD",
		DurationUnit:           SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, DB.Create(plan).Error)

	err := PurchaseSubscriptionWithBalance(1, plan.Id)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "Coding Plan is not on sale right now.")
}
