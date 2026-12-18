package service

import (
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 预扣成功、实际用量超过剩余月额度时，结算差额必须记账（欠账），不能因月上限
// 失败被丢弃（reservation 已 settled，回收任务不会再处理）；下一笔预扣随后被拒。
func TestCodingPlanSettlementOverrunIsRecorded(t *testing.T) {
	user, sub := setupCodingPlanFundingTest(t)
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("amount_total", 10).Error)
	sub.AmountTotal = 10
	ctx := codingPlanFundingContext()
	ctx.Set(model.CodingPlanTokenContextKey, 7)
	ctx.Set(model.CodingPlanSubscriptionContextKey, sub)

	relayInfo := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-overrun-settle", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	session, apiErr := NewBillingSession(ctx, relayInfo, 5)
	require.Nil(t, apiErr)
	require.NotNil(t, session)
	require.NoError(t, session.Settle(20))

	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, sub.Id).Error)
	assert.EqualValues(t, 20, reloaded.AmountUsed, "实际用量 20 必须全部记入月额度")

	next := &relaycommon.RelayInfo{UserId: user.Id, RequestId: "coding-overrun-next", TokenUnlimited: true, OriginModelName: "claude-sonnet-4-5"}
	_, apiErr = NewBillingSession(ctx, next, 5)
	require.NotNil(t, apiErr)
	assert.Equal(t, types.ErrorCode(codingplan.CodeMonthlyQuotaExhausted), apiErr.GetErrorCode())
}
