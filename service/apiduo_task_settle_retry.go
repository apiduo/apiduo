package service

import (
	"context"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

var lastPendingSettlementID atomic.Int64

// 复用差额结算的日志路径，成功重放也要写入原请求的净消耗明细。
func RetryPendingTaskSettlements(limit int) error {
	if limit <= 0 {
		limit = 50
	}
	afterID := lastPendingSettlementID.Load()
	tasks, err := model.ListPendingTaskSettlementsAfter(afterID, limit)
	if err == nil && len(tasks) == 0 && afterID != 0 {
		tasks, err = model.ListPendingTaskSettlements(limit)
	}
	if err != nil {
		return err
	}
	var first error
	for i := range tasks {
		task := &tasks[i]
		if err := RecalculateTaskQuota(context.Background(), task, task.BillingPendingTarget, common.NewMessage("Task billing")); err != nil && first == nil {
			first = err
		}
		lastPendingSettlementID.Store(task.ID)
	}
	if len(tasks) < limit {
		lastPendingSettlementID.Store(0)
	}
	return first
}
