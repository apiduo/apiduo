package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 余额购买校验用户确认时的价格快照：弹窗打开期间管理员调价后，旧价格确认必须被拒。
func TestPurchaseSubscriptionWithBalanceCheckedPriceSnapshot(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	require.NoError(t, SetCodingPlanEnabled(true))

	plan := codingPlanMatrixPlan("PriceCheck", 0)
	require.NoError(t, db.Create(plan).Error)
	expectedQuota, err := calcSubscriptionBalanceQuota(plan.PriceAmount)
	require.NoError(t, err)
	user := createCodingPlanMatrixUser(t, "price-snapshot-user", expectedQuota*2)

	err = PurchaseSubscriptionWithBalanceChecked(user.Id, plan.Id, plan.PriceAmount+1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "price has changed")
	var reloaded User
	require.NoError(t, db.First(&reloaded, user.Id).Error)
	assert.Equal(t, expectedQuota*2, reloaded.Quota, "价格不一致不得扣款")
	var count int64
	require.NoError(t, db.Model(&UserSubscription{}).Where("user_id = ?", user.Id).Count(&count).Error)
	assert.Zero(t, count)

	require.NoError(t, PurchaseSubscriptionWithBalanceChecked(user.Id, plan.Id, plan.PriceAmount))
	require.NoError(t, db.First(&reloaded, user.Id).Error)
	assert.Equal(t, expectedQuota, reloaded.Quota, "价格一致时正常扣款")
}
