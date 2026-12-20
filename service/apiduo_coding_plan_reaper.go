package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
)

const (
	codingPlanReservationReaperInterval = 10 * time.Minute
	codingPlanReservationReaperBatch    = 200
	codingPlanReservationReaperMaxBatch = 20
)

// 两个启动入口共享同一次选举和同一组后台任务。
func StartCodingPlanReservationReaperTask() {
	StartCodingPlanGateMaintenanceTask()
}

func runCodingPlanReservationReaperOnce(ctx context.Context, cursor *model.CodingPlanSweepCursor) {
	start := time.Now()
	s, err := cursor.Sweep(ctx, 0, codingPlanReservationReaperBatch, codingPlanReservationReaperMaxBatch)
	if err != nil {
		logger.LogWarn(ctx, common.LogText("Coding Plan stale reservation sweep failed: %v", err))
	}
	logger.LogInfo(ctx, common.LogText("Coding Plan reaper scanned=%d refunded=%d uncertain=%d failed=%d skipped=%d oldest_age=%ds duration=%s cursor=%d/%d cutoff=%d", s.Scanned, s.Refunded, s.Uncertain, s.Failed, s.Skipped, s.OldestAge, time.Since(start), cursor.UpdatedAt, cursor.ID, cursor.Cutoff))
}
