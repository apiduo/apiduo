package controller

import (
	"maps"
	"net/http"
	"slices"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/console_setting"

	"github.com/gin-gonic/gin"
)

// GetModelCatalog serves the public model catalog.
//
// This used to answer with "channel type -> the model names that adaptor
// advertises", which is a channel configuration reference: 599 upstream names,
// only 8 of them sellable here. The catalog answers the caller's question
// instead — what can I call, on which endpoint, in which group.
func GetModelCatalog(c *gin.Context) {
	catalog, err := model.GetModelCatalog()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	now := time.Now()
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	groups := slices.Collect(maps.Keys(service.GetUserUsableGroups(userGroup)))
	if len(groups) == 0 {
		groups = []string{"default"}
	}
	names := make([]string, len(catalog))
	for i := range catalog {
		names[i] = catalog[i].ModelName
	}
	views := model.PublicLifecycleViews(now, groups, names)
	for i := range catalog {
		row := &catalog[i]
		view := views[row.ModelName]
		row.Lifecycle, row.Promo, row.Price = view.Lifecycle, view.Promo, view.Price
	}
	// 场景片随目录一起下发：它们是对这份数据的判读，分成两个请求只会让
	// 首屏先画出一排错数字再跳一次。空配置时字段省略，前端只用内置场景。
	scenes, sceneOrder := model.CurrentPlazaSceneSetting()
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"data":    catalog,
		// Keep release_days aligned with the server calendar even for cached catalogs.
		"today": now.Format(time.DateOnly),
		"now":   now.Unix(),
		// scene_order 是显式的展示顺序（含内置场景）；没配过就是空，前端用默认次序。
		"scenes":       scenes,
		"scene_order":  sceneOrder,
		"plaza_banner": console_setting.GetPlazaBanner(),
		// 加价票券开关随目录下发，卡片 / 表格 / 详情共用同一份（默认 false = 显示）。
		"plaza_hide_markup_badge": console_setting.GetConsoleSetting().PlazaHideMarkupBadge,
	})
}

// filterPricingByUsableGroups already copied these rows for the viewer.
func publicPlazaPricing(pricing []model.Pricing, usable map[string]string) ([]model.Pricing, int64) {
	now := time.Now()
	names := make([]string, 0, len(pricing))
	visible := pricing[:0]
	for _, row := range pricing {
		if model.IsModelHiddenFromPlaza(row.ModelName, now) {
			continue
		}
		names = append(names, row.ModelName)
		visible = append(visible, row)
	}
	views := model.PublicLifecycleViews(now, slices.Collect(maps.Keys(usable)), names)
	for i := range visible {
		row := &visible[i]
		view := views[row.ModelName]
		row.Lifecycle, row.Promo, row.Price = view.Lifecycle, view.Promo, view.Price
	}
	return visible, now.Unix()
}

// BackfillModelMeta creates the metadata rows that the console edits.
//
// Models served by a channel but missing from the models table cannot be given
// a description: the console lists the table, not the abilities. Running this
// once turns the 64 sellable models into 64 empty rows to fill in.
func BackfillModelMeta(c *gin.Context) {
	names, err := model.ListSellableModelNames()
	if err != nil {
		common.ApiError(c, err)
		return
	}
	result, err := model.BackfillModelMeta(names)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": result})
}
