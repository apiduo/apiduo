package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// CodingPlanLandingView 是匿名落地页看价用的公开档位字段白名单。
//
// 不含购买计数、支付产品号、可用支付方式等运营/用户态信息；开关关闭或支付合规未确认时
// 列表为空，落地页据此显示不可售空态。
type CodingPlanLandingView struct {
	Id                         int      `json:"id"`
	Title                      string   `json:"title"`
	Subtitle                   string   `json:"subtitle"`
	PriceAmount                float64  `json:"price_amount"`
	Currency                   string   `json:"currency"`
	TotalAmount                int64    `json:"total_amount"`
	SortOrder                  int      `json:"sort_order"`
	CodingProtocols            []string `json:"coding_protocols"`
	CodingModelPrefixes        []string `json:"coding_model_prefixes"`
	CodingModels               []string `json:"coding_models"`
	CodingExtraModels          []string `json:"coding_extra_models"`
	CodingWindow5hQuota        int64    `json:"coding_window_5h_quota"`
	CodingWindowWeekQuota      int64    `json:"coding_window_week_quota"`
	CodingWindowShortSeconds   int64    `json:"coding_window_short_seconds"`
	CodingWindowLongSeconds    int64    `json:"coding_window_long_seconds"`
	CodingConcurrencyLimit     int      `json:"coding_concurrency_limit"`
	CodingTokenLimit           int      `json:"coding_token_limit"`
	CodingTeamSeats            int      `json:"coding_team_seats"`
	CodingSeatTokenLimit       int      `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit int      `json:"coding_seat_concurrency_limit"`
	CodingRPMLimit             int      `json:"coding_rpm_limit"`
	CodingResetLimit           int      `json:"coding_reset_limit"`
	// FirstPurchaseOnly 仅限账号首次购买本计划：落地页据此展示首开优惠标识。
	FirstPurchaseOnly  bool   `json:"first_purchase_only"`
	DurationUnit       string `json:"duration_unit"`
	DurationValue      int    `json:"duration_value"`
	CustomSeconds      int64  `json:"custom_seconds"`
	SiteKey            string `json:"site_key,omitempty"`
	SalePriceFen       int64  `json:"sale_price_fen,omitempty"`
	EntitlementVersion int    `json:"entitlement_version,omitempty"`
	PoolKind           string `json:"pool_kind,omitempty"`
}

// UserListPublicCodingPlans 返回落地页公开计划列表（匿名只读）。
func UserListPublicCodingPlans(c *gin.Context) {
	enabled := model.IsCodingPlanEnabled()
	plans := make([]CodingPlanLandingView, 0)
	commonPrefixes := []string{}
	commonModels := []string{}
	modelDetails := map[string]CodingPlanModelDetail{}
	if enabled && operation_setting.IsPaymentComplianceConfirmed() {
		var rows []model.SubscriptionPlan
		if err := model.DB.Where("enabled = ? AND coding_enabled = ?", true, true).
			Order("sort_order desc, id desc").
			Find(&rows).Error; err != nil {
			common.ApiError(c, err)
			return
		}
		rows = model.FilterPublicPlansForHost(c.Request.Host, rows)
		catalog := codingPlanModelOptions()
		commonPrefixes = model.GetCodingPlanCommonModelPrefixes()
		effectivePrefixes := make([][]string, len(rows))
		planModels := make([][]string, len(rows))
		listedModels := make([]string, 0, len(catalog))
		for i, plan := range rows {
			effectivePrefixes[i] = model.MergeCodingModelPrefixes(commonPrefixes, model.DecodeCodingStringList(plan.CodingModelPrefixes))
			planModels[i] = codingPlanModelsForPrefixes(effectivePrefixes[i], catalog)
			listedModels = append(listedModels, planModels[i]...)
		}
		commonModels = codingPlanCommonModelList(commonPrefixes, effectivePrefixes, catalog)
		modelDetails = codingPlanModelDetails(listedModels)
		poolKinds := model.PoolKindsForPlans(rows)
		for i, plan := range rows {
			shortSeconds, longSeconds := model.EffectiveCodingWindowSeconds(plan.CodingWindowShortSeconds, plan.CodingWindowLongSeconds)
			prefixes := model.DecodeCodingStringList(plan.CodingModelPrefixes)
			plans = append(plans, CodingPlanLandingView{
				Id:                         plan.Id,
				Title:                      plan.Title,
				Subtitle:                   plan.Subtitle,
				PriceAmount:                plan.PriceAmount,
				Currency:                   plan.Currency,
				TotalAmount:                plan.TotalAmount,
				SortOrder:                  plan.SortOrder,
				CodingProtocols:            model.DecodeCodingStringList(plan.CodingProtocols),
				CodingModelPrefixes:        prefixes,
				CodingModels:               planModels[i],
				CodingExtraModels:          codingPlanExtraModels(planModels[i], commonModels),
				CodingWindow5hQuota:        plan.CodingWindow5hQuota,
				CodingWindowWeekQuota:      plan.CodingWindowWeekQuota,
				CodingWindowShortSeconds:   shortSeconds,
				CodingWindowLongSeconds:    longSeconds,
				CodingConcurrencyLimit:     plan.CodingConcurrencyLimit,
				CodingTokenLimit:           plan.CodingTokenLimit,
				CodingTeamSeats:            plan.CodingTeamSeats,
				CodingSeatTokenLimit:       plan.CodingSeatTokenLimit,
				CodingSeatConcurrencyLimit: plan.CodingSeatConcurrencyLimit,
				CodingRPMLimit:             plan.CodingRPMLimit,
				CodingResetLimit:           plan.CodingResetLimit,
				FirstPurchaseOnly:          plan.FirstPurchaseOnly,
				DurationUnit:               plan.DurationUnit,
				DurationValue:              plan.DurationValue,
				CustomSeconds:              plan.CustomSeconds,
				SiteKey:                    plan.SiteKey,
				SalePriceFen:               plan.SalePriceFen,
				EntitlementVersion:         plan.EntitlementVersion,
				PoolKind:                   poolKinds[plan.Id],
			})
		}
	}
	common.ApiSuccess(c, gin.H{
		"enabled":               enabled,
		"display_name":          model.GetCodingPlanDisplayName(),
		"common_model_prefixes": commonPrefixes,
		"common_models":         commonModels,
		"model_details":         modelDetails,
		"plans":                 plans,
	})
}

// CodingPublicOriginForRequest 返回 coding 门面对外公开 origin：
// 优先 APIDUO_CODING_PUBLIC_ORIGIN，其次 server_address，最后按请求 Host 推导。
func CodingPublicOriginForRequest(c *gin.Context) string {
	if c != nil && c.Request != nil {
		if site := common.FindBrandSiteByHost(c.Request.Host); site != nil && site.PublicOrigin != "" {
			return site.PublicOrigin
		}
	}
	if origin := common.ApiduoCodingPublicOrigin(); origin != "" {
		return origin
	}
	if base := strings.TrimRight(strings.TrimSpace(system_setting.ServerAddress), "/"); base != "" {
		return base
	}
	if c == nil || c.Request == nil || strings.TrimSpace(c.Request.Host) == "" {
		return ""
	}
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	return scheme + "://" + strings.TrimSpace(c.Request.Host)
}
