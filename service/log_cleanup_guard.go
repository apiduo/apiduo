package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// 清理持有写锁直到删除结束，防止复核通过后另一条入口开始出账。
var billingActivity sync.RWMutex

func ValidLogCleanupTime(target int64) bool {
	return target > 0 && target < time.Now().Unix()
}

type LogCleanupEstimate struct {
	EstimatedRows   int64 `json:"estimated_rows"`
	ConfirmRequired bool  `json:"confirm_required"`
	Threshold       int64 `json:"threshold"`
}

func logCleanupEstimate(rows int64) LogCleanupEstimate {
	threshold := int64(common.GetEnvOrDefault("LOG_CLEANUP_CONFIRM_THRESHOLD", 100000))
	if threshold < 0 {
		threshold = 100000
	}
	return LogCleanupEstimate{EstimatedRows: rows, ConfirmRequired: rows > threshold, Threshold: threshold}
}

func (e LogCleanupEstimate) checkConfirmation(confirmed bool) error {
	if !confirmed && e.ConfirmRequired {
		return common.NewMessage("Confirm deletion of approximately {{rows}} log entries.", map[string]any{"rows": e.EstimatedRows})
	}
	return nil
}

func EstimateLogCleanup(ctx context.Context, target int64) (LogCleanupEstimate, error) {
	if !ValidLogCleanupTime(target) {
		return LogCleanupEstimate{}, common.NewMessage("Choose a past timestamp in Unix seconds.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := model.VerifyBillingLogVisibility(ctx); err != nil {
		return LogCleanupEstimate{}, err
	}
	rows, err := model.CountOldLog(ctx, target)
	return logCleanupEstimate(rows), err
}

func checkLogCleanup(ctx context.Context, target int64) error {
	if !ValidLogCleanupTime(target) {
		return common.NewMessage("Choose a past timestamp in Unix seconds.")
	}
	period := CurrentBillingPeriod(time.Unix(target-1, 0))
	_, _, err := ClosedBillingPeriodBounds(period)
	if err != nil {
		return common.NewMessage("Cannot delete logs from an open billing period.")
	}
	if billingIssueRunning.Load() {
		return common.NewMessage("Wait for billing to finish before cleaning logs.")
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := model.ReconcileTaskBillingCommits(ctx, 0, target); err != nil {
		return err
	}
	if model.CountInFlightTaskBillingLogs(0, target) > 0 {
		return common.NewMessage("Wait for pending task billing logs to commit.")
	}
	queued, pending, busy, dirty, gap := model.LogWriterBacklog()
	if queued != 0 || pending != 0 || busy || dirty || gap {
		return common.NewMessage("Wait for pending log writes and replay to finish.")
	}
	if err := model.VerifyBillingLogVisibility(ctx); err != nil {
		return err
	}
	count, err := model.CountPendingTaskBillingLogs(ctx, 0, target)
	if err != nil {
		return err
	}
	if count > 0 {
		return common.NewMessage("There are {{count}} undelivered task billing logs.", map[string]any{"count": count})
	}
	earliest, found, err := model.EarliestBillableLog(ctx, target)
	if err != nil || !found {
		return err
	}
	for at := earliest; at < target; {
		period := CurrentBillingPeriod(time.Unix(at, 0))
		start, end, err := BillingPeriodBounds(period)
		if err != nil {
			return err
		}
		at = end
		users, err := model.ListBillingCandidateUsers(ctx, start, end)
		if err != nil {
			return err
		}
		if len(users) == 0 {
			continue
		}
		complete, err := model.CompletedBillingUsers(ctx, period)
		if err != nil {
			return err
		}
		for _, id := range users {
			if !complete[id] {
				return common.NewMessage("Billing is incomplete for {{period}}.", map[string]any{"period": period})
			}
		}
	}
	return nil
}
