package service

import (
	"fmt"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func seedCodingPlanGateCompensationFixtures(t *testing.T, resolvedAt []int64) {
	t.Helper()
	for i, stamp := range resolvedAt {
		row := model.CodingPlanGateCompensation{
			EventKey:    fmt.Sprintf("cleanup-%d", i),
			Kind:        "release_concurrency",
			ResolvedAt:  stamp,
			CreatedAt:   stamp,
			NextRetryAt: common.GetTimestamp() + 3600,
		}
		require.NoError(t, model.DB.Create(&row).Error)
	}
}

func TestPruneCodingPlanGateCompensationsAdaptive(t *testing.T) {
	setupCodingPlanFundingTest(t)
	now := common.GetTimestamp()
	old := now - 8*24*3600
	resolved := make([]int64, 0, 902)
	for range 900 {
		resolved = append(resolved, old)
	}
	resolved = append(resolved, now-3600, 0)
	seedCodingPlanGateCompensationFixtures(t, resolved)

	pruneCodingPlanGateCompensations()

	var remaining int64
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.EqualValues(t, 2, remaining, "900 条过期已完成补偿应跨两批清空，新完成与未完成记录保留")
	oldest, err := model.CodingPlanGateCompensationCleanupWatermark(7 * 24 * 3600)
	require.NoError(t, err)
	assert.Zero(t, oldest)
}

func TestCodingPlanGateCompensationCleanupWatermark(t *testing.T) {
	setupCodingPlanFundingTest(t)
	now := common.GetTimestamp()
	oldestAt := now - 10*24*3600
	newerAt := now - 9*24*3600
	seedCodingPlanGateCompensationFixtures(t, []int64{newerAt, oldestAt, now - 3600, 0})

	oldest, err := model.CodingPlanGateCompensationCleanupWatermark(7 * 24 * 3600)
	require.NoError(t, err)
	assert.Equal(t, oldestAt, oldest)
}

func TestPruneCodingPlanGateCompensationsBoundedBatches(t *testing.T) {
	setupCodingPlanFundingTest(t)
	prevBatch, prevMax := codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch
	prevBatches, prevBudget, prevLag := codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget, codingPlanGateCompensationPruneLagSeconds
	t.Cleanup(func() {
		codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch = prevBatch, prevMax
		codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget, codingPlanGateCompensationPruneLagSeconds = prevBatches, prevBudget, prevLag
	})
	now := common.GetTimestamp()
	stamps := make([]int64, 0, 20)
	for range 20 {
		stamps = append(stamps, now-7*24*3600-6*3600)
	}
	seedCodingPlanGateCompensationFixtures(t, stamps)

	codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch = 5, 8
	codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget = 2, time.Minute
	codingPlanGateCompensationPruneLagSeconds = 24 * 3600
	pruneCodingPlanGateCompensations()
	var remaining int64
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.EqualValues(t, 7, remaining, "两批上限：5 + min(10, 8) = 13")
	pruneCodingPlanGateCompensations()
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.Zero(t, remaining)
}

func TestPruneCodingPlanGateCompensationsBudgetAndLag(t *testing.T) {
	t.Run("budget stops after one batch", func(t *testing.T) {
		setupCodingPlanFundingTest(t)
		prevBatch, prevMax := codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch
		prevBatches, prevBudget, prevLag := codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget, codingPlanGateCompensationPruneLagSeconds
		t.Cleanup(func() {
			codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch = prevBatch, prevMax
			codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget, codingPlanGateCompensationPruneLagSeconds = prevBatches, prevBudget, prevLag
		})
		now := common.GetTimestamp()
		stamps := make([]int64, 0, 10)
		for range 10 {
			stamps = append(stamps, now-7*24*3600-6*3600)
		}
		seedCodingPlanGateCompensationFixtures(t, stamps)
		codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch = 5, 8
		codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget = 8, 0
		codingPlanGateCompensationPruneLagSeconds = 24 * 3600
		pruneCodingPlanGateCompensations()
		var remaining int64
		require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
		assert.EqualValues(t, 5, remaining, "时间预算耗尽后立即停止")
	})

	t.Run("lag escalates to max batch", func(t *testing.T) {
		setupCodingPlanFundingTest(t)
		prevBatch, prevMax := codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch
		prevBatches, prevBudget, prevLag := codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget, codingPlanGateCompensationPruneLagSeconds
		t.Cleanup(func() {
			codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch = prevBatch, prevMax
			codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget, codingPlanGateCompensationPruneLagSeconds = prevBatches, prevBudget, prevLag
		})
		now := common.GetTimestamp()
		stamps := make([]int64, 0, 10)
		for range 10 {
			stamps = append(stamps, now-9*24*3600)
		}
		seedCodingPlanGateCompensationFixtures(t, stamps)
		codingPlanGateCompensationPruneBatch, codingPlanGateCompensationPruneMaxBatch = 5, 8
		codingPlanGateCompensationPruneBatches, codingPlanGateCompensationPruneBudget = 1, time.Minute
		codingPlanGateCompensationPruneLagSeconds = 24 * 3600
		pruneCodingPlanGateCompensations()
		var remaining int64
		require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
		assert.EqualValues(t, 2, remaining, "最旧记录滞留超过保留期 1 天时首轮直接按上限 8 清理")
	})
}

func TestCodingPlanMaintenancePrunesCompensationsEveryTick(t *testing.T) {
	setupCodingPlanFundingTest(t)
	initCodingPlanMaintenanceTestDB(t)
	seedCodingPlanGateCompensationFixtures(t, []int64{common.GetTimestamp() - 8*24*3600})

	runCodingPlanMaintenance(1)

	var remaining int64
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.Zero(t, remaining, "每轮维护都清理已完成补偿，不再等 120 轮")
}
