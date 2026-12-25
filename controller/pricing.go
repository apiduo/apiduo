package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	// APIDUO:discount:BEGIN
	"github.com/QuantumNous/new-api/pkg/apiduo/discount"
	"github.com/QuantumNous/new-api/setting/console_setting"
	// APIDUO:discount:END
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"

	"github.com/gin-gonic/gin"
)

func filterPricingByUsableGroups(pricing []model.Pricing, usableGroup map[string]string) []model.Pricing {
	if len(pricing) == 0 {
		return pricing
	}
	if len(usableGroup) == 0 {
		return []model.Pricing{}
	}

	filtered := make([]model.Pricing, 0, len(pricing))
	for _, item := range pricing {
		// The pricing cache is shared by all viewers.
		groups := make([]string, 0, len(item.EnableGroup))
		for _, group := range item.EnableGroup {
			if _, ok := usableGroup[group]; ok || group == "all" {
				groups = append(groups, group)
			}
		}
		if len(groups) > 0 {
			item.EnableGroup = groups
			filtered = append(filtered, item)
		}
	}
	return filtered
}

func GetPricing(c *gin.Context) {
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroup := service.GetUserUsableGroups(userGroup)
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	// APIDUO:model-lifecycle:BEGIN
	pricing, now := publicPlazaPricing(pricing, usableGroup)
	// APIDUO:model-lifecycle:END
	groupRatio := ratio_setting.GetGroupRatioCopy()
	for group := range groupRatio {
		if _, ok := usableGroup[group]; !ok {
			delete(groupRatio, group)
			continue
		}
		if userGroup != "" {
			if ratio, ok := ratio_setting.GetGroupGroupRatio(userGroup, group); ok {
				groupRatio[group] = ratio
			}
		}
	}

	// APIDUO:discount:BEGIN
	// 个人折扣按「组 × 模型」返回折后倍率，前端只查表；不写 Pricing 元素，避免污染全局缓存。
	var userDiscountRatios map[string]map[string]float64
	if userId, exists := c.Get("id"); exists {
		if userCache, cacheErr := model.GetUserCache(userId.(int)); cacheErr == nil {
			rules := discount.Parse(userCache.GetSetting().ApiduoDiscounts)
			if len(rules) > 0 {
				groups := make([]string, 0, len(usableGroup))
				for usable := range usableGroup {
					groups = append(groups, usable)
				}
				userDiscountRatios = discount.Expand(rules, groups, common.GetTimestamp())
			}
		}
	}
	// APIDUO:discount:END

	c.JSON(200, gin.H{
		"success":            true,
		"data":               pricing,
		"vendors":            model.GetVendors(),
		"group_ratio":        groupRatio,
		"usable_group":       usableGroup,
		"supported_endpoint": model.GetSupportedEndpointMap(),
		"auto_groups":        service.GetUserAutoGroup(userGroup),
		"model_order":        service.BuildModelSquareOrder(pricing),
		"pricing_version":    "a42d372ccf0b5dd13ecf71203521f9d2",
		// APIDUO:discount:BEGIN
		"user_discount_ratios": userDiscountRatios,
		// APIDUO:discount:END
		// APIDUO:model-lifecycle:BEGIN
		"now": now,
		// APIDUO:model-lifecycle:END
		// APIDUO:plaza-pricing:BEGIN
		// 优惠展示开关随定价快照一起下发：目录接口失败时前端仍能据此隐藏票券与划线价。
		"plaza_hide_offer_display": console_setting.GetPlazaHideOfferDisplay(),
		// APIDUO:plaza-pricing:END
	})
}

type modelSquareUsage struct {
	ModelName  string `json:"model_name"`
	Icon       string `json:"icon,omitempty"`
	VendorName string `json:"vendor_name,omitempty"`
	VendorIcon string `json:"vendor_icon,omitempty"`
	Requests   int64  `json:"requests"`
	Tokens     int64  `json:"tokens"`
}

// GetModelSquareUsage lists every model of the model square, whichever group
// can see it, with its usage for the order preview.
func GetModelSquareUsage(c *gin.Context) {
	days := c.DefaultQuery("days", "7")
	if err := operation_setting.ValidateModelSquareOption("model_square_setting.sort_days", days); err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, err)
		return
	}
	dayCount, _ := strconv.Atoi(days)
	totals, err := service.GetModelUsageTotals(dayCount)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	usage := make(map[string]model.ModelUsageTotal, len(totals))
	for _, total := range totals {
		usage[total.ModelName] = total
	}
	pricing := model.GetPricing()
	vendors := make(map[int]model.PricingVendor)
	for _, vendor := range model.GetVendors() {
		vendors[vendor.ID] = vendor
	}
	// APIDUO:model-square-alias:BEGIN
	// 管理端排序候选项排除会被广场折叠的别名行，避免保存后置顶/推荐无效果。
	folded := service.FoldedModelAliases(pricing)
	// APIDUO:model-square-alias:END
	rows := make([]modelSquareUsage, 0, len(pricing))
	for _, item := range pricing {
		// APIDUO:model-square-alias:BEGIN
		if _, isFolded := folded[item.ModelName]; isFolded {
			continue
		}
		// APIDUO:model-square-alias:END
		vendor := vendors[item.VendorID]
		total := usage[item.ModelName]
		rows = append(rows, modelSquareUsage{
			ModelName:  item.ModelName,
			Icon:       item.Icon,
			VendorName: vendor.Name,
			VendorIcon: vendor.Icon,
			Requests:   total.Requests,
			Tokens:     total.Tokens,
		})
	}
	common.ApiSuccess(c, rows)
}

func ResetModelRatio(c *gin.Context) {
	defaultStr := ratio_setting.DefaultModelRatio2JSONString()
	err := model.UpdateOption("ModelRatio", defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	err = ratio_setting.UpdateModelRatioByJSONString(defaultStr)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccessT(c, "Model ratios reset", nil)
}
