package service

import (
	"context"
	"errors"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

func TrackWebSocket(c *gin.Context, ws *websocket.Conn, kind string) func() {
	ctx, session := wsmanager.Gateway.Open(c.Request.Context(), wsmanager.SessionInfo{Kind: kind, RequestID: c.GetString(common.RequestIdKey), UserID: c.GetInt("id"), ChannelID: c.GetInt("channel_id")}, func() {
		_ = ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseGoingAway, "server shutdown"), time.Now().Add(time.Second))
		_ = ws.Close()
	})
	if session == nil {
		return nil
	}
	c.Request = c.Request.WithContext(ctx)
	return func() { session.Finish(model.RecordWebSocketGap) }
}

func ShutdownWebSockets(ctx context.Context) {
	for _, session := range wsmanager.Gateway.Shutdown(ctx) {
		model.RecordWebSocketGap(session)
	}
}

func socketBilling(c *gin.Context) *wsmanager.Session {
	if c == nil || c.Request == nil {
		return nil
	}
	return wsmanager.FromContext(c.Request.Context())
}

// 两个账户分别确认，首个错误不能掩盖另一笔已入队的变更。
func confirmCharge(info *relaycommon.RelayInfo, fundingAccepted, tokenAccepted bool, opErr error) (wsmanager.ChargeOutcome, error) {
	out := wsmanager.ChargeOutcome{Funding: "confirmed", Token: "confirmed", FundingFlush: "direct", TokenFlush: "direct"}
	if !fundingAccepted {
		out.Funding = "unknown"
		if common.BatchUpdateEnabled && info.BillingSource != BillingSourceSubscription && !errors.Is(opErr, model.ErrQuotaCommitUnknown) {
			out.Funding = "failed"
		}
		out.FundingFlush = "not_queued"
	}
	if !tokenAccepted {
		out.Token = "unknown"
		if common.BatchUpdateEnabled && !errors.Is(opErr, model.ErrQuotaCommitUnknown) {
			out.Token = "failed"
		}
		if !fundingAccepted {
			out.Token = "not_attempted"
		}
		out.TokenFlush = "not_queued"
	}
	if !common.BatchUpdateEnabled {
		return out, opErr
	}
	var walletErr, tokenErr error
	if fundingAccepted && info.BillingSource != BillingSourceSubscription {
		walletErr = model.FlushSubmissionWallet(info.UserId)
		out.Funding, out.FundingFlush = flushOutcome(walletErr)
	}
	if tokenAccepted && !info.IsPlayground && info.TokenId > 0 {
		tokenErr = model.FlushSubmissionToken(info.TokenId)
		out.Token, out.TokenFlush = flushOutcome(tokenErr)
	}
	return out, errors.Join(opErr, walletErr, tokenErr)
}

func flushOutcome(err error) (string, string) {
	if err == nil {
		return "confirmed", "flushed"
	}
	if errors.Is(err, model.ErrQuotaCommitUnknown) {
		return "unknown", "unknown"
	}
	return "queued", "failed"
}

func (s *BillingSession) billingEvidence(phase string, expected, attempted int) wsmanager.SessionInfo {
	info := s.relayInfo
	channel := 0
	if info.ChannelMeta != nil {
		channel = info.ChannelId
	}
	id := info.RequestId
	if id == "" {
		id = s.socketRequest
	}
	if id == "" {
		id = common.NewRequestId()
	}
	return wsmanager.SessionInfo{Kind: "http", RequestID: id, UserID: info.UserId, ChannelID: channel, TokenID: info.TokenId, SubscriptionID: info.SubscriptionId, Source: s.funding.Source(), Started: common.GetTimestamp(), Phase: phase, Expected: expected, Prepaid: s.preConsumedQuota, Attempted: attempted, LogState: "pending"}
}

func (s *BillingSession) failedSettlement(actual int, funding bool, err error) {
	if sub, ok := s.funding.(*SubscriptionFunding); ok && sub.coding {
		return
	}
	s.reserveUnresolved = true
	if s.socket != nil {
		return
	}
	// 参数 funding 表示资金来源腿是否已成功提交（true=资金已扣、令牌调整失败；false=资金扣款失败、令牌尚未调整）。
	// 钱包差额（actual-preConsumedQuota）与令牌净消耗差额（actual-tokenConsumed）方向可能相反，
	// 例如信任额度钱包预扣 0、令牌预扣 8,000,200、实消 500,000：钱包尝试扣 +500,000，令牌尝试退 -7,500,200。
	fundingAttempt := actual - s.preConsumedQuota
	evidence := s.billingEvidence("settlement", actual, fundingAttempt)
	out, _ := confirmCharge(s.relayInfo, funding, false, err)
	evidence.SetOutcome(out)
	evidence.FundingAttempt = fundingAttempt
	if out.Funding == "confirmed" {
		evidence.FundingConfirmed = fundingAttempt
	} else {
		evidence.FundingConfirmed = 0
	}
	if funding {
		// 资金已提交，令牌调整（SettleTokenDelta 入参为 tokenConsumed-actual）已尝试但失败，净消耗增量为 actual-tokenConsumed。
		evidence.TokenAttempt = actual - s.tokenConsumed
		evidence.TokenConfirmed = 0
	} else {
		// 资金未提交，流程未走到令牌调整。
		evidence.Token, evidence.TokenAttempt, evidence.TokenConfirmed = "not_attempted", 0, 0
	}
	model.RecordBillingGap(evidence)
}

func recordUnsettledCharge(info *relaycommon.RelayInfo, phase string, actual, delta int, funded bool, err error) {
	channel := 0
	if info.ChannelMeta != nil {
		channel = info.ChannelId
	}
	evidence := wsmanager.SessionInfo{Kind: "http", RequestID: info.RequestId, UserID: info.UserId, ChannelID: channel, TokenID: info.TokenId, SubscriptionID: info.SubscriptionId, Source: info.BillingSource, Started: common.GetTimestamp(), Phase: phase, Expected: actual, Prepaid: actual - delta, Attempted: delta, LogState: "pending"}
	out, _ := confirmCharge(info, funded, false, err)
	evidence.SetOutcome(out)
	model.RecordBillingGap(evidence)
}
