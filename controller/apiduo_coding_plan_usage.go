package controller

import (
	"strconv"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

const (
	codingPlanUsageDefaultDays = 7
	codingPlanUsageMaxDays     = 30
)

// UserGetCodingPlanUsage 返回当前用户 Token Plan（coding 组）最近若干天的用量统计：
// 每日趋势（缺失日期补零）、模型分布、最近调用与合计，供控制台「套餐概览」看板展示。
//
// 查询参数：
//   - days：1..30，缺省 7，超过 30 按 30 处理；
//   - tz_offset_minutes：调用方时区偏移（东为正，如北京 480），缺省取服务器本地时区，
//     非法值回落到服务器本地时区。
//
// 只统计当前用户自己的消费日志（group='coding'、type=2），不跨用户、不含错误/充值日志。
func UserGetCodingPlanUsage(c *gin.Context) {
	days := codingPlanUsageDefaultDays
	if raw := c.Query("days"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed > 0 {
			days = parsed
		}
	}
	if days > codingPlanUsageMaxDays {
		days = codingPlanUsageMaxDays
	}

	_, localOffset := time.Now().Zone()
	tzOffsetMinutes := localOffset / 60
	if raw := c.Query("tz_offset_minutes"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= -720 && parsed <= 840 {
			tzOffsetMinutes = parsed
		}
	}

	usage, err := model.GetCodingPlanUsage(c.Request.Context(), c.GetInt("id"), days, tzOffsetMinutes)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, usage)
}
