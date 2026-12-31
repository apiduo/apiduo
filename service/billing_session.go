/* APIDUO:legacy-unmarked:BEGIN */
package service

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	// APIDUO:ws-supplement:BEGIN
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	// APIDUO:ws-supplement:END
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
)

// ---------------------------------------------------------------------------
// BillingSession — 统一计费会话
// ---------------------------------------------------------------------------

// BillingSession 封装单次请求的预扣费/结算/退款生命周期。
// 实现 relaycommon.BillingSettler 接口。
type BillingSession struct {
	// APIDUO:ws-supplement:BEGIN
	socket            *wsmanager.Session
	socketRequest     string
	reserveUnresolved bool
	preConsumeTarget  int
	// APIDUO:ws-supplement:END
	relayInfo        *relaycommon.RelayInfo
	funding          FundingSource
	preConsumedQuota int    // 实际预扣额度（信任用户可能为 0）
	tokenConsumed    int    // 令牌额度实际扣减量
	extraReserved    int    // 发送前补充预扣的额度（订阅退款时需要单独回滚）
	trusted          bool   // 是否命中信任额度旁路
	fundingSettled   bool   // funding.Settle 已成功，资金来源已提交
	settled          bool   // Settle 全部完成（资金 + 令牌）
	refunded         bool   // Refund 已调用
	lang             string // 请求声明的语言，为空表示未声明
	mu               sync.Mutex
}

// Settle 根据实际消耗额度进行结算。
// 资金来源和令牌额度分两步提交：若资金来源已提交但令牌调整失败，
// 会标记 fundingSettled 防止 Refund 对已提交的资金来源执行退款。
func (s *BillingSession) Settle(actualQuota int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// APIDUO:ws-supplement:BEGIN
	if s.reserveUnresolved {
		return model.ErrQuotaCommitUnknown
	}
	if s.refunded {
		return ErrBillingSessionRefunded
	}
	if s.tokenConsumed > s.preConsumedQuota {
		return s.settleWithTokenHold(actualQuota)
	}
	// APIDUO:ws-supplement:END
	if s.settled {
		return nil
	}
	delta := actualQuota - s.preConsumedQuota
	if delta == 0 {
		/* APIDUO:coding-plan-admission:BEGIN */
		// Coding 预扣在 delta==0 时也要把 reservation 置 settled 并释放并发租约；
		// 失败时返回错误且不置 fundingSettled/settled，保留重试结算的机会，避免租约与 reservation 泄漏。
		if sub, ok := s.funding.(*SubscriptionFunding); ok && sub.coding && !s.fundingSettled {
			if err := sub.finalizeCodingPlanAdmission(); err != nil {
				common.SysLog(common.LogText("error finalizing coding plan admission for request %s: %s", sub.requestId, err.Error()))
				return err
			}
			s.fundingSettled = true
		}
		/* APIDUO:coding-plan-admission:END */
		// APIDUO:subscription-settle-snapshot:BEGIN
		if sub, ok := s.funding.(*SubscriptionFunding); ok && !sub.coding {
			if used, ok := model.SubscriptionAmountUsedSnapshot(sub.subscriptionId); ok {
				s.relayInfo.SubscriptionSettledUsed, s.relayInfo.SubscriptionSettledUsedKnown = used, true
			}
		}
		// APIDUO:subscription-settle-snapshot:END
		s.settled = true
		return nil
	}
	// 1) 调整资金来源（仅在尚未提交时执行，防止重复调用）
	if !s.fundingSettled {
		if err := s.funding.Settle(delta); err != nil {
			// APIDUO:settlement-proof:BEGIN
			s.failedSettlement(actualQuota, false, err)
			if s.reserveUnresolved {
				return errors.Join(ErrSettlementPending, err)
			}
			// APIDUO:settlement-proof:END
			return err
		}
		s.fundingSettled = true
	}
	// 2) 调整令牌额度
	var tokenErr error
	if !s.relayInfo.IsPlayground {
		// APIDUO:billing-close:BEGIN
		tokenErr = model.SettleTokenDelta(s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.TokenKey, -delta)
		// APIDUO:billing-close:END
		if tokenErr != nil {
			// APIDUO:settlement-proof:BEGIN
			s.failedSettlement(actualQuota, true, tokenErr)
			if s.reserveUnresolved {
				tokenErr = errors.Join(ErrSettlementPending, tokenErr)
			}
			// APIDUO:settlement-proof:END
			// 资金来源已提交，令牌调整失败只能记录日志；标记 settled 防止 Refund 误退资金
			common.SysLog(common.LogText("error adjusting token quota after funding settled (userId=%d, tokenId=%d, delta=%d): %s",
				s.relayInfo.UserId, s.relayInfo.TokenId, delta, tokenErr.Error()))
		}
	}
	// 3) 更新 relayInfo 上的订阅 PostDelta（用于日志），按实际生效的差额计
	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		s.relayInfo.SubscriptionPostDelta += sub.settledDelta
		// APIDUO:subscription-cap:BEGIN
		s.relayInfo.SubscriptionSettledUncovered += sub.settledUncovered
		// APIDUO:subscription-cap:END
		// APIDUO:subscription-settle-snapshot:BEGIN
		if !sub.coding {
			if used, ok := model.SubscriptionAmountUsedSnapshot(sub.subscriptionId); ok {
				s.relayInfo.SubscriptionSettledUsed, s.relayInfo.SubscriptionSettledUsedKnown = used, true
			}
		}
		// APIDUO:subscription-settle-snapshot:END
	}
	s.settled = true
	return tokenErr
}

// SettlementCommitted reports whether the funding source has already been
// charged, even if a later token-quota adjustment failed. A false result means
// the pre-consumption is still refundable and must not be accounted as usage.
func (s *BillingSession) SettlementCommitted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.fundingSettled || s.settled
}

// Refund 退还所有预扣费，幂等安全，异步执行。
func (s *BillingSession) Refund(c *gin.Context) {
	// APIDUO:refund-handoff:BEGIN
	session := socketBilling(c)
	if err := s.refund(c, session != nil, nil); err == nil && session != nil {
		session.Refunded(c.GetString(common.RequestIdKey))
	}
}

func (s *BillingSession) SubmissionReservation() (int, int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.preConsumedQuota, s.tokenConsumed
}

func (s *BillingSession) RefundAndWait(c *gin.Context, decision *model.SubmissionDecision) error {
	return s.refund(c, true, decision)
}

func (s *BillingSession) refund(c *gin.Context, wait bool, decision *model.SubmissionDecision) error {
	// APIDUO:refund-handoff:END
	s.mu.Lock()
	// APIDUO:settlement-proof:BEGIN
	if s.reserveUnresolved {
		s.mu.Unlock()
		return model.ErrQuotaCommitUnknown
	}
	// APIDUO:settlement-proof:END
	if s.settled || s.refunded || !s.needsRefundLocked() {
		s.mu.Unlock()
		// APIDUO:refund-handoff:BEGIN
		return nil
		// APIDUO:refund-handoff:END
	}
	s.refunded = true
	s.mu.Unlock()

	logger.LogInfo(c, common.LogText("user %d request failed, refunding the pre-consumed quota (token_quota=%s, funding=%s)",
		s.relayInfo.UserId,
		logger.FormatQuota(s.tokenConsumed),
		s.funding.Source(),
	))

	// 复制需要的值到闭包中
	// APIDUO:billing-close:BEGIN
	userID := s.relayInfo.UserId
	// APIDUO:billing-close:END
	tokenId := s.relayInfo.TokenId
	tokenKey := s.relayInfo.TokenKey
	isPlayground := s.relayInfo.IsPlayground
	tokenConsumed := s.tokenConsumed
	extraReserved := s.extraReserved
	// APIDUO:subscription-refund:BEGIN
	refundInfo := s.billingEvidence("refund", 0, -s.preConsumedQuota)
	socket, requestID := s.socket, s.socketRequest
	if socket != nil {
		socket.Attempt(requestID, "refund", -s.preConsumedQuota)
	}
	// APIDUO:subscription-refund:END
	funding := s.funding

	// APIDUO:refund-handoff:BEGIN
	run := func() error {
		var failure error
		// APIDUO:refund-handoff:END
		// 1) 退还资金来源
		// APIDUO:subscription-refund:BEGIN
		var fundingErr error
		if sub, ok := funding.(*SubscriptionFunding); ok {
			fundingErr = sub.refundReserved(extraReserved)
		} else {
			fundingErr = funding.Refund()
		}
		if err := fundingErr; err != nil {
			// APIDUO:subscription-refund:END
			// APIDUO:refund-handoff:BEGIN
			failure = errors.Join(failure, err)
			// APIDUO:refund-handoff:END
			common.SysLog(common.LogText("error refunding billing source: %s", err.Error()))
		}
		// APIDUO:coding-plan-admission:BEGIN
		// 普通订阅补扣与初始预扣在同一事务退回。
		// APIDUO:refund-handoff:BEGIN
		refundInfo.LogState = "not_required"
		// APIDUO:refund-handoff:END
		// APIDUO:coding-plan-admission:END
		// APIDUO:refund-handoff:BEGIN
		if decision != nil {
			if failure == nil {
				failure = decision.ConfirmFunding()
			} else {
				decision.Checkpoint("funding_unconfirmed")
			}
		}
		var tokenErr error
		// APIDUO:refund-handoff:END
		// 2) 退还令牌额度
		if tokenConsumed > 0 && !isPlayground {
			// APIDUO:billing-close:BEGIN
			if err := model.SettleTokenDelta(userID, tokenId, tokenKey, tokenConsumed); err != nil {
				// APIDUO:billing-close:END
				// APIDUO:refund-handoff:BEGIN
				tokenErr = err
				failure = errors.Join(failure, err)
				// APIDUO:refund-handoff:END
				common.SysLog(common.LogText("error refunding token quota: %s", err.Error()))
			}
		}
		// APIDUO:refund-handoff:BEGIN
		if decision != nil {
			if tokenErr == nil {
				failure = errors.Join(failure, decision.ConfirmToken())
			} else {
				decision.Checkpoint("token_unconfirmed")
			}
		}
		if decision == nil && (socket != nil || failure != nil) {
			info := &relaycommon.RelayInfo{UserId: userID, TokenId: tokenId, IsPlayground: isPlayground, BillingSource: funding.Source()}
			out, confirmErr := confirmCharge(info, fundingErr == nil, tokenErr == nil, failure)
			failure = confirmErr
			if failure != nil {
				if fundingErr != nil && tokenErr != nil {
					out.Token = "unknown"
				}
				if socket != nil {
					socket.RecordOutcome(requestID, out, failure)
					socket.ReportRequest(requestID, model.RecordWebSocketGap)
				} else {
					refundInfo.SetOutcome(out)
					// 双腿预扣可能不同（如钱包信任预扣 0、令牌持有保证金），退款净变化分别记录（负号表示返还）。
					refundInfo.FundingAttempt = -s.preConsumedQuota
					if out.Token != "not_attempted" {
						refundInfo.TokenAttempt = -tokenConsumed
					} else {
						refundInfo.TokenAttempt = 0
					}
					model.RecordBillingGap(refundInfo)
				}
			}
		}
		return failure
	}
	if wait {
		return run()
	}
	gopool.Go(func() { _ = run() })
	return nil
	// APIDUO:refund-handoff:END
}

// NeedsRefund 返回是否存在需要退还的预扣状态。
func (s *BillingSession) NeedsRefund() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.needsRefundLocked()
}

func (s *BillingSession) needsRefundLocked() bool {
	// APIDUO:ws-supplement:BEGIN
	if s.reserveUnresolved {
		return false
	}
	// APIDUO:ws-supplement:END
	if s.settled || s.refunded || s.fundingSettled {
		// fundingSettled 时资金来源已提交结算，不能再退预扣费
		return false
	}
	// APIDUO:coding-plan-admission:BEGIN
	if sub, ok := s.funding.(*SubscriptionFunding); ok && sub.settlementStarted {
		return false
	}
	// APIDUO:coding-plan-admission:END
	if s.tokenConsumed > 0 {
		return true
	}
	// 订阅可能在 tokenConsumed=0 时仍预扣了额度
	// APIDUO:coding-plan-admission:BEGIN
	if sub, ok := s.funding.(*SubscriptionFunding); ok && (sub.preConsumed > 0 || sub.coding) {
		// APIDUO:coding-plan-admission:END
		return true
	}
	return false
}

// GetPreConsumedQuota 返回实际预扣的额度。
func (s *BillingSession) GetPreConsumedQuota() int {
	return s.preConsumedQuota
}

func (s *BillingSession) Reserve(targetQuota int) error {
	return s.reserve(targetQuota, false)
}

// ReserveBeforeSubmit 在发起上游请求前补扣，钱包余额必须覆盖差额。
func (s *BillingSession) ReserveBeforeSubmit(targetQuota int) error {
	return s.reserve(targetQuota, true)
}

func (s *BillingSession) reserve(targetQuota int, requireAvailableQuota bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	// APIDUO:ws-supplement:BEGIN
	if s.reserveUnresolved {
		return model.ErrQuotaCommitUnknown
	}
	// APIDUO:ws-supplement:END

	if s.relayInfo != nil {
		_, imageRequest := s.relayInfo.Request.(*dto.ImageRequest)
		requireAvailableQuota = requireAvailableQuota || imageRequest || s.relayInfo.ImageRequestCount > 0
	}
	if s.settled || s.refunded {
		return nil
	}
	if s.trusted && !requireAvailableQuota {
		if s.tokenOutputHoldNeeded() {
			return s.reserveTrustedTokenOnly(nil, targetQuota)
		}
		return nil
	}
	if targetQuota <= s.preConsumedQuota {
		return nil
	}

	delta := targetQuota - s.preConsumedQuota
	if delta <= 0 {
		return nil
	}

	// APIDUO:ws-supplement:BEGIN
	record := func(funding, token, compensation string, uncertain bool) {
		s.reserveUnresolved = uncertain
		if s.socket == nil {
			if uncertain {
				evidence := s.billingEvidence("supplement", targetQuota, delta)
				evidence.SetSupplement(delta, s.preConsumedQuota, s.tokenConsumed, funding, token, compensation, true)
				model.RecordBillingGap(evidence)
			}
			return
		}
		s.socket.Reserved(s.socketRequest, s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.SubscriptionId, s.preConsumedQuota, s.funding.Source())
		s.socket.Supplement(s.socketRequest, delta, s.preConsumedQuota, s.tokenConsumed, funding, token, compensation, uncertain)
	}
	record("pending", "not_attempted", "none", false)
	if err := s.reserveFunding(delta, requireAvailableQuota); err != nil {
		if model.RecordPriorQuotaGap(err, s.relayInfo.UserId, s.socketRequest) {
			record("not_attempted", "not_attempted", "none", false)
			return err
		}
		if errors.Is(err, model.ErrQuotaCommitUnknown) {
			record("unknown", "not_attempted", "none", true)
			return model.ErrQuotaCommitUnknown
		} else {
			record("rejected", "not_attempted", "none", false)
		}
		return err
	}
	record("confirmed", "pending", "none", false)
	if err := s.reserveToken(delta); err != nil {
		token := "rejected"
		if model.RecordPriorQuotaGap(err, s.relayInfo.UserId, s.socketRequest) {
			token = "not_attempted"
		} else if errors.Is(err, model.ErrQuotaCommitUnknown) {
			token = "unknown"
		}
		record("confirmed", token, "pending", false)
		if rollbackErr := s.rollbackFundingReserve(delta); rollbackErr != nil {
			status := "failed"
			if errors.Is(rollbackErr, model.ErrQuotaCommitUnknown) {
				status = "unknown"
			}
			record("confirmed", token, status, true)
			return errors.Join(model.ErrQuotaCommitUnknown, rollbackErr)
		}
		record("confirmed", token, "confirmed", token == "unknown")
		if s.reserveUnresolved {
			return model.ErrQuotaCommitUnknown
		}
		return err
	}
	record("confirmed", "confirmed", "none", false)
	// APIDUO:ws-supplement:END
	s.preConsumedQuota += delta
	s.tokenConsumed += delta
	s.extraReserved += delta
	if requireAvailableQuota {
		s.trusted = false
	}
	s.syncRelayInfo()
	return nil
}

// ---------------------------------------------------------------------------
// PreConsume — 统一预扣费入口（含信任额度旁路）
// ---------------------------------------------------------------------------

// preConsume 执行预扣费：信任检查 -> 令牌预扣 -> 资金来源预扣。
// 任一步骤失败时原子回滚已完成的步骤。
func (s *BillingSession) preConsume(c *gin.Context, quota int) *types.NewAPIError {
	effectiveQuota := quota

	// ---- 信任额度旁路 ----
	if s.shouldTrust(c) {
		s.trusted = true
		effectiveQuota = 0
		logger.LogInfo(c, common.LogText("user %d has enough quota, trusted without pre-consume (funding=%s)", s.relayInfo.UserId, s.funding.Source()))
	} else if effectiveQuota > 0 {
		logger.LogInfo(c, common.LogText("user %d needs pre-consume %s (funding=%s)", s.relayInfo.UserId, logger.FormatQuota(effectiveQuota), s.funding.Source()))
	}

	// APIDUO:ws-reserve:BEGIN
	ws := socketBilling(c)
	if c != nil {
		s.socketRequest = c.GetString(common.RequestIdKey)
	}
	if s.socketRequest == "" {
		s.socketRequest = s.relayInfo.RequestId
	}
	if ws != nil {
		s.socket = ws
	}
	id := ""
	tracked := ws != nil && effectiveQuota > 0
	tokenState := "not_attempted"
	if tracked {
		id = c.GetString(common.RequestIdKey)
		ws.Reserved(id, s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.SubscriptionId, 0, s.funding.Source())
		ws.ReservationStep(id, "not_attempted", "pending", effectiveQuota, false)
	}
	// ---- 1) 预扣令牌额度 ----
	tokenBaseQuota := s.tokenLegBaseQuota(quota, effectiveQuota)
	if tokenBaseQuota > 0 || s.tokenOutputHoldNeeded() {
		if err := s.preConsumeTokenLegWithHold(c, tokenBaseQuota); err != nil {
			// APIDUO:ws-reserve:END
			// APIDUO:ws-reserve:BEGIN
			tokenAttempt := s.preConsumeTarget
			if tokenAttempt <= 0 {
				tokenAttempt = tokenBaseQuota
			}
			if model.RecordPriorQuotaGap(err, s.relayInfo.UserId, s.socketRequest) {
				if tracked {
					ws.ReservationRejected(id)
				}
				return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			if errors.Is(err, model.ErrQuotaCommitUnknown) {
				s.reserveUnresolved = true
				s.relayInfo.Billing = s
			}
			if !tracked && errors.Is(err, model.ErrQuotaCommitUnknown) {
				// 保持 attempted 字段为原 effectiveQuota 口径不变（兼容既有 gap 断言），
				// 单独在 TokenAttempt 中记录完整令牌保证金目标 tokenAttempt。
				evidence := s.billingEvidence("reservation", effectiveQuota, effectiveQuota)
				evidence.Funding, evidence.Token = "not_attempted", "unknown"
				evidence.FundingAttempt = 0
				evidence.TokenAttempt = tokenAttempt
				model.RecordBillingGap(evidence)
			}
			if tracked {
				if errors.Is(err, model.ErrQuotaCommitUnknown) {
					ws.ReservationStep(id, "not_attempted", "unknown", tokenAttempt, true)
					ws.ReportRequest(id, model.RecordWebSocketGap)
				} else {
					ws.ReservationRejected(id)
				}
			}
			// APIDUO:ws-reserve:END
			return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		// APIDUO:ws-reserve:BEGIN
		s.tokenConsumed = s.preConsumeTarget
		if tracked {
			if !s.relayInfo.IsPlayground && s.relayInfo.TokenId > 0 {
				tokenState = "reserved"
			}
			ws.ReservationStep(id, "pending", tokenState, effectiveQuota, false)
		}
		// APIDUO:ws-reserve:END
	}

	// ---- 2) 预扣资金来源 ----
	if err := s.funding.PreConsume(effectiveQuota); err != nil {
		// APIDUO:ws-reserve:BEGIN
		var compensationErr error
		// APIDUO:ws-reserve:END
		// 预扣费失败，回滚令牌额度
		if s.tokenConsumed > 0 && !s.relayInfo.IsPlayground {
			// APIDUO:ws-reserve:BEGIN
			rollbackErr := model.SettleTokenDelta(s.relayInfo.UserId, s.relayInfo.TokenId, s.relayInfo.TokenKey, s.tokenConsumed)
			if (tracked || errors.Is(err, model.ErrQuotaCommitUnknown)) && rollbackErr == nil && s.relayInfo.TokenId > 0 {
				rollbackErr = model.FlushSubmissionToken(s.relayInfo.TokenId)
				tokenState = "compensated"
			}
			if rollbackErr != nil {
				compensationErr = rollbackErr
				tokenState = "compensation_unknown"
				// APIDUO:ws-reserve:END
				common.SysLog(common.LogText("error rolling back token quota (userId=%d, tokenId=%d, amount=%d, fundingErr=%s): %s",
					s.relayInfo.UserId, s.relayInfo.TokenId, s.tokenConsumed, err.Error(), rollbackErr.Error()))
			}
			s.tokenConsumed = 0
		}
		// APIDUO:ws-reserve:BEGIN
		prior := model.RecordPriorQuotaGap(err, s.relayInfo.UserId, s.socketRequest)
		if prior && compensationErr == nil {
			if tracked {
				ws.ReservationRejected(id)
			}
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		if compensationErr != nil || errors.Is(err, model.ErrQuotaCommitUnknown) {
			s.reserveUnresolved = true
			s.relayInfo.Billing = s
		}
		if !tracked && s.reserveUnresolved {
			evidence := s.billingEvidence("reservation", effectiveQuota, effectiveQuota)
			evidence.Funding, evidence.Token = "rejected", tokenState
			if prior {
				evidence.Funding = "not_attempted"
			} else if errors.Is(err, model.ErrQuotaCommitUnknown) {
				evidence.Funding = "unknown"
			}
			model.RecordBillingGap(evidence)
			return types.NewError(model.ErrQuotaCommitUnknown, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		if tracked {
			if compensationErr != nil || errors.Is(err, model.ErrQuotaCommitUnknown) {
				funding := "rejected"
				if prior {
					funding = "not_attempted"
				} else if errors.Is(err, model.ErrQuotaCommitUnknown) {
					funding = "unknown"
				}
				ws.ReservationStep(id, funding, tokenState, effectiveQuota, true)
				ws.ReportRequest(id, model.RecordWebSocketGap)
				return types.NewError(errors.Join(model.ErrQuotaCommitUnknown, err, compensationErr), types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			ws.ReservationRejected(id)
		}
		// APIDUO:ws-reserve:END
		// TODO: model 层应定义哨兵错误（如 ErrNoActiveSubscription），用 errors.Is 替代字符串匹配
		/* APIDUO:coding-plan-admission:BEGIN */
		if errors.Is(err, ErrInsufficientWalletQuota) {
			userQuota, quotaErr := model.GetUserQuota(s.relayInfo.UserId, false)
			if quotaErr != nil {
				userQuota = 0
			}
			return types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog(), quotaTopUp(userQuota))
		}

		// 准入拒绝沿用闸门的错误码和 HTTP 状态，包括 Team 令牌无效时的 401。
		var codingGateErr *model.CodingPlanGateError
		if errors.As(err, &codingGateErr) {
			return codingPlanGateAPIError(codingGateErr)
		}
		errMsg := err.Error()
		if strings.Contains(errMsg, "no active subscription") || strings.Contains(errMsg, "subscription quota insufficient") {
			return types.NewErrorWithStatusCode(errors.New(i18n.T(c, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": errMsg})), types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog(), quotaTopUp(0))
		}
		/* APIDUO:coding-plan-admission:END */
		return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}

	/* APIDUO:coding-plan-seat-context:BEGIN */
	// 消费日志使用预扣提交的席位快照。
	if sf, ok := s.funding.(*SubscriptionFunding); ok && sf.coding {
		c.Set(model.CodingPlanSeatContextKey, sf.codingSeatId)
		effectiveQuota = int(sf.preConsumed)
	}
	/* APIDUO:coding-plan-seat-context:END */
	s.preConsumedQuota = effectiveQuota
	// APIDUO:ws-reserve:BEGIN
	if tracked {
		ws.ReservationStep(id, "pending", tokenState, effectiveQuota, false)
	}
	// APIDUO:ws-reserve:END

	// ---- 同步 RelayInfo 兼容字段 ----
	s.syncRelayInfo()

	return nil
}

func (s *BillingSession) reserveFunding(delta int, requireAvailableQuota bool) error {
	switch funding := s.funding.(type) {
	case *WalletFunding:
		if requireAvailableQuota {
			// Image quantities and task retry prices are known before
			// submission. Reserve atomically instead of admitting wallet debt.
			if err := funding.PreConsume(delta); err != nil {
				if errors.Is(err, ErrInsufficientWalletQuota) {
					return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
				}
				return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
			}
			return nil
		}
		// 与结算补扣（SettleBilling 正差额 → WalletFunding.Settle）语义一致：
		// 全额无条件扣减，余额不足的部分记为欠费（余额可为负），不中断请求，
		// 保证日志记录的预扣额度与用户余额的实际变动始终对账一致。
		// DecreaseUserQuota 仅在数据库错误时失败。
		if err := model.DecreaseUserQuota(funding.userId, delta, false); err != nil {
			return types.NewError(err, types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
		}
		funding.consumed += delta
		return nil
	case *SubscriptionFunding:
		// APIDUO:coding-plan-admission:BEGIN
		if funding.coding {
			if funding.settlementStarted {
				return errors.New("Coding Plan settlement already started")
			}
			if err := model.AdjustCodingPlanWindowUsage(funding.requestId, int64(delta)); err != nil {
				var codingGateErr *model.CodingPlanGateError
				if errors.As(err, &codingGateErr) {
					return codingPlanGateAPIError(codingGateErr)
				}
				return types.NewErrorWithStatusCode(
					errors.New(i18n.Translate(s.lang, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": err.Error()})),
					types.ErrorCodeInsufficientUserQuota,
					http.StatusForbidden,
					types.ErrOptionWithSkipRetry(),
					types.ErrOptionWithNoRecordErrorLog(),
				)
			}
			return nil
		}

		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, int64(delta)); err != nil {
			if errors.Is(err, model.ErrQuotaCommitUnknown) {
				return err
			}
			return types.NewErrorWithStatusCode(
				errors.New(i18n.Translate(s.lang, i18n.MsgQuotaSubscriptionInsufficient, map[string]any{"Error": err.Error()})),
				types.ErrorCodeInsufficientUserQuota,
				http.StatusForbidden,
				types.ErrOptionWithSkipRetry(),
				types.ErrOptionWithNoRecordErrorLog(),
			)
		}
		// APIDUO:coding-plan-admission:END
		return nil
	default:
		return types.NewError(fmt.Errorf("unsupported funding source: %s", s.funding.Source()), types.ErrorCodeUpdateDataError, types.ErrOptionWithSkipRetry())
	}
}

// APIDUO:ws-supplement:BEGIN
func (s *BillingSession) rollbackFundingReserve(delta int) error {
	// APIDUO:ws-supplement:END
	switch funding := s.funding.(type) {
	case *WalletFunding:
		// APIDUO:ws-supplement:BEGIN
		if err := model.SettleWalletDelta(funding.userId, delta); err != nil {
			// APIDUO:ws-supplement:END
			common.SysLog(common.LogText("error rolling back wallet funding reserve: %s", err.Error()))
			// APIDUO:ws-supplement:BEGIN
			return err
			// APIDUO:ws-supplement:END
		} else {
			funding.consumed -= delta
			// APIDUO:wallet-reminder-rearm:BEGIN
			// 补扣回滚把额度加回钱包，同样可能恢复低余额提醒阈值。
			model.RearmWalletQuotaReminderIfRecovered(funding.userId)
			// APIDUO:wallet-reminder-rearm:END
		}
	case *SubscriptionFunding:
		/* APIDUO:coding-plan-admission:BEGIN */
		if funding.coding {
			if err := model.AdjustCodingPlanWindowUsage(funding.requestId, -int64(delta)); err != nil {
				common.SysLog(common.LogText("error rolling back coding plan window usage: %s", err.Error()))
				// APIDUO:ws-supplement:BEGIN
				return err
				// APIDUO:ws-supplement:END
			}
			// APIDUO:ws-supplement:BEGIN
			return nil
			// APIDUO:ws-supplement:END
		}

		if err := model.PostConsumeUserSubscriptionDelta(funding.subscriptionId, -int64(delta)); err != nil {
			common.SysLog(common.LogText("error rolling back subscription funding reserve: %s", err.Error()))
			// APIDUO:ws-supplement:BEGIN
			return err
			// APIDUO:ws-supplement:END
		}
		/* APIDUO:coding-plan-admission:END */
	}
	// APIDUO:ws-supplement:BEGIN
	return nil
	// APIDUO:ws-supplement:END
}

func (s *BillingSession) reserveToken(delta int) error {
	if delta <= 0 || s.relayInfo.IsPlayground {
		return nil
	}
	if err := PreConsumeTokenQuota(s.relayInfo, delta); err != nil {
		return types.NewErrorWithStatusCode(err, types.ErrorCodePreConsumeTokenQuotaFailed, http.StatusForbidden, types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
	}
	return nil
}

// shouldTrust 统一信任额度检查，适用于钱包和订阅。
func (s *BillingSession) shouldTrust(c *gin.Context) bool {
	// 异步任务（ForcePreConsume=true）必须预扣全额，不允许信任旁路
	if s.relayInfo.ForcePreConsume {
		return false
	}

	trustQuota := operation_setting.GetQuotaSetting().TrustQuotaUSD * common.QuotaPerUnit
	if trustQuota <= 0 || math.IsNaN(trustQuota) || math.IsInf(trustQuota, 0) {
		return false
	}

	// 检查令牌是否充足
	tokenTrusted := s.relayInfo.TokenUnlimited
	if !tokenTrusted {
		tokenQuota := c.GetInt("token_quota")
		tokenTrusted = float64(tokenQuota) > trustQuota
	}
	if !tokenTrusted {
		return false
	}

	switch s.funding.Source() {
	case BillingSourceWallet:
		return float64(s.relayInfo.UserQuota) > trustQuota
	case BillingSourceSubscription:
		// 订阅不能启用信任旁路。原因：
		// 1. PreConsumeUserSubscription 要求 amount>0 来创建预扣记录并锁定订阅
		// 2. SubscriptionFunding.PreConsume 忽略参数，始终用 s.amount 预扣
		// 3. 若信任旁路将 effectiveQuota 设为 0，会导致 preConsumedQuota 与实际订阅预扣不一致
		return false
	default:
		return false
	}
}

// syncRelayInfo 将 BillingSession 的状态同步到 RelayInfo 的兼容字段上。
func (s *BillingSession) syncRelayInfo() {
	info := s.relayInfo
	info.FinalPreConsumedQuota = s.preConsumedQuota
	info.BillingSource = s.funding.Source()

	if sub, ok := s.funding.(*SubscriptionFunding); ok {
		info.SubscriptionId = sub.subscriptionId
		info.SubscriptionPreConsumed = sub.preConsumed + int64(s.extraReserved)
		info.SubscriptionPostDelta = 0
		info.SubscriptionAmountTotal = sub.AmountTotal
		info.SubscriptionAmountUsedAfterPreConsume = sub.AmountUsedAfter + int64(s.extraReserved)
		info.SubscriptionPlanId = sub.PlanId
		info.SubscriptionPlanTitle = sub.PlanTitle
	} else {
		info.SubscriptionId = 0
		info.SubscriptionPreConsumed = 0
	}
}

// ---------------------------------------------------------------------------
// NewBillingSession 工厂 — 根据计费偏好创建会话并处理回退
// ---------------------------------------------------------------------------

// NewBillingSession 根据用户计费偏好创建 BillingSession，处理 subscription_first / wallet_first 的回退。
func NewBillingSession(c *gin.Context, relayInfo *relaycommon.RelayInfo, preConsumedQuota int) (*BillingSession, *types.NewAPIError) {
	if relayInfo == nil {
		return nil, types.NewError(fmt.Errorf("relayInfo is nil"), types.ErrorCodeInvalidRequest, types.ErrOptionWithSkipRetry())
	}

	pref := common.NormalizeBillingPreference(relayInfo.UserSetting.BillingPreference)

	// 钱包路径需要先检查用户额度
	tryWallet := func() (*BillingSession, *types.NewAPIError) {
		userQuota, err := model.GetUserQuota(relayInfo.UserId, false)
		if err != nil {
			// APIDUO:billing-recovery:BEGIN
			model.RecordPriorQuotaGap(err, relayInfo.UserId, relayInfo.RequestId)
			// APIDUO:billing-recovery:END
			return nil, types.NewError(err, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if userQuota <= 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaUserInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		if userQuota-preConsumedQuota < 0 {
			return nil, types.NewErrorWithStatusCode(
				errors.New(i18n.T(c, i18n.MsgQuotaPreConsumeInsufficient, map[string]any{"Remaining": logger.FormatQuota(userQuota), "Required": logger.FormatQuota(preConsumedQuota)})),
				types.ErrorCodeInsufficientUserQuota, http.StatusForbidden,
				types.ErrOptionWithSkipRetry(), types.ErrOptionWithNoRecordErrorLog())
		}
		relayInfo.UserQuota = userQuota

		session := &BillingSession{
			relayInfo: relayInfo,
			funding:   &WalletFunding{userId: relayInfo.UserId},
			lang:      i18n.StatedLang(c),
		}
		if apiErr := session.preConsume(c, preConsumedQuota); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	trySubscription := func() (*BillingSession, *types.NewAPIError) {
		subConsume := int64(preConsumedQuota)
		if subConsume <= 0 {
			subConsume = 1
		}
		session := &BillingSession{
			relayInfo: relayInfo,
			lang:      i18n.StatedLang(c),
			funding: &SubscriptionFunding{
				requestId: relayInfo.RequestId,
				userId:    relayInfo.UserId,
				modelName: relayInfo.GetBillingModelName(),
				amount:    subConsume,
			},
		}
		/* APIDUO:coding-plan-admission:BEGIN */
		// Coding Plan 令牌：预扣只作用于令牌绑定的订阅，并参与订阅级并发与 5h/周窗口闸门。
		// 只带令牌上下文而缺少绑定订阅时按 coding_subscription_missing 失败关闭，绝不落到通用选订阅逻辑。
		if _, isCodingToken := c.Get(model.CodingPlanTokenContextKey); isCodingToken {
			if sf, ok := session.funding.(*SubscriptionFunding); ok {
				sf.coding = true
				if relayInfo.PriceData.FreeModel && preConsumedQuota == 0 {
					subConsume = 0
					sf.amount = 0
					sf.free = true
				}
				// 通用 token_id 对 Coding 令牌固定为 0（两张表的 id 会撞号），
				// reservation 记录归属用自己的 CodingPlanTokenContextKey。
				sf.tokenId = c.GetInt(model.CodingPlanTokenContextKey)
				if raw, ok := c.Get(model.CodingPlanSubscriptionContextKey); ok {
					if sub, ok := raw.(*model.UserSubscription); ok && sub != nil {
						sf.boundSubscriptionId = sub.Id
					}
				}
			}
		}
		/* APIDUO:coding-plan-admission:END */
		// 必须传 subConsume 而非 preConsumedQuota，保证 SubscriptionFunding.amount、
		// preConsume 参数和 FinalPreConsumedQuota 三者一致，避免订阅多扣费。
		if apiErr := session.preConsume(c, int(subConsume)); apiErr != nil {
			return nil, apiErr
		}
		return session, nil
	}

	/* APIDUO:coding-plan-funding:BEGIN */
	// Coding Plan 令牌只走订阅预扣：不看 BillingPreference，也绝不回退钱包。
	// 否则用户偏好 wallet_only、或另有一份允许钱包回退的普通订阅时，
	// 订阅额度耗尽会静默回退到钱包扣费。
	if _, ok := c.Get(model.CodingPlanTokenContextKey); ok {
		return trySubscription()
	}
	/* APIDUO:coding-plan-funding:END */
	switch pref {
	case "subscription_only":
		return trySubscription()
	case "wallet_only":
		return tryWallet()
	case "wallet_first":
		session, err := tryWallet()
		if err != nil {
			if err.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				return trySubscription()
			}
			return nil, err
		}
		return session, nil
	case "subscription_first":
		fallthrough
	default:
		hasSub, subCheckErr := model.HasActiveUserSubscription(relayInfo.UserId)
		if subCheckErr != nil {
			return nil, types.NewError(subCheckErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
		}
		if !hasSub {
			return tryWallet()
		}
		session, apiErr := trySubscription()
		if apiErr != nil {
			if apiErr.GetErrorCode() == types.ErrorCodeInsufficientUserQuota {
				// 仅当用户的活跃订阅允许钱包回退时才回退到钱包，否则返回订阅额度不足错误
				allowOverflow, overflowErr := model.UserActiveSubscriptionsAllowWalletOverflow(relayInfo.UserId)
				if overflowErr != nil {
					return nil, types.NewError(overflowErr, types.ErrorCodeQueryDataError, types.ErrOptionWithSkipRetry())
				}
				if allowOverflow {
					return tryWallet()
				}
				return nil, apiErr
			}
			return nil, apiErr
		}
		return session, nil
	}
}

/* APIDUO:legacy-unmarked:END */
