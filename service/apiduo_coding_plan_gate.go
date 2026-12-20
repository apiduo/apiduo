package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/bytedance/gopkg/util/gopool"
)

var (
	codingPlanGateMaintenanceOnce     sync.Once
	codingPlanGateMaintenanceInterval = 30 * time.Second
	codingPlanGateCompensationBatch   = 200
	codingPlanPendingResetBatch       = 20
	codingPlanGateReconcileBatch      = 50
	codingPlanLedgerReconcileTicks    = 20
	codingPlanLedgerReconcileBatch    = 50
	codingPlanTaskSettlementBatch     = 50
	codingPlanReservationRetryBatch   = 50
	codingPlanRetentionTicks          = 120

	codingPlanGateCompensationRetentionSeconds = int64(model.CodingGateRetentionSeconds)
	codingPlanGateCompensationPruneBatch       = 500
	codingPlanGateCompensationPruneMaxBatch    = 2000
	codingPlanGateCompensationPruneBatches     = 16
	codingPlanGateCompensationPruneBudget      = 4 * time.Second
	codingPlanGateCompensationPruneLagSeconds  = int64(60)
)

func StartCodingPlanGateMaintenanceTask() {
	if !common.IsMasterNode {
		return
	}
	codingPlanGateMaintenanceOnce.Do(func() {
		gopool.Go(func() { runRetentionWorker(pruneCodingPlanGateCompensations) })
		gopool.Go(func() { runRetentionWorker(pruneSubscriptionPreConsumeRecords) })
		gopool.Go(func() {
			var scan model.CodingPlanArchiveScan
			runRetentionWorker(func() {
				if n, err := scan.Run(context.Background(), 4*time.Second); err != nil {
					common.SysLog(common.LogText("Coding Plan archive failed: %s", err.Error()))
				} else if n > 0 && common.DebugEnabled {
					common.SysLog(common.LogText("Coding Plan archived %d rows", n))
				}
			})
		})
		if _, err := model.EnsureCodingPlanGateRecoveryState(); err != nil {
			common.SysError(common.LogText("Coding Plan gate initialization failed: %s", err.Error()))
		}
		gopool.Go(func() {
			ticker := time.NewTicker(codingPlanGateMaintenanceInterval)
			defer ticker.Stop()
			ticks := 0
			for range ticker.C {
				ticks++
				runCodingPlanMaintenance(ticks)
			}
		})
	})
}

func runCodingPlanMaintenance(ticks int) {
	if err := model.RetryPendingCodingPlanSettlements(codingPlanReservationRetryBatch); err != nil {
		common.SysError(common.LogText("Coding Plan settlement retry failed: %s", err.Error()))
	}
	if err := model.FlushCodingPlanGateCompensations(codingPlanGateCompensationBatch); err != nil {
		common.SysLog(common.LogText("Coding Plan gate compensation failed: %s", err.Error()))
	}
	if _, err := model.CompletePendingCodingPlanResets(codingPlanPendingResetBatch); err != nil {
		common.SysLog(common.LogText("Coding Plan pending reset retry failed: %s", err.Error()))
	}
	if err := RetryPendingTaskSettlements(codingPlanTaskSettlementBatch); err != nil {
		common.SysLog(common.LogText("Task settlement retry failed: %s", err.Error()))
	}
	maintainCodingPlanGateState(ticks)
	if ticks%codingPlanLedgerReconcileTicks == 0 && model.CodingPlanLedgerAuditEnabled() {
		if _, _, err := ReconcileCodingPlanLedgerBatch(codingPlanLedgerReconcileBatch); err != nil {
			common.SysLog(common.LogText("Coding Plan ledger reconciliation failed: %s", err.Error()))
		}
	}
	if ticks%codingPlanRetentionTicks == 0 {
		if _, err := model.PruneAuditOutbox(30*24*3600, 500); err != nil {
			common.SysLog(common.LogText("Audit outbox cleanup failed: %s", err.Error()))
		}
	}
}

func maintainCodingPlanGateState(ticks int) {
	if _, err := model.EnsureCodingPlanGateRecoveryState(); err != nil {
		if common.RedisEnabled || ticks%20 == 0 {
			common.SysLog(common.LogText("Coding Plan gate initialization failed: %s", err.Error()))
		}
		return
	}
	recovered, err := model.RecoverCodingPlanGateSubscriptions(0)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate recovery failed: %s", err.Error()))
	}
	if recovered > 0 {
		common.SysLog(common.LogText("Coding Plan gate recovered %d subscriptions", recovered))
	}
	fast, err := model.ReconcileCodingPlanGateFastState(0)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate fast check failed: %s", err.Error()))
	}
	if fast.Rebuilds > 0 || err != nil || (ticks%20 == 0 && (fast.CheckedCandidates > 0 || fast.TimedOut)) {
		common.SysLog(common.LogText("Coding Plan gate fast check: candidates=%d reserved=%d rechecked=%d commands=%d peak_pipeline=%d busy=%d failures=%d rebuilt=%d reasons=%v timed_out=%t duration=%s", fast.CheckedCandidates, fast.ReservedRows, fast.RecheckedRows, fast.Commands, fast.MaxPipelineCommands, fast.Busy, fast.Failures, fast.Rebuilds, fast.RebuildReasons, fast.TimedOut, fast.Duration))
	}
	stats, err := model.ReconcileCodingPlanGateStateWithStats(codingPlanGateReconcileBatch)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate reconciliation failed: %s", err.Error()))
	}
	if stats.Rebuilds > 0 || err != nil || (ticks%20 == 0 && (stats.CheckedCandidates > 0 || stats.TimedOut)) {
		common.SysLog(common.LogText("Coding Plan gate reconciliation: candidates=%d rows=%d rechecked=%d batches=%d final_pages=%d max_hold=%s commands=%d peak_pipeline=%d pruned=%d busy=%d failures=%d rebuilt=%d reasons=%v timed_out=%t duration=%s", stats.CheckedCandidates, stats.RowsChecked, stats.RecheckedRows, stats.Batches, stats.FinalPages, stats.MaxHold, stats.Commands, stats.MaxPipelineCommands, stats.Pruned, stats.Busy, stats.Failures, stats.Rebuilds, stats.RebuildReasons, stats.TimedOut, stats.Duration))
	}
}

// Each worker runs serially, independent of recovery and settlement retries.
func runRetentionWorker(run func()) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for range ticker.C {
		run()
	}
}

func pruneSubscriptionPreConsumeRecords() {
	start := time.Now()
	var total int64
	for range 16 {
		n, full, err := model.PruneSubscriptionPreConsumeBatch()
		if err != nil {
			common.SysLog(common.LogText("Subscription pre-consume cleanup failed: %s", err.Error()))
			return
		}
		total += n
		if !full {
			return
		}
		if time.Since(start) >= 4*time.Second {
			break
		}
	}
	common.SysLog(common.LogText("Subscription pre-consume cleanup backlog: deleted=%d duration=%s", total, time.Since(start)))
}

func pruneCodingPlanGateCompensations() {
	deadline := time.Now().Add(codingPlanGateCompensationPruneBudget)
	batch := codingPlanGateCompensationPruneBatch
	oldest, err := model.CodingPlanGateCompensationCleanupWatermark(codingPlanGateCompensationRetentionSeconds)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate compensation cleanup failed: %s", err.Error()))
		return
	}
	if oldest == 0 {
		return
	}
	lag := common.GetTimestamp() - oldest - codingPlanGateCompensationRetentionSeconds
	if lag > codingPlanGateCompensationPruneLagSeconds {
		batch = codingPlanGateCompensationPruneMaxBatch
	}
	var total int64
	for range codingPlanGateCompensationPruneBatches {
		deleted, full, err := model.PruneCodingPlanGateBatch(codingPlanGateCompensationRetentionSeconds, batch)
		if err != nil {
			common.SysLog(common.LogText("Coding Plan gate compensation cleanup failed: %s", err.Error()))
			return
		}
		total += deleted
		if !full || !time.Now().Before(deadline) {
			break
		}
		batch = min(batch*2, codingPlanGateCompensationPruneMaxBatch)
	}
	if lag > codingPlanGateCompensationPruneLagSeconds {
		common.SysLog(common.LogText("Coding Plan gate compensation cleanup backlog: oldest=%d lag=%ds deleted=%d", oldest, lag, total))
	}
}
