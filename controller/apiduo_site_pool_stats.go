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

// AdminPreviewSitePoolRemindPreview lists pools that would currently receive reminders without sending anything.
func AdminPreviewSitePoolReminders(c *gin.Context) {
	ctx := c.Request.Context()
	type previewItem struct {
		UserSubscriptionId int    `json:"user_subscription_id"`
		UserId             int    `json:"user_id"`
		SiteKey            string `json:"site_key"`
		PoolKind           string `json:"pool_kind"`
		Stage              string `json:"stage"` // expiry_7d | expiry_1d | low_balance
		RemainingCredits   string `json:"remaining_credits_preview"`
		EndTime            int64  `json:"end_time"`
	}
	out := []previewItem{}
	now := model.GetDBTimestamp()
	var rows []model.UserSubscription
	if err := model.DB.WithContext(ctx).
		Where("site_key <> '' AND coding_enabled = ? AND status = ? AND end_time > ? AND coding_team_seats = 0 AND amount_total > 0",
			true, "active", now).
		Order("end_time asc").Limit(500).Find(&rows).Error; err != nil {
		common.ApiErrorT(c, "Query failed")
		return
	}
	kinds := model.PoolKindsForUserSubscriptions(rows)
	ids := make([]int, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.Id)
	}
	var metas []model.SiteSubscriptionPoolMeta
	if len(ids) > 0 {
		_ = model.DB.WithContext(ctx).Where("user_subscription_id IN ?", ids).Find(&metas).Error
	}
	metaMap := map[int]model.SiteSubscriptionPoolMeta{}
	for _, m := range metas {
		metaMap[m.UserSubscriptionId] = m
	}
	for _, s := range rows {
		kind := kinds[s.Id]
		rem := max(s.AmountTotal-s.AmountUsed, 0)
		m := metaMap[s.Id]
		mask := m.ExpiryRemindStage
		if m.ExpiryRemindEndTime != s.EndTime {
			mask = 0
		}
		q := s.QuotaPerCredit
		if q <= 0 {
			q = 50000
		}
		creditsStr := formatPreviewCredits(rem, q)
		add := func(stage string) {
			out = append(out, previewItem{
				UserSubscriptionId: s.Id, UserId: s.UserId, SiteKey: s.SiteKey, PoolKind: kind,
				Stage: stage, RemainingCredits: creditsStr, EndTime: s.EndTime,
			})
		}
		if s.EndTime <= now+86400 && mask&2 == 0 {
			add("expiry_1d")
		} else if s.EndTime <= now+7*86400 && mask&1 == 0 {
			add("expiry_7d")
		}
		if float64(rem) < model.SitePoolLowBalanceRatio()*float64(s.AmountTotal) && !m.LowBalanceReminded {
			add("low_balance")
		}
	}
	common.ApiSuccess(c, gin.H{"count": len(out), "items": out, "remind_task_type": service.SystemTaskTypeSitePoolRemind})
}

func formatPreviewCredits(rem, q int64) string {
	return strconv.FormatFloat(float64(rem)/float64(q), 'f', 2, 64)
}

// AdminRunSitePoolReminders triggers a reminder sweep immediately (root only), or with ?dry_run=true returns preview.
func AdminRunSitePoolReminders(c *gin.Context) {
	if c.Query("dry_run") == "true" || c.Query("preview") == "true" {
		AdminPreviewSitePoolReminders(c)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 30*time.Second)
	defer cancel()
	res, err := service.RunSitePoolRemindOnce(ctx)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, errors.New("pool remind failed"), gin.H{"code": "POOL_REMIND_FAILED"})
		return
	}
	common.ApiSuccess(c, res)
}
