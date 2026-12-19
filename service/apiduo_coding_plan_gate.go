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
)

func StartCodingPlanGateMaintenanceTask() {
	if !common.IsMasterNode {
		return
	}
	codingPlanGateMaintenanceOnce.Do(func() {
		gopool.Go(func() {
			ticker := time.NewTicker(codingPlanGateMaintenanceInterval)
			defer ticker.Stop()
			for range ticker.C {
				if err := model.FlushCodingPlanGateCompensations(codingPlanGateCompensationBatch); err != nil {
					common.SysLog(common.LogText("Coding Plan gate compensation failed: %s", err.Error()))
				}
				if _, err := model.ReconcileCodingPlanGateState(codingPlanGateReconcileBatch); err != nil {
					common.SysLog(common.LogText("Coding Plan gate reconciliation failed: %s", err.Error()))
				}
			}
		})
	})
}
