package service

import (
	"context"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
)

// 复用差额结算的日志路径，成功重放也要写入原请求的净消耗明细。
func RetryPendingTaskSettlements(limit int) error {
	tasks, err := model.ListPendingTaskSettlements(limit)
	if err != nil {
		return err
	}
	var first error
	for i := range tasks {
		task := &tasks[i]
		if err := RecalculateTaskQuota(context.Background(), task, task.BillingPendingTarget, common.NewMessage("Task billing")); err != nil && first == nil {
			first = err
		}
	}
	return first
}
