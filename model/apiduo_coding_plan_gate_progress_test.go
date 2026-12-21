package model

import (
	"context"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

type gateSQLProbe struct {
	logger.Interface
	queries []string
}

func (p *gateSQLProbe) Trace(_ context.Context, _ time.Time, sql func() (string, int64), _ error) {
	text, _ := sql()
	p.queries = append(p.queries, text)
}

func TestCodingPlanGateCandidateProgressMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			table := db.NamingStrategy.TableName("UserSubscription")
			// 只插入普通购买快照列，避免 10 万份业务结构体的构造成本。
			for range 100 {
				require.NoError(t, db.Exec("INSERT INTO "+table+" (coding_enabled) VALUES "+strings.Repeat("(false),", 999)+"(false)").Error)
			}
			first := seedCodingPlanMatrixAdmission(t, db).sub
			require.Greater(t, first.Id, 100000)
			second, third := first, first
			second.Id, third.Id = 0, 0
			require.NoError(t, db.Create(&second).Error)
			require.NoError(t, db.Create(&third).Error)
			for _, s := range []UserSubscription{first, second, third} {
				_, err := PreConsumeCodingPlanSubscription(admissionRequest(s, strconv.Itoa(s.Id), 3))
				require.NoError(t, err)
			}
			require.NoError(t, SettleCodingPlanReservation(strconv.Itoa(third.Id), 0))
			require.NoError(t, db.Model(&second).UpdateColumn("coding_enabled", false).Error)
			require.NoError(t, db.Model(&third).UpdateColumn("status", "cancelled").Error)
			if dialect == "mysql" {
				require.NoError(t, db.Exec("ANALYZE TABLE "+table).Error)
			} else {
				require.NoError(t, db.Exec("ANALYZE "+table).Error)
			}
			probe := &gateSQLProbe{Interface: db.Logger}
			db.Logger = probe
			defer func() { db.Logger = probe.Interface }()
			started := time.Now()
			ids, _, err := codingGateCandidates(t.Context(), 0, codingGateCandidatePage)
			require.NoError(t, err)
			assert.Equal(t, []int{first.Id, second.Id, third.Id}, ids)
			require.Len(t, probe.queries, 3)
			t.Logf("ordinary=100000 candidates=%d discovery sql=%d duration=%s", len(ids), len(probe.queries), time.Since(started))
			db.Logger = probe.Interface
			explain := "EXPLAIN "
			if dialect == "sqlite" {
				explain += "QUERY PLAN "
			}
			for i, query := range probe.queries {
				if i == 1 {
					continue
				}
				var plan []map[string]any
				require.NoError(t, db.Raw(explain+query).Scan(&plan).Error)
				t.Logf("discovery plan %d %v", i, plan)
				if i == 0 {
					assert.Contains(t, fmt.Sprint(plan), "idx_sub_coding_enabled_id")
				}
			}
			old, fast := codingGateCursor.Swap(0), codingGateFastCursor.Swap(0)
			defer codingGateCursor.Store(old)
			defer codingGateFastCursor.Store(fast)
			stats, err := ReconcileCodingPlanGateStateWithStats(50)
			require.NoError(t, err)
			require.Equal(t, 3, stats.CheckedCandidates)
			assert.False(t, stats.TimedOut)
			for _, id := range ids {
				assert.Equal(t, "clean", gateCheckProgress(t, id).LastResult)
			}
			quick, err := ReconcileCodingPlanGateFastState(50)
			require.NoError(t, err)
			assert.Equal(t, 3, quick.CheckedCandidates)

			// 发现超时后保留整页，第一项连续失败也不能卡住后续项。
			const hook = "gate_discovery_deadline"
			var attempts []int
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
				switch dest := tx.Statement.Dest.(type) {
				case *[]UserSubscription:
					tx.AddError(context.DeadlineExceeded)
				case *UserSubscription:
					if dest.Id != 0 {
						attempts = append(attempts, dest.Id)
					}
					if dest.Id == first.Id {
						tx.AddError(context.DeadlineExceeded)
					}
				}
			}))
			for range 2 {
				_, err = ReconcileCodingPlanGateStateWithStats(1)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				_, err = ReconcileCodingPlanGateStateWithStats(1)
				require.ErrorIs(t, err, context.DeadlineExceeded)
				require.EqualValues(t, first.Id, codingGateCursor.Load())
				for _, id := range ids[1:] {
					before := len(attempts)
					stats, err = ReconcileCodingPlanGateStateWithStats(1)
					require.NoError(t, err)
					require.Contains(t, attempts[before:], id)
					assert.Equal(t, 1, stats.CheckedCandidates)
				}
			}
			require.NoError(t, db.Callback().Query().Remove(hook))
			// 跳过空闲整页，仍找到禁用且没有任何 reservation 的 final 检查点。
			idle := make([]UserSubscription, 500)
			for i := range idle {
				idle[i].CodingEnabled = true
			}
			require.NoError(t, db.CreateInBatches(idle, 50).Error)
			tail := idle[499].Id
			require.NoError(t, db.Model(&idle[499]).UpdateColumn("coding_enabled", false).Error)
			short, long := first.CodingWindowSeconds()
			require.NoError(t, db.Create(&CodingPlanGateCheck{UserSubscriptionId: tail, Phase: "final", RoundStartedAt: 1, ShortSeconds: short, LongSeconds: long}).Error)
			for _, offset := range []int{199, 399} {
				stats, err = ReconcileCodingPlanGateStateWithStats(50)
				require.NoError(t, err)
				assert.Zero(t, stats.CheckedCandidates)
				assert.EqualValues(t, idle[offset].Id, codingGateCursor.Load())
			}
			stats, err = ReconcileCodingPlanGateStateWithStats(50)
			require.NoError(t, err)
			assert.Equal(t, 1, stats.CheckedCandidates)
			assert.Equal(t, "clean", gateCheckProgress(t, tail).LastResult)
			require.NoError(t, common.RDB.FlushDB(t.Context()).Err())
			probe.queries = nil
			db.Logger = probe
			started = time.Now()
			marked, err := EnsureCodingPlanGateRecoveryState()
			db.Logger = probe.Interface
			require.NoError(t, err)
			assert.Equal(t, 2, marked)
			t.Logf("bootstrap enabled=501 sql=%d time=%s", len(probe.queries), time.Since(started))
			require.LessOrEqual(t, len(probe.queries), 10)
			for _, query := range probe.queries {
				if !strings.Contains(query, "AS latest") {
					continue
				}
				var plan []map[string]any
				require.NoError(t, db.Raw(explain+query).Scan(&plan).Error)
				t.Logf("bootstrap plan %v", plan)
				assert.Contains(t, fmt.Sprint(plan), "idx_cpr_sub_gen_status_reserved")
				break
			}

		})
	}
}

func TestCodingPlanGateBootstrapRenewMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "boot-live", 23))
			require.NoError(t, err)
			idle := sub
			idle.Id, idle.CodingWindowRev, idle.CodingWindowGeneration = 0, 8, 2
			require.NoError(t, db.Create(&idle).Error)
			ctx, client := t.Context(), common.RDB
			require.NoError(t, client.FlushDB(ctx).Err())
			ttl, page := codingGateBootstrapTTL, codingGateBootstrapPage
			t.Cleanup(func() { codingGateBootstrapTTL, codingGateBootstrapPage = ttl, page })
			codingGateBootstrapTTL, codingGateBootstrapPage = 450*time.Millisecond, 1
			wait := 2 * codingGateBootstrapTTL
			if os.Getenv("APIDUO_TEST_LONG_BOOTSTRAP") == "1" {
				wait = 31 * time.Second
			}
			const hook = "gate_slow_bootstrap"
			var pages []int
			var owner string
			attempts := 0
			require.NoError(t, db.Callback().Query().After("gorm:query").Register(hook, func(tx *gorm.DB) {
				rows, ok := tx.Statement.Dest.(*[]UserSubscription)
				if !ok || len(*rows) == 0 {
					return
				}
				pages = append(pages, (*rows)[0].Id)
				if len(pages) == 4 {
					require.NoError(t, client.Set(ctx, codingGateBootstrapKey, "peer", time.Minute).Err())
					require.NoError(t, client.Set(ctx, codingGateAppliedKey(idle.Id), "peer", 0).Err())
					return
				}
				if len(pages) != 2 {
					return
				}
				owner = client.Get(ctx, codingGateBootstrapKey).Val()
				require.NotEmpty(t, owner)
				until := time.Now().Add(wait)
				for time.Now().Before(until) {
					_, err := PreConsumeCodingPlanSubscription(admissionRequest(idle, "boot-blocked", 1))
					assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
					attempts++
					require.Equal(t, owner, client.Get(ctx, codingGateBootstrapKey).Val())
					require.Positive(t, client.PTTL(ctx, codingGateBootstrapKey).Val())
					n, err := EnsureCodingPlanGateRecoveryState()
					require.NoError(t, err)
					require.Zero(t, n)
					n, err = RecoverCodingPlanGateSubscriptions(2)
					require.NoError(t, err)
					require.Zero(t, n)
					time.Sleep(codingGateBootstrapTTL / 4)
				}
			}))
			defer db.Callback().Query().Remove(hook)
			start := time.Now()
			n, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.Equal(t, []int{sub.Id, idle.Id}, pages)
			require.Equal(t, owner, client.Get(ctx, codingPlanGateReadyKey()).Val())
			require.Greater(t, attempts, 2)
			assert.Equal(t, "8:0", client.Get(ctx, codingGateAppliedKey(idle.Id)).Val())
			assert.Equal(t, "8", client.Get(ctx, codingPlanWindowFloorKey(idle.Id)).Val())
			t.Logf("bootstrap elapsed=%s pages=%v rejected=%d/%d", time.Since(start), pages, attempts, attempts)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "busy", 1))
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			n, err = RecoverCodingPlanGateSubscriptions(2)
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assertCodingPlanGateUsage(t, sub.Id, 23, 23, 1)
			// 再次丢失 Redis，第二页失锁不得写 peer 的空闲 fence；新 epoch 重扫已提交页。
			require.NoError(t, client.FlushDB(ctx).Err())
			n, err = EnsureCodingPlanGateRecoveryState()
			require.ErrorContains(t, err, "bootstrap lock lost")
			require.Equal(t, 1, n)
			require.Equal(t, "peer", client.Get(ctx, codingGateAppliedKey(idle.Id)).Val())
			require.Equal(t, "peer", client.Get(ctx, codingGateBootstrapKey).Val())
			require.Zero(t, client.Exists(ctx, codingPlanGateReadyKey(), codingPlanWindowFloorKey(idle.Id)).Val())
			require.NoError(t, client.FlushDB(ctx).Err())
			n, err = EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			assert.Equal(t, 1, n)
			assert.NotEqual(t, owner, client.Get(ctx, codingPlanGateReadyKey()).Val())
			assert.Equal(t, "8:0", client.Get(ctx, codingGateAppliedKey(idle.Id)).Val())
		})
	}
}

func TestCodingPlanGateLegacyRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			ctx, client, sid := t.Context(), common.RDB, sub.Id
			probe := &gateSQLProbe{Interface: db.Logger}
			db.Logger = probe
			defer func() { db.Logger = probe.Interface }()
			n, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			require.Zero(t, n)
			require.Len(t, probe.queries, 1)
			assert.True(t, strings.HasPrefix(probe.queries[0], "SELECT"))
			probe.queries = nil
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "legacy-live", 75))
			require.NoError(t, err)
			hot := 0
			for _, sql := range probe.queries {
				if !strings.Contains(sql, "subscription_plans") {
					hot++
				}
			}
			require.LessOrEqual(t, hot, 10)
			t.Logf("hot sql=%d with plan lookup=%d", hot, len(probe.queries))
			db.Logger = probe.Interface
			require.NoError(t, client.Del(ctx, codingPlanWindowAllKeys(sid)...).Err())
			require.NoError(t, client.Set(ctx, codingGateAppliedKey(sid), "1:0", 0).Err())
			old := []CodingPlanGateCompensation{
				{UserSubscriptionId: sid, EventKey: "legacy", Kind: "set_window", WindowSum: 1, WindowRev: 91},
				{UserSubscriptionId: sid, EventKey: "unknown", Kind: "other_kind"},
				{UserSubscriptionId: sid, EventKey: "mixed", Kind: "SYNC_WINDOW"},
				{UserSubscriptionId: sid, EventKey: "normal", Kind: gateAdvanceRevision, Attempts: 1, WindowRev: 1},
			}
			require.NoError(t, db.Create(&old).Error)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "before-maintenance", 26))
			assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
			require.NoError(t, FlushCodingPlanGateCompensations(1))
			var normal CodingPlanGateCompensation
			require.NoError(t, db.First(&normal, old[3].Id).Error)
			require.Positive(t, normal.ResolvedAt)
			_, err = EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			require.NoError(t, db.First(&sub, sid).Error)
			require.True(t, sub.CodingGateRecovery)
			require.ErrorIs(t, AdjustCodingPlanWindowUsage("legacy-live", 1), errCodingGateRebuilding)

			for _, mode := range []string{"rollback", "lost-owner", "lost-floor"} {
				const hook = "gate_legacy_crash"
				fired := false
				require.NoError(t, db.Callback().Update().After("gorm:update").Register(hook, func(tx *gorm.DB) {
					if tx.Statement.Table != db.NamingStrategy.TableName("CodingPlanGateCompensation") || fired {
						return
					}
					fired = true
					switch mode {
					case "rollback":
						tx.AddError(context.Canceled)
					case "lost-owner":
						require.NoError(t, client.Set(ctx, codingPlanGateHoldKey(sid), "peer", time.Minute).Err())
					case "lost-floor":
						require.NoError(t, client.Del(ctx, codingPlanWindowFloorKey(sid)).Err())
					}
				}))
				n, err = RecoverCodingPlanGateSubscriptions(1)
				require.NoError(t, db.Callback().Update().Remove(hook))
				require.True(t, fired)
				require.Error(t, err)
				require.Zero(t, n)
				require.NoError(t, db.First(&sub, sid).Error)
				require.True(t, sub.CodingGateRecovery)
				var pending int64
				require.NoError(t, legacyCodingGateEvents(db).Count(&pending).Error)
				require.EqualValues(t, 3, pending)
				if mode == "lost-owner" {
					require.Equal(t, "peer", client.Get(ctx, codingPlanGateHoldKey(sid)).Val())
					unholdCodingPlanGate(sid, "peer")
				}
				_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "blocked", 1))
				assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
				n, err = RecoverCodingPlanGateSubscriptions(1)
				require.NoError(t, err)
				require.Zero(t, n)
				require.NoError(t, legacyCodingGateEvents(db).UpdateColumn("next_retry_at", 0).Error)
			}
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			require.NoError(t, db.First(&sub, sid).Error)
			assert.False(t, sub.CodingGateRecovery)
			assertCodingPlanGateUsage(t, sid, 75, 75, 1)
			assertCodingGateWindows(t, sid, map[string]string{"legacy-live": "75"})
			var resolved []CodingPlanGateCompensation
			require.NoError(t, db.Where("id >= ?", old[0].Id).Order("id").Find(&resolved).Error)
			require.Len(t, resolved, 4)
			for _, e := range resolved[:3] {
				assert.Positive(t, e.ResolvedAt)
				assert.Contains(t, e.LastError, "Rebuilt from SQL, epoch 1, applied 1:")
			}
			assert.Equal(t, normal, resolved[3])
			_, err = EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			n, err = RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Zero(t, n)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "too-much", 26))
			assertCodingGateError(t, err, codingplan.Code5hWindowExhausted, 429)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "allowed", 24))
			require.NoError(t, err)
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "too-many", 1))
			assertCodingGateError(t, err, codingplan.CodeConcurrencyExhausted, 429)
		})
	}
}

type gatePruneOutage struct {
	gateCommandHook
	failed bool
}

func (h *gatePruneOutage) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	if !h.failed && cmd.Name() == "evalsha" && cmd.Args()[1] == codingPlanPruneWindowsScript.Hash() {
		h.failed = true
		return ctx, context.DeadlineExceeded
	}
	return ctx, nil
}

func TestCodingPlanGateFinalProgressMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			ctx, client, sid := t.Context(), common.RDB, sub.Id
			now := codingAdmissionRedisNowMs(t)
			_, long := sub.CodingWindowSeconds()
			first := codingWindowFirstSecond(now - long*1000)
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "old-live", 3))
			require.NoError(t, err)
			require.NoError(t, db.Model(&CodingPlanReservation{}).Where("request_id = ?", "old-live").UpdateColumn("reserved_at", first+600).Error)
			for i, at := range []int64{first - 60, first + 100*60, first + 510*60, first + 1010*60, now / 1000} {
				require.NoError(t, db.Create(&CodingPlanReservation{UserSubscriptionId: sid, RequestId: fmt.Sprintf("old-%d", i), ReservedAt: at, Status: CodingReservationStatusSettled, SettledQuota: 2}).Error)
			}
			require.NoError(t, RebuildCodingPlanGateState(sid))
			check := gateCheckProgress(t, sid)
			check.Phase, check.RoundStartedAt = "final", common.GetTimestamp()
			require.NoError(t, db.Save(&check).Error)
			pages := codingGateFinalPages
			codingGateFinalPages = 1
			defer func() { codingGateFinalPages = pages }()
			// 从前两分钟的快照启动，首个检查点含有现已滑出的长窗桶。
			g, err := readCodingGateSnapshot(ctx, sid)
			require.NoError(t, err)
			g.now = now - 120000
			v := codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}
			totals, err := v.aggregateGate(ctx, &check, &g)
			require.NoError(t, err)
			require.Nil(t, totals)
			var prefix codingGateFinal
			require.NoError(t, common.UnmarshalJsonStr(gateCheckProgress(t, sid).FinalState, &prefix))
			require.EqualValues(t, 7, prefix.Used[1])
			stats, err := ReconcileCodingPlanGateStateWithStats(1)
			require.NoError(t, err)
			require.Zero(t, stats.MaxHold)
			require.NoError(t, common.UnmarshalJsonStr(gateCheckProgress(t, sid).FinalState, &prefix))
			require.EqualValues(t, 5, prefix.Used[1])
			// 修改已汇总区的版本，必须放弃旧前缀。
			require.NoError(t, SettleCodingPlanReservation("old-live", 2))
			stats, err = ReconcileCodingPlanGateStateWithStats(1)
			require.NoError(t, err)
			require.Zero(t, stats.MaxHold)
			require.NoError(t, common.UnmarshalJsonStr(gateCheckProgress(t, sid).FinalState, &prefix))
			require.EqualValues(t, 7, prefix.Used[1])
			require.EqualValues(t, 2, prefix.Rev)

			const hook = "gate_final_deadline"
			fired := false
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register(hook, func(tx *gorm.DB) {
				if fired || !strings.Contains(strings.Join(tx.Statement.Selects, " "), " AS amount") {
					return
				}
				fired = true
				assert.Zero(t, client.Exists(ctx, codingPlanGateHoldKey(sid)).Val())
				for i := range 3 {
					id := fmt.Sprintf("tail-%d", i)
					_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, id, 1))
					require.NoError(t, err)
					require.NoError(t, SettleCodingPlanReservation(id, 0))
				}
				<-tx.Statement.Context.Done()
				tx.AddError(tx.Statement.Context.Err())
			}))
			stats, err = ReconcileCodingPlanGateStateWithStats(1)
			require.NoError(t, db.Callback().Row().Remove(hook))
			require.True(t, fired)
			require.NoError(t, err)
			require.True(t, stats.TimedOut)
			require.Zero(t, stats.MaxHold)
			require.GreaterOrEqual(t, stats.Duration, 2*time.Second)
			t.Logf("slow final duration=%s hold=%s admitted=3/3", stats.Duration, stats.MaxHold)
			var resumed codingGateFinal
			require.NoError(t, common.UnmarshalJsonStr(gateCheckProgress(t, sid).FinalState, &resumed))
			assert.Equal(t, prefix.Next, resumed.Next)
			assert.Less(t, resumed.Width, prefix.Width)
			outage := &gatePruneOutage{}
			client.AddHook(outage)
			for tick := range 60 {
				stats, err = ReconcileCodingPlanGateStateWithStats(1)
				if err != nil {
					require.ErrorIs(t, err, context.DeadlineExceeded)
					require.True(t, outage.failed)
					require.Zero(t, stats.Rebuilds)
					require.Zero(t, client.Exists(ctx, codingPlanGateHoldKey(sid)).Val())
					require.Equal(t, "final", gateCheckProgress(t, sid).Phase)
					continue
				}
				require.Zero(t, stats.Rebuilds)
				require.Less(t, stats.MaxHold, codingGateCompareBudget)
				check = gateCheckProgress(t, sid)
				if check.LastResult == "clean" {
					t.Logf("final ticks=%d hold=%s", tick+1, stats.MaxHold)
					break
				}
				require.Zero(t, stats.MaxHold)
				prev := resumed
				require.NoError(t, common.UnmarshalJsonStr(check.FinalState, &resumed))
				require.True(t, resumed.Next > prev.Next || resumed.Start != prev.Start)
			}
			require.True(t, outage.failed)
			require.Equal(t, "clean", check.LastResult)
			require.Empty(t, check.FinalState)
			assertCodingPlanGateUsage(t, sid, 5, 16, 0)
			codingGateFinalPages = pages
			require.NoError(t, client.Incr(ctx, codingPlanWindowLongUsedKey(sid)).Err())
			stats, err = ReconcileCodingPlanGateStateWithStats(1)
			require.NoError(t, err)
			require.Equal(t, 1, stats.RebuildReasons["aggregate_mismatch"])
			assertCodingPlanGateUsage(t, sid, 5, 16, 0)

			// 单个超密分钟退到行分页，包含相同秒的不同主键，不能在页边界重复累加。
			other := sub
			other.Id = 0
			require.NoError(t, db.Create(&other).Error)
			dense := make([]CodingPlanReservation, 1002)
			for i := range dense {
				dense[i] = CodingPlanReservation{UserSubscriptionId: other.Id, RequestId: fmt.Sprintf("dense-%d", i), ReservedAt: now/60000*60 + int64(i/1001), Status: CodingReservationStatusSettled, SettledQuota: 1}
			}
			require.NoError(t, db.CreateInBatches(dense, 100).Error)
			require.NoError(t, RebuildCodingPlanGateState(other.Id))
			denseCheck := gateCheckProgress(t, other.Id)
			denseCheck.Phase, denseCheck.RoundStartedAt = "final", common.GetTimestamp()
			require.NoError(t, db.Save(&denseCheck).Error)
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register(hook, func(tx *gorm.DB) {
				if strings.Contains(strings.Join(tx.Statement.Selects, " "), " AS amount") {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			err = v.verifySubscription(ctx, other.Id, 1)
			require.NoError(t, db.Callback().Row().Remove(hook))
			require.ErrorIs(t, err, context.DeadlineExceeded)
			codingGateFinalPages = 1
			require.NoError(t, v.verifySubscription(ctx, other.Id, 1))
			require.Equal(t, "final", gateCheckProgress(t, other.Id).Phase)
			require.NoError(t, v.verifySubscription(ctx, other.Id, 1))
			assert.Equal(t, "clean", gateCheckProgress(t, other.Id).LastResult)
			assertCodingPlanGateUsage(t, other.Id, 1002, 1002, 0)
		})
	}
}

// apiduo-v0.0.366 的检查点和补偿表仍有 set_window 与 target_quota。
func seedReleasedGate(t *testing.T) {
	t.Helper()
	type CodingPlanGateCheck struct {
		UserSubscriptionId int `gorm:"primaryKey;autoIncrement:false"`
		CursorId           int
		ThroughId          int
		RecheckId          int
		Phase              string `gorm:"size:16"`
		Generation         int
		ShortSeconds       int64
		LongSeconds        int64
		RowsChecked        int64
		LastResult         string `gorm:"size:32"`
		RoundStartedAt     int64
		LastCheckedAt      int64
		LastCompletedAt    int64
		UpdatedAt          int64 `gorm:"autoUpdateTime:nano"`
	}
	type CodingPlanGateCompensation struct {
		Id                 int64  `gorm:"primaryKey"`
		EventKey           string `gorm:"type:varchar(160);not null;uniqueIndex"`
		UserSubscriptionId int    `gorm:"index"`
		SeatId             int
		RequestId          string `gorm:"type:varchar(128);index"`
		Kind               string `gorm:"type:varchar(32)"`
		TargetQuota        int64
		ResolvedAt         int64 `gorm:"index"`
		Attempts           int
		NextRetryAt        int64 `gorm:"index"`
		ClaimUntil         int64
		LastError          string `gorm:"type:varchar(255)"`
		CreatedAt          int64
		UpdatedAt          int64
	}
	type CodingPlanReservation struct {
		SettlementPending  bool   `gorm:"column:settlement_pending;not null;default:false;index:idx_cpr_pending_id,priority:1"`
		SettlementDelta    int64  `gorm:"column:settlement_delta;type:bigint;not null;default:0"`
		WindowGeneration   int    `gorm:"type:int;not null;default:0"`
		Revision           int    `gorm:"not null;default:0"`
		ModelName          string `gorm:"type:varchar(128);default:''"`
		SeatId             int    `gorm:"column:seat_id;default:0"`
		Id                 int    `gorm:"primaryKey;index:idx_cpr_pending_id,priority:2"`
		RequestId          string `gorm:"type:varchar(128);uniqueIndex"`
		UserId             int    `gorm:"index"`
		UserSubscriptionId int    `gorm:"index;index:idx_cpr_sub_status,priority:1"`
		TokenId            int    `gorm:"default:0"`
		Window5hReserved   int64  `gorm:"type:bigint;default:0"`
		WindowWeekReserved int64  `gorm:"type:bigint;default:0"`
		Window5hBucket     string `gorm:"type:varchar(32);default:''"`
		WindowWeekBucket   string `gorm:"type:varchar(32);default:''"`
		ReservedQuota      int64  `gorm:"type:bigint;default:0"`
		SettledQuota       int64  `gorm:"type:bigint;default:0"`
		Status             string `gorm:"type:varchar(16);default:'reserved';index;index:idx_cpr_sub_status,priority:2"`
		ReservedAt         int64  `gorm:"type:bigint;default:0"`
		SettledAt          int64  `gorm:"type:bigint;default:0"`
		UpdatedAt          int64  `gorm:"type:bigint;default:0"`
	}
	type Task struct {
		BillingPendingTarget int  `gorm:"type:int;not null;default:0"`
		BillingSettlePending bool `gorm:"not null;default:false"`
		Quota                int
		ID                   int64           `gorm:"primaryKey"`
		PrivateData          TaskPrivateData `gorm:"type:json"`
	}
	require.NoError(t, DB.AutoMigrate(&CodingPlanGateCheck{}, &CodingPlanGateCompensation{}, &CodingPlanReservation{}, &Task{}))
	require.NoError(t, DB.Create(&Task{BillingSettlePending: true, BillingPendingTarget: 35, Quota: 29, PrivateData: TaskPrivateData{BillingSource: "subscription", SubscriptionId: 1, Execution: &TaskExecutionSnapshot{RequestID: "v2-live"}}}).Error)
	require.NoError(t, DB.Create(&CodingPlanGateCheck{UserSubscriptionId: 1, RoundStartedAt: 100, Phase: "final", RowsChecked: 15, LastCompletedAt: 80}).Error)
	require.NoError(t, DB.Create(&CodingPlanGateCompensation{UserSubscriptionId: 1, EventKey: "v2", Kind: "set_window", TargetQuota: 29}).Error)
	require.NoError(t, DB.Create(&CodingPlanGateCompensation{UserSubscriptionId: 1, EventKey: "v2-release", RequestId: "v2-live", Kind: "release_all", NextRetryAt: common.GetTimestamp() + 300}).Error)
	require.NoError(t, DB.Create(&CodingPlanReservation{UserSubscriptionId: 1, RequestId: "v2-live", ReservedAt: common.GetTimestamp(), ReservedQuota: 29}).Error)
}

func TestCodingPlanGateUpgradeMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openCodingMigrationDB(t, dialect)
			seedReleasedGate(t)
			before, checkErr := InspectCodingPlanGateLegacyCompensations(t.Context())
			require.NoError(t, checkErr)
			require.Equal(t, map[string]int64{"set_window": 1, "release_all": 1}, before.Kinds)
			type Log struct {
				Id        int
				RequestId string `gorm:"type:varchar(64);index:idx_logs_request_id;default:''"`
			}
			require.NoError(t, DB.AutoMigrate(&Log{}))
			require.NoError(t, DB.Create(&[]Log{{RequestId: "old"}, {RequestId: "old"}}).Error)
			require.NoError(t, ensureUserQuotaColumns(DB, common.MainDatabaseType()))
			for pass := range 2 {
				require.NoError(t, migrateDB())
				assertGateMigration(t)
				op := CodingPlanGateRebuildOp{OperationId: "upgrade-id", UserSubscriptionId: 99, State: rebuildPending, LeaseUntil: 123, Payload: `{"event_id":"kept"}`}
				if pass == 0 {
					require.NoError(t, DB.Create(&op).Error)
				}
				op.Id = 0
				require.Error(t, DB.Create(&op).Error)
				var keptOp CodingPlanGateRebuildOp
				require.NoError(t, DB.Where("operation_id = ?", op.OperationId).First(&keptOp).Error)
				assert.Equal(t, op.Payload, keptOp.Payload)
				assert.Equal(t, op.State, keptOp.State)
				assert.Equal(t, op.LeaseUntil, keptOp.LeaseUntil)
				var old int64
				require.NoError(t, DB.Model(&Log{}).Where("request_id = ? AND task_event_key IS NULL", "old").Count(&old).Error)
				require.EqualValues(t, 2, old)
				if pass == 0 {
					require.NoError(t, DB.Table("logs").Create(map[string]any{"task_event_key": "task_initial:77"}).Error)
				}
				require.Error(t, DB.Table("logs").Create(map[string]any{"task_event_key": "task_initial:77"}).Error)
				intent := TaskBillingLogOutbox{EventKey: "task_delta:1:1", TaskId: 1, Payload: "{}", Attempts: 3}
				if pass == 0 {
					require.NoError(t, DB.Create(&intent).Error)
				}
				intent.Id = 0
				require.Error(t, DB.Create(&intent).Error)
				var kept TaskBillingLogOutbox
				require.NoError(t, DB.Where("event_key = ?", intent.EventKey).First(&kept).Error)
				assert.Equal(t, 3, kept.Attempts)
				assert.Zero(t, kept.DeliveredAt)
				indexed, err := indexCodingTaskRequests(DB)
				require.NoError(t, err)
				assert.Equal(t, 1-pass, indexed)
				var task Task
				require.NoError(t, DB.Where("coding_request_id = ?", "v2-live").First(&task).Error)
				require.Equal(t, "v2-live", taskCodingPlanRequestID(&task))
				require.Equal(t, 1, task.BillingPendingSubscriptionId)
				require.True(t, task.BillingSettlePending)
				baseline := CodingPlanLedgerBaseline{UserSubscriptionId: 99, SeatId: 0, EventCount: 2, EventSettled: 29}
				if pass == 0 {
					require.NoError(t, DB.Create(&baseline).Error)
				}
				require.Error(t, DB.Create(&baseline).Error)
				var saved CodingPlanLedgerBaseline
				require.NoError(t, DB.Where("user_subscription_id = ? AND seat_id = ?", 99, 0).First(&saved).Error)
				assert.Equal(t, baseline, saved)
				check := gateCheckProgress(t, 1)
				assert.Equal(t, "final", check.Phase)
				assert.Empty(t, check.FinalState)
				assert.EqualValues(t, 15, check.RowsChecked)
				assert.EqualValues(t, 80, check.LastCompletedAt)
				var event CodingPlanGateCompensation
				require.NoError(t, legacyCodingGateEvents(DB).First(&event).Error)
				require.Equal(t, "v2", event.EventKey)
				require.NoError(t, ApplyCodingPlanGateCompensations([]string{"v2-release"}))
				after, err := InspectCodingPlanGateLegacyCompensations(t.Context())
				require.NoError(t, err)
				require.Equal(t, before, after)
				var quota int64
				require.NoError(t, DB.Model(&event).Select("target_quota").Scan(&quota).Error)
				assert.EqualValues(t, 29, quota)
				require.Error(t, DB.Create(&CodingPlanGateCompensation{EventKey: "v2"}).Error)
				require.Error(t, DB.Create(&CodingPlanReservation{RequestId: "v2-live"}).Error)
			}
			sub := seedCodingPlanMatrixAdmission(t, DB).sub
			require.Equal(t, 1, sub.Id)
			_, err := EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			n, err := RecoverCodingPlanGateSubscriptions(1)
			require.NoError(t, err)
			require.Equal(t, 1, n)
			assertCodingPlanGateUsage(t, 1, 29, 29, 1)
			var legacy CodingPlanGateCompensation
			require.NoError(t, DB.Where("event_key = ?", "v2-release").First(&legacy).Error)
			require.Positive(t, legacy.ResolvedAt)
			require.Contains(t, legacy.LastError, "Rebuilt from SQL")
			require.NoError(t, ApplyCodingPlanGateCompensations([]string{legacy.EventKey}))
			assertCodingPlanGateUsage(t, 1, 29, 29, 1)
			require.NoError(t, common.RDB.ZScore(t.Context(), codingPlanConcurrencyKey(1), codingGateMember("v2-live")).Err())
			_, err = PreConsumeCodingPlanSubscription(admissionRequest(sub, "post-upgrade", 1))
			assertCodingGateError(t, err, "coding_gate_unavailable", 503)
		})
	}
}

func TestCodingPlanGateLegacyInspectionMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			ctx := t.Context()
			empty, err := InspectCodingPlanGateLegacyCompensations(ctx)
			require.NoError(t, err)
			assert.Zero(t, empty.Total)
			require.False(t, db.Migrator().HasTable(&CodingPlanGateCompensation{}))
			migrateCodingPlanMatrixTables(t, db)
			empty, err = InspectCodingPlanGateLegacyCompensations(ctx)
			require.NoError(t, err)
			assert.Zero(t, empty.Total)
			events := []CodingPlanGateCompensation{
				{EventKey: "first", Kind: "set_window", UserSubscriptionId: 7, CreatedAt: 11, Attempts: 3, ClaimUntil: 99},
				{EventKey: "second", Kind: "set_window", UserSubscriptionId: 8, CreatedAt: 12},
				{EventKey: "mixed", Kind: "SYNC_WINDOW", UserSubscriptionId: 7, CreatedAt: 13},
				{EventKey: "space", Kind: "sync_window ", UserSubscriptionId: 8, CreatedAt: 14},
				{EventKey: "blank", Kind: "", UserSubscriptionId: 8, CreatedAt: 15},
				{EventKey: "other", Kind: "Other", UserSubscriptionId: 9, CreatedAt: 16},
				{EventKey: "lower", Kind: "other", UserSubscriptionId: 9, CreatedAt: 17},
				{EventKey: "null", Kind: "", UserSubscriptionId: 9, CreatedAt: 18},
				{EventKey: "history", Kind: "set_window", UserSubscriptionId: 10, CreatedAt: 1, ResolvedAt: 20},
			}
			for _, kind := range codingGateSupportedKinds {
				events = append(events, CodingPlanGateCompensation{EventKey: kind, Kind: kind, CreatedAt: 100, UserSubscriptionId: 11, WindowRev: 1, WindowBucket: 1, ShortMillis: 60000, LongMillis: 600000})
			}
			require.NoError(t, db.Create(&events).Error)
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("event_key = ?", "null").UpdateColumn("kind", nil).Error)
			var before, after []CodingPlanGateCompensation
			require.NoError(t, db.Order("id").Find(&before).Error)
			probe := &gateSQLProbe{Interface: db.Logger}
			db.Logger = probe
			report, err := InspectCodingPlanGateLegacyCompensations(ctx)
			db.Logger = probe.Interface
			require.NoError(t, err)
			assert.Equal(t, LegacyCompensationReport{Total: 8, Subscriptions: 3, Oldest: 11, Newest: 18, NullKind: 1, SubscriptionSample: []int{7, 8, 9}, Kinds: map[string]int64{"set_window": 2, "SYNC_WINDOW": 1, "sync_window ": 1, "": 1, "Other": 1, "other": 1}}, report)
			require.NoError(t, db.Order("id").Find(&after).Error)
			assert.Equal(t, before, after)
			var n int64
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("kind IS NULL").Count(&n).Error)
			assert.EqualValues(t, 1, n)
			for _, query := range probe.queries {
				assert.True(t, strings.HasPrefix(query, "SELECT"), query)
			}
			db.Logger = probe
			require.NoError(t, FlushTaskBillingLogs(ctx, 100))
			(&Task{ID: 123}).DeliverBillingLogs(0)
			_, err = PruneTaskBillingLogOutbox(30*86400, 500)
			require.NoError(t, err)
			db.Logger = probe.Interface
			explainCodingMaintenance(t, db, probe.queries)
		})
	}
}

func TestCodingPlanGateRedisCapacity(t *testing.T) {
	const info = "# Memory\r\nused_memory:314572800\r\nused_memory_peak:345678901\r\nmaxmemory:524288000\r\nused_memory_rss:333333333\r\nmaxmemory_policy:noeviction\r\n"
	s, err := parseCodingPlanRedisMemory(info)
	require.NoError(t, err)
	assert.Equal(t, CodingPlanRedisCapacity{Used: 314572800, Peak: 345678901, Max: 524288000, RSS: 333333333, Policy: "noeviction"}, s)
	for _, bad := range []string{"", strings.Replace(info, "used_memory:", "missing:", 1), strings.Replace(info, "524288000", "xyz", 1), strings.Replace(info, "333333333", "-1", 1)} {
		_, err := parseCodingPlanRedisMemory(bad)
		require.Error(t, err)
	}
	for _, tc := range []struct {
		max, used uint64
		level     string
	}{
		{0, 1 << 30, ""}, {400 << 20, 0, ""}, {(400 << 20) - 1, 0, "WARN"}, {500 << 20, (300 << 20) - 1, ""}, {500 << 20, 300 << 20, "WARN"}, {500 << 20, (400 << 20) - 1, "WARN"}, {500 << 20, 400 << 20, "CRITICAL"}, {500 << 20, 501 << 20, "CRITICAL"},
	} {
		assert.Equal(t, tc.level, (CodingPlanRedisCapacity{Max: tc.max, Used: tc.used}).Level())
	}
	if os.Getenv("TEST_REDIS_ADDR") != "" {
		useCodingAdmissionMiniRedis(t)
		stats, err := CheckCodingPlanRedisCapacity(t.Context())
		require.NoError(t, err)
		assert.Positive(t, stats.Used)
		assert.NotEmpty(t, stats.Policy)
		t.Logf("INFO memory %+v", stats)
	}
}

func TestCodingPlanMaintenanceCeilingMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			var scan CodingMaintenanceCursor
			for id := 1; id <= 5; id++ {
				require.NoError(t, db.Create(&UserSubscription{Id: id, CodingEnabled: true}).Error)
				if id < 2 {
					continue
				}
				page, err := scan.LedgerSubscriptions(t.Context(), 1)
				require.NoError(t, err)
				require.Equal(t, []int{1 + id%2}, page)
			}
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			_, err := scan.LedgerSubscriptions(ctx, 1)
			require.ErrorIs(t, err, context.Canceled)
			_, err = PruneDeliveredTaskLogs(ctx)
			require.ErrorIs(t, err, context.Canceled)
		})
	}
}

func TestCodingPlanGateSlowPageMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			_, err := PreConsumeCodingPlanSubscription(admissionRequest(sub, "slow-page", 7))
			require.NoError(t, err)
			const hook = "gate_slow_bucket"
			fired := false
			require.NoError(t, db.Callback().Row().Before("gorm:row").Register(hook, func(tx *gorm.DB) {
				if strings.Contains(strings.Join(tx.Statement.Selects, " "), " AS amount") {
					fired = true
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			_, err = ReconcileCodingPlanGateStateWithStats(1)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.True(t, fired)
			check := gateCheckProgress(t, sub.Id)
			require.Equal(t, "buckets", check.Phase)
			require.Contains(t, check.FinalState, "Dense")
			v := codingGateVerifier{CodingPlanGateReconcileStats: &CodingPlanGateReconcileStats{}}
			// The minute now passes. The persistent fault must first reappear in final.
			require.ErrorIs(t, v.verifySubscription(t.Context(), sub.Id, 1), context.DeadlineExceeded)
			require.NoError(t, db.Callback().Row().Remove(hook))
			require.Equal(t, "final", gateCheckProgress(t, sub.Id).Phase)
			stats, err := ReconcileCodingPlanGateStateWithStats(1)
			require.NoError(t, err)
			assert.Zero(t, stats.Rebuilds)
			assert.Equal(t, "clean", gateCheckProgress(t, sub.Id).LastResult)
			assertCodingPlanGateUsage(t, sub.Id, 7, 7, 1)
		})
	}
}
