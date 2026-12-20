package service

import (
	"context"
	"fmt"
	"math"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

// Compute against the submission snapshot. Only the terminal CAS may publish the decision.
func prepareTaskSettlement(adaptor TaskPollingAdaptor, task *model.Task, result *relaycommon.TaskInfo) error {
	if adaptor == nil || task.Status != model.TaskStatusSuccess || task.PrivateData.FundingRefunded || task.PrivateData.RefundPending {
		return nil
	}
	var target int
	var reason *common.Message
	var clamp *common.QuotaClamp
	bc := task.PrivateData.BillingContext
	switch {
	case bc != nil && bc.TieredSnapshot != nil:
		price, facts, err := EvaluateTaskCompletionUsage(bc.TieredSnapshot, result.UsageFacts)
		if err != nil {
			return err
		}
		// A competing poll or the submission context may still own the original snapshot.
		billing, snapshot := *bc, *bc.TieredSnapshot
		snapshot.UsageFacts, snapshot.EstimatedTier = facts, price.MatchedTier
		billing.TieredSnapshot = &snapshot
		task.PrivateData.BillingContext = &billing
		target, clamp = price.ActualQuotaAfterGroup, price.Clamp
		reason = common.NewMessage("Settled by the task usage expression")
	case bc != nil && bc.PerCallBilling:
		return nil
	default:
		if adjusted := adaptor.AdjustBillingOnComplete(task, result); adjusted > 0 {
			target, clamp = common.QuotaFromFloatChecked(float64(adjusted))
			reason = common.NewMessage("Adjusted by the channel adaptor")
		} else {
			tokens := result.TotalTokens
			if tokens == 0 {
				tokens = result.CompletionTokens
			}
			target, reason, clamp = taskTokenSettlement(task, tokens)
		}
	}
	if reason == nil || target < 0 {
		return nil
	}
	evidence := &model.TaskSettlementEvidence{Revision: task.BillingSettleRevision + 1, Reason: reason}
	if clamp != nil {
		evidence.Saturation = clamp.AuditMap()
		if math.IsInf(clamp.Original, 0) || math.IsNaN(clamp.Original) {
			evidence.Saturation["original"] = fmt.Sprint(clamp.Original)
		}
	}
	task.PrivateData.Settlement = evidence
	if target != task.Quota {
		task.BillingPendingTarget, task.BillingSettlePending = target, true
	}
	return nil
}

func updatePolledTask(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, from model.TaskStatus, result *relaycommon.TaskInfo) (bool, error) {
	billingErr := prepareTaskSettlement(adaptor, task, result)
	won, err := task.UpdateWithStatus(from)
	if err != nil || !won {
		return false, err
	}
	if billingErr != nil {
		logger.LogWarn(ctx, common.LogText("task %s expression settlement failed, keeping the pre-consumed quota: %v", task.TaskID, billingErr))
	} else if evidence := task.PrivateData.Settlement; evidence != nil && task.Status == model.TaskStatusSuccess {
		if evidence.Saturation != nil {
			logger.LogWarn(ctx, common.LogText("task %s settlement quota was clamped: %+v", task.TaskID, evidence.Saturation))
		}
		if !task.BillingSettlePending {
			RecordTaskUsageFallbackAudit(context.WithoutCancel(ctx), task, task.Quota, task.Quota)
		}
	}
	return true, nil
}

var lastPendingSettlementID atomic.Int64

// 维护只提交资金和差额日志 outbox，独立 worker 负责投递。
func RetryPendingTaskSettlements(limit int) error {
	return retryPendingTaskSettlements(context.Background(), limit)
}

func retryPendingTaskSettlements(ctx context.Context, limit int) error {
	if limit <= 0 {
		limit = 50
	}
	afterID := lastPendingSettlementID.Load()
	tasks, err := model.ListPendingTaskSettlementsContext(ctx, afterID, limit)
	if err == nil && len(tasks) == 0 && afterID != 0 {
		tasks, err = model.ListPendingTaskSettlementsContext(ctx, 0, limit)
	}
	if err != nil {
		return err
	}
	var first error
	for i := range tasks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task := &tasks[i]
		if _, err := task.SettleQuotaWithLog(ctx, task.BillingPendingTarget, common.NewMessage("Task billing")); err != nil && first == nil {
			first = fmt.Errorf("task %s: %w", task.TaskID, err)
		}
		lastPendingSettlementID.Store(task.ID)
	}
	if len(tasks) < limit {
		lastPendingSettlementID.Store(0)
	}
	return first
}
