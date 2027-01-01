package model

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupTokenPlanNotifyTestDB(t *testing.T) *SiteNotifyConfig {
	t.Helper()
	setupSiteTestDB(t)
	require.NoError(t, DB.AutoMigrate(&UserSubscription{}))
	require.NoError(t, EnsureSiteProfileSchema())
	require.NoError(t, EnsureSitePoolStatsSchema())
	require.NoError(t, EnsureSiteNotifyTables())
	require.NoError(t, EnsureSiteUserRemindPrefTables())
	t.Setenv("APIDUO_CODING_HOSTS", "tokenplan.apiduo.cn")
	t.Setenv("APIDUO_CODING_PUBLIC_ORIGIN", "https://tokenplan.apiduo.cn")
	DB.Exec("DELETE FROM user_subscriptions WHERE site_key = ''")
	DB.Exec("DELETE FROM apiduo_site_user_remind_prefs WHERE site_key = ?", TokenPlanNotifySiteKey)
	return defaultGatewaySurfaceNotifyConfig(TokenPlanNotifySiteKey)
}

func TestTokenPlanNotifyScopeDefaultsDisabledAndDoesNotTouchSubscriptions(t *testing.T) {
	cfg := setupTokenPlanNotifyTestDB(t)
	ctx := context.Background()
	now := time.Now().Unix()

	// Real subscription with site_key="" and window quota settings (EntitlementVersion=0)
	sub := UserSubscription{
		UserId: 70001, PlanId: 4, SiteKey: "", EntitlementVersion: 0, QuotaPerCredit: 0,
		AmountTotal: 22500000, AmountUsed: 20000000, Status: "active", CodingEnabled: true,
		CodingWindow5hQuota: 5000000, CodingWindowWeekQuota: 22500000,
		StartTime: now - 86400, EndTime: now + 2*86400, // expires in 2 days (within 3d threshold)
	}
	require.NoError(t, DB.Create(&sub).Error)
	defer DB.Where("id = ?", sub.Id).Delete(&UserSubscription{})

	// 1. Unconfigured notify config for tokenplan defaults to Enabled=false -> nothing claimed even though preview/days match
	assert.False(t, cfg.Enabled)
	_, err := SaveSiteNotifyConfig(TokenPlanNotifySiteKey, SiteNotifyConfigPatch{ExpiryDays: []int{7, 3, 1}})
	require.NoError(t, err)
	cfgSaved := LoadSiteNotifyConfig(TokenPlanNotifySiteKey)
	assert.False(t, cfgSaved.Enabled, "Token Plan scope must stay disabled by default until operator explicitly enables")
	exps, err := ScopeClaimSitePoolExpiryAlerts(ctx, TokenPlanNotifySiteKey, cfgSaved, 50)
	require.NoError(t, err)
	assert.Empty(t, exps)

	// 2. Explicitly enable the scope -> preview returns items but does NOT write latches
	require.NoError(t, DB.Model(&SiteNotifyConfig{}).Where("site_key = ?", TokenPlanNotifySiteKey).Update("enabled", true).Error)
	cfgOn := LoadSiteNotifyConfig(TokenPlanNotifySiteKey)
	require.True(t, cfgOn.Enabled)
	pv, err := ScopePreviewSitePoolReminders(ctx, TokenPlanNotifySiteKey, cfgOn, 50)
	require.NoError(t, err)
	assert.Len(t, pv, 1, "preview should find the expiring window subscription")

	var metaCnt int64
	DB.Model(&SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", sub.Id).Count(&metaCnt)
	assert.Equal(t, int64(0), metaCnt, "preview must not write meta latches")

	// 3. Claim returns item, writes meta latch under scope site_key='tokenplan', leaves user_subscriptions untouched
	exps, err = ScopeClaimSitePoolExpiryAlerts(ctx, TokenPlanNotifySiteKey, cfgOn, 50)
	require.NoError(t, err)
	require.Len(t, exps, 1)
	assert.Equal(t, 3, exps[0].Days, "2-day remaining window subscription should match 3d threshold")
	assert.Equal(t, modelWindowKind(), exps[0].PoolKind)

	var after UserSubscription
	require.NoError(t, DB.First(&after, sub.Id).Error)
	assert.Equal(t, "", after.SiteKey, "subscription site_key must remain ''")
	assert.Equal(t, 0, after.EntitlementVersion, "entitlement_version must remain 0")
	assert.Equal(t, int64(0), after.QuotaPerCredit, "quota_per_credit must remain 0")
	assert.Equal(t, int64(5000000), after.CodingWindow5hQuota, "window quotas must remain untouched")

	var meta SiteSubscriptionPoolMeta
	require.NoError(t, DB.Where("user_subscription_id = ?", sub.Id).First(&meta).Error)
	assert.Equal(t, TokenPlanNotifySiteKey, meta.SiteKey)
	assert.NotZero(t, meta.ExpiryRemindStage)

	// Second claim must not re-send the 3d threshold (may legitimately send another still-unsent entered threshold like 7d)
	exps2, err := ScopeClaimSitePoolExpiryAlerts(ctx, TokenPlanNotifySiteKey, cfgOn, 50)
	require.NoError(t, err)
	for _, e := range exps2 {
		assert.NotEqual(t, exps[0].Days, e.Days, "same threshold must never be sent twice for the same end_time")
	}

	// 4. User opt-out via remind-pref disables further threshold alerts for a new subscription
	require.NoError(t, SetUserSiteRemindDisabled(sub.UserId, TokenPlanNotifySiteKey, true))
	assert.True(t, IsUserSiteRemindDisabled(sub.UserId, TokenPlanNotifySiteKey))
	sub2 := sub
	sub2.Id = 0
	sub2.EndTime = now + 20*3600 // 20h -> matches 1d threshold
	require.NoError(t, DB.Create(&sub2).Error)
	defer DB.Where("id = ?", sub2.Id).Delete(&UserSubscription{})
	exps3, err := ScopeClaimSitePoolExpiryAlerts(ctx, TokenPlanNotifySiteKey, cfgOn, 50)
	require.NoError(t, err)
	assert.Empty(t, exps3, "opted-out user must not receive reminders")
}

func modelWindowKind() string { return CreditPoolKindSubscription }
