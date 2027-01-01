package controller

import (
	// APIDUO:log-export:BEGIN
	"fmt"
	// APIDUO:log-export:END
	"net/http"
	// APIDUO:log-safety:BEGIN
	"net/url"
	// APIDUO:log-safety:END
	"strconv"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	// APIDUO:observability:BEGIN
	"github.com/QuantumNous/new-api/pkg/apiduo/trace"
	// APIDUO:observability:END
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/gin-gonic/gin"
)

// logFilterFromQuery reads the log search shared by the log list and the log
// export. Username and channel are read only for administrators.
// APIDUO:log-safety:BEGIN
func logFilterFromQuery(c *gin.Context, admin bool) (model.LogFilter, bool) {
	logType, _ := strconv.Atoi(c.Query("type"))
	var startTimestamp, endTimestamp int64
	seen := map[*int64]bool{}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return model.LogFilter{}, false
	}
	for _, field := range []struct {
		key    string
		target *int64
	}{{"start_timestamp", &startTimestamp}, {"from", &startTimestamp}, {"end_timestamp", &endTimestamp}, {"to", &endTimestamp}} {
		for _, raw := range query[field.key] {
			value, err := strconv.ParseInt(raw, 10, 64)
			if err != nil || value < 0 || (seen[field.target] && *field.target != value) {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
				return model.LogFilter{}, false
			}
			seen[field.target] = true
			*field.target = value
		}
	}
	if startTimestamp > endTimestamp && seen[&endTimestamp] {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid parameters"))
		return model.LogFilter{}, false
	}
	// APIDUO:log-safety:END
	filter := model.LogFilter{
		Type:              logType,
		StartTimestamp:    startTimestamp,
		EndTimestamp:      endTimestamp,
		ModelName:         c.Query("model_name"),
		TokenName:         c.Query("token_name"),
		Group:             c.Query("group"),
		RequestId:         c.Query("request_id"),
		UpstreamRequestId: c.Query("upstream_request_id"),
		// APIDUO:log-ip-filter:BEGIN
		Ip: c.Query("ip"),
		// APIDUO:log-ip-filter:END
	}
	if admin {
		filter.Username = c.Query("username")
		filter.Channel, _ = strconv.Atoi(c.Query("channel"))
		// APIDUO:log-user-filter:BEGIN
		filter.UserId, _ = strconv.Atoi(c.Query("user_id"))
		filter.UserKeyword = c.Query("user")
		// APIDUO:log-user-filter:END
	}
	// APIDUO:log-safety:BEGIN
	return filter, true
	// APIDUO:log-safety:END
}

// limitLogTimeRange returns the start of a log or dashboard search kept within
// the longest log time range. A missing start reaches back the whole range, and
// time after now does not count toward it.
func limitLogTimeRange(startTimestamp int64, endTimestamp int64) (int64, error) {
	maxRange := operation_setting.GetLogSetting().MaxRangeSeconds()
	end := common.GetTimestamp()
	if endTimestamp != 0 {
		end = min(end, endTimestamp)
	}
	if startTimestamp == 0 {
		return end - maxRange, nil
	}
	if end-startTimestamp > maxRange {
		return 0, common.NewMessage("The time range cannot exceed {{days}} days", map[string]any{"days": maxRange / (24 * 60 * 60)})
	}
	return startTimestamp, nil
}

// APIDUO:log-page:BEGIN
// 限制深分页的扫描成本，先除后比较，避免计算 OFFSET 时溢出。
const maxLogOffset = 1_000_000

func validLogPage(c *gin.Context, page *common.PageInfo) bool {
	for _, key := range []string{"p", "page_size", "ps", "size"} {
		if raw := c.Query(key); raw != "" {
			if n, err := strconv.Atoi(raw); err != nil || n < 0 {
				return false
			}
		}
	}
	return page.Page >= 1 && page.PageSize >= 1 && page.PageSize <= 100 && page.Page-1 <= maxLogOffset/page.PageSize
}

// APIDUO:log-page:END

func GetAllLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	// APIDUO:log-page:BEGIN
	if !validLogPage(c, pageInfo) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// APIDUO:log-page:END
	// APIDUO:log-safety:BEGIN
	filter, valid := logFilterFromQuery(c, true)
	if !valid {
		return
	}
	model.FlushConsumeLogsForRead(c.Request.Context(), model.ConsumeVisibilityReadBudget())
	logs, total, err := model.GetAllLogs(filter, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), c.Request.Context())
	// APIDUO:log-safety:END
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if c.GetInt("role") < common.RoleRootUser {
		// APIDUO:observability:BEGIN
		model.FormatAdminLogsForViewer(logs, trace.TraceViewerAllowed(c.GetInt("id")))
		// APIDUO:observability:END
	} else {
		model.FormatRootLogs(logs)
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

func GetUserLogs(c *gin.Context) {
	pageInfo := common.GetPageQuery(c)
	// APIDUO:log-page:BEGIN
	if !validLogPage(c, pageInfo) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// APIDUO:log-page:END
	// APIDUO:log-safety:BEGIN
	filter, valid := logFilterFromQuery(c, false)
	if !valid {
		return
	}
	// APIDUO:log-safety:END
	if c.GetInt("role") < common.RoleAdminUser {
		startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		filter.StartTimestamp = startTimestamp
	}
	// APIDUO:log-safety:BEGIN
	model.FlushConsumeLogsForRead(c.Request.Context(), model.ConsumeVisibilityReadBudget())
	logs, total, err := model.GetUserLogs(c.GetInt("id"), filter, pageInfo.GetStartIdx(), pageInfo.GetPageSize(), c.Request.Context())
	// APIDUO:log-safety:END
	if err != nil {
		common.ApiError(c, err)
		return
	}
	pageInfo.SetTotal(int(total))
	pageInfo.SetItems(logs)
	common.ApiSuccess(c, pageInfo)
	return
}

// ExportAllLogs streams every user's logs matching the search.
func ExportAllLogs(c *gin.Context) {
	exportLogs(c, true)
}

// ExportUserLogs streams the caller's own logs matching the search.
func ExportUserLogs(c *gin.Context) {
	if c.GetInt("role") < common.RoleAdminUser && !operation_setting.GetLogSetting().UserExportEnabled {
		common.ApiErrorT(c, "Log export is disabled")
		return
	}
	exportLogs(c, false)
}

// APIDUO:log-export:BEGIN
// logExportMaxConcurrent bounds exports across all users of this instance, so a
// handful of large exports cannot starve the request pool.
const logExportMaxConcurrent = 2

// logExportMaxRows caps one synchronous export. It is a safety valve, not a
// target: a busy account's month is far past it, and the answer there is a
// snapshot file generated at billing time, not a longer stream. Raise it with
// LOG_EXPORT_MAX_ROWS when a deployment's rows are short.
func logExportMaxRows() int {
	return common.GetEnvOrDefault("LOG_EXPORT_MAX_ROWS", 500_000)
}

// logExportSlots is the process-wide export gate. It is per instance: behind a
// load balancer the cluster ceiling is logExportMaxConcurrent x instances.
var logExportSlots = make(chan struct{}, logExportMaxConcurrent)

// APIDUO:log-export:END

// APIDUO:log-export:BEGIN
// exportLogs writes one JSON log per line, newest first, and ends with an API
// response object: success with the log count, or the failure. Each user runs
// one export at a time, every export stays within the longest log time range
// and above the row ceiling is refused before any bytes are written.
// APIDUO:log-export:END
func exportLogs(c *gin.Context, all bool) {
	// APIDUO:log-safety:BEGIN
	filter, valid := logFilterFromQuery(c, all)
	if !valid {
		return
	}
	// APIDUO:log-safety:END
	startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	filter.StartTimestamp = startTimestamp

	userId := c.GetInt("id")
	release, ok, err := service.AcquireLogExportLock(userId)
	if err != nil {
		common.SysError(common.LogText("failed to lock log export: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	if !ok {
		common.ApiErrorT(c, "Another log export is running. Try again after it finishes.")
		return
	}
	defer release()

	// APIDUO:log-export:BEGIN
	select {
	case logExportSlots <- struct{}{}:
		defer func() { <-logExportSlots }()
	default:
		common.ApiErrorT(c, "Too many log exports are running. Try again in a minute.")
		return
	}

	// Count before streaming: refusing up front is honest, while stopping
	// halfway would hand out a file that looks complete but is not. The answer
	// for a large range is a narrower query, and the message says which.
	countUser := 0
	if !all {
		countUser = userId
	}
	if err := model.VerifyBillingLogVisibility(c.Request.Context()); err != nil {
		common.SysError(common.LogText("refusing filtered log export: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	total, err := model.CountLogsForExport(c.Request.Context(), filter, countUser)
	if err != nil {
		// APIDUO:log-ip-filter:BEGIN
		if message, ok := err.(*common.Message); ok && (filter.Ip != "" || filter.UserKeyword != "") {
			common.ApiError(c, message)
			return
		}
		// APIDUO:log-ip-filter:END
		common.SysError(common.LogText("failed to count logs for export: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	if limit := logExportMaxRows(); total > int64(limit) {
		common.ApiError(c, fmt.Errorf(
			"log export matches %d rows, above the %d row limit; add a model or group filter, narrow the time range, or raise LOG_EXPORT_MAX_ROWS",
			total, limit))
		return
	}
	// APIDUO:log-export:END

	c.Header("Content-Type", "application/x-ndjson; charset=utf-8")
	c.Header("Cache-Control", "no-store")
	c.Header("X-Accel-Buffering", "no")
	c.Status(http.StatusOK)

	count := 0
	writeLog := func(log *model.Log) error {
		// APIDUO:export-completeness:BEGIN
		if int64(count) >= total {
			return fmt.Errorf("log count increased during export")
		}
		// APIDUO:export-completeness:END
		line, err := common.Marshal(log)
		if err != nil {
			return err
		}
		if _, err := c.Writer.Write(append(line, '\n')); err != nil {
			return err
		}
		count++
		return nil
	}
	ctx := c.Request.Context()
	if all {
		// APIDUO:log-visibility:BEGIN
		err = model.StreamAllLogsForViewer(ctx, filter, c.GetInt("role"), trace.TraceViewerAllowed(userId), writeLog)
		// APIDUO:log-visibility:END
	} else {
		err = model.StreamUserLogs(ctx, userId, filter, writeLog)
	}
	if ctx.Err() != nil {
		return
	}
	// APIDUO:export-completeness:BEGIN
	if err == nil && int64(count) != total {
		err = fmt.Errorf("log export produced %d rows, expected %d", count, total)
	}
	// APIDUO:export-completeness:END
	// The status is already sent, so the result object becomes the last line.
	if err != nil {
		common.SysError(common.LogText("failed to export logs: %s", err.Error()))
		common.ApiErrorT(c, "Failed to export logs")
		return
	}
	common.ApiSuccess(c, gin.H{"count": count})
}

// Deprecated: SearchAllLogs 已废弃，前端未使用该接口。
func SearchAllLogs(c *gin.Context) {
	common.ApiErrorT(c, "This API is deprecated")
}

// Deprecated: SearchUserLogs 已废弃，前端未使用该接口。
func SearchUserLogs(c *gin.Context) {
	common.ApiErrorT(c, "This API is deprecated")
}

func GetLogByKey(c *gin.Context) {
	tokenId := c.GetInt("token_id")
	if tokenId == 0 {
		common.ApiErrorI18n(c, i18n.MsgTokenInvalid)
		return
	}
	// APIDUO:log-safety:BEGIN
	logs, err := model.GetLogByTokenId(tokenId, c.Request.Context())
	// APIDUO:log-safety:END
	if err != nil {
		common.ApiError(c, err)
		return
	}
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data":    logs,
	})
}

func GetLogsStat(c *gin.Context) {
	// APIDUO:log-user-filter:BEGIN
	// 统计与列表共用 logFilterFromQuery + LogFilter.apply：用户关键词、用户 ID、
	// 请求 ID、类型等筛选必须同步收窄「用量 / RPM / TPM」，否则列表只剩一个用户
	// 时顶部仍是全站数字。
	// APIDUO:log-safety:BEGIN
	filter, valid := logFilterFromQuery(c, true)
	if !valid {
		return
	}
	stat, err := model.SumLogStats(filter, 0, c.Request.Context())
	// APIDUO:log-safety:END
	// APIDUO:log-user-filter:END
	if err != nil {
		common.ApiError(c, err)
		return
	}
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, "")
	c.JSON(http.StatusOK, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota": stat.Quota,
			"rpm":   stat.Rpm,
			"tpm":   stat.Tpm,
		},
	})
	return
}

func GetLogsSelfStat(c *gin.Context) {
	// APIDUO:log-user-filter:BEGIN
	// APIDUO:log-safety:BEGIN
	filter, valid := logFilterFromQuery(c, false)
	if !valid {
		return
	}
	// 个人统计必须绑定认证用户；缺有效用户 ID 时拒绝，避免退化成全站汇总
	// （SumLogStats 的 userId==0 是管理员全站视图）。
	userId := c.GetInt("id")
	if userId <= 0 {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid user ID"))
		return
	}
	// APIDUO:log-safety:END
	if c.GetInt("role") < common.RoleAdminUser {
		startTimestamp, err := limitLogTimeRange(filter.StartTimestamp, filter.EndTimestamp)
		if err != nil {
			common.ApiError(c, err)
			return
		}
		filter.StartTimestamp = startTimestamp
	}
	// APIDUO:log-safety:BEGIN
	stat, err := model.SumLogStats(filter, userId, c.Request.Context())
	// APIDUO:log-safety:END
	// APIDUO:log-user-filter:END
	if err != nil {
		common.ApiError(c, err)
		return
	}
	// APIDUO:log-safety:BEGIN
	//tokenNum := model.SumUsedToken(logType, startTimestamp, endTimestamp, modelName, username, tokenName)
	c.JSON(200, gin.H{
		"success": true,
		"message": "",
		"data": gin.H{
			"quota": stat.Quota,
			"rpm":   stat.Rpm,
			"tpm":   stat.Tpm,
			//"token": tokenNum,
		},
	})
	return
	// APIDUO:log-safety:END
}
