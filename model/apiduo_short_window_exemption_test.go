package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func newEqualWindowFixture(t *testing.T, quota, total int64) codingAdmissionFixture {
	t.Helper()
	return seedCodingAdmissionFixture(t, func(s *UserSubscription, p *SubscriptionPlan) {
		s.CodingWindow5hQuota, p.CodingWindow5hQuota = quota, quota
		s.CodingWindowWeekQuota, p.CodingWindowWeekQuota = quota, quota
		s.AmountTotal, p.TotalAmount = total, total
		s.CodingConcurrencyLimit, p.CodingConcurrencyLimit = 64, 64
	})
}

func TestShortWindowExemptionEqualQuotasBypassesShortLimitAndReportsLongError(t *testing.T) {
	const winQuota = int64(2000)
	fx := newEqualWindowFixture(t, winQuota, 10000)
	fx.retriever.SetTime(time.Now())

	// 分散消费到 1800（< 长窗 2000），全部放行。
	amounts := []int64{600, 600, 600}
	for i, amt := range amounts {
		reqID := []string{"eq-a", "eq-b", "eq-c"}[i]
		_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, reqID, amt))
		require.NoError(t, err)
	}

	// 对比组：同额度的独立短窗（如改为 short=1000, long=2000）此时已 > 1000，会优先返回 5h 错误码。
	// 但在等额豁免下，继续加 250 到 2050（超过两窗共同的 2000），必须返回长窗错误码而非 5h 错误码。
	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "eq-overflow", 250))
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.CodeWeekWindowExhausted, 429)

	usage, err := GetCodingPlanGateUsage(fx.sub.Id, 18000, 604800)
	require.NoError(t, err)
	assert.EqualValues(t, 1800, usage.Window5hUsed, "short window usage is still tracked for display")
	assert.EqualValues(t, 1800, usage.WindowWeekUsed)
}

func TestShortWindowExemptionIndependentShortStillEnforcedAndRolling(t *testing.T) {
	// Lite 形态：短窗 1000 < 长窗 5000，独立短窗限制完整生效。
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, p *SubscriptionPlan) {
		s.CodingWindow5hQuota, p.CodingWindow5hQuota = 1000, 1000
		s.CodingWindowWeekQuota, p.CodingWindowWeekQuota = 5000, 5000
		s.AmountTotal, p.TotalAmount = 20000, 20000
		s.CodingConcurrencyLimit, p.CodingConcurrencyLimit = 64, 64
		s.CodingWindowShortSeconds = 18000 // 5h
		s.CodingWindowLongSeconds = 604800 // 7d
	})
	base := time.Now()
	fx.retriever.SetTime(base)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "ind-1", 800))
	require.NoError(t, err)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "ind-2", 250))
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)

	// 2 小时后第一笔（时刻 base）仍在 5h 窗内，仍会触发短窗限制。
	fx.retriever.SetTime(base.Add(2 * time.Hour))
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "ind-3", 250))
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)

	// 6 小时后（越过 5h 短窗，但在 7d 长窗内）老用量滚出短窗，放行成功。
	fx.retriever.SetTime(base.Add(6 * time.Hour))
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "ind-4", 250))
	require.NoError(t, err)
}

func TestShortWindowExemptionDynamicQuotaToggleTakesEffectImmediately(t *testing.T) {
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, p *SubscriptionPlan) {
		s.CodingWindow5hQuota, p.CodingWindow5hQuota = 1000, 1000
		s.CodingWindowWeekQuota, p.CodingWindowWeekQuota = 5000, 5000
		s.AmountTotal, p.TotalAmount = 20000, 20000
		s.CodingConcurrencyLimit, p.CodingConcurrencyLimit = 64, 64
	})
	base := time.Now()
	fx.retriever.SetTime(base)

	_, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "dyn-1", 900))
	require.NoError(t, err)

	// 运营把短窗改为与长窗相等（恢复豁免）：下一次立即放行，无需重建或清 Redis。
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).
		Update("coding_window_5h_quota", 5000).Error)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "dyn-2", 800))
	require.NoError(t, err)

	// 运营再把短窗调回独立限制（1000）：由于当前短窗占用已是 1700 > 1000，立即恢复拦截。
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).
		Update("coding_window_5h_quota", 1000).Error)
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "dyn-3", 1))
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
}

func TestShortWindowExemptionAppliesToAdjustmentAndReserveScriptPaths(t *testing.T) {
	// 先建 fixture（内部会 truncate 清表并初始化 Gate epoch），后续不再重复 truncate。
	fx := newEqualWindowFixture(t, 2000, 10000)

	// 1) 独立短窗 short=1000, long=2000：预留 900 后再预留 200 -> 5h 超限。
	nowSec := time.Now().Unix()
	sidInd := fxReserveSub(t, 1000, 2000)
	require.NoError(t, reserveCodingPlanWindows(sidInd, "scr-ind-1", 900, 1000, 2000, 18000, 604800))
	err := reserveCodingPlanWindows(sidInd, "scr-ind-2", 200, 1000, 2000, 18000, 604800)
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
	_ = nowSec

	// 2) 等额短窗 short=1000, long=1000：预留 900 后再预留 50（总 950 <= 1000）-> 放行；
	// 再加 100（总 1050 > 1000）-> 返回长窗错误码而非 5h。
	sidEq := fxReserveSub(t, 1000, 1000)
	require.NoError(t, reserveCodingPlanWindows(sidEq, "scr-eq-1", 900, 1000, 1000, 18000, 604800))
	require.NoError(t, reserveCodingPlanWindows(sidEq, "scr-eq-2", 50, 1000, 1000, 18000, 604800))
	err = reserveCodingPlanWindows(sidEq, "scr-eq-3", 100, 1000, 1000, 18000, 604800)
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.CodeWeekWindowExhausted, 429)

	// 3) 准入后追加预留（Adjust）在等额短窗下跨 5h 阈值由长窗把关：
	// short=long=2000，先预扣 1500，再追加 400 到 1900 放行；再追加 200 到 2100 报长窗超限。
	_, err = PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "adj-base", 1500))
	require.NoError(t, err)
	require.NoError(t, AdjustCodingPlanWindowUsage("adj-base", 400))
	err = AdjustCodingPlanWindowUsage("adj-base", 200)
	require.Error(t, err)
	assertCodingGateError(t, err, codingplan.CodeWeekWindowExhausted, 429)
}

func fxReserveSub(t *testing.T, shortQ, longQ int64) int {
	t.Helper()
	sub := UserSubscription{
		UserId: 501, PlanId: 1, Status: "active",
		StartTime: time.Now().Unix(), EndTime: time.Now().Add(30 * 24 * time.Hour).Unix(),
		AmountTotal: longQ * 10, CodingEnabled: true,
		CodingWindow5hQuota: shortQ, CodingWindowWeekQuota: longQ,
		CodingWindowShortSeconds: 18000, CodingWindowLongSeconds: 604800,
	}
	require.NoError(t, DB.Create(&sub).Error)
	return sub.Id
}
