package controller

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// UserGetSitePoolBalances returns per-pool balance, expiry and burn-pace statistics for the current user.
// Query param site_key (optional): defaults to the site of the current Host (or all independent sites if non-site host).
func UserGetSitePoolBalances(c *gin.Context) {
	siteKey := strings.TrimSpace(c.Query("site_key"))
	if siteKey == "" {
		if doc := model.FindPublishedSiteByHost(c.Request.Host); doc != nil {
			siteKey = doc.SiteKey
		}
	}
	userId := c.GetInt("id")
	rep, err := model.GetSitePoolBalanceReport(c.Request.Context(), userId, siteKey)
	if err != nil {
		common.SysLog(common.LogText("site pool balance report failed: %s", err.Error()))
		common.ApiErrorT(c, "Failed to load pool balance statistics")
		return
	}
	common.ApiSuccess(c, rep)
}

// AdminPreviewSitePoolReminders lists alerts that the reminder engine would currently claim, evaluated with
// each site's own notify-config (enabled, expiry_days, low_balance_percent) and user remind-pref opt-out.
func AdminPreviewSitePoolReminders(c *gin.Context) {
	ctx := c.Request.Context()
	type previewItem struct {
		UserSubscriptionId int    `json:"user_subscription_id"`
		UserId             int    `json:"user_id"`
		SiteKey            string `json:"site_key"`
		PoolKind           string `json:"pool_kind"`
		Stage              string `json:"stage"` // expiry_<days>d (e.g. expiry_3d) or low_balance
		RemainingCredits   string `json:"remaining_credits_preview"`
		EndTime            int64  `json:"end_time"`
	}
	out := []previewItem{}
	onlySiteKey := strings.TrimSpace(c.Query("site_key"))
	var siteKeys []string
	if onlySiteKey != "" {
		siteKeys = []string{onlySiteKey}
	} else {
		keys, err := model.ListActiveSitePoolSiteKeys(ctx)
		if err != nil {
			common.ApiErrorT(c, "Query failed")
			return
		}
		siteKeys = keys
	}
	for _, sk := range siteKeys {
		cfg := model.LoadSiteNotifyConfig(sk)
		items, err := model.ScopePreviewSitePoolReminders(ctx, sk, cfg, 500)
		if err != nil {
			common.SysLog(common.LogText("site pool remind preview failed: %s", err.Error()))
			common.ApiErrorT(c, "Query failed")
			return
		}
		for _, it := range items {
			q := it.Sub.QuotaPerCredit
			if q <= 0 {
				if strings.TrimSpace(it.Sub.SiteKey) == "" && it.Sub.EntitlementVersion < 1 {
					q = int64(common.QuotaPerUnit)
					if q <= 0 {
						q = 500000
					}
				} else {
					q = 50000
				}
			}
			out = append(out, previewItem{
				UserSubscriptionId: it.Sub.Id, UserId: it.Sub.UserId, SiteKey: sk, PoolKind: it.PoolKind,
				Stage: it.Stage, RemainingCredits: formatPreviewCredits(it.RemQuota, q), EndTime: it.Sub.EndTime,
			})
		}
	}
	common.ApiSuccess(c, gin.H{"count": len(out), "items": out, "remind_task_type": service.SystemTaskTypeSitePoolRemind})
}

func formatPreviewCredits(rem, q int64) string {
	return strconv.FormatFloat(float64(rem)/float64(q), 'f', 2, 64)
}

// AdminRunSitePoolReminders triggers a reminder sweep immediately (root only), or with ?dry_run=true returns preview.
// Optional ?site_key=... restricts both preview and actual sweep to a single independent site.
func AdminRunSitePoolReminders(c *gin.Context) {
	if c.Query("dry_run") == "true" || c.Query("preview") == "true" {
		AdminPreviewSitePoolReminders(c)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	var res service.SitePoolRemindRunResult
	var err error
	if siteKey := strings.TrimSpace(c.Query("site_key")); siteKey != "" {
		res, err = service.RunSitePoolRemindForSite(ctx, siteKey)
	} else {
		res, err = service.RunSitePoolRemindOnce(ctx)
	}
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, errors.New("pool remind failed"), gin.H{"code": "POOL_REMIND_FAILED"})
		return
	}
	common.ApiSuccess(c, res)
}

func authorizeSitePoolTargetUser(c *gin.Context, subId int) (int, bool) {
	var sub model.UserSubscription
	if err := model.DB.Select("id", "user_id").First(&sub, subId).Error; err != nil {
		common.ApiErrorT(c, "Subscription does not exist")
		return 0, false
	}
	if !checkDomainTargetUserPermission(c, sub.UserId, c.Request.Method != "GET") {
		return 0, false
	}
	return sub.UserId, true
}

// AdminSitePoolAdjustSummary returns safe deduction capacity for one site pool.
// GET /api/apiduo/admin/site-pools/:id/summary (billing:read or session admin)
func AdminSitePoolAdjustSummary(c *gin.Context) {
	subId, _ := strconv.Atoi(c.Param("id"))
	if _, ok := authorizeSitePoolTargetUser(c, subId); !ok {
		return
	}
	sum, err := model.GetSitePoolAdjustSummary(subId)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// Recent completed orders for this pool (for "deduct by this order" reference)
	var orders []model.SubscriptionOrder
	model.DB.Where("user_id = ? AND status = ?", sum.UserId, common.TopUpStatusSuccess).
		Order("complete_time desc, id desc").Limit(10).Find(&orders)
	type orderRef struct {
		Id           int     `json:"id"`
		TradeNo      string  `json:"trade_no"`
		PlanId       int     `json:"plan_id"`
		Money        float64 `json:"money"`
		CompleteTime int64   `json:"complete_time"`
		PoolKind     string  `json:"pool_kind"`
		Credits      int64   `json:"credits"`
	}
	refs := make([]orderRef, 0, len(orders))
	for _, o := range orders {
		planCredits := int64(0)
		var plan model.SubscriptionPlan
		if err := model.DB.Select("total_amount").Where("id = ?", o.PlanId).First(&plan).Error; err == nil && sum.QuotaPerCredit > 0 {
			planCredits = plan.TotalAmount / sum.QuotaPerCredit
		}
		refs = append(refs, orderRef{
			Id: o.Id, TradeNo: o.TradeNo, PlanId: o.PlanId, Money: o.Money,
			CompleteTime: o.CompleteTime, PoolKind: model.PoolKindOfPlan(o.PlanId), Credits: planCredits,
		})
	}
	common.ApiSuccess(c, gin.H{"summary": sum, "recent_orders": refs})
}

// AdminAdjustSitePoolQuota deducts credit quota from one merged pool safely.
// POST /api/apiduo/admin/site-pools/:id/adjust
func AdminAdjustSitePoolQuota(c *gin.Context) {
	subId, _ := strconv.Atoi(c.Param("id"))
	if _, ok := authorizeSitePoolTargetUser(c, subId); !ok {
		return
	}
	var req struct {
		DeductCredits  float64 `json:"deduct_credits"`
		DeductQuota    int64   `json:"deduct_quota"`
		ExpectedTotal  *int64  `json:"expected_total"`
		IdempotencyKey string  `json:"idempotency_key"`
		OrderId        string  `json:"order_id"`
		Reason         string  `json:"reason"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	if req.DeductCredits <= 0 && req.DeductQuota <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, errors.New("deduct_credits or deduct_quota must be positive"))
		return
	}
	summary, rec, err := model.AdjustSitePoolQuota(c.Request.Context(), model.SitePoolAdjustInput{
		UserSubscriptionId: subId,
		OperatorUserId:     c.GetInt("id"),
		DeductCredits:      req.DeductCredits,
		DeductQuota:        req.DeductQuota,
		ExpectedTotal:      req.ExpectedTotal,
		IdempotencyKey:     req.IdempotencyKey,
		OrderId:            req.OrderId,
		Reason:             req.Reason,
	})
	if err != nil {
		var ins *model.SitePoolAdjustInsufficientError
		switch {
		case errors.Is(err, model.ErrSitePoolRevisionConflict):
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{
				"success": false, "code": "SITE_POOL_REVISION_CONFLICT", "message": err.Error(),
			})
			return
		case errors.As(err, &ins):
			cur, _ := model.GetSitePoolAdjustSummary(subId)
			c.AbortWithStatusJSON(http.StatusConflict, gin.H{
				"success": false, "code": "SITE_POOL_INSUFFICIENT_DEDUCTIBLE",
				"message": err.Error(), "data": gin.H{"max_deductible_quota": ins.MaxDeductible, "summary": cur},
			})
			return
		default:
			common.ApiErrorStatus(c, http.StatusBadRequest, err)
			return
		}
	}
	recordManageAuditFor(c, summary.UserId, "site_pool.quota_adjust", map[string]any{
		"user_subscription_id": subId,
		"site_key":             summary.SiteKey,
		"pool_kind":            summary.PoolKind,
		"delta_quota":          rec.DeltaQuota,
		"prev_amount_total":    rec.PrevAmountTotal,
		"new_amount_total":     rec.NewAmountTotal,
		"order_id":             rec.OrderId,
		"reason":               rec.Reason,
		"idempotency_key":      rec.IdempotencyKey,
	})
	common.ApiSuccess(c, gin.H{"summary": summary, "adjustment": rec})
}

// AdminListSitePoolAdjustments returns the audit trail of quota deductions for a pool.
// GET /api/apiduo/admin/site-pools/:id/adjustments
func AdminListSitePoolAdjustments(c *gin.Context) {
	subId, _ := strconv.Atoi(c.Param("id"))
	if _, ok := authorizeSitePoolTargetUser(c, subId); !ok {
		return
	}
	if err := model.EnsureSitePoolQuotaAdjustmentTable(); err != nil {
		common.ApiError(c, err)
		return
	}
	var rows []model.SitePoolQuotaAdjustment
	if err := model.DB.Where("user_subscription_id = ?", subId).Order("id desc").Limit(50).Find(&rows).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, rows)
}
