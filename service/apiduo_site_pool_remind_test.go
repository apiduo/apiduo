package service

import (
	"context"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"gorm.io/gorm"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSitePoolExpiryAndLowBalanceReminders(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())
	model.DB.Exec("DELETE FROM apiduo_site_subscription_pool_meta WHERE site_key = ?", "wb-remind-test")

	prevQuotaRemind := common.QuotaRemindEnabled
	common.QuotaRemindEnabled = true
	defer func() { common.QuotaRemindEnabled = prevQuotaRemind }()

	prevNotify := sitePoolRemindNotifyFn
	defer func() { sitePoolRemindNotifyFn = prevNotify }()

	type sentMsg struct {
		userId  int
		subject string
		content string
	}
	var sent []sentMsg
	sitePoolRemindNotifyFn = func(userId int, userEmail string, userSetting dto.UserSetting, data dto.Notify) error {
		sent = append(sent, sentMsg{userId: userId, subject: data.Title, content: data.Content})
		return nil
	}

	plan := model.SubscriptionPlan{
		Title: "加量包E2E提醒", SiteKey: "wb-remind-test", EntitlementVersion: 1, CodingEnabled: true, Enabled: true,
		DurationUnit: "day", DurationValue: 365, PriceAmount: 19.9, TotalAmount: 6000 * 50000,
	}
	require.NoError(t, model.DB.Create(&plan).Error)
	require.NoError(t, model.SetSitePlanPoolKindTx(model.DB, plan.Id, "wb-remind-test", model.CreditPoolKindTopup))

	user := model.User{
		Username: "site-pool-remind-user", Password: "x", AffCode: "spruser1", Role: 1, Status: common.UserStatusEnabled,
		Email: "remind@example.test", AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", `{"language":"zh-CN","notify_type":"webhook","webhook_url":"https://example.test/hook"}`).Error)

	defer func() {
		model.DB.Where("user_subscription_id IN (SELECT id FROM user_subscriptions WHERE user_id = ?)", user.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("user_id = ?", user.Id).Delete(&model.UserSubscription{})
		model.DB.Where("site_key = ?", "wb-remind-test").Delete(&model.SubscriptionPlan{})
		model.DB.Where("id = ?", user.Id).Delete(&model.User{})
	}()

	now := time.Now().Unix()
	// Topup pool expiring in 6 days (within 7-day window), with 80% balance left (NOT low balance yet)
	topPool := model.UserSubscription{
		UserId: user.Id, PlanId: plan.Id, SiteKey: "wb-remind-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now - 20*86400, EndTime: now + 6*86400, AmountTotal: 6000 * 50000, AmountUsed: 1200 * 50000,
		CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
	}
	require.NoError(t, model.DB.Create(&topPool).Error)
	require.NoError(t, model.DB.Create(&model.SiteSubscriptionPoolMeta{
		UserSubscriptionId: topPool.Id, SiteKey: "wb-remind-test", PoolKind: model.CreditPoolKindTopup, UpdatedAt: now,
	}).Error)

	// 1) 7-day expiry reminder fires for topup pool, with Chinese credits wording and site link (not wallet)
	res, err := RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res.Expiry7dSent)
	require.Len(t, sent, 1)
	assert.Contains(t, sent[0].subject, "积分加量包池")
	assert.Contains(t, sent[0].content, "积分")
	assert.NotContains(t, sent[0].content, "/wallet")

	// 2) Running again does NOT send duplicate for same end_time & stage
	res2, err := RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 0, res2.Expiry7dSent)
	assert.Equal(t, 0, res2.LowQuotaSent)
	assert.Len(t, sent, 1)

	// 3) Recharge merges into topup pool via MergeSiteEntitlementPoolTx -> extends end_time and resets reminder latch
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		newSub := &model.UserSubscription{
			UserId: user.Id, PlanId: plan.Id, SiteKey: "wb-remind-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
			Status: "active", StartTime: now, EndTime: now + 365*86400, AmountTotal: 6000 * 50000,
			CodingEnabled: true,
		}
		if e := tx.Create(newSub).Error; e != nil {
			return e
		}
		return model.MergeSiteEntitlementPoolTx(tx, user.Id, &plan, newSub)
	})
	require.NoError(t, err)
	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, topPool.Id).Error)
	assert.EqualValues(t, 12000*50000, reloaded.AmountTotal, "topup merged into existing topup pool (6000+6000)")
	assert.Greater(t, reloaded.EndTime, now+365*86400, "validity extended from original end_time")

	// 4) Move expiry to 12 hours away -> 1-day expiry reminder fires even though 7-day was sent earlier for a previous expiry
	model.DB.Model(&model.UserSubscription{}).Where("id = ?", topPool.Id).Update("end_time", now+12*3600)

		res3, err := RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res3.Expiry1dSent)
	assert.Len(t, sent, 2)
	assert.Contains(t, sent[1].subject, "加量包池")

	// 5) Low balance (<10% remaining) triggers low-balance reminder in credits; once only; recovers on recharge
	model.DB.Model(&model.UserSubscription{}).Where("id = ?", topPool.Id).Updates(map[string]any{
		"end_time": now + 200*86400, "amount_total": 12000 * 50000, "amount_used": 11500 * 50000, // remaining 500/12000 = 4.2% < 10%
	})
	res4, err := RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res4.LowQuotaSent)
	require.Len(t, sent, 3)
	assert.Contains(t, sent[2].content, "积分")

	// Second run: latch prevents duplicate
	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Len(t, sent, 3)

	// Balance recovers above 10% (refund or top-up): latch clears, then dropping below 10% reminds again
	model.DB.Model(&model.UserSubscription{}).Where("id = ?", topPool.Id).Update("amount_used", 5000*50000)
	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Len(t, sent, 3, "recovery itself should not send a low-balance notice")

	model.DB.Model(&model.UserSubscription{}).Where("id = ?", topPool.Id).Update("amount_used", 11800*50000)
	res5, err := RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Equal(t, 1, res5.LowQuotaSent)
	assert.Len(t, sent, 4)
}

func TestGetSitePoolBalanceReportAndScopedUsage(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}, &model.Log{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())

	user := model.User{Username: "site-pool-stats-user", Password: "x", AffCode: "spstats1", Role: 1, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&user).Error)
	defer func() {
		model.DB.Where("user_id = ?", user.Id).Delete(&model.UserSubscription{})
		model.DB.Where("user_id = ?", user.Id).Delete(&model.Log{})
		model.DB.Where("site_key = ?", "wb-stats-test").Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("id = ?", user.Id).Delete(&model.User{})
	}()

	now := time.Now().Unix()
	makeSub := func(kind string, total, used int64, endOffset int64) model.UserSubscription {
		s := model.UserSubscription{
			UserId: user.Id, PlanId: 9991, SiteKey: "wb-stats-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
			Status: "active", StartTime: now - 30*86400, EndTime: now + endOffset, AmountTotal: total * 50000, AmountUsed: used * 50000,
			CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
		}
		require.NoError(t, model.DB.Create(&s).Error)
		require.NoError(t, model.DB.Create(&model.SiteSubscriptionPoolMeta{
			UserSubscriptionId: s.Id, SiteKey: "wb-stats-test", PoolKind: kind, UpdatedAt: now,
		}).Error)
		return s
	}
	ms := makeSub(model.CreditPoolKindSubscription, 20000, 5000, 25*86400)
	ts := makeSub(model.CreditPoolKindTopup, 35000, 1000, 3*86400) // expires in 3 days -> expiring soon

	// Logs: topup pool consumed 7000 credits in last 14 days; a key bound to monthly pool also drew from topup pool
	keyBoundToMonthly := model.CodingPlanToken{UserId: user.Id, UserSubscriptionId: ms.Id, TokenHash: "stats-h1", Name: "main-key", Status: "active"}
	require.NoError(t, model.DB.Create(&keyBoundToMonthly).Error)
	require.NoError(t, model.DB.Create(&model.Log{
		UserId: user.Id, Type: model.LogTypeConsume, Group: model.CodingPlanLogGroup, CreatedAt: now - 3600,
		CodingSubscriptionId: ts.Id, CodingTokenId: keyBoundToMonthly.Id, TokenName: "main-key", Quota: 7000 * 50000, ModelName: "deepseek-v4",
	}).Error)
	prevLogDB := model.LOG_DB
	model.LOG_DB = model.DB
	defer func() { model.LOG_DB = prevLogDB }()
	require.NoError(t, model.SetCodingLogGroupColForTest())

	rep, err := model.GetSitePoolBalanceReport(context.Background(), user.Id, "wb-stats-test")
	require.NoError(t, err)
	require.Len(t, rep.Pools, 2)
	// Ordered by deduction priority: subscription first, then topup even though topup expires sooner!
	assert.Equal(t, model.CreditPoolKindSubscription, rep.Pools[0].PoolKind)
	assert.Equal(t, model.CreditPoolKindTopup, rep.Pools[1].PoolKind)
	assert.EqualValues(t, 15000*50000, rep.SubscriptionRemaining)
	assert.EqualValues(t, 34000*50000, rep.TopupRemaining)
	assert.EqualValues(t, 49000*50000, rep.TotalRemaining)
	assert.EqualValues(t, 34000*50000, rep.ExpiringSoonQuota, "topup pool expires in 3 days -> all its remaining credits are expiring soon")
	assert.EqualValues(t, 3, rep.ExpiringSoonDays)
	assert.Greater(t, rep.Pools[1].DailyAvg, int64(0), "topup pool daily avg reflects recent 14d consumption (7000 credits)")
	assert.Equal(t, ts.Id, rep.Pools[1].SubscriptionId)
	_ = model.GetSitePoolBalanceReport

	// Scoped usage on topup pool must include key bound to monthly pool (cross-pool draw)
	usage, err := model.GetCodingPlanScopedUsage(context.Background(), &ts, model.CodingPlanUsageParams{Range: "7d", TzOffsetMinutes: 480})
	require.NoError(t, err)
	assert.Equal(t, model.CreditPoolKindTopup, usage.Budget.PoolKind)
	assert.Greater(t, usage.Budget.DailyAvg, int64(0))
	assert.Greater(t, usage.Budget.EstimatedDaysLeft, int64(0))
	foundKey := false
	for _, tk := range usage.Tokens {
		if tk.TokenId == keyBoundToMonthly.Id {
			foundKey = true
		}
	}
	assert.True(t, foundKey, "cross-pool draw by a key bound to another pool must appear in topup pool's key breakdown")
}

func TestGetUserCodingDetailIncludesPoolKindAndSitePools(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}, &model.Log{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())

	user := model.User{Username: "coding-detail-pool-user", Password: "x", AffCode: "cdpuser1", Role: 1, Status: common.UserStatusEnabled, AuthVersion: 1}
	require.NoError(t, model.DB.Create(&user).Error)
	defer func() {
		model.DB.Where("user_subscription_id IN (SELECT id FROM user_subscriptions WHERE user_id = ?)", user.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("user_id = ?", user.Id).Delete(&model.UserSubscription{})
		model.DB.Where("id = ?", user.Id).Delete(&model.User{})
	}()

	now := time.Now().Unix()
	top := model.UserSubscription{
		UserId: user.Id, PlanId: 9992, SiteKey: "workbuddy", EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", StartTime: now - 86400, EndTime: now + 300*86400,
		AmountTotal: 10000 * 50000, AmountUsed: 2500 * 50000,
		CodingEnabled: true, CodingConcurrencyLimit: 5,
		CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel, CodingWindowWeekQuota: model.CreditPackWindowQuotaSentinel,
	}
	require.NoError(t, model.DB.Create(&top).Error)
	require.NoError(t, model.DB.Create(&model.SiteSubscriptionPoolMeta{
		UserSubscriptionId: top.Id, SiteKey: "workbuddy", PoolKind: model.CreditPoolKindTopup, UpdatedAt: now,
	}).Error)

	d, err := model.GetUserCodingDetail(context.Background(), user.Id)
	require.NoError(t, err)
	require.NotEmpty(t, d.Subscriptions)
	foundKind := false
	for _, s := range d.Subscriptions {
		if s.Subscription.Id == top.Id {
			assert.Equal(t, model.CreditPoolKindTopup, s.PoolKind)
			foundKind = true
		}
	}
	assert.True(t, foundKind, "subscription entry must carry pool_kind=topup")
	require.Len(t, d.SitePools, 1)
	assert.Equal(t, "workbuddy", d.SitePools[0].SiteKey)
	assert.EqualValues(t, 7500*50000, d.SitePools[0].Report.TopupRemaining)
}
