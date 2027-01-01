package service

import (
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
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
	old := now - codingPlanGateCompensationRetentionSeconds - 10
	resolved := make([]int64, 0, 902)
	for range 900 {
		resolved = append(resolved, old)
	}
	resolved = append(resolved, now-1800, 0)
	seedCodingPlanGateCompensationFixtures(t, resolved)

	pruneCodingPlanGateCompensations()

	var remaining int64
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.EqualValues(t, 2, remaining, "900 条过期已完成补偿应跨两批清空，新完成与未完成记录保留")
	oldest, err := model.CodingPlanGateCompensationCleanupWatermark(codingPlanGateCompensationRetentionSeconds)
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
		stamps = append(stamps, now-codingPlanGateCompensationRetentionSeconds-6*3600)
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
			stamps = append(stamps, now-codingPlanGateCompensationRetentionSeconds-6*3600)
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

func TestCodingPlanPrunesCompensationsIndependentlyOfMaintenance(t *testing.T) {
	setupCodingPlanFundingTest(t)
	initCodingPlanMaintenanceTestDB(t)
	seedCodingPlanGateCompensationFixtures(t, []int64{common.GetTimestamp() - 8*24*3600})

	runCodingPlanMaintenance(1)

	var remaining int64
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.EqualValues(t, 1, remaining)
	pruneCodingPlanGateCompensations()
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Count(&remaining).Error)
	assert.Zero(t, remaining)
}

func TestCodingPlanRetentionTickMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			dsn := os.Getenv("TEST_" + strings.ToUpper(dialect) + "_DSN")
			if dialect != "sqlite" && dsn == "" {
				t.Skip("missing test DSN")
			}
			_, sub := setupCodingPlanFundingTestBackend(t, dialect, dsn)
			db := model.DB
			old := common.GetTimestamp() - 8*86400
			// A full protected page must not stop either worker.
			require.NoError(t, db.Model(sub).UpdateColumn("coding_window_rev", 1).Error)
			pages := 3
			if os.Getenv("APIDUO_RETENTION_SCALE") == "1" {
				pages = 18
			}
			for k := range pages {
				gate := make([]model.CodingPlanGateCompensation, 2000)
				pre := make([]model.SubscriptionPreConsumeRecord, 1000)
				for i := range gate {
					gate[i] = model.CodingPlanGateCompensation{EventKey: fmt.Sprint(2000*k + i), ResolvedAt: old, WindowRev: 1, UserSubscriptionId: sub.Id}
					if k == 0 {
						gate[i].WindowRev = 2
					}
				}
				for i := range pre {
					pre[i] = model.SubscriptionPreConsumeRecord{RequestId: fmt.Sprint(1000*k + i), Status: "consumed", UpdatedAt: old}
					if k == 0 {
						pre[i].Status = "pending"
					}
				}
				require.NoError(t, db.CreateInBatches(&gate, 500).Error)
				require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(&pre).Error)
			}
			for _, tc := range []struct {
				name  string
				table any
				batch int
				run   func()
			}{
				{"gate", &model.CodingPlanGateCompensation{}, 2000, pruneCodingPlanGateCompensations},
				{"pre", &model.SubscriptionPreConsumeRecord{}, 1000, func() { pruneSubscriptionPreConsumeRecords(t.Context()) }},
			} {
				var left int64
				start := time.Now()
				tc.run()
				elapsed := time.Since(start)
				require.NoError(t, db.Model(tc.table).Count(&left).Error)
				assert.EqualValues(t, (1+max(0, pages-16))*tc.batch, left)
				t.Logf("TICK %s %s deleted=%d elapsed=%s", dialect, tc.name, pages*tc.batch-int(left), elapsed)
				tc.run()
				require.NoError(t, db.Model(tc.table).Count(&left).Error)
				assert.EqualValues(t, tc.batch, left)
			}
		})
	}
}

func TestPruneCodingPlanGateCompensationsIgnoresOrphanAndProtectedRowsInBacklog(t *testing.T) {
	setupCodingPlanFundingTest(t)
	now := common.GetTimestamp()
	old := now - codingPlanGateCompensationRetentionSeconds - 60

	// 1) Orphan resolved rows whose subscription is gone (the exact production noise source).
	for i := range 5 {
		require.NoError(t, model.DB.Create(&model.CodingPlanGateCompensation{
			EventKey: fmt.Sprintf("orphan-old-%d", i), UserSubscriptionId: 998800 + i,
			Kind: "sync_window", WindowRev: 99, ResolvedAt: old + int64(i), CreatedAt: old,
		}).Error)
	}
	// 2) A future-revision protected row (subscription exists, but its coding_window_rev is behind window_rev).
	plan := model.SubscriptionPlan{Title: "cleanup-prot", PriceAmount: 1, Currency: "USD", DurationUnit: "month", DurationValue: 1, TotalAmount: 100}
	require.NoError(t, model.DB.Create(&plan).Error)
	sub := model.UserSubscription{UserId: 889901, PlanId: plan.Id, AmountTotal: 100, Status: "active", StartTime: now - 60, EndTime: now + 3600, CodingEnabled: true, CodingWindowRev: 3}
	require.NoError(t, model.DB.Create(&sub).Error)
	require.NoError(t, model.DB.Create(&model.CodingPlanGateCompensation{
		EventKey: "protected-future", UserSubscriptionId: sub.Id, Kind: "sync_window", WindowRev: 10, ResolvedAt: old - 10, CreatedAt: old - 10,
	}).Error)

	// Watermark must NOT report the earlier protected row (old-10); it must report the oldest prunable orphan (old).
	oldest, err := model.CodingPlanGateCompensationCleanupWatermark(codingPlanGateCompensationRetentionSeconds)
	require.NoError(t, err)
	assert.Equal(t, old, oldest)

	pruneCodingPlanGateCompensations()

	// After prune: orphan rows deleted, protected row remains, watermark returns 0 (no further backlog alarm).
	oldest, err = model.CodingPlanGateCompensationCleanupWatermark(codingPlanGateCompensationRetentionSeconds)
	require.NoError(t, err)
	assert.Zero(t, oldest)
	var left []string
	require.NoError(t, model.DB.Model(&model.CodingPlanGateCompensation{}).Pluck("event_key", &left).Error)
	assert.Equal(t, []string{"protected-future"}, left)
}
