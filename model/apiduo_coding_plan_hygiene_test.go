package model

import (
	"github.com/go-redis/redis/v8"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestP2OrphanResolvedCompensationPrunedAndWatermarkAligned(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)

			now := common.GetTimestamp()
			old := now - CodingGateRetentionSeconds - 60
			// Live subscription with coding_window_rev = 10 (advance to create row, then overwrite).
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			require.NoError(t, db.Model(&sub).UpdateColumn("coding_window_rev", 10).Error)
			sub.CodingWindowRev = 10

			rows := []CodingPlanGateCompensation{
				// Orphan resolved rows: their subscription was hard-deleted.
				{EventKey: "orphan-1", UserSubscriptionId: 998877, Kind: gateSyncWindow, WindowRev: 42, ResolvedAt: old, CreatedAt: old},
				{EventKey: "orphan-2", UserSubscriptionId: 998878, Kind: gateSyncWindow, WindowRev: 99, ResolvedAt: old + 1, CreatedAt: old + 1},
				// Protected: live subscription, event window_rev is still ahead of sub.coding_window_rev (future revision).
				{EventKey: "protected-future", UserSubscriptionId: sub.Id, Kind: gateSyncWindow, WindowRev: 11, ResolvedAt: old + 2, CreatedAt: old + 2},
				// Prunable: live subscription, window_rev <= coding_window_rev.
				{EventKey: "prunable-past", UserSubscriptionId: sub.Id, Kind: gateSyncWindow, WindowRev: 5, ResolvedAt: old + 3, CreatedAt: old + 3},
			}
			require.NoError(t, db.Create(&rows).Error)

			// Watermark must point at prunable-past (old+3), NOT the earlier protected or orphan rows
			// once orphan rows are handled. First run prune: orphan rows MUST be deleted even though
			// their subscription's coding_window_rev is missing (NULL), while protected-future stays.
			n, err := PruneCodingPlanGateCompensations(CodingGateRetentionSeconds, 100)
			require.NoError(t, err)
			assert.GreaterOrEqual(t, n, int64(3), "both orphan resolved rows and old past row must be pruned")

			var remaining []string
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Order("event_key").Pluck("event_key", &remaining).Error)
			assert.Equal(t, []string{"protected-future"}, remaining, "only future-revision protected row may remain")

			// Watermark must now be 0 (no eligible non-blocked rows left), not stuck on protected-future.
			oldest, err := CodingPlanGateCompensationCleanupWatermark(CodingGateRetentionSeconds)
			require.NoError(t, err)
			assert.Zero(t, oldest, "watermark must ignore protected-only rows so backlog alarm does not fire spuriously")

			// Even without pruning protected-future, orphan-only resolved rows must not drive watermark either.
			require.NoError(t, db.Create(&CodingPlanGateCompensation{
				EventKey: "orphan-only", UserSubscriptionId: 998879, Kind: gateSyncWindow, WindowRev: 7, ResolvedAt: old - 1000, CreatedAt: old - 1000,
			}).Error)
			oldest, err = CodingPlanGateCompensationCleanupWatermark(CodingGateRetentionSeconds)
			require.NoError(t, err)
			assert.Equal(t, old-1000, oldest, "watermark must point at the prunable orphan row, skipping protected-future")
			n, err = PruneCodingPlanGateCompensations(CodingGateRetentionSeconds, 100)
			require.NoError(t, err)
			assert.EqualValues(t, 1, n)
			oldest, err = CodingPlanGateCompensationCleanupWatermark(CodingGateRetentionSeconds)
			require.NoError(t, err)
			assert.Zero(t, oldest, "after pruning, only protected rows remain so watermark is zero")
		})
	}
}

func TestP2OrphanUnresolvedCompensationPrunedOnlyAfterGrace(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	sub := seedCodingPlanMatrixAdmission(t, db).sub

	now := common.GetTimestamp()
	rows := []CodingPlanGateCompensation{
		// Old orphan unresolved event (subscription gone): safe to prune.
		{EventKey: "unres-orphan-old", UserSubscriptionId: 777001, Kind: gateSyncWindow, WindowRev: 3, WindowBucket: 1, ShortMillis: 1000, LongMillis: 2000, WindowGeneration: 0, CreatedAt: now - 3600},
		// Recent orphan unresolved event (within grace period): keep.
		{EventKey: "unres-orphan-recent", UserSubscriptionId: 777002, Kind: gateSyncWindow, WindowRev: 3, WindowBucket: 1, ShortMillis: 1000, LongMillis: 2000, WindowGeneration: 0, CreatedAt: now - 30},
		// Unresolved event on an EXISTING subscription: NEVER prune, regardless of age.
		{EventKey: "unres-live-sub", UserSubscriptionId: sub.Id, Kind: gateSyncWindow, WindowRev: sub.CodingWindowRev, WindowBucket: 1, ShortMillis: 1000, LongMillis: 2000, WindowGeneration: sub.CodingWindowGeneration, CreatedAt: now - 7200},
	}
	require.NoError(t, db.Create(&rows).Error)

	n, err := PruneOrphanCodingPlanGateCompensations(300, 100)
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)

	var keys []string
	require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("resolved_at = 0").Order("event_key").Pluck("event_key", &keys).Error)
	assert.Equal(t, []string{"unres-live-sub", "unres-orphan-recent"}, keys)
}

func TestP2PoisonWindowCompensationEscalatesToAuthoritativeRebuild(t *testing.T) {
	db := openCodingPlanMatrixDB(t, "sqlite")
	migrateCodingPlanMatrixTables(t, db)
	sub := seedCodingPlanMatrixAdmission(t, db).sub
	_ = useCodingAdmissionMiniRedis(t)

	// Insert a trusted window event whose payload deterministically fails Lua execution (WRONGTYPE)
	// by setting a string key where a zset/hash is expected. Simpler deterministic failure: corrupt
	// window hash type on the short window hash so HGET/HDEL fails every time.
	ctx := t.Context()
	now := common.GetTimestamp()
	bucket := now / 60
	rev := sub.CodingWindowRev + 1
	require.NoError(t, db.Model(&sub).UpdateColumn("coding_window_rev", rev).Error)
	sub.CodingWindowRev = rev

	event := CodingPlanGateCompensation{
		EventKey: "poison-sync-" + common.GetUUID(), RequestId: "poison-req", UserSubscriptionId: sub.Id,
		Kind: gateSyncWindow, WindowBucket: bucket, WindowRev: rev, WindowSum: 10,
		ShortMillis: sub.CodingWindowSecondsShortMillisForTest(), LongMillis: sub.CodingWindowSecondsLongMillisForTest(),
		WindowGeneration: sub.CodingWindowGeneration, CreditMember: "poison-member",
		Attempts: 7, NextRetryAt: now - 1, CreatedAt: now - 600,
	}
	require.NoError(t, db.Create(&event).Error)

	// Force deterministic Redis error via closed client so applyOutcome always fails.
	broken := newClosedRedisClientForHygieneTest(t)
	prevRDB := common.RDB
	common.RDB = broken
	defer func() { common.RDB = prevRDB }()

	var s CodingGateFlushStats
	_ = s.flush(ctx, []CodingPlanGateCompensation{event})

	var after CodingPlanGateCompensation
	require.NoError(t, db.First(&after, event.Id).Error)
	assert.Zero(t, after.ResolvedAt, "poison row must NEVER be falsely marked resolved")
	assert.Equal(t, 8, after.Attempts)

	// Escalated to authoritative SQL rebuild instead of retrying blindly every 5 minutes forever.
	var subAfter UserSubscription
	require.NoError(t, db.First(&subAfter, sub.Id).Error)
	assert.True(t, subAfter.CodingGateRecovery, "repeatedly failing window sync must flag subscription for authoritative SQL rebuild")
	assert.GreaterOrEqual(t, after.NextRetryAt, now+50, "escalated row backs off to let rebuild run rather than hammering Redis")

	// Non-window event exceeding threshold degrades to low-frequency retry (1h), never dropped (resolved_at=0).
	nonWin := CodingPlanGateCompensation{
		EventKey: "poison-nonwin-" + common.GetUUID(), RequestId: "poison-nw", UserSubscriptionId: sub.Id,
		Kind: gateReleaseConcurrency, Attempts: 15, NextRetryAt: now - 1, CreatedAt: now - 3600,
	}
	require.NoError(t, db.Create(&nonWin).Error)
	s = CodingGateFlushStats{}
	_ = s.flush(ctx, []CodingPlanGateCompensation{nonWin})
	var nwAfter CodingPlanGateCompensation
	require.NoError(t, db.First(&nwAfter, nonWin.Id).Error)
	assert.Zero(t, nwAfter.ResolvedAt)
	assert.GreaterOrEqual(t, nwAfter.NextRetryAt, now+3500, "persistent non-window failure drops to hourly cadence instead of hogging retry slots")
}

func TestP2PruneCodingPlanGateRebuildOpsOnlyTerminalStates(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			require.NoError(t, db.AutoMigrate(&CodingPlanGateRebuildOp{}, &AuditOutbox{}))
			now := common.GetTimestamp()
			old := now - CodingGateRebuildOpRetentionSeconds - 60

			ops := []CodingPlanGateRebuildOp{
				{OperationId: "old-ok", UserSubscriptionId: 1, State: rebuildSucceeded, Payload: "{}", FailureSummary: "", FinishedAt: old, UpdatedAt: old},
				{OperationId: "old-failed", UserSubscriptionId: 1, State: rebuildFailed, Payload: "{}", FailureSummary: "x", FinishedAt: old, UpdatedAt: old},
				{OperationId: "old-pending", UserSubscriptionId: 1, State: rebuildPending, Payload: "{}", LeaseUntil: 0, StartedAt: old, UpdatedAt: old},
				{OperationId: "old-verif", UserSubscriptionId: 1, State: rebuildVerification, Payload: "{}", FinishedAt: old, UpdatedAt: old},
				{OperationId: "fresh-ok", UserSubscriptionId: 1, State: rebuildSucceeded, Payload: "{}", FinishedAt: now, UpdatedAt: now},
			}
			require.NoError(t, db.Create(&ops).Error)

			n, err := PruneCodingPlanGateRebuildOpsContext(t.Context(), CodingGateRebuildOpRetentionSeconds, 100)
			require.NoError(t, err)
			assert.EqualValues(t, 2, n)

			var ids []string
			require.NoError(t, db.Model(&CodingPlanGateRebuildOp{}).Order("operation_id").Pluck("operation_id", &ids).Error)
			assert.Equal(t, []string{"fresh-ok", "old-pending", "old-verif"}, ids, "pending/pending_verification and fresh terminal rows must be kept")
		})
	}
}

// helpers
func newClosedRedisClientForHygieneTest(t *testing.T) *redis.Client {
	t.Helper()
	c := redis.NewClient(&redis.Options{Addr: "127.0.0.1:1", MaxRetries: -1})
	require.NoError(t, c.Close())
	return c
}

func (s *UserSubscription) CodingWindowSecondsShortMillisForTest() int64 {
	short, _ := s.CodingWindowSeconds()
	return short * 1000
}

func (s *UserSubscription) CodingWindowSecondsLongMillisForTest() int64 {
	_, long := s.CodingWindowSeconds()
	return long * 1000
}
