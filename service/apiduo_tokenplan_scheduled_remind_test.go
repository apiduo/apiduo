package service

import (
	"context"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

type tokenPlanRemindSentRecord struct {
	userID  int
	subject string
	body    string
}

type tokenPlanRemindCollector struct {
	mu    sync.Mutex
	items []tokenPlanRemindSentRecord
}

func (c *tokenPlanRemindCollector) add(userID int, n dto.Notify) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.items = append(c.items, tokenPlanRemindSentRecord{userID: userID, subject: n.Title, body: n.Content})
}

func (c *tokenPlanRemindCollector) forUser(userID int) []tokenPlanRemindSentRecord {
	c.mu.Lock()
	defer c.mu.Unlock()
	out := make([]tokenPlanRemindSentRecord, 0)
	for _, it := range c.items {
		if it.userID == userID {
			out = append(out, it)
		}
	}
	return out
}

func setupTokenPlanScheduledRemindTest(t *testing.T) *tokenPlanRemindCollector {
	t.Helper()
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())
	require.NoError(t, model.EnsureSiteNotifyTables())
	require.NoError(t, model.EnsureSiteUserRemindPrefTables())

	t.Setenv("APIDUO_CODING_HOSTS", "tokenplan.apiduo.cn")
	t.Setenv("APIDUO_CODING_PUBLIC_ORIGIN", "https://tokenplan.apiduo.cn")

	prevQ := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	prevNotify := sitePoolRemindNotifyFn
	prevSMS := siteSmsSendFn
	siteSmsSendFn = func(_ context.Context, _ *model.ResolvedSiteSMSCredentials, _, _ string, _ string) error { return nil }

	collector := &tokenPlanRemindCollector{}
	sitePoolRemindNotifyFn = func(userId int, _ string, _ dto.UserSetting, data dto.Notify) error {
		collector.add(userId, data)
		return nil
	}

	t.Cleanup(func() {
		common.QuotaPerUnit = prevQ
		sitePoolRemindNotifyFn = prevNotify
		siteSmsSendFn = prevSMS
		model.DB.Where("site_key = ?", model.TokenPlanNotifySiteKey).Delete(&model.SiteNotifyConfig{})
	})
	return collector
}

func createTokenPlanWindowSubForTest(t *testing.T, userID int, endOffset int64, total, used int64) model.UserSubscription {
	t.Helper()
	now := time.Now().Unix()
	sub := model.UserSubscription{
		UserId: userID, PlanId: 4, SiteKey: "", EntitlementVersion: 0, QuotaPerCredit: 0,
		Status: "active", CodingEnabled: true, StartTime: now - 3600, EndTime: now + endOffset,
		AmountTotal: total, AmountUsed: used,
	}
	require.NoError(t, model.DB.Create(&sub).Error)
	t.Cleanup(func() {
		model.DB.Where("user_subscription_id = ?", sub.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("id = ?", sub.Id).Delete(&model.UserSubscription{})
	})
	return sub
}

func createTokenPlanNotifyUserForTest(t *testing.T, name string) model.User {
	t.Helper()
	user := model.User{
		Username: name + "_" + strconv.FormatInt(time.Now().UnixNano(), 36), Password: "x", AffCode: "tp" + strconv.FormatInt(time.Now().UnixNano(), 36),
		Role: 1, Status: common.UserStatusEnabled, Email: name + "@example.test", AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", `{"language":"zh-CN","notify_type":"email"}`).Error)
	t.Cleanup(func() {
		model.DB.Where("user_id = ?", user.Id).Delete(&model.SiteUserRemindPref{})
		model.DB.Where("user_subscription_id IN (SELECT id FROM user_subscriptions WHERE user_id = ?)", user.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("user_id = ?", user.Id).Delete(&model.UserSubscription{})
		model.DB.Where("id = ?", user.Id).Delete(&model.User{})
	})
	return user
}

// TestRunSitePoolRemindOnceIncludesTokenPlanScope locks down the full-sweep scheduler entry point
// (RunSitePoolRemindOnce / background system task), not just RunSitePoolRemindForSite.
func TestRunSitePoolRemindOnceIncludesTokenPlanScope(t *testing.T) {
	collector := setupTokenPlanScheduledRemindTest(t)

	// Isolate from any legacy site_key='' window subscriptions created by other tests in the same DB:
	// those belong to other user IDs and our assertions filter strictly by our own user IDs.
	uExpiry := createTokenPlanNotifyUserForTest(t, "tp-sched-exp")
	uLow := createTokenPlanNotifyUserForTest(t, "tp-sched-low")
	uOptOut := createTokenPlanNotifyUserForTest(t, "tp-sched-opt")
	uExpired := createTokenPlanNotifyUserForTest(t, "tp-sched-ended")

	// $50 remaining (25,000,000 quota at QuotaPerUnit=500000), expires in 6 days -> within [7,1] hits expiry_7d first
	subExp := createTokenPlanWindowSubForTest(t, uExpiry.Id, 6*86400, 25_000_000, 0)
	// Remaining $8 out of $200 = 4% (<10%), expires in 30 days -> low_balance only
	subLow := createTokenPlanWindowSubForTest(t, uLow.Id, 30*86400, 100_000_000, 96_000_000)
	// Opted-out user with an expiring window subscription -> nothing sent
	createTokenPlanWindowSubForTest(t, uOptOut.Id, 20*3600, 25_000_000, 0)
	// Already-expired subscription -> nothing sent
	createTokenPlanWindowSubForTest(t, uExpired.Id, -3600, 25_000_000, 0)

	require.NoError(t, model.SetUserSiteRemindDisabled(uOptOut.Id, model.TokenPlanNotifySiteKey, true))

	en := true
	_, err := model.SaveSiteNotifyConfig(model.TokenPlanNotifySiteKey, model.SiteNotifyConfigPatch{
		Enabled: &en, ExpiryDays: []int{7, 1}, LowBalancePercent: new(10.0), AllowSMS: boolPtrS(false),
	})
	require.NoError(t, err)

	// 1. Source of truth shared with preview must include tokenplan scope
	keys, err := model.ListActiveSitePoolSiteKeys(context.Background())
	require.NoError(t, err)
	assert.Contains(t, keys, model.TokenPlanNotifySiteKey)

	// 2. Full sweep (the background scheduler entry) must deliver Token Plan 7d expiry + low balance reminders
	res, err := RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)

	expMsgs := collector.forUser(uExpiry.Id)
	require.Len(t, expMsgs, 1, "RunSitePoolRemindOnce must scan site_key='' window subscriptions via tokenplan scope; got res=%+v", res)
	assert.Contains(t, expMsgs[0].subject, "Token Plan")
	assert.Contains(t, expMsgs[0].body, "Token Plan 订阅")
	assert.Contains(t, expMsgs[0].body, "50.00")
	assert.Contains(t, expMsgs[0].body, "https://tokenplan.apiduo.cn/console")
	assert.NotContains(t, expMsgs[0].body, "积分")

	lowMsgs := collector.forUser(uLow.Id)
	require.Len(t, lowMsgs, 1)
	assert.Contains(t, lowMsgs[0].subject, "Token Plan")
	assert.Contains(t, lowMsgs[0].body, "$8.00")
	assert.Contains(t, lowMsgs[0].body, "https://tokenplan.apiduo.cn/console")

	assert.Empty(t, collector.forUser(uOptOut.Id), "opt-out user must not receive Token Plan reminders in full sweep")
	assert.Empty(t, collector.forUser(uExpired.Id), "expired subscription must not receive Token Plan reminders")

	// Latches recorded under logical scope key 'tokenplan' while subscription rows remain untouched
	var metaExp model.SiteSubscriptionPoolMeta
	require.NoError(t, model.DB.Where("user_subscription_id = ?", subExp.Id).First(&metaExp).Error)
	assert.Equal(t, model.TokenPlanNotifySiteKey, metaExp.SiteKey)
	assert.NotZero(t, metaExp.ExpiryRemindStage)

	for _, subID := range []int{subExp.Id, subLow.Id} {
		var reloaded model.UserSubscription
		require.NoError(t, model.DB.First(&reloaded, subID).Error)
		assert.Empty(t, reloaded.SiteKey, "full sweep must not rewrite user_subscriptions.site_key")
		assert.EqualValues(t, 0, reloaded.EntitlementVersion, "full sweep must not convert window subscriptions to credit pools")
	}

	// 3. Idempotency: immediate second full sweep must not send duplicate 7d or low-balance alerts
	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Len(t, collector.forUser(uExpiry.Id), 1)
	assert.Len(t, collector.forUser(uLow.Id), 1)
	assert.GreaterOrEqual(t, res.Expiry7dSent, 1)
	assert.GreaterOrEqual(t, res.LowQuotaSent, 1)

	// 4. User opts out in real time -> subsequent full sweep sends nothing even on a fresh subscription
	require.NoError(t, model.SetUserSiteRemindDisabled(uExpiry.Id, model.TokenPlanNotifySiteKey, true))
	createTokenPlanWindowSubForTest(t, uExpiry.Id, 2*86400, 30_000_000, 0)
	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Len(t, collector.forUser(uExpiry.Id), 1, "user opt-out must suppress Token Plan reminders in full sweep")

	// 5. User opts back in -> full sweep delivers for the un-reminded subscription window (2d within 7d threshold)
	// Disable old threshold mask check on the opted-out sub by clearing only meta latches of that fresh row is not needed:
	// claim latches were NOT written while user was opted out (ScopeClaim skips disabledUsers before claiming).
	require.NoError(t, model.SetUserSiteRemindDisabled(uExpiry.Id, model.TokenPlanNotifySiteKey, false))
	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Len(t, collector.forUser(uExpiry.Id), 2, "opt-in again must allow reminders for subscriptions whose latches were not claimed during opt-out")
}

// TestRunSitePoolRemindOnceTokenPlanDefaultOffAndNoWindowSubs verifies the safety invariants:
// (a) with enabled=false (the default), full sweep never touches Token Plan subscribers even if thresholds match;
// (b) when no active site_key=” window subscriptions exist, tokenplan is not forced into scope keys.
func TestRunSitePoolRemindOnceTokenPlanDefaultOffAndNoWindowSubs(t *testing.T) {
	collector := setupTokenPlanScheduledRemindTest(t)

	u := createTokenPlanNotifyUserForTest(t, "tp-sched-off")
	// Expires in 12h AND remaining 1% -> would match both expiry_1d and low_balance if enabled
	createTokenPlanWindowSubForTest(t, u.Id, 12*3600, 10_000_000, 9_900_000)

	// Explicitly disabled config (same as default on a fresh instance)
	en := false
	_, err := model.SaveSiteNotifyConfig(model.TokenPlanNotifySiteKey, model.SiteNotifyConfigPatch{
		Enabled: &en, ExpiryDays: []int{7, 1}, LowBalancePercent: new(10.0),
	})
	require.NoError(t, err)

	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)
	assert.Empty(t, collector.forUser(u.Id), "disabled tokenplan scope must never send reminders during full sweep")

	var metaCnt int64
	require.NoError(t, model.DB.Model(&model.SiteSubscriptionPoolMeta{}).
		Where("user_subscription_id IN (SELECT id FROM user_subscriptions WHERE user_id = ?)", u.Id).Count(&metaCnt).Error)
	assert.Zero(t, metaCnt, "disabled full sweep must not write latch meta rows")

	// Remove active site_key='' subscriptions belonging to this test -> window scope key should disappear
	model.DB.Where("user_id = ?", u.Id).Delete(&model.UserSubscription{})
	var otherWinSubs int64
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).
		Where("site_key = '' AND coding_enabled = ? AND status = 'active' AND end_time > ?", true, time.Now().Unix()).
		Count(&otherWinSubs).Error)
	if otherWinSubs == 0 {
		keys, err := model.ListActiveSitePoolSiteKeys(context.Background())
		require.NoError(t, err)
		assert.NotContains(t, keys, model.TokenPlanNotifySiteKey, "tokenplan scope should only be listed when active window subscriptions exist")
	}
}

// TestRunSitePoolRemindOnceMixedCreditSiteAndTokenPlanIsolation ensures that during a full sweep,
// a user holding BOTH a credit-site pool and a Token Plan window subscription receives each reminder
// from its own scope with its own units, site_key, and link — never cross-merged into one bucket.
func TestRunSitePoolRemindOnceMixedCreditSiteAndTokenPlanIsolation(t *testing.T) {
	collector := setupTokenPlanScheduledRemindTest(t)
	siteKey := "wb-mix-" + strconv.FormatInt(time.Now().UnixNano(), 36)
	u := createTokenPlanNotifyUserForTest(t, "tp-mix")

	// Token Plan window subscription expiring in 20h ($50 left)
	tpSub := createTokenPlanWindowSubForTest(t, u.Id, 20*3600, 25_000_000, 0)

	// Credit-site topup pool expiring in 6 days (1200 of 6000 credits left -> 80%, not low balance)
	plan := model.SubscriptionPlan{
		Title: "MixTopup", SiteKey: siteKey, EntitlementVersion: 1, CodingEnabled: true, Enabled: true,
		DurationUnit: "day", DurationValue: 365, PriceAmount: 19.9, TotalAmount: 6000 * 50000,
	}
	require.NoError(t, model.DB.Create(&plan).Error)
	require.NoError(t, model.SetSitePlanPoolKindTx(model.DB, plan.Id, siteKey, model.CreditPoolKindTopup))
	t.Cleanup(func() {
		model.DB.Where("id = ?", plan.Id).Delete(&model.SubscriptionPlan{})
	})
	csiteSub := model.UserSubscription{
		UserId: u.Id, PlanId: plan.Id, SiteKey: siteKey, EntitlementVersion: 1, QuotaPerCredit: 50000,
		Status: "active", CodingEnabled: true, StartTime: time.Now().Unix() - 86400, EndTime: time.Now().Unix() + 6*86400,
		AmountTotal: 6000 * 50000, AmountUsed: 4800 * 50000,
	}
	require.NoError(t, model.DB.Create(&csiteSub).Error)
	require.NoError(t, model.DB.Create(&model.SiteSubscriptionPoolMeta{
		UserSubscriptionId: csiteSub.Id, SiteKey: siteKey, PoolKind: model.CreditPoolKindTopup, UpdatedAt: time.Now().Unix(),
	}).Error)
	t.Cleanup(func() {
		model.DB.Where("user_subscription_id = ?", csiteSub.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("id = ?", csiteSub.Id).Delete(&model.UserSubscription{})
	})

	en := true
	_, err := model.SaveSiteNotifyConfig(siteKey, model.SiteNotifyConfigPatch{
		Enabled: &en, ExpiryDays: []int{7, 1}, LowBalancePercent: new(10.0), AllowSMS: boolPtrS(false),
	})
	require.NoError(t, err)
	_, err = model.SaveSiteNotifyConfig(model.TokenPlanNotifySiteKey, model.SiteNotifyConfigPatch{
		Enabled: &en, ExpiryDays: []int{7, 1}, LowBalancePercent: new(10.0), AllowSMS: boolPtrS(false),
	})
	require.NoError(t, err)
	t.Cleanup(func() {
		model.DB.Where("site_key = ?", siteKey).Delete(&model.SiteNotifyConfig{})
	})

	_, err = RunSitePoolRemindOnce(context.Background())
	require.NoError(t, err)

	msgs := collector.forUser(u.Id)
	require.Len(t, msgs, 2, "must receive one reminder from tokenplan scope and one from credit-site scope")

	var sawTP, sawSite bool
	for _, m := range msgs {
		if strings.Contains(m.body, "tokenplan.apiduo.cn/console") {
			sawTP = true
			assert.Contains(t, m.body, "Token Plan 订阅")
			assert.Contains(t, m.body, "$50.00")
			assert.NotContains(t, m.body, "加量包池")
		} else {
			sawSite = true
			assert.Contains(t, m.body, "积分")
			assert.NotContains(t, m.body, "Token Plan")
		}
	}
	assert.True(t, sawTP, "Token Plan scope message must be present")
	assert.True(t, sawSite, "Credit-site scope message must be present")

	// Token Plan latches must carry site_key='tokenplan'; credit-site meta keeps its own site_key
	var metaTP model.SiteSubscriptionPoolMeta
	require.NoError(t, model.DB.Where("user_subscription_id = ?", tpSub.Id).First(&metaTP).Error)
	assert.Equal(t, model.TokenPlanNotifySiteKey, metaTP.SiteKey)

	var metaSite model.SiteSubscriptionPoolMeta
	require.NoError(t, model.DB.Where("user_subscription_id = ?", csiteSub.Id).First(&metaSite).Error)
	assert.Equal(t, siteKey, metaSite.SiteKey)
}
