package router

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupSitePoolGuardTestDB(t *testing.T) {
	t.Helper()
	origDB := model.DB
	dsn := "file:" + t.Name() + "?mode=memory&cache=shared"
	db, err := gorm.Open(sqlite.Open(dsn), &gorm.Config{})
	require.NoError(t, err)
	origLog := model.LOG_DB
	model.DB = db
	model.LOG_DB = db
	common.SetMainDatabaseType(common.DatabaseTypeSQLite)
	t.Cleanup(func() { model.DB = origDB; model.LOG_DB = origLog })
	gin.SetMode(gin.TestMode)
	require.NoError(t, model.DB.AutoMigrate(&model.UserSubscription{}, &model.SubscriptionPlan{}, &model.User{}, &model.CodingPlanReservation{}))
	require.NoError(t, model.EnsureSitePoolQuotaAdjustmentTable())
	require.NoError(t, model.EnsureSitePoolStatsSchema())
	model.DB.Exec("DELETE FROM apiduo_site_pool_quota_adjustments")
}

func TestSitePoolAdminWriteGuardProtectsMergedPools(t *testing.T) {
	setupSitePoolGuardTestDB(t)

	now := time.Now().Unix()
	siteSub := model.UserSubscription{
		UserId: 90001, PlanId: 1, SiteKey: "wb-guard-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
		AmountTotal: 1000 * 50000, AmountUsed: 100 * 50000, StartTime: now - 100, EndTime: now + 30*86400,
		Status: "active", CodingEnabled: true,
	}
	require.NoError(t, model.DB.Create(&siteSub).Error)
	normalSub := model.UserSubscription{
		UserId: 90001, PlanId: 2, SiteKey: "", AmountTotal: 100, AmountUsed: 10,
		StartTime: now - 100, EndTime: now + 86400, Status: "active", CodingEnabled: false,
	}
	require.NoError(t, model.DB.Create(&normalSub).Error)

	r := gin.New()
	// Guard mounted before routes (same pattern as registerApiduoRoutes on apiRouter)
	r.Use(SitePoolAdminWriteGuard())
	// Downstream fake handler simulates upstream AdminInvalidateUserSubscription
	r.POST("/api/subscription/admin/user_subscriptions/:id/invalidate", func(c *gin.Context) {
		id, _ := strconv.Atoi(c.Param("id"))
		model.DB.Model(&model.UserSubscription{}).Where("id = ?", id).Update("status", "cancelled")
		c.JSON(http.StatusOK, gin.H{"success": true})
	})
	r.DELETE("/api/subscription/admin/user_subscriptions/:id", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"success": true})
	})

	// 1. Site pool invalidate without explicit scope -> 409 SITE_POOL_CANCEL_PROTECTED, status unchanged
	reqBody := bytes.NewBufferString(`{}`)
	w := httptest.NewRecorder()
	req, _ := http.NewRequest(http.MethodPost, "/api/subscription/admin/user_subscriptions/"+itoa(siteSub.Id)+"/invalidate", reqBody)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer session-token")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusConflict, w.Code)
	var resp map[string]any
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	assert.Equal(t, "SITE_POOL_CANCEL_PROTECTED", resp["code"])
	var reloaded model.UserSubscription
	require.NoError(t, model.DB.First(&reloaded, siteSub.Id).Error)
	assert.Equal(t, "active", reloaded.Status)

	// 2. DELETE hard-delete on site pool -> 409 SITE_POOL_DELETE_PROTECTED
	w2 := httptest.NewRecorder()
	req2, _ := http.NewRequest(http.MethodDelete, "/api/subscription/admin/user_subscriptions/"+itoa(siteSub.Id), nil)
	req2.Header.Set("Authorization", "Bearer session-token")
	r.ServeHTTP(w2, req2)
	assert.Equal(t, http.StatusConflict, w2.Code)

	// 3. Unauthenticated request (no Authorization header) -> passes guard to downstream auth (not 409 pool code)
	w3 := httptest.NewRecorder()
	req3, _ := http.NewRequest(http.MethodPost, "/api/subscription/admin/user_subscriptions/"+itoa(siteSub.Id)+"/invalidate", bytes.NewBufferString(`{}`))
	r.ServeHTTP(w3, req3)
	assert.Equal(t, http.StatusOK, w3.Code) // reaches downstream fake handler without pool 409

	// Reset status back to active and test explicit entire_pool scope
	model.DB.Model(&model.UserSubscription{}).Where("id = ?", siteSub.Id).Update("status", "active")
	w4 := httptest.NewRecorder()
	req4, _ := http.NewRequest(http.MethodPost, "/api/subscription/admin/user_subscriptions/"+itoa(siteSub.Id)+"/invalidate",
		bytes.NewBufferString(`{"scope":"entire_pool","reason":"refund entire pool"}`))
	req4.Header.Set("Content-Type", "application/json")
	req4.Header.Set("Authorization", "Bearer session-token")
	r.ServeHTTP(w4, req4)
	assert.Equal(t, http.StatusOK, w4.Code)

	// 4. Non-site subscription (site_key="") -> guard never interferes
	w5 := httptest.NewRecorder()
	req5, _ := http.NewRequest(http.MethodPost, "/api/subscription/admin/user_subscriptions/"+itoa(normalSub.Id)+"/invalidate", bytes.NewBufferString(`{}`))
	req5.Header.Set("Authorization", "Bearer session-token")
	r.ServeHTTP(w5, req5)
	assert.Equal(t, http.StatusOK, w5.Code)
}

func TestAdjustSitePoolQuotaSafetyAndIdempotency(t *testing.T) {
	setupSitePoolGuardTestDB(t)

	now := time.Now().Unix()
	sub := model.UserSubscription{
		UserId: 90002, PlanId: 72, SiteKey: "wb-adjust-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
		AmountTotal: 12000 * 50000, AmountUsed: 2000 * 50000, StartTime: now - 100, EndTime: now + 300*86400,
		Status: "active", CodingEnabled: true, CodingWindow5hQuota: model.CreditPackWindowQuotaSentinel,
	}
	require.NoError(t, model.DB.Create(&sub).Error)
	require.NoError(t, model.DB.Create(&model.SiteSubscriptionPoolMeta{
		UserSubscriptionId: sub.Id, SiteKey: sub.SiteKey, PoolKind: model.CreditPoolKindTopup, UpdatedAt: now,
	}).Error)

	// Summary: max deductible = 10000 credits (12000 - 2000 used)
	s, err := model.GetSitePoolAdjustSummary(sub.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 12000*50000, s.AmountTotal)
	assert.EqualValues(t, 10000*50000, s.MaxDeductible)
	assert.True(t, s.CancelProtected)

	// 1. Deduct 6000 credits (one top-up pack's worth) leaving 6000 total, 2000 used
	ctx := t.Context()
	s1, rec1, err := model.AdjustSitePoolQuota(ctx, model.SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, OperatorUserId: 1, DeductCredits: 6000,
		IdempotencyKey: "adj-1", OrderId: "ORD-001", Reason: "refund one pack", ExpectedTotal: int64PtrModel(12000 * 50000),
	})
	require.NoError(t, err)
	assert.EqualValues(t, 6000*50000, s1.AmountTotal)
	assert.EqualValues(t, -6000*50000, rec1.DeltaQuota)
	assert.EqualValues(t, 4000*50000, s1.RemainingQuota, "remaining = total(6000) - used(2000) = 4000")

	// 2. Replay same idempotency key -> no second deduction
	s2, rec2, err := model.AdjustSitePoolQuota(ctx, model.SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, OperatorUserId: 1, DeductCredits: 6000, IdempotencyKey: "adj-1",
	})
	require.NoError(t, err)
	assert.EqualValues(t, 6000*50000, s2.AmountTotal)
	assert.Equal(t, rec1.ID, rec2.ID)

	// 3. Stale expected_total -> revision conflict
	_, _, err = model.AdjustSitePoolQuota(ctx, model.SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, DeductCredits: 100, ExpectedTotal: int64PtrModel(12000 * 50000),
	})
	assert.ErrorIs(t, err, model.ErrSitePoolRevisionConflict)

	// 4. Deduct more than safe floor (try deducting 5000 when max deductible is now 4000) -> insufficient
	_, _, err = model.AdjustSitePoolQuota(ctx, model.SitePoolAdjustInput{
		UserSubscriptionId: sub.Id, DeductCredits: 5000, IdempotencyKey: "adj-too-much",
	})
	var ins *model.SitePoolAdjustInsufficientError
	assert.ErrorAs(t, err, &ins)
	assert.EqualValues(t, 4000*50000, ins.MaxDeductible)

	// 4b. Full deduction when AmountUsed=0 deducts exact AmountTotal and lands at 1 (never 0=unlimited)
	full := model.UserSubscription{
		UserId: 90003, PlanId: 72, SiteKey: "wb-adjust-test", EntitlementVersion: 1, QuotaPerCredit: 50000,
		AmountTotal: 6000 * 50000, AmountUsed: 0, StartTime: now - 100, EndTime: now + 300*86400, Status: "active", CodingEnabled: true,
	}
	require.NoError(t, model.DB.Create(&full).Error)
	sf, err := model.GetSitePoolAdjustSummary(full.Id)
	require.NoError(t, err)
	assert.EqualValues(t, 6000*50000, sf.MaxDeductible, "unused pool max deductible must equal exact remaining credits")
	sFull, _, err := model.AdjustSitePoolQuota(ctx, model.SitePoolAdjustInput{
		UserSubscriptionId: full.Id, DeductCredits: 6000, IdempotencyKey: "adj-full-1",
	})
	require.NoError(t, err)
	assert.EqualValues(t, 1, sFull.AmountTotal, "deducting exact remaining lands on 1 quota, never 0 (unlimited sentinel)")

	// 5. Non-site subscription rejected from site-pool adjust endpoint
	ns := model.UserSubscription{UserId: 90002, PlanId: 99, SiteKey: "", AmountTotal: 1000, Status: "active"}
	require.NoError(t, model.DB.Create(&ns).Error)
	_, _, err = model.AdjustSitePoolQuota(ctx, model.SitePoolAdjustInput{
		UserSubscriptionId: ns.Id, DeductQuota: 10, IdempotencyKey: "adj-nonsite",
	})
	require.Error(t, err)
	_ = common.GetTimestamp()
}

func itoa(v int) string { return strconv.Itoa(v) }
func int64PtrModel(v int64) *int64 { return &v }
