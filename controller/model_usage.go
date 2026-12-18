package controller

import (
	"cmp"
	"net/http"
	"slices"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// GetModelUsage serves the plaza's "popular" ordering.
//
// It is a separate endpoint on purpose: the catalog is one cheap query and is
// requested by every visitor, while this aggregates the ClickHouse log table.
// Keeping them apart lets the page render prices first and fill popularity in
// when it arrives — and lets the whole feature disappear on a deployment whose
// logs are empty.
func GetModelUsage(c *gin.Context) {
	days, _ := strconv.Atoi(c.DefaultQuery("days", "7"))
	if days <= 0 || days > 90 {
		days = 7
	}
	rows, _, err := model.GetModelUsage(days)
	var catalog []model.ModelCatalogEntry
	if err == nil {
		catalog, err = model.GetModelCatalog()
	}
	if err != nil {
		// Popularity is an enhancement: report the failure but do not fail the
		// plaza. The front end hides the sort option and the share badges.
		common.SysError("failed to aggregate model usage: " + err.Error())
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
			"days": days, "total_tokens": 0, "models": []model.ModelUsageRow{},
		}})
		return
	}
	userGroup := common.GetContextKeyString(c, constant.ContextKeyUserGroup)
	usableGroup := service.GetUserUsableGroups(userGroup)
	pricing := filterPricingByUsableGroups(model.GetPricing(), usableGroup)
	rows, total := visibleModelUsage(rows, pricing, catalog)
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"days":         days,
		"total_tokens": total,
		"models":       rows,
	}})
}

func visibleModelUsage(rows []model.ModelUsageRow, pricing []model.Pricing, catalog []model.ModelCatalogEntry) ([]model.ModelUsageRow, int64) {
	visible := make(map[string]bool, len(pricing))
	for _, item := range pricing {
		visible[item.ModelName] = true
	}
	aliasOf := make(map[string]string, len(catalog))
	for _, item := range catalog {
		if item.Status == 1 && visible[item.ModelName] {
			aliasOf[item.ModelName] = item.AliasOf
		}
	}

	// Filter before folding so an invisible alias cannot contribute to a visible card.
	result := make([]model.ModelUsageRow, 0, len(rows))
	index := make(map[string]int, len(rows))
	var total int64
	for _, row := range rows {
		if !visible[row.ModelName] {
			continue
		}
		if main := aliasOf[row.ModelName]; main != "" {
			if target, ok := aliasOf[main]; ok && target == "" {
				row.ModelName = main
			}
		}
		total += row.Tokens
		if i, ok := index[row.ModelName]; ok {
			result[i].Tokens += row.Tokens
			result[i].Calls += row.Calls
		} else {
			index[row.ModelName] = len(result)
			result = append(result, row)
		}
	}
	slices.SortFunc(result, func(a, b model.ModelUsageRow) int {
		if a.Tokens != b.Tokens {
			return cmp.Compare(b.Tokens, a.Tokens)
		}
		return cmp.Compare(a.ModelName, b.ModelName)
	})
	return result, total
}
