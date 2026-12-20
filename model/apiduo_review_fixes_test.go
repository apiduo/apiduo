package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 正差额补扣必须检查两个窗口的限额：此前 Lua 直接加差额，图片数量变化或换贵渠道
// 触发补扣后可以超过 5h/周窗口继续提交。
func TestAdjustCodingPlanWindowUsageRejectsWindowOverflow(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(sub *UserSubscription, _ *SubscriptionPlan) {
		sub.CodingWindow5hQuota = 30
		sub.CodingWindowWeekQuota = 100
	})
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-limit", 20))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-other", 5))
	require.NoError(t, err)

	// 5h 窗口已用 25/30：+10 越界，必须拒绝且不留下任何改动。
	err = AdjustCodingPlanWindowUsage("req-limit", 10)
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)

	window, err := common.RDB.HGet(common.RDB.Context(), codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-limit")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 20, window, "超限时 Redis 窗口不得被修改")
	var reservation CodingPlanReservation
	require.NoError(t, DB.Where("request_id = ?", "req-limit").First(&reservation).Error)
	assert.EqualValues(t, 20, reservation.ReservedQuota)
	var record SubscriptionPreConsumeRecord
	require.NoError(t, DB.Where("request_id = ?", "req-limit").First(&record).Error)
	assert.EqualValues(t, 20, record.PreConsumed)

	// +5 正好填满 30，允许；预扣记录与 reservation 同步放大（孤儿回收按记录回冲）。
	require.NoError(t, AdjustCodingPlanWindowUsage("req-limit", 5))
	require.NoError(t, DB.Where("request_id = ?", "req-limit").First(&record).Error)
	assert.EqualValues(t, 25, record.PreConsumed)
	require.NoError(t, DB.Where("request_id = ?", "req-limit").First(&reservation).Error)
	assert.EqualValues(t, 25, reservation.ReservedQuota)
}

// 短窗成员已滚出但长窗成员仍在时，结算/补扣必须只调整长窗，而不是因短窗缺失就整体跳过。
func TestAdjustCodingPlanWindowUsageAdjustsLongWindowAfterShortExpired(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingWindowShortSeconds, s.CodingWindowLongSeconds = 60, 600
	})
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "req-cross", 20))
	require.NoError(t, err)
	ctx := common.RDB.Context()
	at := codingAdmissionRedisNowMs(t)/1000 - 90
	require.NoError(t, DB.Model(&CodingPlanReservation{}).Where("request_id = ?", "req-cross").Update("reserved_at", at).Error)
	require.NoError(t, RebuildCodingPlanGateState(fx.sub.Id))
	assertCodingPlanGateUsage(t, fx.sub.Id, 0, 20, 1)
	check := gateCheckProgress(t, fx.sub.Id)

	require.NoError(t, AdjustCodingPlanWindowUsage("req-cross", 5))
	assert.Equal(t, check.UpdatedAt, gateCheckProgress(t, fx.sub.Id).UpdatedAt)
	assertCodingPlanGateUsage(t, fx.sub.Id, 0, 25, 1)
	longUsed, err := common.RDB.HGet(ctx, codingPlanWindowLongQuotaKey(fx.sub.Id), codingGateMember("req-cross")).Int64()
	require.NoError(t, err)
	assert.EqualValues(t, 25, longUsed)
	_, err = common.RDB.HGet(ctx, codingPlanWindowShortQuotaKey(fx.sub.Id), codingGateMember("req-cross")).Result()
	assert.Error(t, err, "已过期的短窗成员不应被重建")
}

// 结算差额允许越过月额度上限记账（欠账）：否则 reservation 已置 settled 后这笔真实用量
// 会被月上限拒绝并永久少扣。
func TestCodingPlanSettlementAllowsMonthlyOverrun(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, nil)
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).Update("amount_total", 10).Error)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "overrun", 10))
	require.NoError(t, err)
	require.NoError(t, SettleCodingPlanReservation("overrun", 15))
	var reloaded UserSubscription
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 25, reloaded.AmountUsed)

	task := &Task{TaskID: "overrun", UserId: fx.sub.UserId, Quota: 25, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: fx.sub.Id, Execution: &TaskExecutionSnapshot{RequestID: "overrun"}}}
	insertTask(t, task)
	require.NoError(t, task.RefundFunding(t.Context()))
	require.NoError(t, DB.First(&reloaded, fx.sub.Id).Error)
	assert.EqualValues(t, 0, reloaded.AmountUsed)
}

// 对账列表支持按 id 游标轮转：避免最早的未支付订单永久占满候选导致后续订单饥饿。
func TestListPendingOfficialOrdersSupportAfterIDCursor(t *testing.T) {
	truncateTables(t)

	user := insertUserForPaymentGuardTest(t, 604, 0)
	a := createOfficialTestOrder(t, user.Id, "CUR-ALI-1", PaymentProviderAlipay, common.TopUpStatusPending)
	b := createOfficialTestOrder(t, user.Id, "CUR-WX-2", PaymentProviderWechatPay, common.TopUpStatusPending)
	c := createOfficialTestOrder(t, user.Id, "CUR-ALI-3", PaymentProviderAlipay, common.TopUpStatusPending)

	first, err := ListPendingOfficialTopUps(2)
	require.NoError(t, err)
	require.Len(t, first, 2)
	assert.Equal(t, a.Id, first[0].Id)
	assert.Equal(t, b.Id, first[1].Id)
	next, err := ListPendingOfficialTopUps(2, first[1].Id)
	require.NoError(t, err)
	require.Len(t, next, 1)
	assert.Equal(t, c.Id, next[0].Id)

	plan := insertSubscriptionPlanForPaymentGuardTest(t, 404)
	insertSubscriptionOrderForPaymentGuardTest(t, "SUB-CUR-1", user.Id, plan.Id, PaymentProviderAlipay)
	insertSubscriptionOrderForPaymentGuardTest(t, "SUB-CUR-2", user.Id, plan.Id, PaymentProviderWechatPay)
	var orders []SubscriptionOrder
	require.NoError(t, DB.Where("trade_no IN ?", []string{"SUB-CUR-1", "SUB-CUR-2"}).Order("id asc").Find(&orders).Error)
	require.Len(t, orders, 2)

	firstOrders, err := ListPendingOfficialSubscriptionOrders(1)
	require.NoError(t, err)
	require.Len(t, firstOrders, 1)
	assert.Equal(t, orders[0].Id, firstOrders[0].Id)
	nextOrders, err := ListPendingOfficialSubscriptionOrders(1, firstOrders[0].Id)
	require.NoError(t, err)
	require.Len(t, nextOrders, 1)
	assert.Equal(t, orders[1].Id, nextOrders[0].Id)
}
