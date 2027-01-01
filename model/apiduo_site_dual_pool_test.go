package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestDualPoolSubscriptionAndTopupCoexistence(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	prevDB := DB
	DB = db
	t.Cleanup(func() { DB = prevDB })
	require.NoError(t, EnsureSiteProfileSchema())
	siteDraftMu.Lock()
	siteSnapshotPtr.Store(emptySiteSnapshot())
	siteDraftMu.Unlock()
	t.Cleanup(func() {
		siteDraftMu.Lock()
		siteSnapshotPtr.Store(emptySiteSnapshot())
		siteDraftMu.Unlock()
	})

	ctx := context.Background()
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-dual", EcosystemWorkBuddy, "wb-dual.example.com", "", "tester")
	require.NoError(t, err)
	doc.Unit.QuotaPerUnit = 50000
	doc.Models = []SiteModelRate{
		{PublicID: "deepseek-v4.1-flash", TargetID: "deepseek-v4.1-flash-1214", Enabled: true, PinCredits: 22, POutCredits: 88, PCrCredits: 0.4},
		{PublicID: "kimi-k3", TargetID: "kimi-k3", Enabled: true, PinCredits: 324, POutCredits: 1620, PCrCredits: 32.4},
	}

	// Subscription product: ¥69 / 45,000 credits (1 month)
	subPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-dual", SitePlanUpsertInput{
		Title: "月度订阅", SalePriceCNY: 69, SalePriceFen: 6900, TotalQuota: 45_000 * 50_000,
		Concurrency: 6, TokenLimit: 5, Enabled: true, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, PoolKind: CreditPoolKindSubscription,
		TargetPrefixes: []string{"deepseek-v4.1-flash-1214"},
	})
	require.NoError(t, err)
	assert.Equal(t, CreditPoolKindSubscription, PoolKindOfPlan(subPlan.Id))

	// Top-up credit pack: ¥19.9 / 5,000 credits (1 year)
	topPlan, err := UpsertSiteCodingPlanTx(ctx, "wb-dual", SitePlanUpsertInput{
		Title: "积分加量包", SalePriceCNY: 19.9, SalePriceFen: 1990, TotalQuota: 5_000 * 50_000,
		Concurrency: 3, TokenLimit: 5, Enabled: true, DurationUnit: SubscriptionDurationDay, DurationValue: 365, PoolKind: CreditPoolKindTopup,
		TargetPrefixes: []string{"deepseek-v4.1-flash-1214", "kimi-k3"},
	})
	require.NoError(t, err)
	assert.Equal(t, CreditPoolKindTopup, PoolKindOfPlan(topPlan.Id))

	// Preflight must NOT treat cross-kind price difference as inversion (sub 69/45000=0.00153 vs pack 19.9/5000=0.00398)
	// pack unit price > sub unit price -> in mixed list it is HIGHER on higher/lower tier; check preflight passes
	_ = db.Model(&SubscriptionPlan{}).Where("id = ?", topPlan.Id).Update("site_key", "wb-dual")
	doc.PlanIDs = []int{subPlan.Id, topPlan.Id}
	doc.Settlement.Methods = []string{"alipay", "wechat"}
	fresh, err := GetSiteProfileByKey(ctx, "wb-dual")
	require.NoError(t, err)
	_, norm, err := SaveSiteProfileDraft(ctx, "wb-dual", fresh.LockRevision, doc)
	require.NoError(t, err)
	fresh2, err := GetSiteProfileByKey(ctx, "wb-dual")
	require.NoError(t, err)
	items, _, err := PreflightSiteDoc(ctx, norm, true)
	require.NoError(t, err)
	for _, it := range items {
		assert.NotEqual(t, "plan_price_inverted", it.Code, it.Text)
	}
	_ = fresh2
	_, _, err = PublishSiteProfile(ctx, "wb-dual", fresh2.LockRevision, &norm, "dual", "tester")
	require.NoError(t, err)

	// Create user and buy BOTH products -> must create TWO separate pools of different pool_kind
	user := User{Username: "dual-buyer", Password: "x", Role: 1, Status: 1}
	require.NoError(t, db.Create(&user).Error)
	buy := func(p *SubscriptionPlan) *UserSubscription {
		var s *UserSubscription
		require.NoError(t, db.Transaction(func(tx *gorm.DB) error {
			var e error
			s, e = CreateUserSubscriptionFromPlanTx(tx, user.Id, p, "order")
			return e
		}))
		return s
	}
	s1 := buy(subPlan)
	t1 := buy(topPlan)
	require.NotEqual(t, s1.Id, t1.Id, "subscription pool and topup pool MUST be separate rows")
	assert.Equal(t, CreditPoolKindSubscription, PoolKindOfSubscription(s1.Id))
	assert.Equal(t, CreditPoolKindTopup, PoolKindOfSubscription(t1.Id))

	// Create one sk-coding token initially bound to subscription pool
	tok := &CodingPlanToken{UserId: user.Id, UserSubscriptionId: s1.Id, TokenHash: "dual-hash-1", TokenPrefix: "sk-dual", Name: "wb-key", Status: "active"}
	require.NoError(t, db.Create(tok).Error)

	// Top up MORE credits (another 5,000 pack) -> merges into TOPUP pool t1, NOT subscription pool s1
	buy(topPlan)
	var t1Reload, s1Reload UserSubscription
	require.NoError(t, db.First(&t1Reload, t1.Id).Error)
	require.NoError(t, db.First(&s1Reload, s1.Id).Error)
	assert.EqualValues(t, 10_000*50_000, t1Reload.AmountTotal, "second topup merges into topup pool (5,000 + 5,000 = 10,000 credits)")
	assert.EqualValues(t, 45_000*50_000, s1Reload.AmountTotal, "subscription pool quota unchanged by credit pack purchase")

	// FEFO selection: request fits inside subscription pool remaining -> picks subscription pool first
	chosen := ResolveSiteCreditPoolForToken(tok, &s1Reload, "deepseek-v4.1-flash", 500_000)
	require.NotNil(t, chosen)
	assert.Equal(t, s1.Id, chosen.Id, "FEFO must consume subscription pool before topup pool")

	// Simulate subscription pool nearly exhausted (only 1000 quota left = 0.02 credits) and request est = 500,000
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", s1.Id).Update("amount_used", s1Reload.AmountTotal-1000).Error)
	s1Reload.AmountUsed = s1Reload.AmountTotal - 1000
	chosen2 := ResolveSiteCreditPoolForToken(tok, &s1Reload, "deepseek-v4.1-flash", 500_000)
	require.NotNil(t, chosen2)
	assert.Equal(t, t1.Id, chosen2.Id, "when subscription pool cannot cover estimated cost, automatically fall back to topup pool")
	// Token DB binding is intentionally NOT mutated (avoids races under concurrent requests);
	// pre-consume uses the chosen pool's subscription id from context, and Gate admission allows
	// same-user same-site pool tokens via codingPlanAdmissionSeat.

	// Simulate subscription pool EXPIRED: token auth automatically falls back to topup pool and keeps working!
	past := time.Now().Add(-1 * time.Hour).Unix()
	require.NoError(t, db.Model(&UserSubscription{}).Where("id = ?", s1.Id).Updates(map[string]any{"end_time": past}).Error)
	tok2 := &CodingPlanToken{Id: tok.Id, UserId: user.Id, UserSubscriptionId: s1.Id, Status: "active"}
	effSub, err := GetCodingPlanSubscriptionForToken(tok2, time.Now().Unix())
	require.NoError(t, err, "expired subscription pool must NOT break the key while topup credits remain")
	assert.Equal(t, t1.Id, effSub.Id, "token auth falls back to active topup pool when subscription pool expires")
	// Context must allow BOTH deepseek and kimi-k3 (union of pools' model snapshots)
	allow := EffectiveSubscriptionModelPrefixesForSub(effSub)
	assert.Contains(t, allow, "deepseek-v4.1-flash-1214")
	assert.Contains(t, allow, "kimi-k3")

	// Renew subscription pool later -> creates/reuses subscription pool separate from topup pool
	s2 := buy(subPlan)
	assert.Equal(t, s1.Id, s2.Id, "renewing subscription reuses existing subscription pool ID (even if expired), not topup pool ID")
	assert.NotEqual(t, t1.Id, s2.Id)
	s2Reload, _ := getUserSubByID(t, db, s1.Id)
	daysLeft := float64(s2Reload.EndTime-time.Now().Unix()) / 86400
	assert.InDelta(t, 30, daysLeft, 2.0, "renewed subscription pool gets a fresh 1-month validity")
	// Both pools active again -> summaries show subscription first
	sums := UserSitePoolSummaries(user.Id, "wb-dual")
	require.Len(t, sums, 2)
	assert.Equal(t, CreditPoolKindSubscription, sums[0].PoolKind)
	assert.Equal(t, CreditPoolKindTopup, sums[1].PoolKind)
}

func getUserSubByID(t *testing.T, db *gorm.DB, id int) (*UserSubscription, error) {
	t.Helper()
	var s UserSubscription
	err := db.First(&s, id).Error
	return &s, err
}

func TestGateCrossPoolReservationAndSettlementWithSingleTokenId(t *testing.T) {
	// Use real admission fixture (SQLite in-memory + miniredis + Gate bootstrap) to prove that
	// one sk-coding token (TokenId=77, bound to subscription pool) can reserve on topup pool
	// and settlement / refund settle against the TOPUP pool while subscription pool stays untouched.
	fx := seedCodingAdmissionFixture(t, nil)

	// Create second pool (topup pool) for same user with larger balance
	topPool := fx.sub
	topPool.Id = 0
	topPool.AmountTotal = 500
	topPool.AmountUsed = 0
	topPool.CodingWindow5hQuota = CreditPackWindowQuotaSentinel
	topPool.CodingWindowWeekQuota = CreditPackWindowQuotaSentinel
	topPool.EndTime = fx.sub.EndTime + 200*86400
	require.NoError(t, DB.Create(&topPool).Error)

	// Simulate subscription pool low balance (30 remaining)
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).Update("amount_used", int64(90)).Error)

	// 1) Request routed to subscription pool -> reserves on fx.sub.Id
	r1, err := PreConsumeCodingPlanSubscription(admissionRequest(fx.sub, "dual-req-sub", 20))
	require.NoError(t, err)
	assert.Equal(t, fx.sub.Id, r1.UserSubscriptionId)

	// 2) Next request routed to topup pool using the SAME TokenId=77 -> must succeed and reserve on topPool.Id!
	topReq := CodingPlanAdmissionRequest{RequestId: "dual-req-top", UserId: topPool.UserId, SubscriptionId: topPool.Id, TokenId: 77, Amount: 40}
	r2, err := PreConsumeCodingPlanSubscription(topReq)
	require.NoError(t, err, "same sk-coding token id can draw from another pool on same user")
	assert.Equal(t, topPool.Id, r2.UserSubscriptionId)

	// Settle both reservations with actual quota deltas (exact refund delta)
	require.NoError(t, SettleCodingPlanReservation("dual-req-sub", -5))  // reserved 20, actual 15 -> refund 5 on subscription pool
	require.NoError(t, SettleCodingPlanReservation("dual-req-top", -10)) // reserved 40, actual 30 -> refund 10 on topup pool

	var sReload, tReload UserSubscription
	require.NoError(t, DB.First(&sReload, fx.sub.Id).Error)
	require.NoError(t, DB.First(&tReload, topPool.Id).Error)
	// Subscription pool used: 90 + 15 = 105
	assert.EqualValues(t, 105, sReload.AmountUsed, "subscription pool only charged its own request")
	// Topup pool used: 30 (refund of 10 released back to topup pool)
	assert.EqualValues(t, 30, tReload.AmountUsed, "topup pool only charged its own request, refund returned to topup pool")
}
