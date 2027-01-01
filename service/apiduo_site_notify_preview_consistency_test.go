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

func TestSiteNotifyPreviewConsistentWithActualDelivery(t *testing.T) {
	users := []model.User{
		{Username: "npc-u-a", Password: "x", AffCode: "npc-aff-a", Role: 1, Status: common.UserStatusEnabled},
		{Username: "npc-u-b", Password: "x", AffCode: "npc-aff-b", Role: 1, Status: common.UserStatusEnabled},
	}
	if sqlDB, err := model.DB.DB(); err == nil {
		sqlDB.SetMaxOpenConns(1)
	}
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.Option{}, &model.UserIdentity{}))
	require.NoError(t, model.EnsureSiteProfileSchema())
	require.NoError(t, model.EnsureSitePoolStatsSchema())
	require.NoError(t, model.EnsureSiteNotifyTables())
	require.NoError(t, model.EnsureSiteUserRemindPrefTables())

	t.Setenv("APIDUO_PHONE_PEPPER", "test-pepper-consistency-123456")

	sk := "site-preview-consist"

	cleanup := func() {
		var ids []int
		model.DB.Unscoped().Model(&model.UserSubscription{}).Where("site_key = ?", sk).Pluck("id", &ids)
		if len(ids) > 0 {
			model.DB.Where("user_subscription_id IN ?", ids).Delete(&model.SiteSubscriptionPoolMeta{})
			model.DB.Unscoped().Where("id IN ?", ids).Delete(&model.UserSubscription{})
		}
		model.DB.Where("site_key = ?", sk).Delete(&model.SiteNotifyConfig{})
		model.DB.Where("site_key = ?", sk).Delete(&model.SiteUserRemindPref{})
		model.DB.Where("site_key = ?", sk).Delete(&model.SiteSmsNotifyDailyCount{})
		model.DB.Where("id IN ?", []int{users[0].Id, users[1].Id}).Delete(&model.User{})
		model.DB.Where("user_id IN ?", []int{users[0].Id, users[1].Id}).Delete(&model.UserIdentity{})
	}
	cleanup()
	defer cleanup()

	for i := range users {
		require.NoError(t, model.DB.Create(&users[i]).Error)
	}
	_, err := model.PutUserIdentityWithTx(model.DB, users[0].Id, model.AuthIdentityProviderMobile, "", "+8613900000001", "")
	require.NoError(t, err)
	_, err = model.PutUserIdentityWithTx(model.DB, users[1].Id, model.AuthIdentityProviderMobile, "", "+8613900000002", "")
	require.NoError(t, err)

	prevSms := siteSmsSendFn
	prevNotify := sitePoolRemindNotifyFn
	defer func() { siteSmsSendFn = prevSms; sitePoolRemindNotifyFn = prevNotify }()

	now := time.Now().Unix()
	type fixture struct {
		uid    int
		days   int64
		usedQ  int64
		optOut bool
	}
	// u-a: 1d-expiry pool (opted OUT -> should NOT be notified) and low-balance pool? u-a opted out so 0 items.
	// u-b: 2d-expiry pool (within [3,1] -> 3d tier) + 4% low balance pool
	fixtures := []fixture{
		{users[0].Id, 1, 0, true},
		{users[1].Id, 2, 0, false},
		{users[1].Id, 20, 96 * 50000, false}, // 4% remaining < 25%
	}
	for _, f := range fixtures {
		s := model.UserSubscription{
			UserId: f.uid, PlanId: 72, SiteKey: sk, Status: "active",
			StartTime: now - 86400, EndTime: now + f.days*86400,
			AmountTotal: 100 * 50000, AmountUsed: f.usedQ, QuotaPerCredit: 50000, CodingEnabled: true,
		}
		require.NoError(t, model.DB.Create(&s).Error)
		require.NoError(t, model.DB.Create(&model.SiteSubscriptionPoolMeta{
			UserSubscriptionId: s.Id, SiteKey: sk, PoolKind: model.CreditPoolKindTopup, UpdatedAt: now,
		}).Error)
	}
	require.NoError(t, model.SetUserSiteRemindDisabled(users[0].Id, sk, true))

	cfg, err := model.SaveSiteNotifyConfig(sk, model.SiteNotifyConfigPatch{
		Enabled: boolPtr2(true), ExpiryDays: []int{3, 1}, LowBalancePercent: floatPtr2(25),
		AllowSMS: boolPtr2(true), SMSProvider: strPtr2("volc"),
		VolcAK: strPtr2("AKfake"), VolcSK: strPtr2("SKfake"), VolcSignName: strPtr2("TestSign"), VolcSmsAccount: strPtr2("acct"),
		ExpiryTemplateID: strPtr2("ST_exp"), LowTemplateID: strPtr2("ST_low"),
	})
	require.NoError(t, err)
	require.True(t, cfg.AllowSMS)

	// Dry-run preview (read-only)
	pv, err := model.PreviewSitePoolRemindersForSite(context.Background(), sk, model.LoadSiteNotifyConfig(sk), 100)
	require.NoError(t, err)
	pvExpUsers, pvLowUsers := map[int]int{}, map[int]int{}
	for _, it := range pv {
		if it.Kind == "expiry" {
			pvExpUsers[it.Sub.UserId]++
			assert.Equal(t, "expiry_3d", it.Stage)
		} else {
			pvLowUsers[it.Sub.UserId]++
		}
	}
	assert.Equal(t, map[int]int{users[1].Id: 1}, pvExpUsers, "only opted-in u-b's 2d pool previews as expiry_3d")
	assert.Equal(t, map[int]int{users[1].Id: 1}, pvLowUsers, "only u-b's 4% pool previews as low_balance")

	// Actual delivery with mocked SMS/notify sinks
	sentPhones := []string{}
	tmpls := []string{}
	siteSmsSendFn = func(ctx context.Context, cred *model.ResolvedSiteSMSCredentials, templateID, paramsJSON, phone string) error {
		tmpls = append(tmpls, templateID)
		sentPhones = append(sentPhones, phone)
		return nil
	}
	notifyCount := 0
	sitePoolRemindNotifyFn = func(userId int, email string, s dto.UserSetting, n dto.Notify) error { notifyCount++; return nil }

	res, err := RunSitePoolRemindForSite(context.Background(), sk)
	require.NoError(t, err)
	assert.Equal(t, 2, res.SMSSent, "2 SMS expected")
	assert.ElementsMatch(t, []string{"ST_exp", "ST_low"}, tmpls, "actual engine must send expiry + low SMS matching preview")
	assert.Equal(t, []string{"+8613900000002", "+8613900000002"}, sentPhones)
	assert.Equal(t, 0, notifyCount)

	// After actual delivery, a second preview must be empty (latches set) and second run must send 0 SMS
	pv2, err := model.PreviewSitePoolRemindersForSite(context.Background(), sk, model.LoadSiteNotifyConfig(sk), 100)
	require.NoError(t, err)
	assert.Empty(t, pv2, "after delivery latches are set so preview must be empty")
	tmpls = nil
	res2, err := RunSitePoolRemindForSite(context.Background(), sk)
	require.NoError(t, err)
	assert.Empty(t, tmpls, "second sweep must not re-send claimed alerts")
	assert.Equal(t, 0, res2.SMSSent)
}

func boolPtr2(b bool) *bool        { return &b }
func floatPtr2(f float64) *float64 { return &f }
func strPtr2(s string) *string     { return &s }
