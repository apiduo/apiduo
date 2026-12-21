package service

import (
	"errors"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	hosttypes "github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// settlementStub reports through SettlementCommitted whether the funding source
// was already charged, mirroring BillingSession after a token-quota failure.
type settlementStub struct {
	settleErr error
	committed bool
	settled   []int
}

func (s *settlementStub) Settle(quota int) error {
	s.settled = append(s.settled, quota)
	return s.settleErr
}
func (s *settlementStub) Refund(*gin.Context)           {}
func (s *settlementStub) NeedsRefund() bool             { return false }
func (s *settlementStub) GetPreConsumedQuota() int      { return 0 }
func (s *settlementStub) Reserve(int) error             { return nil }
func (s *settlementStub) ReserveBeforeSubmit(int) error { return nil }
func (s *settlementStub) SettlementCommitted() bool     { return s.committed }

func testQuotaRelayInfo(userID, channelID int, billing relaycommon.BillingSettler) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId:          userID,
		OriginModelName: "settlement-order",
		UsingGroup:      "default",
		StartTime:       time.Now(),
		RelayFormat:     types.RelayFormatOpenAI,
		ChannelMeta:     &relaycommon.ChannelMeta{ChannelId: channelID, ChannelType: constant.ChannelTypeOpenAI},
		PriceData: hosttypes.PriceData{
			ModelRatio:      1,
			CompletionRatio: 1,
			GroupRatioInfo:  hosttypes.GroupRatioInfo{GroupRatio: 1},
		},
		Billing: billing,
	}
}

func TestPostConsumeQuotaSkipsAccountingWhenSettlementNotCommitted(t *testing.T) {
	gin.SetMode(gin.TestMode)
	settlementErr := errors.New("funding settlement failed")
	for _, tc := range []struct {
		name string
		call func(*gin.Context, *relaycommon.RelayInfo, *dto.Usage)
	}{
		{"text", func(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
			PostTextConsumeQuota(ctx, info, usage, nil)
		}},
		{"audio", func(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
			PostAudioConsumeQuota(ctx, info, usage, nil)
		}},
		{"realtime", func(ctx *gin.Context, info *relaycommon.RelayInfo, usage *dto.Usage) {
			PostWssConsumeQuota(ctx, info, info.OriginModelName, &dto.RealtimeUsage{
				InputTokens:  usage.PromptTokens,
				OutputTokens: usage.CompletionTokens,
				TotalTokens:  usage.TotalTokens,
			}, nil)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, channelID = 71, 71
			seedUser(t, userID, 100_000)
			seedChannel(t, channelID)
			ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
			ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			billing := &settlementStub{settleErr: settlementErr}
			info := testQuotaRelayInfo(userID, channelID, billing)
			usage := &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}

			tc.call(ctx, info, usage)

			assert.Len(t, billing.settled, 1, "settlement must still be attempted")
			var user model.User
			require.NoError(t, model.DB.First(&user, userID).Error)
			assert.Zero(t, user.UsedQuota)
			assert.Zero(t, user.RequestCount)
			var channel model.Channel
			require.NoError(t, model.DB.First(&channel, channelID).Error)
			assert.Zero(t, channel.UsedQuota)
			assert.Zero(t, countLogs(t), "unsettled request must not leave a consume log")
			assert.Zero(t, info.PerformanceOutputTokens)
		})
	}
}

func TestPostConsumeQuotaRecordsCommittedSettlementDespiteTokenError(t *testing.T) {
	truncate(t)
	const userID, channelID = 72, 72
	seedUser(t, userID, 100_000)
	seedChannel(t, channelID)
	gin.SetMode(gin.TestMode)
	ctx, _ := gin.CreateTestContext(httptest.NewRecorder())
	ctx.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
	// Funding already moved; only the token-quota adjustment failed. Usage
	// stats and the consume log must still reflect the charged request.
	billing := &settlementStub{settleErr: errors.New("token quota update failed"), committed: true}
	info := testQuotaRelayInfo(userID, channelID, billing)
	usage := &dto.Usage{PromptTokens: 100, CompletionTokens: 20, TotalTokens: 120}

	PostTextConsumeQuota(ctx, info, usage, nil)

	log := getLastLog(t)
	require.NotNil(t, log)
	require.NotZero(t, log.Quota)
	var user model.User
	require.NoError(t, model.DB.First(&user, userID).Error)
	assert.EqualValues(t, log.Quota, user.UsedQuota)
	assert.Equal(t, 1, user.RequestCount)
	var channel model.Channel
	require.NoError(t, model.DB.First(&channel, channelID).Error)
	assert.EqualValues(t, log.Quota, channel.UsedQuota)
	assert.Equal(t, int64(20), info.PerformanceOutputTokens)
	assert.Equal(t, []int{log.Quota}, billing.settled)
}
