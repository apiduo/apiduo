package service

import (
	"context"
	"encoding/base64"
	"fmt"
	"maps"
	"math"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
)

// LogTaskConsumption 记录任务消费日志和统计信息（仅记录，不涉及实际扣费）。
// 实际扣费已由 BillingSession（PreConsumeBilling + SettleBilling）完成。
func LogTaskConsumption(c *gin.Context, info *relaycommon.RelayInfo, task *model.Task) {
	tokenName := c.GetString("token_name")
	logContent := []*common.Message{common.NewMessage("Action {{action}}", map[string]any{"action": info.Action})}
	// 支持任务仅按次计费
	if common.StringsContains(constant.TaskPricePatches, info.OriginModelName) {
		logContent = append(logContent, common.NewMessage("Billed per request"))
	} else {
		var contents []string
		if otherRatios := info.PriceData.OtherRatios(); len(otherRatios) > 0 {
			for key, ra := range otherRatios {
				if 1.0 != ra {
					contents = append(contents, fmt.Sprintf("%s: %.2f", key, ra))
				}
			}
		}
		if snap := info.TieredBillingSnapshot; snap != nil {
			for key, value := range snap.UsageFacts {
				contents = append(contents, fmt.Sprintf("%s: %v", key, value))
			}
		}
		if len(contents) > 0 {
			logContent = append(logContent, common.NewMessage("Billing parameters: {{params}}", map[string]any{"params": strings.Join(contents, ", ")}))
		}
	}
	other := model.NewLogOther()
	other.SetPublic("is_task", true)
	// APIDUO:client-path:BEGIN
	// 任务日志（图片/视频消费）同样回显客户端路径：别名入口已经把
	// URL.Path 改写成内部中继路径。
	appendRequestPath(c, info, other)
	// APIDUO:client-path:END
	if taskDeliveredInline(c, task) {
		other.SetPublic("task_sync", true)
	}
	other.SetPublic("model_price", info.PriceData.ModelPrice)
	// APIDUO:billing-units:BEGIN
	// 按秒计费的任务把口径写进日志：列表页据此显示「按秒 · $x/秒 × Ns」，
	// 而不是把 model_price 一律读成「每次调用」。billed_seconds 就是预扣
	// 时算进 quota 的那个乘数，billing_factors 是其余乘数（分辨率等）。
	if ratios := info.PriceData.OtherRatios(); len(ratios) > 0 {
		if seconds, ok := ratios["seconds"]; ok && seconds > 0 {
			other.SetPublic("billed_seconds", seconds)
			factors := make(map[string]float64, len(ratios))
			for key, value := range ratios {
				if key != "seconds" && value != 1 {
					factors[key] = value
				}
			}
			if len(factors) > 0 {
				other.SetPublic("billing_factors", factors)
			}
		}
	}
	// APIDUO:billing-units:END
	if info.PriceData.ModelRatio > 0 {
		other.SetPublic("model_ratio", info.PriceData.ModelRatio)
	}
	other.SetPublic("group_ratio", info.PriceData.GroupRatioInfo.GroupRatio)
	if info.PriceData.GroupRatioInfo.HasSpecialRatio {
		other.SetPublic("user_group_ratio", info.PriceData.GroupRatioInfo.GroupSpecialRatio)
	}
	/* APIDUO:remap-hardening:BEGIN */
	if info.IsModelMapped {
		other.SetAdmin("is_model_mapped", true)
		other.SetAdmin("upstream_model_name", info.UpstreamModelName)
	}
	/* APIDUO:remap-hardening:END */
	if snap := info.TieredBillingSnapshot; snap != nil {
		other.SetPublic("billing_mode", "tiered_expr")
		other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snap.ExprString)))
		other.SetPublic("matched_tier", snap.EstimatedTier)
		if len(snap.UsageFacts) > 0 {
			other.SetPublic("usage_facts", snap.UsageFacts)
		}
		setTaskImageCount(other, snap.UsageFacts["image_count"])
	} else {
		setTaskImageCount(other, info.PriceData.OtherRatios()["image_count"])
	}
	appendTaskLogInfo(task, other)
	attachQuotaSaturation(c, info, other)
	if len(info.RequestPluginSteps) > 0 {
		other.SetAdmin("request_plugins", info.RequestPluginSteps)
	}
	appendRequestPluginRecord(info, other)
	model.RecordConsumeLog(c, info.UserId, model.RecordConsumeLogParams{
		ChannelId: info.ChannelId,
		ModelName: info.OriginModelName,
		TokenName: tokenName,
		Quota:     info.PriceData.Quota,
		Content:   logContent,
		TokenId:   info.TokenId,
		Group:     info.UsingGroup,
		Other:     other,
	})
	model.UpdateUserUsedQuotaAndRequestCount(info.UserId, info.PriceData.Quota)
	model.UpdateChannelUsedQuota(info.ChannelId, info.PriceData.Quota)
}

// ---------------------------------------------------------------------------
// 异步任务计费辅助函数
// ---------------------------------------------------------------------------

// resolveTokenKey 通过 TokenId 运行时获取令牌 Key（用于 Redis 缓存操作）。
// 如果令牌已被删除或查询失败，返回空字符串。
func resolveTokenKey(ctx context.Context, tokenId int, taskID string) string {
	token, err := model.GetTokenById(tokenId)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to get token key (tokenId=%d, task=%s): %s", tokenId, taskID, err.Error()))
		return ""
	}
	return token.Key
}

// taskIsSubscription 判断任务是否通过订阅计费。
func taskIsSubscription(task *model.Task) bool {
	return task.PrivateData.BillingSource == BillingSourceSubscription && task.PrivateData.SubscriptionId > 0
}

// taskAdjustFunding 调整任务的资金来源（钱包或订阅），delta > 0 表示扣费，delta < 0 表示退还。
func taskAdjustFunding(task *model.Task, delta int) error {
	if taskIsSubscription(task) {
		/* APIDUO:coding-plan-task-settlement:BEGIN */
		// Coding 订阅：差额同时调整月额度（允许欠账）、窗口占用与 reservation.settled_quota。
		requestId := ""
		if task.PrivateData.Execution != nil {
			requestId = task.PrivateData.Execution.RequestID
		}
		if handled, err := model.AdjustCodingPlanTaskSettlement(task.PrivateData.SubscriptionId, requestId, int64(delta)); handled {
			return err
		}
		/* APIDUO:coding-plan-task-settlement:END */
		return model.PostConsumeUserSubscriptionDelta(task.PrivateData.SubscriptionId, int64(delta))
	}
	if delta > 0 {
		return model.DecreaseUserQuota(task.UserId, delta, false)
	}
	return model.IncreaseUserQuota(task.UserId, -delta, false)
}

/* APIDUO:task-refund:BEGIN */
// taskAdjustTokenQuota 调整任务的令牌额度，delta > 0 表示扣费，delta < 0 表示退还。
func taskAdjustTokenQuota(task *model.Task, delta int) error {
	if task.PrivateData.TokenId <= 0 || delta == 0 {
		return nil
	}
	token, err := model.GetTokenById(task.PrivateData.TokenId)
	if err != nil {
		return err
	}
	if token.Key == "" {
		return fmt.Errorf("missing key for token %d", token.Id)
	}
	if delta > 0 {
		return model.DecreaseTokenQuota(token.Id, token.Key, delta)
	}
	return model.IncreaseTokenQuota(token.Id, token.Key, -delta)
}

/* APIDUO:task-refund:END */

/* APIDUO:task-refund:BEGIN */
// taskBillingOther 从 task 的 BillingContext 构建日志 Other 字段。
func taskBillingOther(task *model.Task) *model.LogOther {
	other := model.NewLogOther()
	// 前端列表按 is_task 选择任务档位渲染分支,缺失会把差额/退款日志误判成普通 relay 动态计费
	other.SetPublic("is_task", true)
	if bc := task.PrivateData.BillingContext; bc != nil {
		other.SetPublic("model_price", bc.ModelPrice)
		priceData := taskBillingContextPriceData(bc)
		if priceData.ModelRatio > 0 {
			other.SetPublic("model_ratio", priceData.ModelRatio)
		}
		other.SetPublic("group_ratio", priceData.GroupRatioInfo.GroupRatio)
		if priceData.GroupRatioInfo.HasSpecialRatio {
			other.SetPublic("user_group_ratio", priceData.GroupRatioInfo.GroupSpecialRatio)
		}
		ratios := priceData.OtherRatios()
		for k, v := range ratios {
			if !other.SetPublic(k, v) {
				common.SysError(common.LogText("task billing other ratio key rejected: %s", k))
			}
		}
		if snap := bc.TieredSnapshot; snap != nil {
			other.SetPublic("billing_mode", "tiered_expr")
			other.SetPublic("expr_b64", base64.StdEncoding.EncodeToString([]byte(snap.ExprString)))
			other.SetPublic("matched_tier", snap.EstimatedTier)
			if len(snap.UsageFacts) > 0 {
				other.SetPublic("usage_facts", snap.UsageFacts)
			}
			setTaskImageCount(other, snap.UsageFacts["image_count"])
		} else if len(ratios) > 0 {
			setTaskImageCount(other, ratios["image_count"])
		}
	}
	props := task.Properties
	/* APIDUO:remap-hardening:BEGIN */
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other.SetAdmin("is_model_mapped", true)
		other.SetAdmin("upstream_model_name", props.UpstreamModelName)
	}
	/* APIDUO:remap-hardening:END */
	appendTaskLogInfo(task, other)
	return other
}

/* APIDUO:task-refund:END */

// setTaskImageCount publishes the billed image quantity of an image task as
// other.image_count, the same field the HTTP image relay writes, so the log
// detail shows one "billable image count" regardless of the serving path. The
// value is a host-validated count fact (at most dto.MaxImageN), never a quota.
func setTaskImageCount(other *model.LogOther, value any) {
	count, ok := value.(float64)
	if !ok || count < 0 || count > float64(dto.MaxImageN) {
		return
	}
	other.SetPublic("image_count", common.QuotaRound(count))
}

// taskDeliveredInline reports whether the submitting HTTP request itself
// returns the task deliverable: the upstream completed immediately, or the
// request came through the synchronous OpenAI Images protocol, where the host
// waits for an asynchronous upstream task before answering. The usage log
// presents such requests as synchronous instead of as asynchronous jobs.
func taskDeliveredInline(c *gin.Context, task *model.Task) bool {
	if task != nil && (task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure) {
		return true
	}
	pinnedValue, exists := c.Get(jsplugin.ContextKeyPinnedEndpoint)
	if !exists {
		return false
	}
	pinned, ok := pinnedValue.(jsplugin.PinnedEndpoint)
	return ok && pinned.Protocol == jsplugin.ProtocolOpenAIImage
}

func appendTaskLogInfo(task *model.Task, other *model.LogOther) {
	if task == nil || other == nil {
		return
	}
	if task.TaskID != "" {
		other.SetPublic("task_id", task.TaskID)
	}
	if task.PrivateData.ResultDiscarded {
		// The result was delivered inline and the upstream snapshot was not
		// persisted, so no artifact can be retrieved for this task.
		other.SetPublic("result_discarded", true)
	}
	if task.PrivateData.Execution != nil {
		AppendTaskPluginAuditInfo(other, task.PrivateData.Execution.TaskPlugin)
	}
	if task.PrivateData.UpstreamTaskID == "" && task.PrivateData.NodeName == "" {
		return
	}
	if task.PrivateData.UpstreamTaskID != "" {
		other.SetRoot("upstream_task_id", task.PrivateData.UpstreamTaskID)
	}
	if task.PrivateData.NodeName != "" {
		other.SetRoot("node_name", task.PrivateData.NodeName)
	}
}

/* APIDUO:task-refund:BEGIN */
func taskBillingContextPriceData(bc *model.TaskBillingContext) *types.PriceData {
	priceData := &types.PriceData{}
	if bc != nil {
		if bc.GroupRatio != nil {
			priceData.GroupRatioInfo.GroupRatio = *bc.GroupRatio
		}
		priceData.GroupRatioInfo.GroupSpecialRatio = bc.GroupSpecialRatio
		priceData.GroupRatioInfo.HasSpecialRatio = bc.HasSpecialRatio
		if bc.ModelRatio != nil {
			priceData.ModelRatio = *bc.ModelRatio
		}
		priceData.ReplaceOtherRatios(bc.OtherRatios)
	}
	return priceData
}

/* APIDUO:task-refund:END */

// taskModelName 从 BillingContext 或 Properties 中获取模型名称。
func taskModelName(task *model.Task) string {
	if bc := task.PrivateData.BillingContext; bc != nil && bc.OriginModelName != "" {
		return bc.OriginModelName
	}
	return task.Properties.OriginModelName
}

/* APIDUO:task-refund:BEGIN */
// RefundTaskQuota 统一的任务失败退款逻辑。
// 当异步任务失败时，退还资金与令牌额度，并回减用户和渠道用量。
// 资金和令牌都退还后才清零；未完成时保留 quota，供重试或对账。
func RefundTaskQuota(ctx context.Context, task *model.Task, reason string) bool {
	if task.ID == 0 && task.Quota == 0 {
		return true
	}

	// A disconnected observer cannot cancel an already owed refund.
	ctx = context.WithoutCancel(ctx)
	if err := task.RefundFunding(ctx); err != nil {
		logger.LogWarn(ctx, common.LogText("failed to refund the funding source, task %s: %s", task.TaskID, err.Error()))
		return false
	}
	if task.Quota == 0 {
		return true
	}
	quota, err := task.CompleteRefund(ctx)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("failed to complete task refund, task %s: %s", task.TaskID, err.Error()))
		return false
	}
	if quota == 0 {
		return true
	}
	other := taskBillingOther(task)
	other.SetPublic("task_id", task.TaskID)
	other.SetPublic("reason", reason)
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   model.LogTypeRefund,
		ChannelId: task.GetBillingChannelId(),
		ModelName: taskModelName(task),
		Quota:     quota,
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
	}.WithCodingPlanTask(task))

	return true
}

/* APIDUO:task-refund:END */

/* APIDUO:task-refund:BEGIN */
// RecalculateTaskQuota 通用的异步差额结算。
// actualQuota 是任务完成后的实际应扣额度，与预扣额度 (task.Quota) 做差额结算。
// reason 写入日志内容（例如按 token 重算或 adaptor 调整）。
// clamps 可选：若计算 actualQuota 时发生额度饱和，将其记入日志 admin_info（仅管理员可见）。
func RecalculateTaskQuota(ctx context.Context, task *model.Task, actualQuota int, reason *common.Message, clamps ...*common.QuotaClamp) {
	if actualQuota < 0 {
		return
	}
	preConsumedQuota := task.Quota
	quotaDelta := actualQuota - preConsumedQuota

	if quotaDelta == 0 {
		logger.LogInfo(ctx, common.LogText("task %s pre-consumed quota matches the actual quota (%s, %s)",
			task.TaskID, logger.LogQuota(actualQuota), reason.Error()))
		return
	}

	logger.LogInfo(ctx, common.LogText("task %s settles the difference: delta=%s (actual %s, pre-consumed %s, %s)",
		task.TaskID,
		logger.LogQuota(quotaDelta),
		logger.LogQuota(actualQuota),
		logger.LogQuota(preConsumedQuota),
		reason.Error(),
	))

	// 调整资金来源
	if err := taskAdjustFunding(task, quotaDelta); err != nil {
		logger.LogError(ctx, common.LogText("failed to adjust funding for the difference, task %s: %s", task.TaskID, err.Error()))
		return
	}

	// 调整令牌额度
	if err := taskAdjustTokenQuota(task, quotaDelta); err != nil {
		logger.LogWarn(ctx, common.LogText("failed to adjust token quota (delta=%d, task=%s): %s", quotaDelta, task.TaskID, err.Error()))
	}

	task.Quota = actualQuota
	if err := task.UpdateQuota(); err != nil {
		logger.LogError(ctx, common.LogText("failed to write back the settled task quota, task %s: %s", task.TaskID, err.Error()))
	}

	// 提交阶段已经累计过一次请求；结算阶段只调整最终用量。
	model.UpdateUserUsedQuota(task.UserId, quotaDelta)
	model.UpdateChannelUsedQuota(task.GetBillingChannelId(), quotaDelta)

	var logType int
	var logQuota int
	if quotaDelta > 0 {
		logType = model.LogTypeConsume
		logQuota = quotaDelta
	} else {
		logType = model.LogTypeRefund
		logQuota = -quotaDelta
	}
	other := taskBillingOther(task)
	other.SetPublic("task_id", task.TaskID)
	/* APIDUO:coding-plan-task-settlement:BEGIN */
	// 结算差额日志不是一次新请求：看板按请求数统计时要排除这类行（见 GetCodingPlanUsage）。
	other.SetPublic("task_billing_adjustment", true)
	/* APIDUO:coding-plan-task-settlement:END */
	other.SetPublic("pre_consumed_quota", preConsumedQuota)
	other.SetPublic("actual_quota", actualQuota)
	for _, clamp := range clamps {
		attachQuotaSaturationToOther(other, clamp)
	}
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   logType,
		Content:   []*common.Message{reason},
		ChannelId: task.GetBillingChannelId(),
		ModelName: taskModelName(task),
		Quota:     logQuota,
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
		NodeName:  task.PrivateData.NodeName,
	}.WithCodingPlanTask(task))
}

/* APIDUO:task-refund:END */

/* APIDUO:task-refund:BEGIN */
// RecalculateTaskQuotaByTokens 根据实际 token 消耗重新计费（异步差额结算）。
// 当任务成功且返回了 totalTokens 时，根据模型倍率和分组倍率重新计算实际扣费额度，
// 与预扣费的差额进行补扣或退还。支持钱包和订阅计费来源。
func RecalculateTaskQuotaByTokens(ctx context.Context, task *model.Task, totalTokens int) bool {
	if totalTokens <= 0 {
		return false
	}

	modelName := taskModelName(task)

	// APIDUO:discount:BEGIN
	// 按字段回退，提交时明确记录的零倍率同样是有效价格。
	bc := task.PrivateData.BillingContext
	snapshot := taskBillingContextPriceData(bc)
	modelRatio := snapshot.ModelRatio
	if bc == nil || bc.ModelRatio == nil {
		var ok bool
		modelRatio, ok, _ = ratio_setting.GetModelRatio(modelName)
		if !ok || modelRatio <= 0 {
			return false
		}
	}
	finalGroupRatio := snapshot.GroupRatioInfo.GroupRatio
	if bc == nil || bc.GroupRatio == nil {
		group := task.Group
		if group == "" {
			user, err := model.GetUserById(task.UserId, false)
			if err != nil || user.Group == "" {
				return false
			}
			group = user.Group
		}
		if userGroupRatio, hasUserGroupRatio := ratio_setting.GetGroupGroupRatio(group, group); hasUserGroupRatio {
			finalGroupRatio = userGroupRatio
		} else {
			finalGroupRatio = ratio_setting.GetGroupRatio(group)
		}
	}
	// APIDUO:discount:END

	// 计算实际应扣费额度: totalTokens * modelRatio * groupRatio * otherMultiplier（饱和转换，防止溢出成负数）
	otherMultiplier := snapshot.OtherRatioMultiplier()
	actualQuota, clamp := common.QuotaFromFloatChecked(float64(totalTokens) * modelRatio * finalGroupRatio * otherMultiplier)

	reason := common.NewMessage("Recalculated from tokens: tokens {{tokens}}, model ratio {{model_ratio}}, group ratio {{group_ratio}}, other multiplier {{other_multiplier}}", map[string]any{
		"tokens":           totalTokens,
		"model_ratio":      fmt.Sprintf("%.2f", modelRatio),
		"group_ratio":      fmt.Sprintf("%.2f", finalGroupRatio),
		"other_multiplier": fmt.Sprintf("%.4f", otherMultiplier),
	})
	RecalculateTaskQuota(ctx, task, actualQuota, reason, clamp)
	return true
}

/* APIDUO:task-refund:END */

// EvaluateTaskCompletionUsage evaluates actual facts against the frozen task
// expression. It neither mutates the snapshot nor moves funds: synchronous
// submission and polling have different persistence and settlement barriers.
func EvaluateTaskCompletionUsage(snap *billingexpr.BillingSnapshot, facts map[string]any) (billingexpr.TieredResult, map[string]any, error) {
	if snap == nil {
		return billingexpr.TieredResult{}, nil, fmt.Errorf("task billing snapshot is missing")
	}
	usage := make(map[string]any, len(snap.UsageFacts)+len(facts))
	maps.Copy(usage, snap.UsageFacts)
	maps.Copy(usage, facts)
	result, err := billingexpr.ComputeTieredQuotaWithRequest(snap, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: usage})
	if err == nil && (result.ActualQuotaBeforeGroup < 0 || math.IsNaN(result.ActualQuotaBeforeGroup)) {
		err = fmt.Errorf("task completion expression produced an invalid cost")
	}
	return result, usage, err
}

// APIDUO:task-usage-audit:BEGIN
// recordedUsageFallback reports whether a task priced by the vendor's token
// count settled without one, which means the expression took its non-token
// tier. The amount alone cannot tell: a fallback that equals the reservation
// writes no consume row at all, so support could not answer "why was this
// charged the call price?" after the fact.
func recordedUsageFallback(expression string, usage map[string]any) bool {
	if !billingexpr.UsedUsageKeys(expression)["tokens"] {
		return false
	}
	switch tokens := usage["tokens"].(type) {
	case float64:
		return tokens <= 0
	case int:
		return tokens <= 0
	case int64:
		return tokens <= 0
	default:
		// Absent or unreadable: the token tier cannot have been taken.
		return true
	}
}

// RecordTaskUsageFallbackAudit writes the audit row when the frozen snapshot
// says the task settled without the token count its price expression reads. It
// is a system log, not a charge: the quota already moved through the task's own
// settlement, and a zero-amount consume row would pollute the owner's billing
// list. Exported because the immediate-settlement path only has the persisted
// task after the fact; the polling path calls it in the same place.
func RecordTaskUsageFallbackAudit(ctx context.Context, task *model.Task, reserved, settled int) {
	bc := task.PrivateData.BillingContext
	if bc == nil || bc.TieredSnapshot == nil {
		return
	}
	snap := bc.TieredSnapshot
	if !recordedUsageFallback(snap.ExprString, snap.UsageFacts) {
		return
	}
	logger.LogWarn(ctx, common.LogText("task %s settled without usage tokens (model %s, tier %s, reserved %s, settled %s)",
		task.TaskID, taskModelName(task), snap.EstimatedTier, logger.LogQuota(reserved), logger.LogQuota(settled)))
	other := taskBillingOther(task)
	other.SetPublic("usage_fallback", "tokens_missing")
	other.SetPublic("pre_consumed_quota", reserved)
	other.SetPublic("actual_quota", settled)
	model.RecordTaskBillingLog(model.RecordTaskBillingLogParams{
		UserId:    task.UserId,
		LogType:   model.LogTypeSystem,
		Content:   []*common.Message{common.NewMessage("Task settled on the fallback tier: the vendor reported no usage tokens", nil)},
		ChannelId: task.ChannelId,
		ModelName: taskModelName(task),
		TokenId:   task.PrivateData.TokenId,
		Group:     task.Group,
		Other:     other,
	})
}

// APIDUO:task-usage-audit:END
