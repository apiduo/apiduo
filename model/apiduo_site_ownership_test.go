package model

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSiteCannotClaimMainSitePlansOrStaticHosts(t *testing.T) {
	setupSiteTestDB(t)
	ctx := context.Background()

	// Main-site generic plan (site_key == "")
	mainPlan := SubscriptionPlan{
		Title: "Main Lite", PriceAmount: 9.9, Currency: "CNY",
		DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
		Enabled: true, CodingEnabled: true, TotalAmount: 25_000_000,
		CodingWindow5hQuota: 5_000_000, CodingWindowWeekQuota: 25_000_000,
		CodingConcurrencyLimit: 4, CodingTokenLimit: 5,
		CodingModelPrefixes: `["kimi-k3"]`, QuotaResetPeriod: SubscriptionResetNever,
	}
	require.NoError(t, DB.Create(&mainPlan).Error)

	// 1) Cannot bind main-site plan via draft save
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-sub", EcosystemWorkBuddy, "wb-sub.apiduo.cn", "", "tester")
	require.NoError(t, err)
	doc.PlanIDs = []int{mainPlan.Id}
	_, _, err = SaveSiteProfileDraft(ctx, "wb-sub", 1, doc)
	require.Error(t, err, "must not claim main site_key='' plan")

	// 2) Cannot modify/claim main-site plan via UpsertSiteCodingPlanTx
	_, err = UpsertSiteCodingPlanTx(ctx, "wb-sub", SitePlanUpsertInput{
		PlanID: mainPlan.Id, Title: "Hijacked", SalePriceCNY: 1, TotalQuota: 500000, Enabled: true,
	})
	require.Error(t, err)
	var after SubscriptionPlan
	require.NoError(t, DB.First(&after, mainPlan.Id).Error)
	assert.Equal(t, "Main Lite", after.Title)
	assert.Equal(t, "", after.SiteKey, "main plan site_key must remain untouched")

	// 3) Cannot claim APIDUO_CODING_HOSTS static host
	t.Setenv("APIDUO_CODING_HOSTS", "tokenplan.apiduo.cn")
	_, _, err = CreateSiteProfileDraft(ctx, "evil-tp", EcosystemWorkBuddy, "tokenplan.apiduo.cn", "", "tester")
	require.Error(t, err)

	// 4) Optimistic lock mismatch returns ErrSiteProfileVersionConflict
	_, _, err = SaveSiteProfileDraft(ctx, "wb-sub", 999, doc)
	require.True(t, errors.Is(err, ErrSiteProfileVersionConflict))
}

func TestSiteContextLabelRespectsCustomQ(t *testing.T) {
	setupSiteTestDB(t)
	ctx := context.Background()
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-q10", EcosystemWorkBuddy, "wb-q10.apiduo.cn", "", "tester")
	require.NoError(t, err)
	doc.Unit.QuotaPerUnit = 50000
	doc.Models = []SiteModelRate{
		{PublicID: "deepseek-v4.1-flash", TargetID: "deepseek-v4.1-flash", Enabled: true, PinCredits: 22, POutCredits: 88, PCrCredits: 0.4},
	}
	plan, err := UpsertSiteCodingPlanTx(ctx, "wb-q10", SitePlanUpsertInput{
		Title: "体验包", SalePriceCNY: 19.9, TotalQuota: 500_000_000, WindowShortQuota: 100_000_000, WindowLongQuota: 250_000_000,
		Concurrency: 3, TokenLimit: 5, Enabled: true, TargetPrefixes: []string{"deepseek-v4.1-flash"},
	})
	require.NoError(t, err)
	doc.PlanIDs = []int{plan.Id}
	doc.Settlement.Methods = []string{"alipay", "wechat"}
	latest, err := GetSiteProfileByKey(ctx, "wb-q10")
	require.NoError(t, err)
	_, norm, err := SaveSiteProfileDraft(ctx, "wb-q10", latest.LockRevision, doc)
	require.NoError(t, err)
	latest2, err := GetSiteProfileByKey(ctx, "wb-q10")
	require.NoError(t, err)
	_, _, err = PublishSiteProfile(ctx, "wb-q10", latest2.LockRevision, &norm, "test", "tester")
	require.NoError(t, err)
	sc := PublicSiteContextForHost("wb-q10.apiduo.cn")
	require.NotNil(t, sc)
	models := sc["models"].([]map[string]any)
	require.Len(t, models, 1)
	assert.Equal(t, "0.11x", models[0]["credits_label"], "at Q=50,000 pin=22 must still display 0.11x")
	assert.InDelta(t, 0.11, models[0]["multiple"].(float64), 0.001)
}
