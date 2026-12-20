package model

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 终态差额结算同时调整月额度、Coding 窗口占用与 reservation.settled_quota，允许越过上限记账。
func TestCodingPlanTaskSettlementUpdatesWindowMonthlyAndReservation(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "task-req-1", 20))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("task-req-1", 0))

	ctx := common.RDB.Context()
	windowValue := func(key string) int64 {
		value, err := common.RDB.HGet(ctx, key, bucketForRequest(t, "task-req-1")).Int64()
		if err == redis.Nil {
			return 0
		}
		require.NoError(t, err)
		return value
	}

	// 成功任务实际费用高于预扣：+10 → 月额度 30、双窗 30、settled_quota 30。
	task := &Task{TaskID: "task-req-1", UserId: fx.sub.UserId, Quota: 20, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: fx.sub.Id, Execution: &TaskExecutionSnapshot{RequestID: "task-req-1"}}}
	insertTask(t, task)
	delta, err := task.SettleQuota(ctx, 30)
	require.NoError(t, err)
	assert.Equal(t, 10, delta)
	var sub UserSubscription
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 30, sub.AmountUsed)
	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "task-req-1").First(&reservation).Error)
	assert.EqualValues(t, 30, reservation.SettledQuota)
	assert.EqualValues(t, 30, windowValue(codingPlanWindowShortQuotaKey(fx.sub.Id)))
	assert.EqualValues(t, 30, windowValue(codingPlanWindowLongQuotaKey(fx.sub.Id)))
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 18000, 604800)
	require.NoError(t, err)
	assert.EqualValues(t, 30, usage.Window5hUsed)
	assert.EqualValues(t, 30, usage.WindowWeekUsed)

	// 部分退款：-5 → 月额度 25、双窗 25、settled_quota 25。
	delta, err = task.SettleQuota(ctx, 25)
	require.NoError(t, err)
	assert.Equal(t, -5, delta)
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 25, sub.AmountUsed)
	require.NoError(t, DB.Where("request_id = ?", "task-req-1").First(&reservation).Error)
	assert.EqualValues(t, 25, reservation.SettledQuota)
	assert.EqualValues(t, 25, windowValue(codingPlanWindowShortQuotaKey(fx.sub.Id)))

	// 超额退款按 reservation 实际余额封顶。
	require.NoError(t, DB.Model(task).Update("quota", 100).Error)
	delta, err = task.SettleQuota(ctx, 0)
	require.NoError(t, err)
	assert.Equal(t, -100, delta)
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 0, sub.AmountUsed)
	require.NoError(t, DB.Where("request_id = ?", "task-req-1").First(&reservation).Error)
	assert.EqualValues(t, 0, reservation.SettledQuota)
	_, err = common.RDB.HGet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "task-req-1")).Result()
	assert.Error(t, err, "窗口占用归零后成员必须移除")
	_, err = common.RDB.HGet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), bucketForRequest(t, "task-req-1")).Result()
	assert.Error(t, err)

	// 普通订阅走任务差额路径，不写 Coding 事件。
	plain := UserSubscription{UserId: 502, AmountTotal: 100, AmountUsed: 10, Status: "active", StartTime: time.Now().Unix(), EndTime: time.Now().Unix() + 3600}
	require.NoError(t, DB.Create(&plain).Error)
	ordinary := &Task{TaskID: "plain", UserId: plain.UserId, Quota: 10, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: plain.Id}}
	insertTask(t, ordinary)
	delta, err = ordinary.SettleQuota(ctx, 15)
	require.NoError(t, err)
	assert.Equal(t, 5, delta)
	assert.EqualValues(t, 15, getSubscriptionResetSub(t, plain.Id).AmountUsed)
	var count int64
	require.NoError(t, DB.Model(&CodingPlanUsageEvent{}).Where("user_subscription_id = ?", plain.Id).Count(&count).Error)
	assert.Zero(t, count)
}

// 异步任务失败退款：除了月额度回冲，同时释放 5h/周窗口占用并回退 reservation.settled_quota。
func TestRefundFundingReleasesCodingPlanTaskWindow(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "task-refund-1", 20))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("task-refund-1", 0))

	task := &Task{
		TaskID:     "task-refund-1",
		UserId:     fx.sub.UserId,
		Status:     TaskStatusInProgress,
		Quota:      20,
		SubmitTime: time.Now().Unix(),
	}
	task.PrivateData.BillingSource = "subscription"
	task.PrivateData.SubscriptionId = fx.sub.Id
	task.PrivateData.Execution = &TaskExecutionSnapshot{RequestID: "task-refund-1"}
	insertTask(t, task)
	require.NoError(t, MarkTaskPendingSettlement(task, 25))
	require.NoError(t, task.RefundFunding(context.Background()))
	pending, err := ListPendingTaskSettlements(50)
	require.NoError(t, err)
	assert.Empty(t, pending)

	var sub UserSubscription
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 0, sub.AmountUsed, "失败退款必须回冲月额度")
	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "task-refund-1").First(&reservation).Error)
	assert.EqualValues(t, 0, reservation.SettledQuota, "reservation.settled_quota 同步归零")
	ctx := common.RDB.Context()
	_, err = common.RDB.HGet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), bucketForRequest(t, "task-refund-1")).Result()
	assert.Error(t, err, "失败退款必须释放短窗占用")
	_, err = common.RDB.HGet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), bucketForRequest(t, "task-refund-1")).Result()
	assert.Error(t, err, "失败退款必须释放长窗占用")
	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 18000, 604800)
	require.NoError(t, err)
	assert.Zero(t, usage.Window5hUsed)
	assert.Zero(t, usage.WindowWeekUsed)

	// 幂等：重复调用不再二次回冲。
	require.NoError(t, task.RefundFunding(context.Background()))
	require.NoError(t, DB.First(&sub, fx.sub.Id).Error)
	assert.EqualValues(t, 0, sub.AmountUsed)
}

// 看板消耗按「消费 − 退款」取净额，补差日志不算新请求。
func TestGetCodingPlanUsageNetsTaskRefundsAndAdjustments(t *testing.T) {
	db := newCodingPlanUsageTestDB(t)
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	fixCodingPlanUsageNow(t, now)
	ts := now.Unix()

	logs := []Log{
		// 普通同步请求：30。
		{UserId: 1, CreatedAt: ts - 5, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "glm-5", Quota: 30, RequestId: "u-1"},
		// 失败任务：提交时记 100，随后退款 100 → 净 0，但仍算一次调用请求。
		{UserId: 1, CreatedAt: ts - 4, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "glm-5", Quota: 100, RequestId: "t-1"},
		{UserId: 1, CreatedAt: ts - 3, Type: LogTypeRefund, Group: CodingPlanLogGroup, ModelName: "glm-5", Quota: 100, RequestId: "t-1"},
		// 成功任务：预扣 60，结算补差 +40（带补差标记）→ 净 100，请求数仍只算 1 次。
		{UserId: 1, CreatedAt: ts - 2, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 60, RequestId: "t-2"},
		{UserId: 1, CreatedAt: ts - 1, Type: LogTypeConsume, Group: CodingPlanLogGroup, ModelName: "gpt-5.4", Quota: 40, RequestId: "t-2", CodingEventKind: 2, Other: `{"is_task":true,"task_billing_adjustment":true,"pre_consumed_quota":60,"actual_quota":100}`},
		// 其他分组/其他类型的日志仍不计入。
		{UserId: 1, CreatedAt: ts, Type: LogTypeConsume, Group: "default", ModelName: "gpt-5.4", Quota: 999, RequestId: "u-x"},
		{UserId: 1, CreatedAt: ts, Type: LogTypeRefund, Group: "default", ModelName: "gpt-5.4", Quota: 999, RequestId: "u-y"},
	}
	for i := range logs {
		require.NoError(t, db.Create(&logs[i]).Error)
	}

	usage, err := GetCodingPlanUsage(context.Background(), 1, 7, 0)
	require.NoError(t, err)
	assert.EqualValues(t, 3, usage.Summary.Requests, "补差日志不算新请求，失败任务仍算 1 次")
	assert.EqualValues(t, 130, usage.Summary.Consumed, "失败任务净 0 + 成功任务净 100 + 普通 30")
	assert.EqualValues(t, ts-2, usage.Recent[0].CreatedAt, "最近调用按时间倒序且不含补差/退款行")

	require.Len(t, usage.Recent, 3, "最近调用只列原始消费行（不含补差与退款行）")
	for _, row := range usage.Recent {
		assert.NotEmpty(t, row.Model)
	}
	require.Len(t, usage.Models, 2)
	assert.Equal(t, "gpt-5.4", usage.Models[0].Model, "模型按净消耗降序")
	assert.EqualValues(t, 1, usage.Models[0].Requests)
	assert.EqualValues(t, 100, usage.Models[0].Consumed)
	assert.EqualValues(t, 2, usage.Models[1].Requests, "glm-5：普通请求 + 失败任务（仍算一次请求）")
	assert.EqualValues(t, 30, usage.Models[1].Consumed, "失败任务退款后净消耗为 0")
}
