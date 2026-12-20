package controller

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"
	"unicode"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func scopedUsageRequest(c *gin.Context) (*model.UserSubscription, model.CodingPlanUsageParams) {
	var p model.CodingPlanUsageParams
	id := codingPlanSubscriptionID(c)
	if id == 0 {
		return nil, p
	}
	sub, err := model.GetOwnedCodingPlanSubscription(model.DB.WithContext(c.Request.Context()), c.GetInt("id"), id)
	if err != nil {
		codingPlanTokenError(c, err)
		return nil, p
	}
	p.Range = c.Query("range")
	switch p.Range {
	case "cycle", "7d", "14d", "30d":
	default:
		p.Range = "7d"
	}
	tz, err := strconv.Atoi(c.Query("tz_offset_minutes"))
	if err != nil || tz < -720 || tz > 840 {
		_, offset := time.Now().Zone()
		tz = offset / 60
	}
	p.TzOffsetMinutes = tz
	if seat, err := strconv.Atoi(c.Query("seat_id")); err == nil && seat > 0 {
		p.Filters.SeatId = seat
	}
	if token, err := strconv.Atoi(c.Query("token_id")); err == nil && token > 0 {
		p.Filters.TokenId = token
	}
	p.Filters.Model = strings.TrimSpace(c.Query("model"))
	return sub, p
}

// 汇总包含未使用 Key 的名称、前缀和状态，需同时有 Key 读取权限。
func authorizeCodingUsageKeys(c *gin.Context) bool {
	if !c.GetBool("use_access_token") || service.AccessTokenScopeGranted(c.GetStringSlice("access_token_scopes"), "api_key:read") {
		return true
	}
	common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("The access token lacks the required permission: {{scope}}", map[string]any{"scope": "api_key:read"}), gin.H{"code": "ACCESS_TOKEN_SCOPE_DENIED"})
	return false
}

func UserGetCodingPlanSubscriptionUsage(c *gin.Context) {
	if !authorizeCodingUsageKeys(c) {
		return
	}
	sub, params := scopedUsageRequest(c)
	if sub == nil {
		return
	}
	usage, err := model.GetCodingPlanScopedUsage(c.Request.Context(), sub, params)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, usage)
}

func UserGetCodingPlanSubscriptionUsageLogs(c *gin.Context) {
	sub, params := scopedUsageRequest(c)
	if sub == nil {
		return
	}
	limit, err := strconv.Atoi(c.Query("limit"))
	if err != nil || limit <= 0 {
		limit = 20
	}
	page, err := model.ListCodingPlanScopedUsageLogs(c.Request.Context(), sub, params, min(limit, 100), c.Query("cursor"))
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, page)
}

func UserGetCodingPlanSubscriptionUsageExport(c *gin.Context) {
	if _, ok := requireBrowserSession(c); !ok {
		return
	}
	sub, params := scopedUsageRequest(c)
	if sub == nil {
		return
	}
	if kind := c.Query("kind"); kind != "" && kind != "details" {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	page, err := model.ListCodingPlanScopedUsageLogs(c.Request.Context(), sub, params, 5000, "")
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	if page.NextCursor != "" {
		common.ApiErrorT(c, "Export exceeds 5000 rows, narrow the range")
		return
	}
	zone := time.FixedZone("", params.TzOffsetMinutes*60)
	var content strings.Builder
	content.WriteString("\ufeff时间,分组ID,分组,KeyID,Key,模型,输入Token,输出Token,累计正向扣费,净消耗额度,耗时ms,原始请求ID\n")
	writer := csv.NewWriter(&content)
	for _, r := range page.Rows {
		if err := writer.Write([]string{
			codingCSVText(time.Unix(r.CreatedAt, 0).In(zone).Format(time.DateTime)), strconv.Itoa(r.SeatId), codingCSVText(r.SeatName), strconv.Itoa(r.TokenId), codingCSVText(r.TokenName), codingCSVText(r.Model),
			strconv.FormatInt(r.PromptTokens, 10), strconv.FormatInt(r.CompletionTokens, 10),
			strconv.FormatInt(r.GrossConsumed, 10), strconv.FormatInt(r.Consumed, 10), strconv.FormatInt(r.UseTimeMs, 10), codingCSVText(r.RequestId),
		}); err != nil {
			codingPlanTokenError(c, err)
			return
		}
	}
	writer.Flush()
	if err := writer.Error(); err != nil {
		codingPlanTokenError(c, err)
		return
	}
	filename := fmt.Sprintf("tokenplan-usage-%d-%s-%s.csv", sub.Id, params.Range, time.Now().In(zone).Format("20060102"))
	common.ApiSuccess(c, gin.H{"filename": filename, "content": content.String()})
}

func codingCSVText(value string) string {
	for _, r := range value {
		if strings.ContainsRune("=+-@＝＋－＠\t\r\n", r) {
			return "'" + value
		}
		if !unicode.IsSpace(r) {
			break
		}
	}
	return value
}
