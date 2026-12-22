package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// Coding Plan 预扣后的执行期心跳与已退款结算补偿。
//
// 孤儿 reservation 回收任务（service/apiduo_coding_plan_reaper.go）只回收超过 2 小时仍未开始执行的预扣；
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
	seatID, seatRequired := s.codingSeatId, s.codingSeatLease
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
				held, err := model.RenewCodingPlanExecutionLease(subscriptionId, seatID, requestId, seatRequired)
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

func (s *SubscriptionFunding) settleCodingPlanAdmission(delta int64) error {
	s.settlementStarted = true
	err := model.SettleCodingPlanReservation(s.requestId, delta)
	if err != nil {
		err = errors.Join(ErrSettlementPending, err)
	}
	if !errors.Is(err, model.ErrCodingPlanSettlementIntent) {
		if s.stopSettlementRetry != nil {
			s.stopSettlementRetry()
		}
		s.stopCodingPlanReservationHeartbeat()
		return err
	}
	if s.stopSettlementRetry != nil {
		return err
	}

	// Keep the heartbeat until the intent is durable. A caller retry joins the same worker.
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	s.stopSettlementRetry = func() {
		cancel()
		<-done
	}
	go func() {
		defer close(done)
		defer s.stopCodingPlanReservationHeartbeat()
		defer cancel()
		delay := 250 * time.Millisecond
		for range 15 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(delay):
			}
			if retryErr := model.SettleCodingPlanReservation(s.requestId, delta); retryErr == nil {
				return
			}
			delay = min(2*delay, 30*time.Second)
		}
		common.SysError(common.LogText("CRITICAL Coding Plan settlement retries exhausted request=%q delta=%d", s.requestId, delta))
	}()
	return err
}

func IsCodingPlanRequest(c *gin.Context) bool {
	_, ok := c.Get(model.CodingPlanTokenContextKey)
	return ok
}
