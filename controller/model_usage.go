package controller

import (
	"net/http"
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"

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
	rows, total, err := model.GetModelUsage(days)
	if err != nil {
		// Popularity is an enhancement: report the failure but do not fail the
		// plaza. The front end hides the sort option and the share badges.
		common.SysError("failed to aggregate model usage: " + err.Error())
		c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
			"days": days, "total_tokens": 0, "models": []model.ModelUsageRow{},
		}})
		return
	}
	c.JSON(http.StatusOK, gin.H{"success": true, "data": gin.H{
		"days":         days,
		"total_tokens": total,
		"models":       rows,
	}})
}
