package model

import (
	"context"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupSiteTestDB(t *testing.T) {
	t.Helper()
	truncateTables(t)
	require.NoError(t, EnsureSiteProfileSchema())
	// Global TestMain SQLite persists across -count runs and truncateTables does not cover site tables.
	cleanSiteTables := func() {
		for _, m := range []any{&SiteProfile{}, &SiteProfileRevision{}, &SitePlanPoolMeta{}, &SiteSubscriptionPoolMeta{}} {
			if DB.Migrator().HasTable(m) {
				_ = DB.Unscoped().Where("1 = 1").Delete(m).Error
			}
		}
	}
	cleanSiteTables()
	t.Cleanup(cleanSiteTables)
	siteDraftMu.Lock()
	siteSnapshotPtr.Store(emptySiteSnapshot())
	siteDraftMu.Unlock()
	t.Cleanup(func() {
		siteDraftMu.Lock()
		siteSnapshotPtr.Store(emptySiteSnapshot())
		siteDraftMu.Unlock()
	})
}

func TestSiteProfileValidationAndHostRules(t *testing.T) {
	// Valid default WorkBuddy doc
	doc, err := BuildDefaultSiteDoc("workbuddy", EcosystemWorkBuddy, "workbuddy.tokenduo.cn:443")
	require.NoError(t, err)
	assert.Equal(t, "workbuddy.tokenduo.cn", doc.Hosts[0])
	assert.Equal(t, "https://workbuddy.tokenduo.cn", doc.PublicOrigin)
	assert.False(t, doc.Settlement.AllowBalancePay)

	// Reject public_origin host not in hosts
	bad := doc
	bad.PublicOrigin = "https://evil.example.com"
	_, err = NormalizeAndValidateSiteDoc(bad, false)
	require.Error(t, err)

	// Reject 0.00x free-label model
	bad2 := doc
	bad2.Models = []SiteModelRate{{PublicID: "m1", TargetID: "m1", Enabled: true, PinCredits: 0, POutCredits: 0}}
	_, err = NormalizeAndValidateSiteDoc(bad2, false)
	require.Error(t, err)

	// Reject duplicate case-insensitive public_id
	bad3 := doc
	bad3.Models = []SiteModelRate{
		{PublicID: "Foo", TargetID: "foo", Enabled: true, PinCredits: 2},
		{PublicID: "foo", TargetID: "bar", Enabled: true, PinCredits: 2},
	}
	_, err = NormalizeAndValidateSiteDoc(bad3, false)
	require.Error(t, err)

	// Reject hardcoded API keys in prompt_template
	bad4 := doc
	bad4.Onboarding[0].PromptTemplate = "use sk-abcdefghijklmnopqrstuvwxyz0123456789"
	_, err = NormalizeAndValidateSiteDoc(bad4, false)
	require.Error(t, err)

	// Reject XSS angle brackets in hero
	bad5 := doc
	bad5.Hero.TitleHl = "<script>x</script>"
	_, err = NormalizeAndValidateSiteDoc(bad5, false)
	require.Error(t, err)
}

func TestSitePublishVisibilityCNYChargeAndModelIsolation(t *testing.T) {
	setupSiteTestDB(t)
	ctx := context.Background()

	// Legacy plan on default site (site_key="")
	legacyPlan := SubscriptionPlan{
		Title: "Legacy Lite", PriceAmount: 9.9, Currency: "USD",
		DurationUnit: SubscriptionDurationMonth, DurationValue: 1,
		Enabled: true, CodingEnabled: true, TotalAmount: 25_000_000,
		CodingWindow5hQuota: 2_500_000, CodingWindowWeekQuota: 25_000_000,
		CodingConcurrencyLimit: 4, CodingTokenLimit: 5,
		CodingModelPrefixes: `["legacy-model"]`,
		QuotaResetPeriod:    SubscriptionResetNever,
	}
	require.NoError(t, DB.Create(&legacyPlan).Error)

	// Create independent site
	_, doc, err := CreateSiteProfileDraft(ctx, "wb-site", EcosystemWorkBuddy, "wb.tokenduo.cn", "", "tester")
	require.NoError(t, err)
	assert.False(t, doc.Settlement.AllowBalancePay)

	// Duplicate host must be rejected
	_, _, err = CreateSiteProfileDraft(ctx, "wb-other", EcosystemWorkBuddy, "wb.tokenduo.cn", "", "tester")
	require.Error(t, err)

	// Duplicate site_key must be rejected
	_, _, err = CreateSiteProfileDraft(ctx, "wb-site", EcosystemWorkBuddy, "other.tokenduo.cn", "", "tester")
	require.Error(t, err)

	// Create two site plans with increasing unit credits value
	planA, err := UpsertSiteCodingPlanTx(ctx, "wb-site", SitePlanUpsertInput{
		Title: "体验包", SalePriceCNY: 19, SalePriceFen: 1900, TotalQuota: 2000 * 500000,
		WindowShortQuota: 400 * 500000, WindowLongQuota: 1200 * 500000,
		Concurrency: 3, TokenLimit: 5, DurationUnit: "month", DurationValue: 1, Enabled: true,
		TargetPrefixes: []string{"ds-target"},
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, planA.EntitlementVersion)
	assert.EqualValues(t, "CNY", planA.Currency)

	// Price inversion check (large tier with worse per-credit price must fail)
	_, err = UpsertSiteCodingPlanTx(ctx, "wb-site", SitePlanUpsertInput{
		Title: "倒挂档", SalePriceCNY: 199, SalePriceFen: 19900, TotalQuota: 1000 * 500000,
		WindowShortQuota: 100 * 500000, WindowLongQuota: 500 * 500000,
		Concurrency: 3, TokenLimit: 5, DurationUnit: "month", DurationValue: 1, Enabled: true,
	})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "inversion")

	planB, err := UpsertSiteCodingPlanTx(ctx, "wb-site", SitePlanUpsertInput{
		Title: "标准版", SalePriceCNY: 59, SalePriceFen: 5900, TotalQuota: 7000 * 500000,
		WindowShortQuota: 1400 * 500000, WindowLongQuota: 4200 * 500000,
		Concurrency: 6, TokenLimit: 5, DurationUnit: "month", DurationValue: 1, Enabled: true,
	})
	require.NoError(t, err)

	// Add models to draft then save draft & publish
	doc.Models = []SiteModelRate{
		{PublicID: "deepseek-v4.1-flash", TargetID: "ds-target", Enabled: true, PinCredits: 2.2, POutCredits: 8.8, PCrCredits: 0.04},
		{PublicID: "kimi-k3", TargetID: "kimi-real", Enabled: true, PinCredits: 32.4, POutCredits: 162, PCrCredits: 3.24},
	}
	doc.PlanIDs = []int{planA.Id, planB.Id}
	// Set AllowBalancePay false on planA to verify CNY still works and wallet closed
	lockRev := int64(0)
	p, _ := GetSiteProfileByKey(ctx, "wb-site")
	lockRev = p.LockRevision
	_, savedNorm, err := SaveSiteProfileDraft(ctx, "wb-site", lockRev, doc)
	require.NoError(t, err)
	assert.Len(t, savedNorm.Models, 2)

	rev, pubDoc, err := PublishSiteProfile(ctx, "wb-site", 0, &savedNorm, "first publish", "tester")
	require.NoError(t, err)
	assert.EqualValues(t, 1, rev.Version)
	assert.Equal(t, "wb-site", pubDoc.SiteKey)

	// Host resolution: surface, BrandSite, /api/status branding
	assert.Equal(t, common.SurfaceCoding, common.ApiduoSurfaceForHost("WB.tokenduo.cn:443"))
	bs := common.FindBrandSiteByHost("wb.tokenduo.cn")
	require.NotNil(t, bs)
	assert.Equal(t, "TokenDuo 积分站", bs.SiteName)

	// Plan visibility on Host
	var allPlans []SubscriptionPlan
	require.NoError(t, DB.Find(&allPlans).Error)
	vis := FilterPublicPlansForHost("wb.tokenduo.cn", allPlans)
	assert.Len(t, vis, 2, "site host must only see its own 2 plans")
	visLegacy := FilterPublicPlansForHost("tokenduo.cn", allPlans)
	require.Len(t, visLegacy, 1)
	assert.Equal(t, legacyPlan.Id, visLegacy[0].Id, "legacy host must only see unassigned legacy plans")

	// CNY charge decoupled from display currency: set display currency to CUSTOM "积分"
	_, setErr := SetCodingPlanCurrencySetting(CodingPlanCurrencySetting{Mode: CodingPlanCurrencyCustom, Symbol: "积分", Rate: 50})
	require.NoError(t, setErr)
	t.Cleanup(func() {
		_, _ = SetCodingPlanCurrencySetting(DefaultCodingPlanCurrencySetting())
	})
	charge, err := CodingPlanCNYCharge(planA)
	require.NoError(t, err)
	assert.Equal(t, "19.00", charge.StringFixed(2), "site plan must charge sale CNY even when display currency is CUSTOM")

	// Legacy plan STILL rejects CUSTOM currency (backward compatible)
	_, err = CodingPlanCNYCharge(&legacyPlan)
	require.Error(t, err)

	// External payment product IDs forbidden on site plans
	planACopy := *planA
	planACopy.StripePriceId = "price_123"
	require.Error(t, ValidateCodingPlanConfig(&planACopy))

	// Subscription purchase snapshot: exact allowlist (not merged with global common prefixes)
	// Set global common prefixes to something else
	if common.OptionMap == nil {
		common.OptionMap = make(map[string]string)
	}
	common.OptionMap["CodingPlanCommonModelPrefixes"] = `["glm-*"]`

	user := User{Username: "sitebuyer", Password: "x", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, Quota: 0}
	require.NoError(t, DB.Create(&user).Error)
	var planReloaded SubscriptionPlan
	require.NoError(t, DB.First(&planReloaded, planA.Id).Error)
	sub, err := CreateUserSubscriptionFromPlanTx(DB, user.Id, &planReloaded, "order")
	require.NoError(t, err)
	assert.Equal(t, "wb-site", sub.SiteKey)
	assert.EqualValues(t, 500000, sub.QuotaPerCredit)
	assert.EqualValues(t, 1, sub.EntitlementVersion)

	prefixes := EffectiveSubscriptionModelPrefixesForSub(sub)
	assert.Equal(t, []string{"ds-target"}, prefixes, "site subscription must NOT merge global common prefixes")

	// Model mapping: strict mode maps public_id -> target_id and self-maps target_id
	gin.SetMode(gin.TestMode)
	c, _ := gin.CreateTestContext(nil)
	ApplySiteSubscriptionModelMapping(c, sub)
	rawM, ok := c.Get("token_model_mapping")
	require.True(t, ok)
	m := rawM.(map[string]string)
	assert.Equal(t, "ds-target", m["deepseek-v4.1-flash"])
	assert.Equal(t, "ds-target", m["ds-target"])
	_, hasKimi := m["kimi-k3"]
	assert.False(t, hasKimi, "unbound model kimi-k3 must not be mapped onto this subscription")
	assert.False(t, c.GetBool("token_model_mapping_passthrough"), "passthrough must be false in strict mode")

	// Cross-site user subscription filtering
	subs := []UserSubscription{*sub, {Id: 99, SiteKey: "other-site"}, {Id: 100, SiteKey: ""}}
	filtered := FilterUserSubscriptionsForUser("wb.tokenduo.cn", subs)
	require.Len(t, filtered, 1)
	assert.EqualValues(t, sub.Id, filtered[0].Id)

	// Rollback: publish v2 with changed brand, then rollback to v1 producing v3
	norm2 := savedNorm
	norm2.Brand.SiteName = "改名后的积分站"
	_, _, err = PublishSiteProfile(ctx, "wb-site", 0, &norm2, "rename", "tester")
	require.NoError(t, err)
	assert.Equal(t, common.FindBrandSiteByHost("wb.tokenduo.cn").SiteName, "改名后的积分站")

	rbRev, err := RollbackSiteProfile(ctx, "wb-site", 1, 0, "tester")
	require.NoError(t, err)
	assert.EqualValues(t, 3, rbRev.Version)
	assert.Equal(t, "TokenDuo 积分站", common.FindBrandSiteByHost("wb.tokenduo.cn").SiteName)

	_ = operation_setting.GetGeneralSetting()
	_ = billingexpr.ExprVersion
}
