package service

import (
	"errors"
	"time"

	// APIDUO:coding-plan-admission:BEGIN
	"github.com/QuantumNous/new-api/common"
	// APIDUO:coding-plan-admission:END
	"github.com/QuantumNous/new-api/model"
)

// ---------------------------------------------------------------------------
// FundingSource — 资金来源接口（钱包 or 订阅）
// ---------------------------------------------------------------------------

// FundingSource 抽象了预扣费的资金来源。
type FundingSource interface {
	// Source 返回资金来源标识："wallet" 或 "subscription"
	Source() string
	// PreConsume 从该资金来源预扣 amount 额度
	PreConsume(amount int) error
	// Settle 根据差额调整资金来源（正数补扣，负数退还）
	Settle(delta int) error
	// Refund 退还所有预扣费
	Refund() error
}

// ---------------------------------------------------------------------------
// WalletFunding — 钱包资金来源实现
// ---------------------------------------------------------------------------

// ErrInsufficientWalletQuota 钱包原子预扣失败（余额不足），未发生任何扣减。
// BillingSession 据此映射为 ErrorCodeInsufficientUserQuota，
// 使 wallet_first 等计费偏好可以回退到订阅。
var ErrInsufficientWalletQuota = errors.New("wallet quota insufficient")

type WalletFunding struct {
	userId   int
	consumed int // 实际预扣的用户额度
}

func (w *WalletFunding) Source() string { return BillingSourceWallet }

func (w *WalletFunding) PreConsume(amount int) error {
	if amount <= 0 {
		return nil
	}
	reserved, err := model.TryReserveUserQuota(w.userId, amount)
	if err != nil {
		return err
	}
	if !reserved {
		return ErrInsufficientWalletQuota
	}
	// 发送前补扣会再次预扣，累加后退款才能退回全部预扣。
	w.consumed += amount
	return nil
}

func (w *WalletFunding) Settle(delta int) error {
	if delta == 0 {
		return nil
	}
	// APIDUO:billing-close:BEGIN
	if err := model.SettleWalletDelta(w.userId, -delta); err != nil {
		return err
	}
	// 负差额（退钱）可能把余额抬回提醒阈值，恢复标记以便下次跌破再次提醒。
	if delta < 0 {
		model.RearmWalletQuotaReminderIfRecovered(w.userId)
	}
	return nil
	// APIDUO:billing-close:END
}

func (w *WalletFunding) Refund() error {
	if w.consumed <= 0 {
		return nil
	}
	// IncreaseUserQuota 是 quota += N 的非幂等操作，不能重试，否则会多退额度。
	// 订阅的 RefundSubscriptionPreConsume 有 requestId 幂等保护所以可以重试。
	// APIDUO:billing-close:BEGIN
	if err := model.SettleWalletDelta(w.userId, w.consumed); err != nil {
		return err
	}
	// 预扣退款把余额加回，可能恢复到提醒阈值之上。
	model.RearmWalletQuotaReminderIfRecovered(w.userId)
	return nil
	// APIDUO:billing-close:END
}

// ---------------------------------------------------------------------------
// SubscriptionFunding — 订阅资金来源实现
// ---------------------------------------------------------------------------

type SubscriptionFunding struct {
	requestId      string
	userId         int
	modelName      string
	amount         int64 // 预扣的订阅额度（subConsume）
	subscriptionId int
	preConsumed    int64
	/* APIDUO:coding-plan-admission:BEGIN */
	// Coding Plan 令牌：预扣只作用于 boundSubscriptionId 指定的订阅，
	// 参与订阅级并发 + 5h/周窗口闸门（见 model.PreConsumeCodingPlanSubscription）。
	coding              bool
	free                bool
	boundSubscriptionId int
	tokenId             int
	codingSeatId        int
	codingSeatLease     bool
	heartbeatStop       func()
	settlementStarted   bool
	stopSettlementRetry func()
	/* APIDUO:coding-plan-admission:END */
	/* APIDUO:coding-plan-admission:BEGIN */
	// settledDelta 是本次结算实际生效的差额（普通订阅封顶后可能小于请求差额），
	// BillingSession 以它更新日志与剩余额度；Coding Plan 结算不封顶，等于结算差额。
	settledDelta int64
	/* APIDUO:coding-plan-admission:END */
	/* APIDUO:subscription-cap:BEGIN */
	// settledUncovered 是普通订阅结算封顶后未覆盖的差额（delta - applied）；
	// 任务提交路径把它写入任务账务快照，失败退款只退订阅实际承担的额度。
	settledUncovered int64
	/* APIDUO:subscription-cap:END */
	// 以下字段在 PreConsume 成功后填充，供 RelayInfo 同步使用
	AmountTotal     int64
	AmountUsedAfter int64
	PlanId          int
	PlanTitle       string
}

func (s *SubscriptionFunding) Source() string { return BillingSourceSubscription }

func (s *SubscriptionFunding) PreConsume(_ int) error {
	/* APIDUO:coding-plan-admission:BEGIN */
	if s.coding {
		admit := model.PreConsumeCodingPlanSubscription
		if s.free {
			admit = model.AdmitFreeCodingPlanRequest
		}
		res, err := admit(model.CodingPlanAdmissionRequest{
			ModelName:      s.modelName,
			RequestId:      s.requestId,
			UserId:         s.userId,
			SubscriptionId: s.boundSubscriptionId,
			TokenId:        s.tokenId,
			Amount:         s.amount,
		})
		if err != nil {
			return err
		}
		s.subscriptionId = res.UserSubscriptionId
		s.codingSeatId = res.CodingSeatId
		s.codingSeatLease = res.CodingSeatConcurrencyLease
		s.preConsumed = res.PreConsumed
		if err := model.BeginCodingPlanExecution(s.requestId); err != nil {
			// 尚未发送上游，立即回退本次准入，避免预扣与信用占用到孤儿回收。
			if refundErr := model.RefundCodingPlanSubscription(s.requestId); refundErr != nil {
				common.SysLog(common.LogText("Coding Plan execution marker rollback failed for request %s: %s", s.requestId, refundErr.Error()))
			}
			return err
		}
		s.startCodingPlanReservationHeartbeat()
		s.AmountTotal = res.AmountTotal
		s.AmountUsedAfter = res.AmountUsedAfter
		if planInfo, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId); err == nil && planInfo != nil {
			s.PlanId = planInfo.PlanId
			s.PlanTitle = planInfo.PlanTitle
		}
		return nil
	}
	/* APIDUO:coding-plan-admission:END */
	// amount 参数被忽略，使用内部 s.amount（已在构造时根据 preConsumedQuota 计算）
	res, err := model.PreConsumeUserSubscription(s.requestId, s.userId, s.modelName, 0, s.amount)
	if err != nil {
		return err
	}
	s.subscriptionId = res.UserSubscriptionId
	s.preConsumed = res.PreConsumed
	s.AmountTotal = res.AmountTotal
	s.AmountUsedAfter = res.AmountUsedAfter
	// 获取订阅计划信息
	if planInfo, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(res.UserSubscriptionId); err == nil && planInfo != nil {
		s.PlanId = planInfo.PlanId
		s.PlanTitle = planInfo.PlanTitle
	}
	return nil
}

func (s *SubscriptionFunding) Settle(delta int) error {
	if delta == 0 {
		s.settledDelta = 0
		return nil
	}
	/* APIDUO:coding-plan-admission:BEGIN */
	if s.coding {
		if err := s.settleCodingPlanAdmission(int64(delta)); err != nil {
			return err
		}
		// Coding Plan 以 reservation 账本结算，不套用普通订阅的封顶；
		// 实际生效差额即本次结算差额，供 BillingSession 写日志。
		s.settledDelta = int64(delta)
		// APIDUO:subscription-cap:BEGIN
		s.settledUncovered = 0
		// APIDUO:subscription-cap:END
		return nil
	}
	/* APIDUO:coding-plan-admission:END */
	applied, err := model.SettleUserSubscriptionDelta(s.subscriptionId, int64(delta))
	if err != nil {
		return err
	}
	s.settledDelta = applied
	// APIDUO:subscription-cap:BEGIN
	// 正差额被封顶时记录未覆盖部分，任务提交路径据此让失败退款只退实际承担额。
	if int64(delta) > applied {
		s.settledUncovered = int64(delta) - applied
	} else {
		s.settledUncovered = 0
	}
	// APIDUO:subscription-cap:END
	return nil
}

func (s *SubscriptionFunding) Refund() error {
	// APIDUO:subscription-refund:BEGIN
	return s.refundReserved(0)
}

func (s *SubscriptionFunding) refundReserved(extra int) error {
	// APIDUO:subscription-refund:END
	// APIDUO:coding-plan-admission:BEGIN
	if !s.coding && s.preConsumed <= 0 {
		return nil
	}
	// APIDUO:coding-plan-admission:END
	/* APIDUO:coding-plan-admission:BEGIN */
	if s.coding {
		s.stopCodingPlanReservationHeartbeat()
		return refundWithRetry(func() error {
			return model.RefundCodingPlanSubscription(s.requestId)
		})
	}
	/* APIDUO:coding-plan-admission:END */
	return refundWithRetry(func() error {
		// APIDUO:subscription-refund:BEGIN
		return model.RefundSubscriptionReservation(s.requestId, int64(extra))
		// APIDUO:subscription-refund:END
	})
}

// refundWithRetry 尝试多次执行退款操作以提高成功率，只能用于基于事务的退款函数！！！！！！
// try to refund with retries, only for refund functions based on transactions!!!
func refundWithRetry(fn func() error) error {
	if fn == nil {
		return nil
	}
	const maxAttempts = 3
	var lastErr error
	for i := range maxAttempts {
		if err := fn(); err == nil {
			return nil
		} else {
			lastErr = err
			// APIDUO:subscription-refund:BEGIN
			if errors.Is(err, model.ErrQuotaCommitUnknown) {
				break
			}
			// APIDUO:subscription-refund:END
		}
		if i < maxAttempts-1 {
			time.Sleep(time.Duration(200*(i+1)) * time.Millisecond)
		}
	}
	return lastErr
}
