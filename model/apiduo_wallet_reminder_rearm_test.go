package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 钱包退款把余额抬回提醒阈值以上后，重开标记；再跌破时仍会提醒一次。
func TestRearmWalletQuotaReminderClearsLatchAfterRecovery(t *testing.T) {
	oldRedis, oldRemind, oldBatch := common.RedisEnabled, common.QuotaRemindEnabled, common.BatchUpdateEnabled
	oldThreshold := common.QuotaRemindThreshold
	common.RedisEnabled = false
	common.QuotaRemindEnabled = true
	common.BatchUpdateEnabled = false
	common.QuotaRemindThreshold = 1000
	const userID = 961
	t.Cleanup(func() {
		common.RedisEnabled, common.QuotaRemindEnabled, common.BatchUpdateEnabled = oldRedis, oldRemind, oldBatch
		common.QuotaRemindThreshold = oldThreshold
		quotaReminderMarks.Delete(userID)
		DB.Exec("DELETE FROM users WHERE id = ?", userID)
	})
	require.NoError(t, DB.Create(&User{Id: userID, Username: "rearm-test", Quota: 500, Status: common.UserStatusEnabled, Group: "default"}).Error)

	first, err := ClaimWalletQuotaReminder(userID, true)
	require.NoError(t, err)
	assert.True(t, first)
	again, err := ClaimWalletQuotaReminder(userID, true)
	require.NoError(t, err)
	assert.False(t, again)

	require.NoError(t, DB.Model(&User{}).Where("id = ?", userID).Update("quota", 1500).Error)
	RearmWalletQuotaReminderIfRecovered(userID)
	require.NoError(t, DB.Model(&User{}).Where("id = ?", userID).Update("quota", 400).Error)
	after, err := ClaimWalletQuotaReminder(userID, true)
	require.NoError(t, err)
	assert.True(t, after, "回补到阈值以上后提醒标记应清除，再跌破时仍要提醒")
}
