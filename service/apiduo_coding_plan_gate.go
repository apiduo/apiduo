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
)

func StartCodingPlanGateMaintenanceTask() {
	if !common.IsMasterNode {
		return
	}
	codingPlanGateMaintenanceOnce.Do(func() {
		gopool.Go(func() {
			if _, err := model.ReconcileAllCodingPlanGateStates(200); err != nil {
				common.SysLog(common.LogText("Initial Coding Plan gate reconciliation failed: %s", err.Error()))
			}
			ticker := time.NewTicker(codingPlanGateMaintenanceInterval)
			defer ticker.Stop()
			ticks := 0
			for range ticker.C {
				if err := model.FlushCodingPlanGateCompensations(codingPlanGateCompensationBatch); err != nil {
					common.SysLog(common.LogText("Coding Plan gate compensation failed: %s", err.Error()))
				}
				if _, err := model.ReconcileCodingPlanGateState(codingPlanGateReconcileBatch); err != nil {
					common.SysLog(common.LogText("Coding Plan gate reconciliation failed: %s", err.Error()))
				}
				if err := FlushCodingPlanSeatBudgetAlerts(codingPlanSeatBudgetAlertBatch); err != nil {
					common.SysLog(common.LogText("Coding Plan seat budget delivery failed: %s", common.MaskSensitiveInfo(err.Error())))
				}
				ticks++
				if ticks >= codingPlanLedgerReconcileTicks {
					ticks = 0
					if _, _, err := ReconcileCodingPlanLedgerBatch(codingPlanLedgerReconcileBatch); err != nil {
						common.SysLog(common.LogText("Coding Plan ledger reconciliation failed: %s", err.Error()))
					}
				}
			}
		})
	})
}
