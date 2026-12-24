package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 普通订阅在终态差额结算封顶后，task.Quota 仍按完整实际用量记；失败退款只退订阅
// 实际承担的部分（预扣 + 已生效差额），不能把被封顶的未覆盖额也退回去。
func TestOrdinarySubscriptionTaskCapRefundsActualShare(t *testing.T) {
	plain := UserSubscription{
		UserId: 620, AmountTotal: 1000, AmountUsed: 950, Status: "active",
		StartTime: time.Now().Unix(), EndTime: time.Now().Unix() + 3600,
	}
	require.NoError(t, DB.Create(&plain).Error)
	task := &Task{
		TaskID: "plain-cap", UserId: plain.UserId, Quota: 50,
		PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: plain.Id},
	}
	insertTask(t, task)

	delta, err := task.SettleQuota(context.Background(), 200)
	require.NoError(t, err)
	assert.Equal(t, 150, delta)
	assert.EqualValues(t, 1000, getSubscriptionResetSub(t, plain.Id).AmountUsed)
	var stored Task
	require.NoError(t, DB.First(&stored, task.ID).Error)
	assert.Equal(t, 100, stored.PrivateData.SubscriptionUncovered)
	assert.Equal(t, 200, stored.Quota)

	require.NoError(t, stored.RefundFunding(context.Background()))
	// 订阅实际承担 = 预扣 50 + 封顶后生效的 50 = 100，余额回到 900（预扣前）。
	assert.EqualValues(t, 900, getSubscriptionResetSub(t, plain.Id).AmountUsed)
}

// 提交时差额结算（SettleBilling 路径）封顶的未覆盖额由任务提交方通过
// AddTaskSubscriptionUncovered 持久化，退款同样只退实际承担。
func TestAddTaskSubscriptionUncoveredLimitsRefund(t *testing.T) {
	plain := UserSubscription{
		UserId: 621, AmountTotal: 1000, AmountUsed: 1000, Status: "active",
		StartTime: time.Now().Unix(), EndTime: time.Now().Unix() + 3600,
	}
	require.NoError(t, DB.Create(&plain).Error)
	task := &Task{
		TaskID: "plain-submit-cap", UserId: plain.UserId, Quota: 200,
		PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: plain.Id},
	}
	insertTask(t, task)
	require.NoError(t, AddTaskSubscriptionUncovered(int64(task.ID), 100))

	require.NoError(t, task.RefundFunding(context.Background()))
	assert.EqualValues(t, 900, getSubscriptionResetSub(t, plain.Id).AmountUsed)
}
