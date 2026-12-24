package model

import (
	"encoding/base64"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/types"
)

func TaskBillingOther(task *Task) *LogOther {
	other := NewLogOther()
	// 前端列表按 is_task 选择任务档位渲染分支,缺失会把差额/退款日志误判成普通 relay 动态计费
	other.SetPublic("is_task", true)
	if bc := task.PrivateData.BillingContext; bc != nil {
		other.SetPublic("model_price", bc.ModelPrice)
		priceData := TaskBillingContextPriceData(bc)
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
			SetTaskImageCount(other, snap.UsageFacts["image_count"])
		} else if len(ratios) > 0 {
			SetTaskImageCount(other, ratios["image_count"])
		}
	}
	props := task.Properties
	if props.UpstreamModelName != "" && props.UpstreamModelName != props.OriginModelName {
		other.SetAdmin("is_model_mapped", true)
		other.SetAdmin("upstream_model_name", props.UpstreamModelName)
	}

	AppendTaskLogInfo(task, other)
	return other
}

func TaskBillingContextPriceData(bc *TaskBillingContext) *types.PriceData {
	priceData := &types.PriceData{}
	if bc != nil {
		if bc.GroupRatio != nil {
			priceData.GroupRatioInfo.GroupRatio = *bc.GroupRatio
		}
		priceData.GroupRatioInfo.PromoFactor = bc.PromoFactor
		priceData.GroupRatioInfo.HasPromo = bc.HasPromo
		priceData.GroupRatioInfo.GroupSpecialRatio = bc.GroupSpecialRatio
		priceData.GroupRatioInfo.HasSpecialRatio = bc.HasSpecialRatio
		if bc.ModelRatio != nil {
			priceData.ModelRatio = *bc.ModelRatio
		}
		priceData.ReplaceOtherRatios(bc.OtherRatios)
	}
	return priceData
}

func AppendTaskLogInfo(task *Task, other *LogOther) {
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

func RecordedUsageFallback(expression string, usage map[string]any) bool {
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

func AppendTaskPluginAuditInfo(other *LogOther, snapshot *TaskPluginSnapshot) {
	if other == nil || snapshot == nil || snapshot.Key == "" {
		return
	}
	taskPlugin := map[string]any{
		"key":     snapshot.Key,
		"name":    snapshot.Name,
		"version": snapshot.Version,
	}
	if snapshot.Author != nil && snapshot.Author.Name != "" {
		author := map[string]any{"name": snapshot.Author.Name}
		if snapshot.Author.URL != "" {
			author["url"] = snapshot.Author.URL
		}
		taskPlugin["author"] = author
	}
	other.SetAdmin("task_plugin", taskPlugin)
	other.SetRoot("task_plugin", map[string]any{
		"key":         snapshot.Key,
		"version":     snapshot.Version,
		"api_version": snapshot.APIVersion,
		"generation":  snapshot.Generation,
	})
}

func SetTaskImageCount(other *LogOther, value any) {
	count, ok := value.(float64)
	if !ok || count < 0 || count > float64(dto.MaxImageN) {
		return
	}
	other.SetPublic("image_count", common.QuotaRound(count))
}

func TaskUsageFallbackLog(task *Task, modelName string, reserved, settled int) RecordTaskBillingLogParams {
	other := TaskBillingOther(task)
	other.SetPublic("usage_fallback", "tokens_missing")
	other.SetPublic("pre_consumed_quota", reserved)
	other.SetPublic("actual_quota", settled)
	return RecordTaskBillingLogParams{
		UserId: task.UserId, LogType: LogTypeSystem, ChannelId: task.ChannelId,
		Content:   []*common.Message{common.NewMessage("Task settled on the fallback tier: the vendor reported no usage tokens")},
		ModelName: modelName, TokenId: task.PrivateData.TokenId, Group: task.Group, Other: other,
	}
}
