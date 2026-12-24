package controller

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"github.com/gin-gonic/gin"
)

func ListPromotions(c *gin.Context) {
	rows, err := model.ListPromotions()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{"promotions": rows, "now": time.Now().Unix()})
}

func bindPromotion(c *gin.Context, row *model.Promotion) bool {
	var req struct {
		Name            string   `json:"name"`
		Theme           string   `json:"theme"`
		Kind            string   `json:"kind"`
		Factor          float64  `json:"factor"`
		ScopeModels     []string `json:"scope_models"`
		Groups          []string `json:"groups"`
		StartAt         int64    `json:"start_at"`
		EndAt           int64    `json:"end_at"`
		Enabled         bool     `json:"enabled"`
		Priority        int      `json:"priority"`
		Copy            string   `json:"copy"`
		PerUserDayQuota int64    `json:"per_user_day_quota"`
		TotalBudget     int64    `json:"total_budget"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return false
	}
	*row = model.Promotion{
		Id: row.Id, CreatedTime: row.CreatedTime,
		Name: req.Name, Theme: req.Theme, Kind: req.Kind, Factor: req.Factor,
		ScopeModels: strings.Join(req.ScopeModels, ","), Groups: strings.Join(req.Groups, ","),
		StartAt: req.StartAt, EndAt: req.EndAt, Enabled: req.Enabled, Priority: req.Priority,
		Copy: req.Copy, PerUserDayQuota: req.PerUserDayQuota, TotalBudget: req.TotalBudget,
	}
	return true
}

func CreatePromotion(c *gin.Context) {
	var row model.Promotion
	if !bindPromotion(c, &row) {
		return
	}
	if err := model.CreatePromotion(&row); err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidatePricingCache()
	common.ApiSuccess(c, row)
}

func UpdatePromotion(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	row, err := model.GetPromotion(id)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if !bindPromotion(c, row) {
		return
	}
	if err := model.UpdatePromotion(row); err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidatePricingCache()
	common.ApiSuccess(c, row)
}

func DeletePromotion(c *gin.Context) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if err := model.DeletePromotion(id); err != nil {
		common.ApiError(c, err)
		return
	}
	model.InvalidatePricingCache()
	common.ApiSuccess(c, nil)
}

func GetLifecycleSettings(c *gin.Context) {
	opts, defaults, idleScanAt, trackingReady := model.GetLifecycleSettings()
	common.ApiSuccess(c, gin.H{
		"options": opts, "defaults": defaults,
		"idle_scan_at": idleScanAt, "tracking_ready": trackingReady,
	})
}

func UpdateLifecycleSettings(c *gin.Context) {
	var opts lifecycle.Options
	if err := c.ShouldBindJSON(&opts); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	if _, err := model.SaveLifecycleSettings(opts); err != nil {
		common.ApiError(c, err)
		return
	}
	GetLifecycleSettings(c)
}

func ListModelLifecycle(c *gin.Context) {
	now := time.Now()
	rows, summary, err := model.AdminListModelLifecycle(now)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	status, _, at, ready := model.GetModelLifecycleScanStatus()
	common.ApiSuccess(c, gin.H{
		"now": now.Unix(), "scan": gin.H{"at": at, "ready": ready, "status": status},
		"summary": summary, "models": rows,
	})
}

func ModelLifecycleAction(c *gin.Context) {
	var req struct {
		Action    string `json:"action"`
		ModelName string `json:"model_name"`
		Date      string `json:"date"`
		Pinned    *bool  `json:"pinned"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || strings.TrimSpace(req.ModelName) == "" || strings.TrimSpace(req.Action) == "" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	row, err := model.AdminLifecycleAction(req.Action, req.ModelName, req.Date, req.Pinned, time.Now())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, row)
}

func RunModelLifecycleScan(c *gin.Context) {
	result, err := model.RunModelLifecycleIdleScan(context.Background())
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, result)
}
