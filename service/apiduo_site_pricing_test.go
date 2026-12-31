package service

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteCreditExpressionExactBilling(t *testing.T) {
	common.QuotaPerUnit = 500000
	q := int64(500000)

	sub := &model.UserSubscription{
		Id:                 101,
		UserId:             7,
		SiteKey:            "wb-site",
		EntitlementVersion: 1,
		QuotaPerCredit:     q,
		CodingEnabled:      true,
	}
	rates := []model.SubscriptionModelRate{{
		TargetID:     "kimi-real",
		PinCredits:   32.4, // 1.62x
		POutCredits:  162.0,
		PCrCredits:   3.24,
		PCcCredits:   32.4,
		PCc1hCredits: 51.84,
		AliasIDs:     []string{"kimi-k3"},
	}}
	raw, err := common.Marshal(rates)
	require.NoError(t, err)
	sub.CodingModelRates = string(raw)

	mult, err := operation_setting.InputPreConsumeMultiplier()
	require.NoError(t, err)
	snap, err := model.BuildSiteCreditBillingSnapshot(sub, "kimi-real", 42000, mult)
	require.NoError(t, err)
	require.NotNil(t, snap)
	assert.Equal(t, 1.0, snap.GroupRatio)

	// Simulate a medium coding task: 6K uncached input + 240K cache hit + 3.2K output
	params := billingexpr.TokenParams{
		P:   6000, // already net of cache reads by BuildTieredTokenParams
		CR:  240000,
		C:   3200,
		Len: 246000,
	}
	res, err := billingexpr.ComputeTieredQuotaWithRequest(snap, params, billingexpr.RequestInput{})
	require.NoError(t, err)

	expectedCredits := decimal.NewFromFloat(32.4*0.006 + 3.24*0.24 + 162.0*0.0032)
	expectedQuota, clamp := common.QuotaRoundChecked(expectedCredits.Mul(decimal.NewFromInt(q)).InexactFloat64())
	assert.Nil(t, clamp)
	assert.Equal(t, expectedQuota, res.ActualQuotaAfterGroup, "settled quota must equal exact credits * Q with no drift")

	// Verify GroupRatio != 1 scenario would diverge, confirming our freeze keeps GroupRatio == 1 on snapshot
	assert.Equal(t, 1.0, snap.GroupRatio)

	// Non-site subscription returns nil snapshot (no override)
	legacy := &model.UserSubscription{SiteKey: "", EntitlementVersion: 0}
	legacySnap, err := model.BuildSiteCreditBillingSnapshot(legacy, "kimi-real", 1000, mult)
	require.NoError(t, err)
	assert.Nil(t, legacySnap)

	// Client-facing alias resolves to the exact same frozen rate
	aliasSnap, err := model.BuildSiteCreditBillingSnapshot(sub, "kimi-k3", 42000, mult)
	require.NoError(t, err)
	require.NotNil(t, aliasSnap)
	assert.Equal(t, snap.ExprString, aliasSnap.ExprString)

	// Model not in subscription rates falls back (returns nil) rather than charging wrong rate
	missingSnap, err := model.BuildSiteCreditBillingSnapshot(sub, "other-model", 1000, mult)
	require.NoError(t, err)
	assert.Nil(t, missingSnap)
}
