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
		items, err := model.PreviewSitePoolRemindersForSite(ctx, sk, cfg, 500)
		if err != nil {
			common.SysLog(common.LogText("site pool remind preview failed: %s", err.Error()))
			common.ApiErrorT(c, "Query failed")
			return
		}
		for _, it := range items {
			q := it.Sub.QuotaPerCredit
			if q <= 0 {
				q = 50000
			}
			out = append(out, previewItem{
				UserSubscriptionId: it.Sub.Id, UserId: it.Sub.UserId, SiteKey: it.Sub.SiteKey, PoolKind: it.PoolKind,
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
