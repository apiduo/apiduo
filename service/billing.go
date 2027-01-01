/* APIDUO:legacy-unmarked:BEGIN */
package service

import (
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

const (
	BillingSourceWallet       = "wallet"
	BillingSourceSubscription = "subscription"
)

// PreConsumeBilling 根据用户计费偏好创建 BillingSession 并执行预扣费。
// 会话存储在 relayInfo.Billing 上，供后续 Settle / Refund 使用。
// 会话已存在时（任务重试换到另一个渠道）把预扣补到 preConsumedQuota，
// 和首次预扣一样必须由余额覆盖。
func PreConsumeBilling(c *gin.Context, preConsumedQuota int, relayInfo *relaycommon.RelayInfo) *types.NewAPIError {
	preConsumedQuota = ApplySiteCreditBillingForRequest(c, relayInfo, preConsumedQuota)
	if relayInfo != nil && relayInfo.QuotaClamp != nil {
		return types.NewErrorWithStatusCode(
			relayInfo.QuotaClamp,
			types.ErrorCodeModelPriceError,
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if preConsumedQuota < 0 {
		/* APIDUO:site-credit-fail-closed:BEGIN */
		return types.NewErrorWithStatusCode(
			fmt.Errorf("site credit pricing not configured or pre-consume quota negative: %d", preConsumedQuota),
			types.ErrorCodeModelPriceNotConfigured,
			/* APIDUO:site-credit-fail-closed:END */
			http.StatusBadRequest,
			types.ErrOptionWithSkipRetry(),
		)
	}
	if relayInfo != nil && relayInfo.Billing != nil {
		if err := relayInfo.Billing.ReserveBeforeSubmit(preConsumedQuota); err != nil {
			var apiErr *types.NewAPIError
			if errors.As(err, &apiErr) {
				return apiErr
			}
			return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, http.StatusForbidden, types.ErrOptionWithSkipRetry(), quotaTopUp(0))
		}
		return nil
	}
	session, apiErr := NewBillingSession(c, relayInfo, preConsumedQuota)
	if apiErr != nil {
		return apiErr
	}
	relayInfo.Billing = session
	// APIDUO:ws-settlement:BEGIN
	if ws := socketBilling(c); ws != nil && (relayInfo.FinalPreConsumedQuota > 0 || sHasTokenHold(relayInfo)) {
		ws.Reserved(c.GetString(common.RequestIdKey), relayInfo.UserId, relayInfo.TokenId, relayInfo.SubscriptionId, relayInfo.FinalPreConsumedQuota, relayInfo.BillingSource)
	}
	noteWSTokenHoldPreConsume(c, socketBilling(c), relayInfo)
	// APIDUO:ws-settlement:END
	return nil
}

// ---------------------------------------------------------------------------
// SettleBilling — 后结算辅助函数
// ---------------------------------------------------------------------------

// SettleBilling 执行计费结算。如果 RelayInfo 上有 BillingSession 则通过 session 结算，
// 否则回退到旧的 PostConsumeQuota 路径（兼容按次计费等场景）。
// APIDUO:settlement-proof:BEGIN
var ErrSettlementPending = errors.New("billing settlement requires reconciliation")

// APIDUO:settlement-proof:END
func SettleBilling(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) error {
	_, err := settleBillingWithCommit(ctx, relayInfo, actualQuota)
	return err
}

// settlementCommittedReporter 由 BillingSession（以及包在它外面的 remap
// hardening settlement guard）实现，用来区分「资金来源已经提交、仅令牌额度
// 调整失败」和「资金来源未提交、会被退款」两种结算错误。
type settlementCommittedReporter interface {
	SettlementCommitted() bool
}

func billingSettlementCommitted(relayInfo *relaycommon.RelayInfo) bool {
	if relayInfo == nil || relayInfo.Billing == nil {
		return false
	}
	reporter, ok := relayInfo.Billing.(settlementCommittedReporter)
	return ok && reporter.SettlementCommitted()
}

// settleBillingWithCommit 与 SettleBilling 一致，但额外返回资金来源是否已经
// 提交。未提交的失败请求随后会被退款，调用方不应再写用量统计和消费日志；
// 资金来源已提交（令牌额度调整失败）的请求仍然要记账。
// APIDUO:ws-settlement:BEGIN
func settleBillingWithCommit(ctx *gin.Context, relayInfo *relaycommon.RelayInfo, actualQuota int) (committed bool, settleErr error) {
	// APIDUO:ws-settlement:END
	// APIDUO:ws-lifecycle:BEGIN
	if session := socketBilling(ctx); session != nil {
		channel := 0
		if relayInfo.ChannelMeta != nil {
			channel = relayInfo.ChannelId
		}
		id := ctx.GetString(common.RequestIdKey)
		session.Charge(id, relayInfo.UserId, channel, 0)
		prepaid := relayInfo.FinalPreConsumedQuota
		if relayInfo.Billing != nil {
			prepaid = relayInfo.Billing.GetPreConsumedQuota()
		}
		session.Reserved(id, relayInfo.UserId, relayInfo.TokenId, relayInfo.SubscriptionId, prepaid, relayInfo.BillingSource)
		session.Observe(id, actualQuota+session.Charged(id), prepaid, -1, -1)
		session.Attempt(id, "settlement", actualQuota-prepaid)
		defer func() {
			if bs, ok := relayInfo.Billing.(*BillingSession); ok && (actualQuota != 0 || prepaid != 0 || bs.tokenConsumed > 0 || session.Charged(id) != 0) {
				if bs.settleWSReport(session, id, actualQuota, committed, settleErr) {
					return
				}
			}
			if actualQuota != 0 || prepaid != 0 || session.Charged(id) != 0 {
				out, err := confirmCharge(relayInfo, committed, settleErr == nil, settleErr)
				committed, settleErr = out.Funding == "confirmed", err
				session.RecordOutcome(id, out, err)
				return
			}
			session.Result(id, committed, settleErr)
		}()
	}
	// APIDUO:ws-lifecycle:END
	if relayInfo.Billing != nil {
		preConsumed := relayInfo.Billing.GetPreConsumedQuota()
		delta := actualQuota - preConsumed

		if delta > 0 {
			logger.LogInfo(ctx, common.LogText("charging the difference after pre-consume: %s (actual %s, pre-consumed %s)",
				logger.FormatQuota(delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else if delta < 0 {
			logger.LogInfo(ctx, common.LogText("refunding the difference after pre-consume: %s (actual %s, pre-consumed %s)",
				logger.FormatQuota(-delta),
				logger.FormatQuota(actualQuota),
				logger.FormatQuota(preConsumed),
			))
		} else {
			logger.LogInfo(ctx, common.LogText("pre-consumed quota matches the actual quota, no adjustment: %s (per-request billing)",
				logger.FormatQuota(actualQuota),
			))
		}

		if err := relayInfo.Billing.Settle(actualQuota); err != nil {
			// APIDUO:billing-fix:BEGIN
			// 订阅重试只恢复账本，未交接的消费日志和统计仍须核销。
			if errors.Is(err, ErrSettlementPending) && ctx != nil && IsCodingPlanRequest(ctx) && relayInfo.TaskRelayInfo == nil && socketBilling(ctx) == nil {
				recordUnsettledCharge(relayInfo, "coding_consumption", actualQuota, delta, false, err)
			}
			// APIDUO:billing-fix:END
			return billingSettlementCommitted(relayInfo), err
		}

		// 发送额度通知（订阅计费使用订阅剩余额度）
		if actualQuota != 0 {
			if relayInfo.BillingSource == BillingSourceSubscription {
				checkAndSendSubscriptionQuotaNotify(relayInfo)
			} else {
				checkAndSendQuotaNotify(relayInfo)
			}
		}
		return true, nil
	}

	// 回退：无 BillingSession 时使用旧路径
	quotaDelta := actualQuota - relayInfo.FinalPreConsumedQuota
	if quotaDelta == 0 {
		return true, nil
	}
	result, err := postConsumeQuotaWithResult(relayInfo, quotaDelta, relayInfo.FinalPreConsumedQuota, true)
	// APIDUO:settlement-proof:BEGIN
	if err != nil && socketBilling(ctx) == nil {
		recordUnsettledCharge(relayInfo, "settlement", actualQuota, quotaDelta, result.FundingApplied, err)
		// APIDUO:billing-recovery:BEGIN
		err = errors.Join(ErrSettlementPending, err)
		// APIDUO:billing-recovery:END
	}
	// APIDUO:settlement-proof:END
	if err != nil {
		return result.FundingApplied, err
	}
	return true, nil
}

/* APIDUO:legacy-unmarked:END */
