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
	model.RecordBillingGap(s.dualLegSettlementGap(actual, funding, err))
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

// dualLegSettlementGap builds HTTP gap evidence with independent per-leg deltas.
func (s *BillingSession) dualLegSettlementGap(actual int, fundingSettled bool, err error) wsmanager.SessionInfo {
	ev := s.billingEvidence("settlement", actual, actual-s.preConsumedQuota)
	out, _ := confirmCharge(s.relayInfo, fundingSettled, false, err)
	tokenAttempted := fundingSettled // token delta only attempted after funding succeeded
	if !tokenAttempted {
		out.Token = "not_attempted"
	}
	ev.ApplyDualLegs(out, actual-s.preConsumedQuota, actual-s.tokenConsumed, tokenAttempted)
	return ev
}

func (s *BillingSession) settlementWithLegsGap(actualQuota int, committed bool, settleErr error) wsmanager.SessionInfo {
	ev := s.billingEvidence("settlement", actualQuota, actualQuota-s.preConsumedQuota)
	// Use tokenAccepted=false in confirmCharge to compute failed-attempt states, then set token status cleanly:
	out, _ := confirmCharge(s.relayInfo, committed, false, settleErr)
	if settleErr == nil {
		out = wsmanager.ChargeOutcome{Funding: "confirmed", Token: "confirmed", FundingFlush: "direct", TokenFlush: "direct"}
	}
	if committed {
		ev.ApplyDualLegs(out, actualQuota-s.preConsumedQuota, actualQuota-s.tokenConsumed, true)
	} else {
		out.Token = "not_attempted"
		ev.ApplyDualLegs(out, actualQuota-s.preConsumedQuota, 0, false)
	}
	return ev
}

// settleWSReport handles WS settlement reporting when token hold differs from wallet hold.
// Returns true if handled.
func (s *BillingSession) settleWSReport(session *wsmanager.Session, id string, actualQuota int, committed bool, settleErr error) bool {
	if s == nil || session == nil || s.tokenConsumed == s.preConsumedQuota {
		return false
	}
	ev := s.settlementWithLegsGap(actualQuota, committed, settleErr)
	out := wsmanager.ChargeOutcome{
		Funding: ev.Funding, Token: ev.Token,
		FundingFlush: ev.FundingFlush, TokenFlush: ev.TokenFlush,
	}
	session.RecordOutcomeDual(id, out, settleErr, ev.FundingAttempt, ev.TokenAttempt, out.Token != "not_attempted")
	return true
}

func recordWSRefundAttemptDual(s *BillingSession, requestID string) {
	if s.socket == nil {
		return
	}
	if s.tokenConsumed != s.preConsumedQuota {
		s.socket.RefundAttemptDual(requestID, -s.preConsumedQuota, -s.tokenConsumed)
		return
	}
	s.socket.Attempt(requestID, "refund", -s.preConsumedQuota)
}

func recordWSRefundOutcomeDual(s *BillingSession, socket *wsmanager.Session, requestID string, refundInfo wsmanager.SessionInfo, out wsmanager.ChargeOutcome, failure error, tokenConsumed int) {
	if socket != nil {
		if s.tokenConsumed != s.preConsumedQuota {
			socket.RecordOutcomeDual(requestID, out, failure, -s.preConsumedQuota, -tokenConsumed, out.Token != "not_attempted")
		} else {
			socket.RecordOutcome(requestID, out, failure)
		}
		socket.ReportRequest(requestID, model.RecordWebSocketGap)
		return
	}
	outInfo := refundInfo
	outInfo.ApplyDualLegs(out, -s.preConsumedQuota, -tokenConsumed, out.Token != "not_attempted")
	model.RecordBillingGap(outInfo)
}

func noteWSTokenHoldPreConsume(c *gin.Context, ws *wsmanager.Session, relayInfo *relaycommon.RelayInfo) {
	if ws == nil || relayInfo == nil {
		return
	}
	bs, ok := relayInfo.Billing.(*BillingSession)
	if !ok || bs == nil || bs.tokenConsumed <= 0 || bs.tokenConsumed == bs.preConsumedQuota {
		return
	}
	id := c.GetString(common.RequestIdKey)
	if id == "" {
		id = bs.socketRequest
	}
	if id == "" {
		return
	}
	ws.Reserved(id, relayInfo.UserId, relayInfo.TokenId, relayInfo.SubscriptionId, bs.preConsumedQuota, relayInfo.BillingSource)
	ws.ReservationStepDual(id, "pending", "reserved", bs.preConsumedQuota, bs.tokenConsumed, false)
}
