package controller

import (
	"strings"

	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
)

// applyCodingPlanRetryAfterHeader 给 Coding Plan 准入闸门的 429 响应补 Retry-After 头。
//
// 只处理 coding_* 稳定错误码上的 retry_after 元数据；上游 429 的 Retry-After 仍由
// remap-hardening 路径按渠道开关转发。已有值时（例如 remap 路径刚写过）不覆盖。
func applyCodingPlanRetryAfterHeader(c *gin.Context, apiErr *types.NewAPIError) {
	if c == nil || apiErr == nil || !strings.HasPrefix(string(apiErr.GetErrorCode()), "coding_") {
		return
	}
	if c.Writer.Header().Get("Retry-After") != "" {
		return
	}
	if retryAfter := helper.RetryAfterHint(apiErr); retryAfter != "" {
		c.Header("Retry-After", retryAfter)
	}
}
