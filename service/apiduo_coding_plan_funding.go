package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// Coding Plan 预扣后的执行期心跳与已退款结算补偿。
//
// 孤儿 reservation 回收任务（service/apiduo_coding_plan_reaper.go）按 updated_at 超过 2 小时判定孤儿；
// 仍在执行的长请求靠这里的 5 分钟心跳刷新 updated_at，不会被提前退款。同一个心跳同时续租订阅级
// 并发租约（默认 15 分钟），避免长请求跑到一半槽位过期、并发上限被后续请求突破。
// 若 reservation 已被退款才进入结算（例如心跳未覆盖的极端情况），按「退款 + 结算补偿」补回本次
// 应扣的最终月额度。

var codingPlanReservationHeartbeatInterval = 5 * time.Minute

// 心跳最长维持 24 小时（5 分钟 × 288）；超时自停，避免结算长期失败时 goroutine 永久存活阻止孤儿回收。
const codingPlanReservationHeartbeatMaxTicks = 288

func (s *SubscriptionFunding) startCodingPlanReservationHeartbeat() {
	if s.heartbeatStop != nil {
		return
	}
	interval := codingPlanReservationHeartbeatInterval
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.heartbeatStop = func() {
		cancel()
		<-done
	}
	requestId := s.requestId
	subscriptionId := s.subscriptionId
	ticker := time.NewTicker(interval)
	go func() {
		defer close(done)
		defer ticker.Stop()
		ticks := 0
		leaseMissingLogged := false
		for ctx.Err() == nil {
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
				ticks++
				if ticks > codingPlanReservationHeartbeatMaxTicks {
					return
				}
				if err := model.TouchCodingPlanReservation(requestId); err != nil {
					common.SysLog(common.LogText("Coding Plan reservation heartbeat failed for request %s: %s", requestId, err.Error()))
				}
				held, err := model.RenewCodingPlanConcurrencyLease(subscriptionId, requestId)
				if err != nil {
					common.SysLog(common.LogText("Coding Plan concurrency lease heartbeat failed for request %s: %s", requestId, err.Error()))
				} else if !held && !leaseMissingLogged {
					// 已结算/退款或 Redis 状态丢失：租约不复活，只记一次日志。
					leaseMissingLogged = true
					common.SysLog(common.LogText("Coding Plan concurrency lease missing during heartbeat for request %s; it will not be re-acquired", requestId))
				}
			}
		}
	}()
}

func (s *SubscriptionFunding) stopCodingPlanReservationHeartbeat() {
	if s.heartbeatStop != nil {
		s.heartbeatStop()
	}
}

// finalizeCodingPlanAdmission 处理差额为零时的 reservation 结算。
func (s *SubscriptionFunding) finalizeCodingPlanAdmission() error {
	if !s.coding {
		return nil
	}
	return s.settleCodingPlanAdmission(0)
}

// settleCodingPlanAdmission 结算 Coding Plan 的 reservation 并同步月额度差额。
//
// 正常路径（reservation 仍 reserved）：结算 reservation 后把差额 delta 记到月额度。
// 已被退款路径（reservation refunded）：回收任务已回冲预扣额 preConsumed，本次只补记最终用量
// actualQuota = preConsumed + delta，合并成一次入账，避免负差额被余额下限吞掉。
func (s *SubscriptionFunding) settleCodingPlanAdmission(delta int64) error {
	// 先停心跳再进入结算：结算会释放并发租约，心跳不该再继续刷 updated_at / 续租。
	s.stopCodingPlanReservationHeartbeat()
	err := model.SettleCodingPlanReservation(s.requestId, delta)
	refunded := errors.Is(err, model.ErrCodingPlanReservationRefunded)
	if err != nil && !refunded {
		return err
	}
	monthlyDelta := delta
	if refunded {
		monthlyDelta = max(s.preConsumed+delta, 0)
	}
	if monthlyDelta != 0 {
		// 结算差额允许超过月额度上限（欠账），否则 reservation 已置 settled 后这笔
		// 真实用量会被月上限拒绝而永久少扣。
		if err := model.AdjustCodingPlanMonthlyUsed(s.subscriptionId, monthlyDelta); err != nil {
			return err
		}
	}
	if refunded {
		common.SysLog(common.LogText("Coding Plan reservation was refunded before settle for request %s; monthly quota compensated, window occupancy was released and is not restored", s.requestId))
	}
	return nil
}
