package service

import (
	"context"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"

	"github.com/bytedance/gopkg/util/gopool"
)

const (
	codingPlanReservationReaperInterval = 10 * time.Minute
	codingPlanReservationReaperBatch    = 200
	codingPlanReservationReaperMaxBatch = 20
)

var codingPlanReservationReaperOnce sync.Once

// StartCodingPlanReservationReaperTask 定期回收长时间停在 reserved 的孤儿 Coding Plan reservation。
//
// 只在主节点启动：每 10 分钟扫一批（每批 200 条，最多连续 20 批），走与退款相同的单事务路径。
func StartCodingPlanReservationReaperTask() {
	codingPlanReservationReaperOnce.Do(func() {
		if !common.IsMasterNode {
			return
		}
		gopool.Go(func() {
			logger.LogInfo(context.Background(), common.LogText("Coding Plan reservation reaper task started: tick=%s", codingPlanReservationReaperInterval))
			runCodingPlanReservationReaperOnce()
			ticker := time.NewTicker(codingPlanReservationReaperInterval)
			defer ticker.Stop()
			for range ticker.C {
				runCodingPlanReservationReaperOnce()
			}
		})
	})
}

func runCodingPlanReservationReaperOnce() {
	total := 0
	for range codingPlanReservationReaperMaxBatch {
		n, err := model.SweepStaleCodingPlanReservations(0, codingPlanReservationReaperBatch)
		if err != nil {
			logger.LogWarn(context.Background(), common.LogText("Coding Plan stale reservation sweep failed: %v", err))
			return
		}
		if n > 0 {
			total += n
		}
		if n < codingPlanReservationReaperBatch {
			break
		}
	}
	if total > 0 {
		logger.LogInfo(context.Background(), common.LogText("Coding Plan stale reservations swept: %d", total))
	}
}
