package service

import (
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
	codingPlanGateReconcileBatch      = 50
	codingPlanLedgerReconcileTicks    = 20
	codingPlanLedgerReconcileBatch    = 50
	codingPlanTaskSettlementBatch     = 50
	codingPlanSeatBudgetCursor        int
	codingPlanRetentionTicks          = 120
)

func StartCodingPlanGateMaintenanceTask() {
	if !common.IsMasterNode {
		return
	}
	codingPlanGateMaintenanceOnce.Do(func() {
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
	if err := model.FlushCodingPlanGateCompensations(codingPlanGateCompensationBatch); err != nil {
		common.SysLog(common.LogText("Coding Plan gate compensation failed: %s", err.Error()))
	}
	if _, err := model.ReconcileCodingPlanGateState(codingPlanGateReconcileBatch); err != nil {
		common.SysLog(common.LogText("Coding Plan gate reconciliation failed: %s", err.Error()))
	}
	if err := RetryPendingTaskSettlements(codingPlanTaskSettlementBatch); err != nil {
		common.SysLog(common.LogText("Task settlement retry failed: %s", err.Error()))
	}
	if model.CodingPlanSeatBudgetAlertsEnabled() {
		last, err := model.ScanCodingPlanSeatBudgetAlerts(codingPlanSeatBudgetCursor, 200)
		if err != nil {
			common.SysLog(common.LogText("Coding Plan seat budget scan failed: %s", err.Error()))
		} else {
			codingPlanSeatBudgetCursor = last
		}
		if err := FlushCodingPlanSeatBudgetAlerts(codingPlanSeatBudgetAlertBatch); err != nil {
			common.SysLog(common.LogText("Coding Plan seat budget delivery failed: %s", common.MaskSensitiveInfo(err.Error())))
		}
	}
	if ticks%codingPlanLedgerReconcileTicks == 0 && model.CodingPlanLedgerAuditEnabled() {
		if _, _, err := ReconcileCodingPlanLedgerBatch(codingPlanLedgerReconcileBatch); err != nil {
			common.SysLog(common.LogText("Coding Plan ledger reconciliation failed: %s", err.Error()))
		}
	}
	if ticks%codingPlanRetentionTicks == 0 {
		if _, err := model.PruneCodingPlanGateCompensations(7*24*3600, 500); err != nil {
			common.SysLog(common.LogText("Coding Plan gate compensation cleanup failed: %s", err.Error()))
		}
		if _, err := model.PruneCodingPlanSeatBudgetAlerts(7*24*3600, 500); err != nil {
			common.SysLog(common.LogText("Coding Plan seat budget cleanup failed: %s", err.Error()))
		}
		if _, err := model.PruneAuditOutbox(30*24*3600, 500); err != nil {
			common.SysLog(common.LogText("Audit outbox cleanup failed: %s", err.Error()))
		}
	}
}
