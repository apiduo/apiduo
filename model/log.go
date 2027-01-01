/* APIDUO:legacy-unmarked:BEGIN */
package model

import (
	"context"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	// APIDUO:ws-lifecycle:BEGIN
	"github.com/QuantumNous/new-api/pkg/wsmanager"
	// APIDUO:ws-lifecycle:END
	"github.com/QuantumNous/new-api/types"

	"github.com/gin-gonic/gin"

	"gorm.io/gorm"
)

func applyExplicitLogTextFilter(tx *gorm.DB, column string, value string) (*gorm.DB, error) {
	if value == "" {
		return tx, nil
	}
	if strings.Contains(value, "%") {
		condition, pattern, err := buildLogLikeCondition(column, value)
		if err != nil {
			return nil, err
		}
		return tx.Where(condition, pattern), nil
	}
	return tx.Where(column+" = ?", value), nil
}

func buildLogLikeCondition(column string, value string) (string, string, error) {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		pattern, err := sanitizeClickHouseLikePattern(value)
		if err != nil {
			return "", "", err
		}
		return column + " LIKE ?", pattern, nil
	}

	pattern, err := sanitizeLikePattern(value)
	if err != nil {
		return "", "", err
	}
	return column + " LIKE ? ESCAPE '!'", pattern, nil
}

func sanitizeClickHouseLikePattern(input string) (string, error) {
	input = strings.ReplaceAll(input, `\`, `\\`)
	input = strings.ReplaceAll(input, `_`, `\_`)

	if err := validateLikePattern(input); err != nil {
		return "", err
	}
	return input, nil
}

type Log struct {
	Id               int    `json:"id" gorm:"index:idx_created_at_id,priority:2;index:idx_user_id_id,priority:2"`
	UserId           int    `json:"user_id" gorm:"index;index:idx_user_id_id,priority:1"`
	CreatedAt        int64  `json:"created_at" gorm:"bigint;index:idx_created_at_id,priority:1;index:idx_created_at_type"`
	Type             int    `json:"type" gorm:"index:idx_created_at_type"`
	Content          string `json:"content"`
	Username         string `json:"username" gorm:"index;index:index_username_model_name,priority:2;default:''"`
	TokenName        string `json:"token_name" gorm:"index;default:''"`
	ModelName        string `json:"model_name" gorm:"index;index:index_username_model_name,priority:1;default:''"`
	Quota            int    `json:"quota" gorm:"default:0"`
	PromptTokens     int    `json:"prompt_tokens" gorm:"default:0"`
	CompletionTokens int    `json:"completion_tokens" gorm:"default:0"`
	UseTime          int    `json:"use_time" gorm:"default:0"`
	// APIDUO:latency-ms:BEGIN
	UseTimeMs int `json:"use_time_ms" gorm:"default:0"`
	// APIDUO:latency-ms:END
	IsStream          bool   `json:"is_stream"`
	ChannelId         int    `json:"channel" gorm:"index"`
	ChannelName       string `json:"channel_name" gorm:"->"`
	TokenId           int    `json:"token_id" gorm:"default:0;index"`
	Group             string `json:"group" gorm:"index"`
	Ip                string `json:"ip" gorm:"index;default:''"`
	RequestId         string `json:"request_id,omitempty" gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
	UpstreamRequestId string `json:"upstream_request_id,omitempty" gorm:"type:varchar(128);index:idx_logs_upstream_request_id;default:''"`
	Other             string `json:"other"`
	// APIDUO:coding-log-attribution:BEGIN
	CodingSubscriptionId  int    `json:"coding_subscription_id" gorm:"type:bigint;default:0"`
	CodingSeatId          int    `json:"coding_seat_id" gorm:"type:bigint;default:0"`
	CodingTokenId         int    `json:"coding_token_id" gorm:"type:bigint;default:0"`
	CodingOriginRequestId string `json:"coding_origin_request_id" gorm:"type:varchar(128);default:''"`
	CodingEventKind       int    `json:"coding_event_kind" gorm:"type:int;default:0"`
	// SQL only. Ordinary logs leave the key NULL, including other events on the same request.
	TaskEventKey *string `json:"-" gorm:"type:varchar(64);default:null;uniqueIndex:idx_logs_task_event"`
	// APIDUO:coding-log-attribution:END
	// APIDUO:log-final:BEGIN
	// 仅在内存中携带 ClickHouse 账单分页的事件键。
	eventKey uint64
	// APIDUO:log-final:END
}

// don't use iota, avoid change log type value
const (
	LogTypeUnknown = 0
	LogTypeTopup   = 1
	LogTypeConsume = 2
	LogTypeManage  = 3
	LogTypeSystem  = 4
	LogTypeError   = 5
	LogTypeRefund  = 6
	LogTypeLogin   = 7
)

func ensureLogRequestId(log *Log) {
	if log != nil && log.RequestId == "" {
		log.RequestId = common.NewRequestId()
	}
}

func createLog(log *Log) error {
	// APIDUO:log-producer-admission:BEGIN
	return writeLogWithAdmission(log, nil)
}

func writeLogWithAdmission(log *Log, admitted *logProducer) error {
	if admitted != nil {
		defer admitted.finish()
		if log.RequestId == "" {
			log.RequestId = admitted.row.RequestId
		}
	}
	// APIDUO:log-producer-admission:END
	ensureLogRequestId(log)
	// APIDUO:log-final:BEGIN
	normalizeLogTextFields(log)
	// APIDUO:log-final:END
	// APIDUO:log-writer:BEGIN
	if admitted == nil && common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		_, release, p := beginLogEvent(Log{Type: log.Type, UserId: log.UserId, CreatedAt: log.CreatedAt, Quota: log.Quota, RequestId: log.RequestId})
		defer release()
		admitted = p
	}
	if admitted != nil && admitted.expired.Load() {
		common.SysError(common.LogText("Log writer closed before handoff (request_id=%q)", log.RequestId))
		return common.NewMessage("Operation failed")
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) && !log.fitsClickHouse() {
		if err := quarantineOverflow(log, nil); err != nil {
			recordLogGap(log, "Int32 overflow quarantine failed")
			return err
		}
		return nil
	}
	if handled, err := enqueueLog(log); handled {
		return err
	}
	// APIDUO:log-writer:END
	// APIDUO:log-fallback:BEGIN
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return writeClickHouseLog(log)
	}
	// APIDUO:log-fallback:END
	return LOG_DB.Create(log).Error
}

// APIDUO:mcp:BEGIN
// EnqueueLog 写入一整行日志，走 createLog 的统一路径：补 request_id → 异步批量 → 同步回落。
//
// 供 mcp 包的观察埋点使用。它不能调 RecordXxx 系列（那些函数自己拼 content/other，
// 塞不进 param_snapshot），但**必须**和它们走同一条写入路径，否则：
//   - 每条观察单行 INSERT，ClickHouse 每次生成一个 part，量上来就是 Too many parts；
//   - request_id 为空，而线上 logs 是 ReplacingMergeTree(ORDER BY created_at, request_id)，
//     同一秒内的观察会被后台合并折叠成一行，样本静默丢失。
func EnqueueLog(log *Log) error {
	// APIDUO:billing-barrier:BEGIN
	if log.Type == LogTypeConsume || log.Type == LogTypeRefund {
		at, release, admitted := beginLogEvent(Log{Type: log.Type, UserId: log.UserId, CreatedAt: log.CreatedAt, Quota: log.Quota, RequestId: log.RequestId})
		defer release()
		log.CreatedAt = at
		return writeLogWithAdmission(log, admitted)
	}
	// APIDUO:billing-barrier:END
	return createLog(log)
}

// APIDUO:mcp:END

func clickHouseLogOrder(prefix string) string {
	// APIDUO:log-final:BEGIN
	return prefix + "created_at desc, " + prefix + "request_id desc, " + clickHouseLogEventKeyExpr + " desc"
	// APIDUO:log-final:END
}

func assignDisplayLogIds(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].Id = startIdx + i + 1
	}
}

func formatUserLogs(logs []*Log, startIdx int) {
	for i := range logs {
		logs[i].ChannelName = ""
		logs[i].formatForViewer(logOtherVisibilityUser)
	}
	assignDisplayLogIds(logs, startIdx)
}

// FormatAdminLogs removes root-only diagnostics while retaining operational
// admin_info. Root callers must not pass their results through this formatter.
func FormatAdminLogs(logs []*Log) {
	for i := range logs {
		logs[i].formatForViewer(logOtherVisibilityAdmin)
	}
}

// APIDUO:log-visibility:BEGIN
func FormatAdminLogsForViewer(logs []*Log, allowTrace bool) {
	FormatAdminLogs(logs)
	if !allowTrace {
		StripLogTraceIDs(logs)
	}
	AttachMobileDisplayToLogs(logs)
}

// APIDUO:log-visibility:END

// FormatRootLogs normalizes legacy metadata into the current scoped shape
// without removing root-only diagnostics.
func FormatRootLogs(logs []*Log) {
	for i := range logs {
		logs[i].formatForViewer(logOtherVisibilityRoot)
	}
	AttachMobileDisplayToLogs(logs)
}

func (log *Log) formatForViewer(visibility logOtherVisibility) {
	if log.Type == LogTypeError || log.Type == LogTypeRefund {
		log.Content = common.PublicErrorText(log.Content)
	}
	log.Other = common.PublicErrorFieldsJSON(formatLogOtherJSON(log.Other, visibility))
}

// APIDUO:log-budget:BEGIN
func GetLogByTokenId(tokenId int, contexts ...context.Context) (logs []*Log, err error) {
	// APIDUO:log-budget:END
	order := "id desc"
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("")
	}
	// APIDUO:log-final:BEGIN
	logs, err = recentTokenLogs(contexts, tokenId, order, common.MaxRecentItems)
	// APIDUO:log-final:END
	formatUserLogs(logs, 0)
	return logs, err
}

func RecordLog(userId int, logType int, content *common.Message) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	// APIDUO:billing-barrier:BEGIN
	at, release, admitted := beginLogEvent(Log{Type: logType, UserId: userId})
	defer release()
	// APIDUO:billing-barrier:END
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	// APIDUO:billing-barrier:BEGIN
	log := &Log{UserId: userId, Username: username, CreatedAt: at, Type: logType,
		Content: other.setContent([]*common.Message{content}),
		Other:   other.JSONString(),
	}
	// APIDUO:billing-barrier:END
	// APIDUO:log-producer-admission:BEGIN
	err := writeLogWithAdmission(log, admitted)
	// APIDUO:log-producer-admission:END
	if err != nil {
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLogWithAdminInfo stores operator metadata under other.admin_info and
// an optional, user-visible operation descriptor under other.op for localization.
func RecordLogWithAdminInfo(userId int, logType int, content string, adminInfo *AuditAdminInfo, operation *AuditOperation, request ...*gin.Context) {
	if logType == LogTypeConsume && !common.LogConsumeEnabled {
		return
	}
	// APIDUO:billing-barrier:BEGIN
	at, release, admitted := beginLogEvent(Log{Type: logType, UserId: userId})
	defer release()
	// APIDUO:billing-barrier:END
	username, _ := GetUsernameById(userId, false)
	// APIDUO:billing-barrier:BEGIN
	log := &Log{UserId: userId, Username: username, CreatedAt: at, Type: logType,
		Content: content,
	}
	// APIDUO:billing-barrier:END
	if logType == LogTypeManage {
		var c *gin.Context
		if len(request) > 0 {
			c = request[0]
		}
		actorRole := 0
		if c != nil {
			actorRole = c.GetInt("role")
		}
		RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryOperation, Content: content, Other: AuditOther{AdminInfo: adminInfo, Op: operation}, Success: true})
		return
	}
	if len(request) > 0 && request[0] != nil {
		log.RequestId = request[0].GetString(common.RequestIdKey)
	}
	if adminInfo != nil || operation != nil {
		data, err := common.Marshal(AuditOther{AdminInfo: adminInfo, Op: operation})
		if err != nil {
			common.SysError(common.LogText("failed to encode log admin info: %s", err.Error()))
			return
		}
		log.Other = string(data)
	}
	// APIDUO:log-producer-admission:BEGIN
	if err := writeLogWithAdmission(log, admitted); err != nil {
		// APIDUO:log-producer-admission:END
		common.SysLog(common.LogText("failed to record log: %s", err.Error()))
	}
}

// RecordLoginLog writes new login events to the independent audit table.
// username 由调用方传入（登录流程已持有用户对象），避免额外的数据库查询。
// content 为英文兜底文本（用于导出）；action+params 供前端本地化渲染。
// other 包含 login_method、user_agent 等结构化信息。
func RecordLoginLog(userId, actorRole int, username string, content string, ip string, action string, params map[string]any, other AuditOther, request ...*gin.Context) {
	other.Op = &AuditOperation{Action: action, Params: params}
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	RecordAuditLog(c, AuditLog{UserId: userId, Username: username, ActorRole: actorRole, Category: AuditCategoryLogin, Action: action, Content: content, Ip: ip, Other: other, Success: true})
}

// RecordOperationAuditLog writes new operation/security events to the audit table.
// logUserId 为日志归属者，管理审计日志应归属实际操作者；目标资源/用户放入
// action params。username 内部按 logUserId 查询。content 为英文兜底文本（供导出使用）。
// action+params 写入 Other.op，供前端本地化渲染（普通用户可见，不含敏感信息）。
// adminInfo 存放操作者身份（写入 Other.admin_info，普通用户查询时剥离）；
// auditInfo 存放路由/方法/结果等中间件兜底信息（写入 Other.audit_info，普通用户查询时剥离）。
func RecordOperationAuditLog(logUserId, actorRole int, content string, ip string, action string, params map[string]any, adminInfo *AuditAdminInfo, auditInfo *AuditRequestInfo, request ...*gin.Context) {
	// APIDUO:coding-plan-audit:BEGIN
	var c *gin.Context
	if len(request) > 0 {
		c = request[0]
	}
	entry := BuildOperationAuditLog(logUserId, actorRole, content, ip, action, params, adminInfo, auditInfo)
	RecordAuditLog(c, entry)
}

func BuildOperationAuditLog(logUserId, actorRole int, content string, ip string, action string, params map[string]any, adminInfo *AuditAdminInfo, auditInfo *AuditRequestInfo) AuditLog {
	other := AuditOther{
		Op:        &AuditOperation{Action: action, Params: params},
		AdminInfo: adminInfo,
		AuditInfo: auditInfo,
	}
	category := AuditCategoryOperation
	if adminInfo == nil {
		category = AuditCategorySecurity
	}
	status, success := 200, true
	if auditInfo != nil {
		status = auditInfo.Status
		success = auditInfo.Success
	}
	return AuditLog{UserId: logUserId, ActorRole: actorRole, Category: category, Action: action, Content: content, Ip: ip, Status: status, Success: success, Other: other}
	// APIDUO:coding-plan-audit:END
}

func RecordTopupLog(userId int, content *common.Message, callerIp string, paymentMethod string, callbackPaymentMethod string) {
	username, _ := GetUsernameById(userId, false)
	other := NewLogOther()
	other.MergeAdmin(map[string]any{
		"server_ip":               common.GetIp(),
		"node_name":               common.NodeName,
		"caller_ip":               callerIp,
		"payment_method":          paymentMethod,
		"callback_payment_method": callbackPaymentMethod,
		"version":                 common.Version,
	})
	log := &Log{
		UserId:    userId,
		Username:  username,
		CreatedAt: common.GetTimestamp(),
		Type:      LogTypeTopup,
		Content:   other.setContent([]*common.Message{content}),
		Other:     other.JSONString(),
		// APIDUO:log-ip-filter:BEGIN
		Ip: normalizeLogIP(callerIp),
		// APIDUO:log-ip-filter:END
	}
	err := createLog(log)
	if err != nil {
		common.SysLog(common.LogText("failed to record topup log: %s", err.Error()))
	}
}

func RecordErrorLog(c *gin.Context, userId int, channelId int, modelName string, tokenName string, content string, tokenId int, useTimeSeconds int,
	isStream bool, group string, other *LogOther) {
	logger.LogInfo(c, common.LogText("record error log: userId=%d, channelId=%d, modelName=%s, tokenName=%s, content=%s", userId, channelId, modelName, tokenName, common.LocalLogPreview(content)))
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	// APIDUO:trace:BEGIN
	apiduoTraceErrorLog(c, requestId, other)
	// APIDUO:trace:END
	otherStr := other.JSONString()
	// 判断是否需要记录 IP
	// APIDUO:secure-defaults:BEGIN
	needRecordIp := shouldRecordIP(c, userId)
	// APIDUO:secure-defaults:END
	log := &Log{
		UserId:           userId,
		Username:         username,
		CreatedAt:        common.GetTimestamp(),
		Type:             LogTypeError,
		Content:          content,
		PromptTokens:     0,
		CompletionTokens: 0,
		TokenName:        tokenName,
		ModelName:        modelName,
		Quota:            0,
		ChannelId:        channelId,
		TokenId:          tokenId,
		UseTime:          useTimeSeconds,
		IsStream:         isStream,
		Group:            group,
		Ip: func() string {
			if needRecordIp {
				// APIDUO:log-ip-filter:BEGIN
				return normalizeLogIP(c.ClientIP())
				// APIDUO:log-ip-filter:END
			}
			return ""
		}(),
		RequestId:         requestId,
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	err := createLog(log)
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
}

type RecordConsumeLogParams struct {
	ChannelId        int               `json:"channel_id"`
	PromptTokens     int               `json:"prompt_tokens"`
	CompletionTokens int               `json:"completion_tokens"`
	ModelName        string            `json:"model_name"`
	TokenName        string            `json:"token_name"`
	Quota            int               `json:"quota"`
	Content          []*common.Message `json:"content"`
	TokenId          int               `json:"token_id"`
	UseTimeSeconds   int               `json:"use_time_seconds"`
	// APIDUO:latency-ms:BEGIN
	UseTimeMs int `json:"use_time_ms"`
	// APIDUO:latency-ms:END
	IsStream bool      `json:"is_stream"`
	Group    string    `json:"group"`
	Other    *LogOther `json:"other"`
}

// APIDUO:task-log:BEGIN
func buildConsumeLog(c *gin.Context, userId int, params RecordConsumeLogParams, createdAt int64) *Log {
	username := c.GetString("username")
	requestId := c.GetString(common.RequestIdKey)
	upstreamRequestId := c.GetString(common.UpstreamRequestIdKey)
	other := params.Other
	content := other.setContent(params.Content)
	// APIDUO:trace:BEGIN
	if tid := apiduoTraceConsume(c, requestId, userId, params); tid != "" {
		other.SetAdmin("trace_id", tid)
	}
	// APIDUO:trace:END
	otherStr := other.JSONString()
	// 判断是否需要记录 IP
	// APIDUO:secure-defaults:BEGIN
	needRecordIp := shouldRecordIP(c, userId)
	// APIDUO:secure-defaults:END
	log := &Log{
		UserId:           userId,
		Username:         username,
		CreatedAt:        createdAt,
		Type:             LogTypeConsume,
		Content:          content,
		PromptTokens:     params.PromptTokens,
		CompletionTokens: params.CompletionTokens,
		TokenName:        params.TokenName,
		ModelName:        params.ModelName,
		Quota:            params.Quota,
		ChannelId:        params.ChannelId,
		TokenId:          params.TokenId,
		UseTime:          params.UseTimeSeconds,
		// APIDUO:latency-ms:BEGIN
		UseTimeMs: params.UseTimeMs,
		// APIDUO:latency-ms:END
		IsStream: params.IsStream,
		Group:    params.Group,
		Ip: func() string {
			if needRecordIp {
				// APIDUO:log-ip-filter:BEGIN
				return normalizeLogIP(c.ClientIP())
				// APIDUO:log-ip-filter:END
			}
			return ""
		}(),
		RequestId:         requestId,
		UpstreamRequestId: upstreamRequestId,
		Other:             otherStr,
	}
	// APIDUO:coding-log-attribution:BEGIN
	log.attributeCodingPlanRequest(c)
	// APIDUO:coding-log-attribution:END
	return log
}

func RecordConsumeLog(c *gin.Context, userId int, params RecordConsumeLogParams) {
	// Request plugin report hooks read what the request settled, whether or
	// not consume logs are kept.
	common.SetContextKey(c, constant.ContextKeyConsumeLog, &params)
	options := taskLogOptionsSnapshot()
	if !options.consume {
		// APIDUO:ws-log-duty:BEGIN
		if c.Request != nil {
			if session := wsmanager.FromContext(c.Request.Context()); session != nil {
				session.LogResult(c.GetString(common.RequestIdKey), "disabled")
			}
		}
		// APIDUO:ws-log-duty:END
		return
	}
	at, release, admitted := beginLogEvent(Log{Type: LogTypeConsume, UserId: userId, Quota: params.Quota, RequestId: c.GetString(common.RequestIdKey)})
	defer release()
	log := buildConsumeLog(c, userId, params, at)
	username, createdAt, other := log.Username, log.CreatedAt, params.Other
	logger.LogInfo(c, common.LogText("record consume log: userId=%d, params=%s", userId, common.GetJsonString(params)))
	// APIDUO:task-log:END
	// APIDUO:log-producer-admission:BEGIN
	err := writeLogWithAdmission(log, admitted)
	// APIDUO:log-producer-admission:END
	if err != nil {
		logger.LogError(c, common.LogText("failed to record log: %s", err.Error()))
	}
	// APIDUO:ws-lifecycle:BEGIN
	if c.Request != nil {
		if session := wsmanager.FromContext(c.Request.Context()); session != nil {
			id := c.GetString(common.RequestIdKey)
			if err == nil {
				session.Logged(id)
			} else {
				session.LogResult(id, "failed")
			}
		}
	}
	// APIDUO:ws-lifecycle:END
	// APIDUO:task-log:BEGIN
	if options.export {
		// APIDUO:task-log:END
		var cacheReadTokens, cacheCreationTokens int
		if other != nil {
			cacheReadTokens, _ = other.public["cache_tokens"].(int)
			// The settlement path already normalizes the cache creation total.
			// Do not add the 5m/1h breakdown again or infer tokens from prices.
			cacheCreationTokens, _ = other.public["cache_write_tokens"].(int)
		}
		LogQuotaData(QuotaDataLogParams{
			UserID:              userId,
			Username:            username,
			ModelName:           params.ModelName,
			Quota:               params.Quota,
			CreatedAt:           createdAt,
			TokenUsed:           params.PromptTokens + params.CompletionTokens,
			CacheReadTokens:     int64(cacheReadTokens),
			CacheCreationTokens: int64(cacheCreationTokens),
			UseGroup:            params.Group,
			TokenID:             params.TokenId,
			ChannelID:           params.ChannelId,
			NodeName:            common.NodeName,
		})
	}
}

type RecordTaskBillingLogParams struct {
	// APIDUO:coding-log-attribution:BEGIN
	CodingSubscriptionId  int
	CodingSeatId          int
	CodingTokenId         int
	CodingOriginRequestId string
	CodingEventKind       int
	// APIDUO:coding-log-attribution:END
	UserId    int
	LogType   int
	Content   []*common.Message
	ChannelId int
	ModelName string
	Quota     int
	TokenId   int
	Group     string
	Other     *LogOther
	NodeName  string // 任务发起节点；为空时回退当前节点
}

func RecordTaskBillingLog(params RecordTaskBillingLogParams) {
	// APIDUO:billing-recovery:BEGIN
	options := taskLogOptionsSnapshot()
	if params.LogType == LogTypeConsume && !options.consume {
		// APIDUO:billing-recovery:END
		return
	}
	// APIDUO:billing-barrier:BEGIN
	createdAt, release, admitted := beginLogEvent(Log{Type: params.LogType, UserId: params.UserId, Quota: params.Quota})
	defer release()
	// APIDUO:billing-barrier:END
	username, _ := GetUsernameById(params.UserId, false)
	tokenName := ""
	if params.TokenId > 0 {
		if token, err := GetTokenById(params.TokenId); err == nil {
			tokenName = token.Name
		}
	}
	other := params.Other
	log := &Log{
		UserId:    params.UserId,
		Username:  username,
		CreatedAt: createdAt,
		Type:      params.LogType,
		Content:   other.setContent(params.Content),
		TokenName: tokenName,
		ModelName: params.ModelName,
		Quota:     params.Quota,
		ChannelId: params.ChannelId,
		TokenId:   params.TokenId,
		Group:     params.Group,
		Other:     other.JSONString(),
	}
	// APIDUO:coding-log-attribution:BEGIN
	log.CodingSubscriptionId = params.CodingSubscriptionId
	log.CodingSeatId = params.CodingSeatId
	log.CodingTokenId = params.CodingTokenId
	log.CodingOriginRequestId = params.CodingOriginRequestId
	log.CodingEventKind = params.CodingEventKind
	// APIDUO:coding-log-attribution:END
	// APIDUO:log-producer-admission:BEGIN
	err := writeLogWithAdmission(log, admitted)
	// APIDUO:log-producer-admission:END
	if err != nil {
		common.SysLog(common.LogText("failed to record task billing log: %s", err.Error()))
	}
	// APIDUO:billing-recovery:BEGIN
	if params.LogType == LogTypeConsume && options.export {
		// APIDUO:billing-recovery:END
		nodeName := params.NodeName
		if nodeName == "" {
			nodeName = common.NodeName
		}
		LogQuotaData(QuotaDataLogParams{
			UserID:    params.UserId,
			Username:  username,
			ModelName: params.ModelName,
			Quota:     params.Quota,
			CreatedAt: createdAt,
			UseGroup:  params.Group,
			TokenID:   params.TokenId,
			ChannelID: params.ChannelId,
			NodeName:  nodeName,
		})
	}
}

// LogFilter holds usage-log search criteria. Personal queries scope the logs
// by user ID before applying these filters.
type LogFilter struct {
	Type              int
	StartTimestamp    int64
	EndTimestamp      int64
	ModelName         string
	Username          string
	TokenName         string
	Channel           int
	Group             string
	RequestId         string
	UpstreamRequestId string
	// APIDUO:log-ip-filter:BEGIN
	Ip string
	// APIDUO:log-ip-filter:END
	// APIDUO:log-user-filter:BEGIN
	// UserId 与 UserKeyword 只在管理员查询时从查询串解析（logFilterFromQuery 的
	// admin 分支）。UserKeyword 复用用户管理页的搜索语义（username / email /
	// display_name / 数字 id），先解析成 user_id 集合再走 IN。
	UserId      int
	UserKeyword string
	// APIDUO:log-user-filter:END
}

func (f LogFilter) apply(tx *gorm.DB) (*gorm.DB, error) {
	var err error
	if f.Type != LogTypeUnknown {
		tx = tx.Where("logs.type = ?", f.Type)
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.model_name", f.ModelName); err != nil {
		return nil, err
	}
	if f.Username != "" {
		if kwIDs, ok := resolvePhoneKeywordToUserIDs(f.Username); ok {
			if len(kwIDs) == 0 {
				tx = tx.Where("1 = 0")
			} else {
				tx = tx.Where("logs.user_id IN ?", kwIDs)
			}
			f.Username = ""
		}
	}
	if tx, err = applyExplicitLogTextFilter(tx, "logs.username", f.Username); err != nil {
		return nil, err
	}
	// APIDUO:log-ip-filter:BEGIN
	if tx, err = applyLogIPFilter(tx, f.Ip); err != nil {
		return nil, err
	}
	// APIDUO:log-ip-filter:END
	if f.TokenName != "" {
		tx = tx.Where("logs.token_name = ?", f.TokenName)
	}
	if f.RequestId != "" {
		tx = tx.Where("logs.request_id = ?", f.RequestId)
	}
	if f.UpstreamRequestId != "" {
		tx = tx.Where("logs.upstream_request_id = ?", f.UpstreamRequestId)
	}
	if f.StartTimestamp != 0 {
		tx = tx.Where("logs.created_at >= ?", f.StartTimestamp)
	}
	if f.EndTimestamp != 0 {
		tx = tx.Where("logs.created_at <= ?", f.EndTimestamp)
	}
	if f.Channel != 0 {
		tx = tx.Where("logs.channel_id = ?", f.Channel)
	}
	// APIDUO:log-user-filter:BEGIN
	if f.UserId > 0 {
		tx = tx.Where("logs.user_id = ?", f.UserId)
	}
	if f.UserKeyword != "" {
		ids, err := FindUserIDsByKeyword(f.UserKeyword, 201)
		if err != nil {
			return nil, err
		}
		if len(ids) > 200 {
			return nil, common.NewMessage("More than 200 users match. Narrow your search.")
		}
		if len(ids) == 0 {
			// 关键词解析成空集：没人匹配就返回空结果，不能退化成「不过滤」。
			tx = tx.Where("1 = 0")
		} else {
			tx = tx.Where("logs.user_id IN ?", ids)
		}
	}
	// APIDUO:log-user-filter:END
	if f.Group != "" {
		tx = tx.Where("logs."+logGroupCol+" = ?", f.Group)
	}
	return tx, nil
}

// APIDUO:log-budget:BEGIN
func GetAllLogs(filter LogFilter, startIdx int, num int, contexts ...context.Context) (logs []*Log, total int64, err error) {
	ctx, cancel := shortLogRead(contexts, logSearchSettings())
	defer cancel()
	// APIDUO:log-budget:END
	// APIDUO:log-page:BEGIN
	startIdx = max(startIdx, 0)
	if num <= 0 || num > 100 {
		num = 100
	}
	// APIDUO:log-page:END
	// APIDUO:log-final:BEGIN
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Table(logQueryTableForORM()))
	// APIDUO:log-final:END
	if err != nil {
		return nil, 0, err
	}
	// APIDUO:log-final:BEGIN
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		logs, total, err = clickHouseLogPage(tx, filter, startIdx, num)
	} else {
		err = tx.Model(&Log{}).Count(&total).Error
		if err != nil {
			return nil, 0, err
		}
		err = tx.Order("logs.created_at desc, logs.id desc").Limit(num).Offset(startIdx).Find(&logs).Error
	}
	// APIDUO:log-final:END
	if err != nil {
		return nil, 0, err
	}
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		assignDisplayLogIds(logs, startIdx)
	}

	channelIds := types.NewSet[int]()
	for _, log := range logs {
		if log.ChannelId != 0 {
			channelIds.Add(log.ChannelId)
		}
	}

	if channelIds.Len() > 0 {
		var channels []struct {
			Id   int    `gorm:"column:id"`
			Name string `gorm:"column:name"`
		}
		if common.MemoryCacheEnabled {
			// Cache get channel
			for _, channelId := range channelIds.Items() {
				if cacheChannel, err := CacheGetChannel(channelId); err == nil {
					channels = append(channels, struct {
						Id   int    `gorm:"column:id"`
						Name string `gorm:"column:name"`
					}{
						Id:   channelId,
						Name: cacheChannel.Name,
					})
				}
			}
		} else {
			// Bulk query channels from DB
			if err = DB.Table("channels").Select("id, name").Where("id IN ?", channelIds.Items()).Find(&channels).Error; err != nil {
				return logs, total, err
			}
		}
		channelMap := make(map[int]string, len(channels))
		for _, channel := range channels {
			channelMap[channel.Id] = channel.Name
		}
		for i := range logs {
			logs[i].ChannelName = channelMap[logs[i].ChannelId]
		}
	}

	return logs, total, err
}

// APIDUO:log-budget:BEGIN
func GetUserLogs(userId int, filter LogFilter, startIdx int, num int, contexts ...context.Context) (logs []*Log, total int64, err error) {
	ctx, cancel := shortLogRead(contexts, logSearchSettings())
	defer cancel()
	// APIDUO:log-budget:END
	// APIDUO:log-page:BEGIN
	startIdx = max(startIdx, 0)
	if num <= 0 || num > 100 {
		num = 100
	}
	// APIDUO:log-page:END
	// APIDUO:log-final:BEGIN
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Where("logs.user_id = ?", userId))
	// APIDUO:log-final:END
	if err != nil {
		return nil, 0, err
	}
	// APIDUO:log-safety:BEGIN
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		logs, total, err = clickHouseLogPage(tx, filter, startIdx, num)
	} else {
		err = tx.Model(&Log{}).Count(&total).Error
		if err != nil {
			common.SysError(common.LogText("failed to count user logs: %s", err.Error()))
			return nil, 0, common.NewMessage("Failed to query logs")
		}
		err = tx.Order("logs.id desc").Limit(num).Offset(startIdx).Find(&logs).Error
	}
	// APIDUO:log-safety:END
	if err != nil {
		common.SysError(common.LogText("failed to search user logs: %s", err.Error()))
		return nil, 0, common.NewMessage("Failed to query logs")
	}

	formatUserLogs(logs, startIdx)
	return logs, total, err
}

// APIDUO:log-export:BEGIN
// CountLogsForExport returns how many rows filter matches, so an export can be
// refused before a single byte is written. userId 0 counts every user, which is
// the administrator view.
func CountLogsForExport(ctx context.Context, filter LogFilter, userId int) (int64, error) {
	// APIDUO:log-final:BEGIN
	settings := logSearchSettings()
	settings["max_bytes_before_external_group_by"] = billingAggregateSpillBytes
	ctx, cancel := budgetLogRead(ctx, 20, billingAggregateMemoryUsage, settings)
	defer cancel()
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Table(logQueryTableForORM()))
	// APIDUO:log-final:END
	if err != nil {
		return 0, err
	}
	if userId > 0 {
		tx = tx.Where("logs.user_id = ?", userId)
	}
	var total int64
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		windows, err := planClickHouseLogWindows(tx, filter)
		if err != nil || windows.matched == nil {
			return 0, err
		}
		err = windows.aggregate("count()", &total)
		return total, err
	}
	if err := tx.Model(&Log{}).Count(&total).Error; err != nil {
		return 0, err
	}
	return total, nil
}

// APIDUO:log-export:END

// APIDUO:log-export:BEGIN
// StreamAllLogs calls fn with each log matching filter, newest first, as an
// administrator with role sees it. Rows are read one at a time, so an export
// never holds the whole result in memory. The request/response body is never
// streamed: logs and statements do not carry it, and it dominates row size.
// APIDUO:log-export:END
func StreamAllLogs(ctx context.Context, filter LogFilter, role int, fn func(*Log) error) error {
	// APIDUO:log-visibility:BEGIN
	return StreamAllLogsForViewer(ctx, filter, role, false, fn)
}

func StreamAllLogsForViewer(ctx context.Context, filter LogFilter, role int, allowTrace bool, fn func(*Log) error) error {
	// APIDUO:log-visibility:END
	// APIDUO:log-final:BEGIN
	ctx, cancel := streamLogRead(ctx)
	defer cancel()
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Table(logQueryTableForORM()))
	// APIDUO:log-final:END
	if err != nil {
		return err
	}
	// APIDUO:log-export-pages:BEGIN
	if !common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		return streamAdminSQLLogs(ctx, tx, role, allowTrace, fn)
	}
	// APIDUO:log-export-pages:END
	channelNames := make(map[int]string)
	return streamLogs(tx, "logs.created_at desc, logs.id desc", func(log *Log) error {
		if log.ChannelId != 0 {
			name, ok := channelNames[log.ChannelId]
			if !ok {
				if channel, err := CacheGetChannel(log.ChannelId); err == nil {
					name = channel.Name
				}
				channelNames[log.ChannelId] = name
			}
			log.ChannelName = name
		}
		// APIDUO:log-visibility:BEGIN
		if role >= common.RoleRootUser {
			FormatRootLogs([]*Log{log})
		} else {
			FormatAdminLogsForViewer([]*Log{log}, allowTrace)
		}
		// APIDUO:log-visibility:END
		return fn(log)
	})
}

// StreamUserLogs is StreamAllLogs for one user's own logs, shaped like the
// user log list.
func StreamUserLogs(ctx context.Context, userId int, filter LogFilter, fn func(*Log) error) error {
	// APIDUO:log-final:BEGIN
	ctx, cancel := streamLogRead(ctx)
	defer cancel()
	tx, err := filter.apply(LOG_DB.WithContext(ctx).Table(logQueryTableForORM()).Where("logs.user_id = ?", userId))
	// APIDUO:log-final:END
	if err != nil {
		return err
	}
	count := 0
	return streamLogs(tx, "logs.id desc", func(log *Log) error {
		count++
		log.Id = count
		log.ChannelName = ""
		log.formatForViewer(logOtherVisibilityUser)
		return fn(log)
	})
}

func streamLogs(tx *gorm.DB, order string, fn func(*Log) error) error {
	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		order = clickHouseLogOrder("logs.")
	}
	// APIDUO:log-export:BEGIN
	// content holds a request/response body. Neither the log list nor a
	// statement shows it, and skipping the column keeps both the scan and the
	// transfer proportional to the fields anyone actually reads.
	//
	// channel_name 必须一起排除：它是 gorm:"->" 的只读字段，而 Omit 会让
	// GORM 从「SELECT *」切换成逐列枚举，把只读字段也写进列清单。ClickHouse
	// 的 logs 表没有这一列，导出与出账都会直接报
	// 「Identifier 'logs.channel_name' cannot be resolved」。
	// task_event_key 是 SQL 日志库专用的 outbox 去重键，ClickHouse logs 表
	// 也没有，枚举列时必须一并排除。
	tx = tx.Omit("content", "channel_name", "task_event_key")
	// APIDUO:log-export:END
	rows, err := tx.Model(&Log{}).Order(order).Rows()
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var log Log
		if err := LOG_DB.ScanRows(rows, &log); err != nil {
			return err
		}
		if err := fn(&log); err != nil {
			return err
		}
	}
	if err := rows.Err(); err != nil {
		return reportDirectDatabaseError(tx, err)
	}
	return nil
}

type Stat struct {
	Quota int `json:"quota"`
	Rpm   int `json:"rpm"`
	Tpm   int `json:"tpm"`
}

func SumUsedQuota(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string, channel int, group string) (stat Stat, err error) {
	// APIDUO:log-final:BEGIN
	if finalStat, ok, finalErr := sumUsedQuotaFinal(logType, startTimestamp, endTimestamp, modelName, username, tokenName, channel, group); ok {
		return finalStat, finalErr
	}
	// APIDUO:log-final:END
	tx := LOG_DB.Table("logs").Select("COALESCE(sum(quota), 0) quota")

	// 为rpm和tpm创建单独的查询
	rpmTpmQuery := LOG_DB.Table("logs").Select("count(*) rpm, COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) tpm")

	if tx, err = applyExplicitLogTextFilter(tx, "username", username); err != nil {
		return stat, err
	}
	if rpmTpmQuery, err = applyExplicitLogTextFilter(rpmTpmQuery, "username", username); err != nil {
		return stat, err
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
		rpmTpmQuery = rpmTpmQuery.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if tx, err = applyExplicitLogTextFilter(tx, "model_name", modelName); err != nil {
		return stat, err
	}
	if rpmTpmQuery, err = applyExplicitLogTextFilter(rpmTpmQuery, "model_name", modelName); err != nil {
		return stat, err
	}
	if channel != 0 {
		tx = tx.Where("channel_id = ?", channel)
		rpmTpmQuery = rpmTpmQuery.Where("channel_id = ?", channel)
	}
	if group != "" {
		tx = tx.Where(logGroupCol+" = ?", group)
		rpmTpmQuery = rpmTpmQuery.Where(logGroupCol+" = ?", group)
	}

	tx = tx.Where("type = ?", LogTypeConsume)
	rpmTpmQuery = rpmTpmQuery.Where("type = ?", LogTypeConsume)

	// 只统计最近60秒的rpm和tpm
	rpmTpmQuery = rpmTpmQuery.Where("created_at >= ?", time.Now().Add(-60*time.Second).Unix())

	// 执行查询
	if err := tx.Scan(&stat).Error; err != nil {
		common.SysError(common.LogText("failed to query log stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	var rateStat struct {
		Rpm int
		Tpm int
	}
	if err := rpmTpmQuery.Scan(&rateStat).Error; err != nil {
		common.SysError(common.LogText("failed to query rpm/tpm stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	stat.Rpm = rateStat.Rpm
	stat.Tpm = rateStat.Tpm

	return stat, nil
}

func SumUserUsedQuota(userId int, startTimestamp, endTimestamp int64, modelName, tokenName string, channel int, group string) (Stat, error) {
	if userId <= 0 {
		return Stat{}, common.NewMessage("Invalid user ID")
	}
	return sumUsedQuota(LOG_DB.Where("logs.user_id = ?", userId), startTimestamp, endTimestamp, modelName, tokenName, channel, group)
}

func sumUsedQuota(logs *gorm.DB, startTimestamp, endTimestamp int64, modelName, tokenName string, channel int, group string) (stat Stat, err error) {
	filter := LogFilter{Type: LogTypeConsume, ModelName: modelName, TokenName: tokenName, Channel: channel, Group: group}
	logs, err = filter.apply(logs.Table("logs"))
	if err != nil {
		return stat, err
	}
	// Quota uses the requested time range. Rates use the same logs over the last minute.
	logs = logs.Session(&gorm.Session{})
	quotaQuery := logs.Select("COALESCE(sum(quota), 0) quota")
	if startTimestamp != 0 {
		quotaQuery = quotaQuery.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		quotaQuery = quotaQuery.Where("created_at <= ?", endTimestamp)
	}
	rpmTpmQuery := logs.Select("count(*) rpm, COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0) tpm").
		Where("created_at >= ?", time.Now().Add(-time.Minute).Unix())
	if err := quotaQuery.Scan(&stat).Error; err != nil {
		common.SysError(common.LogText("failed to query log stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	var rateStat struct {
		Rpm int
		Tpm int
	}
	if err := rpmTpmQuery.Scan(&rateStat).Error; err != nil {
		common.SysError(common.LogText("failed to query rpm/tpm stat: %s", err.Error()))
		return stat, common.NewMessage("Failed to query statistics")
	}
	stat.Rpm = rateStat.Rpm
	stat.Tpm = rateStat.Tpm

	return stat, nil
}

func SumUsedToken(logType int, startTimestamp int64, endTimestamp int64, modelName string, username string, tokenName string) (token int) {
	// APIDUO:log-final:BEGIN
	if finalToken, ok := sumUsedTokenFinal(startTimestamp, endTimestamp, modelName, username, tokenName); ok {
		return finalToken
	}
	// APIDUO:log-final:END
	tx := LOG_DB.Table("logs").Select("COALESCE(sum(prompt_tokens), 0) + COALESCE(sum(completion_tokens), 0)")
	if username != "" {
		tx = tx.Where("username = ?", username)
	}
	if tokenName != "" {
		tx = tx.Where("token_name = ?", tokenName)
	}
	if startTimestamp != 0 {
		tx = tx.Where("created_at >= ?", startTimestamp)
	}
	if endTimestamp != 0 {
		tx = tx.Where("created_at <= ?", endTimestamp)
	}
	if modelName != "" {
		tx = tx.Where("model_name = ?", modelName)
	}
	tx.Where("type = ?", LogTypeConsume).Scan(&token)
	return token
}

func CountOldLog(ctx context.Context, targetTimestamp int64) (int64, error) {
	// APIDUO:log-strict:BEGIN
	ctx, cancel := HeavyLogRead(ctx)
	defer cancel()
	tx := LOG_DB.WithContext(ctx).Table(logQueryTableForORM())
	// APIDUO:log-strict:END
	var total int64
	// APIDUO:log-strict:BEGIN
	if err := tx.Model(&Log{}).Where("created_at < ?", targetTimestamp).Count(&total).Error; err != nil {
		// APIDUO:log-strict:END
		return 0, err
	}
	return total, nil
}

func DeleteOldLogBatch(ctx context.Context, targetTimestamp int64, limit int) (int64, error) {
	if limit <= 0 {
		limit = 100
	}
	if nil != ctx.Err() {
		return 0, ctx.Err()
	}

	if common.UsingLogDatabase(common.DatabaseTypeClickHouse) {
		// ClickHouse DELETE is a heavy mutation that rewrites data parts, so
		// per-batch mutations would be pathologically slow. Remove all matching
		// rows in a single synchronous mutation regardless of limit; the reported
		// count lets the caller's progress loop complete in one pass.
		total, err := CountOldLog(ctx, targetTimestamp)
		if err != nil {
			return 0, err
		}
		if total == 0 {
			return 0, nil
		}
		if err := LOG_DB.WithContext(ctx).Exec(
			"ALTER TABLE logs DELETE WHERE created_at < ? SETTINGS mutations_sync = 1",
			targetTimestamp,
		).Error; err != nil {
			return 0, err
		}
		return total, nil
	}

	result := LOG_DB.WithContext(ctx).Where("created_at < ?", targetTimestamp).Limit(limit).Delete(&Log{})
	if nil != result.Error {
		return 0, result.Error
	}
	return result.RowsAffected, nil
}

/* APIDUO:legacy-unmarked:END */
