package service

import (
	"context"
		"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTokenPlanNotifyScopeSweepDeliversUSDQuotaTextAndRespectsDefaultOff(t *testing.T) {
	require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionPlan{}, &model.CodingPlanToken{}, &model.SystemTask{}, &model.SystemTaskLock{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())
	require.NoError(t, model.EnsureSiteNotifyTables())
	require.NoError(t, model.EnsureSiteUserRemindPrefTables())
	t.Setenv("APIDUO_CODING_HOSTS", "tokenplan.apiduo.cn")
	t.Setenv("APIDUO_CODING_PUBLIC_ORIGIN", "https://tokenplan.apiduo.cn")

	prevQ := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	defer func() { common.QuotaPerUnit = prevQ }()

	prevNotify := sitePoolRemindNotifyFn
	defer func() { sitePoolRemindNotifyFn = prevNotify }()
	siteSmsSendFnOrig := siteSmsSendFn
	defer func() { siteSmsSendFn = siteSmsSendFnOrig }()
	siteSmsSendFn = func(_ context.Context, _ *model.ResolvedSiteSMSCredentials, _, _ string, _ string) error { return nil } // prevent real SMS

	var sent []dto.Notify
	sitePoolRemindNotifyFn = func(userId int, userEmail string, userSetting dto.UserSetting, data dto.Notify) error {
		sent = append(sent, data)
		return nil
	}

	user := model.User{
		Username: "tp-notify-scope-u", Password: "x", AffCode: "tpnscope1", Role: 1, Status: common.UserStatusEnabled,
		Email: "tpnotify@example.test", AuthVersion: 1,
	}
	require.NoError(t, model.DB.Create(&user).Error)
	require.NoError(t, model.DB.Model(&model.User{}).Where("id = ?", user.Id).Update("setting", `{"language":"zh-CN","notify_type":"email"}`).Error)

	now := time.Now().Unix()
	sub := model.UserSubscription{
		UserId: user.Id, PlanId: 4, SiteKey: "", EntitlementVersion: 0, QuotaPerCredit: 0,
		Status: "active", CodingEnabled: true, StartTime: now - 86400, EndTime: now + 20*3600,
		AmountTotal: 25_000_000, AmountUsed: 0, // $50 quota remaining
	}
	require.NoError(t, model.DB.Create(&sub).Error)

	defer func() {
		model.DB.Where("user_subscription_id = ?", sub.Id).Delete(&model.SiteSubscriptionPoolMeta{})
		model.DB.Where("id = ?", sub.Id).Delete(&model.UserSubscription{})
		model.DB.Where("site_key = ?", model.TokenPlanNotifySiteKey).Delete(&model.SiteNotifyConfig{})
		model.DB.Where("site_key = ? AND user_id = ?", model.TokenPlanNotifySiteKey, user.Id).Delete(&model.SiteUserRemindPref{})
		model.DB.Where("id = ?", user.Id).Delete(&model.User{})
	}()

	// 1. Default disabled scope -> sweep sends nothing
	res1, err := RunSitePoolRemindForSite(context.Background(), model.TokenPlanNotifySiteKey)
	require.NoError(t, err)
	assert.Empty(t, sent)
	_ = res1

	// 2. Enable with custom message template testing semantic variables -> delivers USD amount + tokenplan console URL
	en := true
	expDays := []int{7, 1}
	customBody := "套餐：{{pool_name}}；剩余：{{credits}} 美元；剩余天数：{{days}}；站点：{{site_name}}"
	_, err = model.SaveSiteNotifyConfig(model.TokenPlanNotifySiteKey, model.SiteNotifyConfigPatch{
		Enabled: &en, ExpiryDays: expDays, AllowSMS: boolPtrS(false), CustomExpiryBody: &customBody,
	})
	require.NoError(t, err)

	res2, err := RunSitePoolRemindForSite(context.Background(), model.TokenPlanNotifySiteKey)
	require.NoError(t, err)
	require.NotEmpty(t, sent, "expected reminder delivered once enabled, got res=%+v", res2)
	body := sent[0].Content
	assert.Contains(t, body, "Token Plan 订阅", "pool_name must be Token Plan 订阅, not 加量包池")
	assert.Contains(t, body, "50", "credits variable must show USD amount 50")
	assert.Contains(t, body, "https://tokenplan.apiduo.cn/console", "console link must point to tokenplan host")
	assert.NotContains(t, body, "加量包池")

	// 3. Opt-out user receives nothing on a new threshold after latches cleared
	require.NoError(t, model.SetUserSiteRemindDisabled(user.Id, model.TokenPlanNotifySiteKey, true))
	model.DB.Model(&model.SiteSubscriptionPoolMeta{}).Where("user_subscription_id = ?", sub.Id).Update("expiry_remind_stage", 0)
	sent = nil
	_, err = RunSitePoolRemindForSite(context.Background(), model.TokenPlanNotifySiteKey)
	require.NoError(t, err)
	assert.Empty(t, sent)
}

func boolPtrS(b bool) *bool { return &b }