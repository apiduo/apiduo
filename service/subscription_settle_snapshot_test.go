package service

import (
	"fmt"
	"math"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBillingSessionSubscriptionSettleCarriesUsedSnapshot(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const (
		userID  = 911
		tokenID = 911
	)
	seedUser(t, userID, 0)
	seedToken(t, tokenID, userID, "sk-sub-snapshot", 100_000)
	sub := seedSubscriptionPlanAndInstance(t, userID, 1000, 400, false, time.Hour)

	c := newBillingTestContext(t)
	info := &relaycommon.RelayInfo{
		RequestId:       "req-snapshot",
		UserId:          userID,
		TokenId:         tokenID,
		TokenKey:        "sk-sub-snapshot",
		OriginModelName: "test-model",
		UserSetting: dto.UserSetting{
			BillingPreference:   "subscription_first",
			QuotaWarningEnabled: common.GetPointer(false),
		},
	}
	require.Nil(t, PreConsumeBilling(c, 100, info))
	// 另一个请求在本请求结算前又预扣了 350：预扣快照已过时，结算后回读的已用额度
	// 才是日志与低余额提醒应使用的值。
	_, err := model.PreConsumeUserSubscription(fmt.Sprintf("req-other-%d", userID), userID, "test-model", 0, 350)
	require.NoError(t, err)
	require.NoError(t, SettleBilling(c, info, 150))

	assert.Equal(t, sub.Id, info.SubscriptionId)
	assert.True(t, info.SubscriptionSettledUsedKnown)
	assert.Equal(t, int64(900), info.SubscriptionSettledUsed)
	other := model.NewLogOther()
	appendBillingInfo(info, other)
	snap := other.Snapshot()
	assert.Equal(t, int64(900), snap["subscription_used"])
	assert.Equal(t, int64(150), snap["subscription_consumed"])
	assert.Equal(t, int64(100), snap["subscription_remain"])
}

func TestPreConsumeUnlimitedSubscriptionRejectsOverflow(t *testing.T) {
	setupSubscriptionSettleTables(t)

	const userID = 912
	sub := seedSubscriptionPlanAndInstance(t, userID, 0, math.MaxInt64, false, time.Hour)
	_, err := model.PreConsumeUserSubscription("req-overflow", userID, "test-model", 0, 10)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "subscription quota insufficient")
	var stored model.UserSubscription
	require.NoError(t, model.DB.First(&stored, sub.Id).Error)
	assert.Equal(t, int64(math.MaxInt64), stored.AmountUsed)
}
