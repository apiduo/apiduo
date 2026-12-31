package controller

import (
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// AdminUserDomainDirectory 返回当前启用的业务域目录（钱包、Token Plan，以及配置启用的 Studio 站点）。
// 未启用/未配置的业务域不在其中，前端据此动态渲染列、筛选器与抽屉 Tab。
func AdminUserDomainDirectory(c *gin.Context) {
	model.LoadStudioUserDomains(c.Request.Context())
	common.ApiSuccess(c, gin.H{
		"domains": model.EnabledUserDomainDescriptors(),
	})
}

type adminUserDomainListRow struct {
	*model.User
	GrowthQuota30d  int                                 `json:"growth_quota_30d"`
	GrowthTrend     string                              `json:"growth_trend"`
	GrowthTier      string                              `json:"growth_tier"`
	Coding          *model.UserCodingSummary            `json:"coding,omitempty"`
	DomainSummaries map[string]*model.UserDomainSummary `json:"domain_summaries"`
}

// AdminListUsersWithDomains 是支持任意业务域筛选与摘要的用户列表接口。
// 兼容上游 /api/user/ 的分页、关键词、状态、角色、分组与排序参数。
func AdminListUsersWithDomains(c *gin.Context) {
	ctx := c.Request.Context()
	model.LoadStudioUserDomains(ctx)
	descriptors := model.EnabledUserDomainDescriptors()

	pageInfo := common.GetPageQuery(c)
	pageSize := pageInfo.GetPageSize()
	if pageSize <= 0 {
		pageSize = 20
	}
	if pageSize > 100 {
		pageSize = 100
	}
	page := pageInfo.GetPage()
	if page <= 0 {
		page = 1
	}

	baseQuery := applyDomainListBaseFilters(c, model.DB.Model(&model.User{}).Unscoped())
	statusSpecified := false
	if statusStr := c.Query("status"); statusStr != "" {
		if status, err := strconv.Atoi(statusStr); err == nil {
			statusSpecified = true
			if status == -1 {
				baseQuery = baseQuery.Where("deleted_at IS NOT NULL")
			} else {
				baseQuery = baseQuery.Where("status = ? AND deleted_at IS NULL", status)
			}
		}
	}
	if !statusSpecified {
		baseQuery = baseQuery.Where("deleted_at IS NULL")
	}

	// 业务域筛选参数 domain_filter=<domain>=<filterKey>（可多个），同时兼容旧 domain_filters 与 coding_status。
	// 所有显式传入的筛选项先统一解析为 (domainID, filterKey) 并严格校验，绝不因格式错误或 unknown_domain=all 静默放宽结果集。
	type domainFilterQuery struct {
		domainID  string
		filterKey string
	}
	parsedFilters := make([]domainFilterQuery, 0)
	for _, item := range c.QueryArray("domain_filter") {
		k, v, ok := strings.Cut(item, "=")
		k, v = strings.TrimSpace(k), strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid business domain filter format"))
			return
		}
		parsedFilters = append(parsedFilters, domainFilterQuery{domainID: k, filterKey: v})
	}
	if legacy := c.Query("domain_filters"); legacy != "" {
		for _, part := range strings.Split(legacy, ",") {
			part = strings.TrimSpace(part)
			idx := strings.LastIndexByte(part, ':')
			if idx <= 0 || idx == len(part)-1 {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid business domain filter format"))
				return
			}
			k, v := strings.TrimSpace(part[:idx]), strings.TrimSpace(part[idx+1:])
			if k == "" || v == "" {
				common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid business domain filter format"))
				return
			}
			parsedFilters = append(parsedFilters, domainFilterQuery{domainID: k, filterKey: v})
		}
	}
	knownDomains := make(map[string]bool, len(descriptors))
	for _, d := range descriptors {
		knownDomains[d.ID] = true
	}
	filterQueries := make([]domainFilterQuery, 0, len(parsedFilters)+1)
	for _, fq := range parsedFilters {
		if !knownDomains[fq.domainID] {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid business domain filter: {{domain}}", map[string]any{"domain": fq.domainID}))
			return
		}
		if fq.filterKey == "all" {
			continue
		}
		if !isValidDomainFilterKey(fq.domainID, fq.filterKey, descriptors) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid business domain filter: {{domain}}", map[string]any{"domain": fq.domainID}))
			return
		}
		filterQueries = append(filterQueries, fq)
	}
	if legacyCoding := c.Query("coding_status"); legacyCoding != "" && legacyCoding != "all" {
		if !knownDomains["token_plan"] || !isValidDomainFilterKey("token_plan", legacyCoding, descriptors) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid business domain filter: {{domain}}", map[string]any{"domain": "token_plan"}))
			return
		}
		filterQueries = append(filterQueries, domainFilterQuery{domainID: "token_plan", filterKey: legacyCoding})
	}
	for _, fq := range filterQueries {
		q, err := applySingleDomainFilter(c, baseQuery, fq.domainID, fq.filterKey)
		if err != nil {
			common.SysLog(common.LogText("domain filter failed (%s:%s): %s", fq.domainID, fq.filterKey, err.Error()))
			common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Business domain filter is temporarily unavailable, please try again later"))
			return
		}
		baseQuery = q
	}

	var total int64
	if err := baseQuery.Count(&total).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	sortOpt := model.NewUserSortOptions(c.Query("sort_by"), c.Query("sort_order"))
	users := make([]*model.User, 0)
	if err := sortOpt.Apply(baseQuery.Session(&gorm.Session{})).Omit("password", "access_token").
		Limit(pageSize).Offset((page - 1) * pageSize).Find(&users).Error; err != nil {
		common.ApiError(c, err)
		return
	}
	ids := make([]int, 0, len(users))
	for _, u := range users {
		ids = append(ids, u.Id)
	}

	// 汇总当前页各启用域摘要：codingSummaries 同时供钱包列拆分「套餐已用 vs 钱包已用」使用（即使 token_plan 列隐藏也需查询）；
	// token_plan 的域摘要由 codingSummaries 纯函数转换（不重复查库），其余 provider 只查已启用的。
	codingSummaries := model.ListUserCodingSummaries(ctx, ids)
	summariesByDomain := make(map[string]map[int]*model.UserDomainSummary, len(descriptors))
	for _, d := range descriptors {
		if d.ID == "token_plan" {
			continue
		}
		if p, ok := model.GetUserDomainProvider(d.ID); ok {
			summariesByDomain[d.ID] = p.Summaries(ctx, ids)
		}
	}
	boards, err := model.GetGrowthBoardsByUserIds(ids)
	if err != nil {
		boards = map[int]model.GrowthUserBoard{}
	}

	items := make([]adminUserDomainListRow, 0, len(users))
	for _, u := range users {
		cs := codingSummaries[u.Id]
		row := adminUserDomainListRow{
			User:            u,
			Coding:          cs,
			DomainSummaries: make(map[string]*model.UserDomainSummary, len(descriptors)),
		}
		if b, ok := boards[u.Id]; ok {
			row.GrowthQuota30d = b.Quota30d
			row.GrowthTrend = b.Trend
			row.GrowthTier = b.EffectiveTier()
		}
		for _, d := range descriptors {
			if d.ID == "token_plan" {
				row.DomainSummaries[d.ID] = model.TokenPlanSummaryFromCoding(cs)
				continue
			}
			row.DomainSummaries[d.ID] = summariesByDomain[d.ID][u.Id]
		}
		items = append(items, row)
	}

	pageInfo.SetTotal(int(total))
	common.ApiSuccess(c, gin.H{
		"items":     items,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
		"domains":   descriptors,
	})
}

// applyDomainListBaseFilters 应用列表基础筛选（关键词、分组、角色、状态），并限制非 Root 操作者只能看到低于自身角色的用户。
func applyDomainListBaseFilters(c *gin.Context, baseQuery *gorm.DB) *gorm.DB {
	keyword := strings.TrimSpace(c.Query("keyword"))
	if keyword != "" {
		like := "%" + keyword + "%"
		if keywordID, err := strconv.Atoi(keyword); err == nil {
			baseQuery = baseQuery.Where("(id = ? OR username LIKE ? OR email LIKE ? OR display_name LIKE ? OR remark LIKE ?)", keywordID, like, like, like, like)
		} else {
			baseQuery = baseQuery.Where("(username LIKE ? OR email LIKE ? OR display_name LIKE ? OR remark LIKE ?)", like, like, like, like)
		}
	}
	if group := c.Query("group"); group != "" {
		baseQuery = baseQuery.Where(model.UserGroupColumnName()+" = ?", group)
	}
	operatorRole := c.GetInt("role")
	if roleStr := c.Query("role"); roleStr != "" {
		if role, err := strconv.Atoi(roleStr); err == nil {
			baseQuery = baseQuery.Where("role = ?", role)
		}
	}
	// 与详情接口 checkDomainTargetUserPermission 一致：非 Root 不能查看同级或更高级（含 Root）用户的完整资料。
	if operatorRole != common.RoleRootUser {
		baseQuery = baseQuery.Where("role < ?", operatorRole)
	}
	return baseQuery
}

func isValidDomainFilterKey(domainID, filterKey string, descriptors []model.UserDomainDescriptor) bool {
	for _, d := range descriptors {
		if d.ID != domainID {
			continue
		}
		for _, opt := range d.Filters {
			if opt.Value == filterKey {
				return true
			}
		}
		return false
	}
	return false
}

func applySingleDomainFilter(c *gin.Context, baseQuery *gorm.DB, domainID, filterKey string) (*gorm.DB, error) {
	p, ok := model.GetUserDomainProvider(domainID)
	if !ok {
		return baseQuery, errors.New("domain provider not found")
	}
	ids, err := p.FilterUserIDs(c.Request.Context(), filterKey)
	if err != nil {
		return baseQuery, err
	}
	if ids == nil {
		return baseQuery, nil
	}
	if len(ids) == 0 {
		return baseQuery.Where("1 = 0"), nil
	}
	return baseQuery.Where("id IN ?", ids), nil
}

// checkDomainTargetUserPermission 与上游 GetUser/ManageUser/AdjustUserQuota 保持一致：
// 非 Root 操作者不能读取详情或修改同级/更高级别（含 Root）用户，且沿用上游 HTTP 200 + success:false 契约。
// 返回 false 表示响应已写出。
func checkDomainTargetUserPermission(c *gin.Context, uid int, isWrite bool) bool {
	var target model.User
	if err := model.DB.Unscoped().Select("id", "role").Where("id = ?", uid).First(&target).Error; err != nil {
		common.ApiErrorT(c, "User does not exist")
		return false
	}
	if !canManageTargetRole(c.GetInt("role"), target.Role) {
		if isWrite {
			common.ApiErrorT(c, "No permission to update users of same or higher permission level")
		} else {
			common.ApiErrorT(c, "No permission to access users of same or higher level")
		}
		return false
	}
	return true
}

// AdminGetUserDomainDetail 返回指定业务域的详情分区（多量纲池、配额批次、订阅、订单等）。
func AdminGetUserDomainDetail(c *gin.Context) {
	ctx := c.Request.Context()
	model.LoadStudioUserDomains(ctx)
	domainID := c.Param("domain")
	uid, err := strconv.Atoi(c.Param("uid"))
	if err != nil || uid <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	p, ok := model.GetUserDomainProvider(domainID)
	if !ok {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Business domain not found or not enabled"), nil)
		return
	}
	if !checkDomainTargetUserPermission(c, uid, false) {
		return
	}
	payload, err := p.Detail(ctx, uid)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	common.ApiSuccess(c, payload)
}

type domainActionRequest struct {
	Reason string         `json:"reason"`
	Params map[string]any `json:"params"`
}

func writeDomainActionParamError(c *gin.Context, err error) {
	var msgErr *common.Message
	if errors.As(err, &msgErr) {
		common.ApiErrorStatus(c, http.StatusOK, msgErr)
		return
	}
	common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid business domain action parameter"))
}

// AdminExecuteUserDomainAction 执行业务域声明的运营操作。
// 安全边界：
//  1. 动作 key 必须在 Provider 的 Descriptor.Actions 白名单中（且已启用）。
//  2. 参数按 Fields 声明做类型、必填、min/max、枚举白名单校验；reason 必填。
//  3. 若声明了 RequireScope 且当前请求是 scoped PAT，则强制校验 scope 授权；浏览器会话与非 legacy PAT 走各自的路由 scope 规则。
func AdminExecuteUserDomainAction(c *gin.Context) {
	ctx := c.Request.Context()
	model.LoadStudioUserDomains(ctx)
	domainID := c.Param("domain")
	uid, err := strconv.Atoi(c.Param("uid"))
	if err != nil || uid <= 0 {
		common.ApiErrorT(c, "Invalid user ID")
		return
	}
	actionKey := c.Param("action")
	p, ok := model.GetUserDomainProvider(domainID)
	if !ok {
		common.ApiErrorStatus(c, http.StatusNotFound, common.NewMessage("Business domain not found or not enabled"), nil)
		return
	}
	desc := p.Descriptor()
	var matched *model.UserDomainActionDescriptor
	for i := range desc.Actions {
		// Endpoint 直连接口型的 action 不在通用代理端点执行，防止绕过目标接口自身的权限与 step-up 校验。
		if desc.Actions[i].ActionKey == actionKey && desc.Actions[i].Endpoint == "" {
			matched = &desc.Actions[i]
			break
		}
	}
	if matched == nil {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Unsupported action for this business domain"))
		return
	}

	// 先校验目标用户角色权限（在任何业务参数/外部库操作之前拒绝越权）。
	if !checkDomainTargetUserPermission(c, uid, true) {
		return
	}

	// 仅对「受 Scope 约束的 PAT」校验 RequireScope；浏览器 Cookie 会话由 AdminAuth 鉴权。
	isScopedPAT := c.GetBool("use_access_token") && !c.GetBool("access_token_legacy")
	if matched.RequireScope != "" && isScopedPAT {
		rawScopes, _ := c.Get("access_token_scopes")
		scopes, _ := rawScopes.([]string)
		if !service.AccessTokenScopeGranted(scopes, matched.RequireScope) {
			common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("The access token lacks the required permission: {{scope}}", map[string]any{"scope": matched.RequireScope}), gin.H{"code": "ACCESS_TOKEN_SCOPE_DENIED"})
			return
		}
	}

	var req domainActionRequest
	if err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 64<<10), &req); err != nil {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Invalid request body"))
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if len([]rune(reason)) < 4 || len([]rune(reason)) > 500 {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Reason must be between 4 and 500 characters"))
		return
	}
	if req.Params == nil {
		req.Params = map[string]any{}
	}
	if err := model.ValidateDomainAction(*matched, req.Params, reason); err != nil {
		writeDomainActionParamError(c, err)
		return
	}

	msg, err := p.ExecuteAction(ctx, &model.UserDomainActionContext{
		UserID:     uid,
		SiteID:     strings.TrimPrefix(domainID, "ledger:"),
		ActionKey:  actionKey,
		Reason:     reason,
		Params:     req.Params,
		ActorID:    c.GetInt("id"),
		ActorRole:  c.GetInt("role"),
		IP:         c.ClientIP(),
		GinContext: c,
	})
	if err != nil {
		common.SysLog(common.LogText("domain action failed (%s:%s user=%d): %s", domainID, actionKey, uid, err.Error()))
		if errors.Is(err, model.ErrDomainActionNotSupported) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("This action is not enabled on the server"))
			return
		}
		if errors.Is(err, model.ErrDomainActionInvalidParam) {
			writeDomainActionParamError(c, err)
			return
		}
		// Provider 若已写入审计/业务原因，只透传带 message_key 的安全公共消息；否则给固定 503 文案。
		var msgErr *common.Message
		if errors.As(err, &msgErr) && model.IsSafePublicDomainMessage(msgErr) {
			common.ApiErrorStatus(c, http.StatusOK, msgErr)
			return
		}
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Business domain operation failed, please check audit log or retry later"))
		return
	}
	// 成功审计由 Provider 写入；统一标记避免中间件兜底再写一条 generic 记录。
	common.SetContextKey(c, constant.ContextKeyAuditLogged, true)
	common.ApiSuccess(c, gin.H{"message": msg})
}
