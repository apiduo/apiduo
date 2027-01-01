package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var (
	codingPlanGateMaintenanceInterval = 30 * time.Second
	codingPlanGateCompensationBatch   = 200
	codingPlanPendingResetBatch       = 20
	codingPlanGateReconcileBatch      = 50
	codingPlanLedgerReconcileTicks    = 20
	codingPlanLedgerReconcileBatch    = 50
	codingPlanTaskSettlementBatch     = 50
	codingPlanReservationRetryBatch   = 50

	codingPlanGateCompensationRetentionSeconds = int64(model.CodingGateRetentionSeconds)
	codingPlanGateCompensationPruneBatch       = 500
	codingPlanGateCompensationPruneMaxBatch    = 2000
	codingPlanGateCompensationPruneBatches     = 16
	codingPlanGateCompensationPruneBudget      = 4 * time.Second
	codingPlanGateCompensationPruneLagSeconds  = int64(60)
)

func runCodingPlanWorkers(ctx context.Context, progress *codingMaintenanceProgress) {
	if ctx.Err() != nil {
		return
	}
	var workers sync.WaitGroup
	var scan model.CodingPlanArchiveScan
	var cursor model.CodingPlanSweepCursor
	var ticks int
	var queues model.CodingPlanQueueMonitor
	var monitor codingPlanMonitor
	var lastDeliveryError time.Time
	for _, job := range []struct {
		period    time.Duration
		immediate bool
		run       func()
	}{
		{codingPlanGateMaintenanceInterval, true, func() {
			ticks++
			if ticks == 1 {
				if common.RedisEnabled {
					progress.ensureGate(ctx)
				}
				return
			}
			progress.maintain(ctx, ticks-1, &queues)
		}},
		{codingPlanGateMaintenanceInterval, true, func() { monitor.inspect(ctx) }},
		{30 * time.Second, false, func() {
			prune, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			if _, err := model.PruneAuditOutboxBatches(prune, 30*24*3600, 500, 20); err != nil && ctx.Err() == nil {
				common.SysLog(common.LogText("Audit outbox cleanup failed: %s", err.Error()))
			}
		}},
		// A slow log database must not delay gate recovery or reservation reaping.
		{5 * time.Second, true, func() {
			batch, cancel := context.WithTimeout(ctx, 8*time.Second)
			defer cancel()
			if err := model.FlushTaskBillingLogs(batch, 100); err != nil && time.Since(lastDeliveryError) >= time.Minute {
				common.SysLog(common.LogText("Task billing log delivery pending: %s", err.Error()))
				lastDeliveryError = time.Now()
			}
		}},
		{5 * time.Second, false, func() {
			batch, cancel := context.WithTimeout(ctx, 4*time.Second)
			defer cancel()
			if _, err := model.PruneDeliveredTaskLogs(batch); err != nil && ctx.Err() == nil {
				common.SysLog(common.LogText("Task billing log cleanup failed: %s", err.Error()))
			}
		}},
		{codingPlanReservationReaperInterval, true, func() { runCodingPlanReservationReaperOnce(ctx, &cursor) }},
		{5 * time.Second, false, func() { pruneCodingPlanGateCompensationsContext(ctx) }},
		{5 * time.Second, false, func() { pruneSubscriptionPreConsumeRecords(ctx) }},
		{60 * time.Second, false, func() {
			batch, cancel := context.WithTimeout(ctx, 3*time.Second)
			defer cancel()
			if _, err := model.PruneOrphanCodingPlanGateCompensationsContext(batch, 300, 500); err != nil && batch.Err() == nil {
				common.SysLog(common.LogText("Coding Plan orphan gate compensation cleanup failed: %s", err.Error()))
			}
			if _, err := model.PruneCodingPlanGateRebuildOpsContext(batch, model.CodingGateRebuildOpRetentionSeconds, 500); err != nil && batch.Err() == nil {
				common.SysLog(common.LogText("Coding Plan gate rebuild operation cleanup failed: %s", err.Error()))
			}
		}},
		{5 * time.Second, false, func() {
			if n, err := scan.Run(ctx, 4*time.Second); err != nil {
				common.SysLog(common.LogText("Coding Plan archive failed: %s", err.Error()))
			} else if n > 0 && common.DebugEnabled {
				common.SysLog(common.LogText("Coding Plan archived %d rows", n))
			}
		}},
	} {
		workers.Go(func() {
			ticker := time.NewTicker(job.period)
			defer ticker.Stop()
			if job.immediate && ctx.Err() == nil {
				job.run()
			}
			for {
				select {
				case <-ctx.Done():
					return
				case <-ticker.C:
					if ctx.Err() == nil {
						job.run()
					}
				}
			}
		})
	}
	workers.Wait()
}

func runCodingPlanMaintenance(ticks int) {
	runCodingPlanMaintenanceContext(context.Background(), ticks, &model.CodingPlanQueueMonitor{})
}

func runCodingPlanMaintenanceContext(ctx context.Context, ticks int, queues *model.CodingPlanQueueMonitor) {
	new(codingMaintenanceProgress).maintain(ctx, ticks, queues)
}

func (p *codingMaintenanceProgress) maintain(ctx context.Context, ticks int, queues *model.CodingPlanQueueMonitor) {
	ok := true
	start := time.Now()
	if ctx.Err() != nil {
		return
	}
	flagged, reconcileErr := model.ReconcileCodingPlanGateRebuildOpsContext(ctx, 20)
	if ctx.Err() != nil {
		return
	}
	if reconcileErr != nil {
		ok = false
	}
	if (flagged > 0 || reconcileErr != nil) && time.Since(p.lastRebuildLog) >= time.Minute {
		common.SysLog(common.LogText("Coding Plan gate rebuild reconciliation pending_verification=%d error=%v", flagged, reconcileErr))
		p.lastRebuildLog = time.Now()
	}
	if err := model.RetryPendingCodingPlanSettlementsContext(ctx, codingPlanReservationRetryBatch); err != nil {
		ok = false
		common.SysError(common.LogText("Coding Plan settlement retry failed: %s", err.Error()))
	}
	if ctx.Err() != nil {
		return
	}
	if common.RedisEnabled {
		w, err := queues.Read(ctx)
		if err != nil {
			ok = false
			common.SysLog(common.LogText("Coding Plan queue watermarks failed: %s", err.Error()))
		}
		if ctx.Err() != nil {
			return
		}
		f, err := model.FlushCodingPlanGateCompensationsWithStats(ctx, codingPlanGateCompensationBatch)
		if err != nil {
			ok = false
			common.SysLog(common.LogText("Coding Plan gate compensation failed: %s", err.Error()))
		}
		if f.Failed > 0 {
			ok = false
		}
		if ticks%20 == 0 || err != nil || f.FailedRetry > 0 || w.Pending > 0 || w.Recovering > 0 || (ticks%2 == 0 && w.RebuildPending+w.RebuildVerification > 0) {
			defer func() {
				common.SysLog(common.LogText("Coding Plan maintenance pending=%d pending_limited=%t oldest_pending_age=%ds due_retry=%d due_fresh=%d retry_limited=%t fresh_limited=%t failed_retry=%d flushed=%d resolved=%d failed=%d recovering=%d recovery_limited=%t oldest_recovery_observed=%ds oldest_subscription_age=%ds rebuild_pending=%d rebuild_verification=%d rebuild_limited=%t oldest_rebuild_age=%ds duration=%s", w.Pending, w.PendingLimited, w.OldestPendingAge, f.RetryDue, f.FreshDue, f.RetryLimited, f.FreshLimited, f.FailedRetry, f.Flushed, f.Resolved, f.Failed, w.Recovering, w.RecoveryLimited, w.OldestRecoveryObserved, w.OldestSubscriptionAge, w.RebuildPending, w.RebuildVerification, w.RebuildLimited, w.OldestRebuildAge, time.Since(start)))
			}()
		}
		if ctx.Err() != nil {
			return
		}
		if _, err := model.CompletePendingCodingPlanResetsContext(ctx, codingPlanPendingResetBatch); err != nil {
			ok = false
			common.SysLog(common.LogText("Coding Plan pending reset retry failed: %s", err.Error()))
		}
		if ctx.Err() != nil {
			return
		}
	}
	if err := retryPendingTaskSettlements(ctx, codingPlanTaskSettlementBatch); err != nil {
		ok = false
		common.SysLog(common.LogText("Task settlement retry failed: %s", err.Error()))
	}
	if ctx.Err() != nil {
		return
	}
	if common.RedisEnabled && !p.maintainGate(ctx, ticks) {
		ok = false
	}
	if ctx.Err() != nil {
		return
	}
	if ticks%codingPlanLedgerReconcileTicks == 0 && model.CodingPlanLedgerAuditEnabled() {
		if _, _, err := reconcileCodingPlanLedgerBatch(ctx, codingPlanLedgerReconcileBatch); err != nil {
			ok = false
			common.SysLog(common.LogText("Coding Plan ledger reconciliation failed: %s", err.Error()))
		}
	}
	if ok && ctx.Err() == nil {
		p.maintenance.Store(common.GetTimestamp())
	}
}

func (p *codingMaintenanceProgress) ensureGate(ctx context.Context) bool {
	_, err := model.EnsureCodingPlanGateRecoveryStateContext(ctx)
	if ctx.Err() != nil {
		return false
	}
	var ready bool
	if err == nil {
		ready, err = model.CodingPlanGateReady(ctx)
	}
	if !ready || err != nil {
		p.initFailures.Add(1)
		common.SysLog(common.LogText("Coding Plan gate initialization incomplete ready=%t error=%v", ready, err))
		return false
	}
	p.initFailures.Store(0)
	p.ready.Store(common.GetTimestamp())
	return true
}

func (p *codingMaintenanceProgress) maintainGate(ctx context.Context, ticks int) bool {
	if !p.ensureGate(ctx) || ctx.Err() != nil {
		return false
	}
	recovered, err := model.RecoverCodingPlanGateSubscriptionsContext(ctx, 0)
	ok := err == nil
	if ok && ctx.Err() == nil {
		p.recovery.Store(common.GetTimestamp())
	}
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate recovery failed: %s", err.Error()))
	}
	if recovered > 0 {
		common.SysLog(common.LogText("Coding Plan gate recovered %d subscriptions", recovered))
	}
	if ctx.Err() != nil {
		return false
	}
	fast, err := model.ReconcileCodingPlanGateFastStateContext(ctx, 0)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate fast check failed: %s", err.Error()))
	}
	if fast.Rebuilds > 0 || err != nil || (ticks%20 == 0 && (fast.CheckedCandidates > 0 || fast.TimedOut)) {
		common.SysLog(common.LogText("Coding Plan gate fast check: candidates=%d reserved=%d rechecked=%d commands=%d peak_pipeline=%d busy=%d failures=%d rebuilt=%d reasons=%v timed_out=%t duration=%s", fast.CheckedCandidates, fast.ReservedRows, fast.RecheckedRows, fast.Commands, fast.MaxPipelineCommands, fast.Busy, fast.Failures, fast.Rebuilds, fast.RebuildReasons, fast.TimedOut, fast.Duration))
	}
	if ctx.Err() != nil {
		return false
	}
	ok = ok && err == nil && fast.Failures == 0 && !fast.TimedOut
	stats, err := model.ReconcileCodingPlanGateStateWithStatsContext(ctx, codingPlanGateReconcileBatch)
	if err != nil {
		common.SysLog(common.LogText("Coding Plan gate reconciliation failed: %s", err.Error()))
	}
	if stats.Rebuilds > 0 || err != nil || (ticks%20 == 0 && (stats.CheckedCandidates > 0 || stats.TimedOut)) {
		common.SysLog(common.LogText("Coding Plan gate reconciliation: candidates=%d rows=%d rechecked=%d batches=%d final_pages=%d max_hold=%s commands=%d peak_pipeline=%d pruned=%d busy=%d failures=%d rebuilt=%d reasons=%v timed_out=%t duration=%s", stats.CheckedCandidates, stats.RowsChecked, stats.RecheckedRows, stats.Batches, stats.FinalPages, stats.MaxHold, stats.Commands, stats.MaxPipelineCommands, stats.Pruned, stats.Busy, stats.Failures, stats.Rebuilds, stats.RebuildReasons, stats.TimedOut, stats.Duration))
	}
	return ok && err == nil && stats.Failures == 0 && !stats.TimedOut
}

func pruneSubscriptionPreConsumeRecords(ctx context.Context) {
	ctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	start := time.Now()
	var total int64
	for range 16 {
		if ctx.Err() != nil {
			return
		}
		n, full, err := model.PruneSubscriptionPreConsumeBatchContext(ctx)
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
	pruneCodingPlanGateCompensationsContext(context.Background())
}

func pruneCodingPlanGateCompensationsContext(ctx context.Context) {
	deadline := time.Now().Add(codingPlanGateCompensationPruneBudget)
	// A zero scheduling budget still permits the first bounded delete.
	ctx, cancel := context.WithTimeout(ctx, max(codingPlanGateCompensationPruneBudget, time.Second))
	defer cancel()
	batch := codingPlanGateCompensationPruneBatch
	oldest, err := model.CodingPlanGateCompensationCleanupWatermarkContext(ctx, codingPlanGateCompensationRetentionSeconds)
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
		if ctx.Err() != nil {
			return
		}
		deleted, full, err := model.PruneCodingPlanGateBatchContext(ctx, codingPlanGateCompensationRetentionSeconds, batch)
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
