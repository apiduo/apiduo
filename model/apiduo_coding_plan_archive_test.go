package model

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCodingPlanArchiveLedgerMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			now := common.GetTimestamp()
			old := now - 40*86400
			sub.CodingTeamSeats = 3
			require.NoError(t, db.Save(&sub).Error)
			a, req := codingGateSeat(t, sub, "first", 0)
			b, other := codingGateSeat(t, sub, "other", 0)
			for _, r := range []CodingPlanAdmissionRequest{req, other} {
				_, err := PreConsumeCodingPlanSubscription(r)
				require.NoError(t, err)
				require.NoError(t, SettleCodingPlanReservation(r.RequestId, 2))
			}
			require.NoError(t, db.Delete(&CodingPlanSeat{}, b.Id).Error)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			require.NoError(t, db.Transaction(func(tx *gorm.DB) error { return correctCodingUsage(tx, &sub, -2) }))
			require.NoError(t, db.Model(&CodingPlanReservation{}).Where("user_subscription_id = ?", sub.Id).UpdateColumns(map[string]any{"reserved_at": old, "updated_at": old, "settled_at": old}).Error)
			require.NoError(t, db.Model(&CodingPlanUsageEvent{}).Where("user_subscription_id = ?", sub.Id).UpdateColumns(map[string]any{"posted_at": old, "occurred_at": old}).Error)
			require.NoError(t, db.Model(&SubscriptionPreConsumeRecord{}).Where("user_subscription_id = ?", sub.Id).UpdateColumn("updated_at", old).Error)
			n, err := CleanupSubscriptionPreConsumeRecords(0)
			require.NoError(t, err)
			require.EqualValues(t, 2, n)
			before, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, before.Ok)
			require.Len(t, before.Seats, 3)
			assert.EqualValues(t, 12, before.EventBalance)
			assert.EqualValues(t, 5, before.EventCount)
			assert.EqualValues(t, 14, before.SettledReservationQuota)
			assert.EqualValues(t, 2, before.SettledReservations)
			assert.Equal(t, old, before.LastEventAt)
			assert.Empty(t, before.Seats[2].SeatName)

			var scan CodingPlanArchiveScan
			require.NoError(t, SetOptionRaw(InviteReferralOptionKey, `{"activation_window_days":60}`))
			count, err := scan.Run(t.Context(), time.Minute)
			require.NoError(t, err)
			assert.Zero(t, count)
			reward := ApiduoInviteReward{SourceSubscriptionId: sub.Id, SourceCompletedAt: old - 1, Kind: "grant", Status: "pending", FaceFen: 10, Asset: InviteCoupon}
			require.NoError(t, db.Create(&reward).Error)
			require.NoError(t, SetOptionRaw(InviteReferralOptionKey, `{"activation_window_days":7}`))
			count, err = scan.Run(t.Context(), time.Minute)
			require.NoError(t, err)
			assert.Zero(t, count)
			require.NoError(t, MaterializeDueInviteRewards(now))
			require.NoError(t, db.First(&reward, reward.Id).Error)
			assert.Equal(t, "available", reward.Status)
			require.NoError(t, db.Model(&sub).UpdateColumn("coding_reset_pending", true).Error)
			count, err = scan.Run(t.Context(), time.Minute)
			require.NoError(t, err)
			assert.Zero(t, count)
			require.NoError(t, db.Model(&sub).UpdateColumn("coding_reset_pending", false).Error)
			final, err := common.Marshal(codingGateFinal{Start: [2]int64{now / 60, old / 60}})
			require.NoError(t, err)
			require.NoError(t, db.Save(&CodingPlanGateCheck{UserSubscriptionId: sub.Id, Phase: "final", FinalState: string(final)}).Error)
			count, err = scan.Run(t.Context(), time.Minute)
			require.NoError(t, err)
			assert.Zero(t, count)
			require.NoError(t, db.Model(&CodingPlanGateCheck{}).Where("user_subscription_id = ?", sub.Id).UpdateColumn("final_state", "").Error)
			require.NoError(t, db.Create(&CodingPlanGateCompensation{EventKey: "protect", RequestId: req.RequestId, UserSubscriptionId: sub.Id}).Error)
			// Abort after both baseline writes and the event delete, before commit.
			fault := errors.New("archive interrupted")
			require.NoError(t, db.Callback().Delete().Before("gorm:delete").Register("interrupt_archive", func(tx *gorm.DB) {
				if tx.Statement.Table == db.NamingStrategy.TableName("CodingPlanReservation") {
					tx.AddError(fault)
				}
			}))
			_, err = scan.Run(t.Context(), time.Minute)
			require.ErrorIs(t, err, fault)
			require.NoError(t, db.Callback().Delete().Remove("interrupt_archive"))
			for _, tc := range []struct {
				table any
				want  int64
			}{{&CodingPlanLedgerBaseline{}, 0}, {&CodingPlanUsageEvent{}, 5}, {&CodingPlanReservation{}, 2}} {
				var left int64
				require.NoError(t, db.Model(tc.table).Count(&left).Error)
				assert.Equal(t, tc.want, left)
			}
			for _, want := range []int{4, 3, 0} {
				if want == 3 {
					require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("event_key = ?", "protect").UpdateColumn("resolved_at", now).Error)
				}
				scan = CodingPlanArchiveScan{}
				count, err = scan.Run(t.Context(), time.Minute)
				require.NoError(t, err)
				require.Equal(t, want, count)
				after, err := BuildCodingPlanLedgerReport(sub.Id)
				require.NoError(t, err)
				assert.Equal(t, before, after)
				var live int64
				require.NoError(t, db.Model(&CodingPlanUsageEvent{}).Count(&live).Error)
				if want == 4 {
					assert.EqualValues(t, 2, live)
				} else {
					assert.Zero(t, live)
				}
			}
			ids, err := ListCodingPlanLedgerAuditIDs(0, 10)
			require.NoError(t, err)
			assert.Equal(t, []int{sub.Id}, ids)
			require.NoError(t, RebuildCodingPlanGateState(sub.Id))
			req.RequestId = "after"
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
			dup, err := PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			assert.Equal(t, a.Id, dup.CodingSeatId)
			require.NoError(t, SettleCodingPlanReservation(req.RequestId, 0))
			added, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.True(t, added.Ok)
			assert.EqualValues(t, 7, added.EventCount)
			assert.EqualValues(t, 17, added.EventBalance)
			assert.EqualValues(t, 3, added.SettledReservations)
			assert.Greater(t, added.LastEventAt, old)
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Where("resolved_at > 0").UpdateColumn("resolved_at", old).Error)
			req.RequestId = "rebuild"
			_, err = PreConsumeCodingPlanSubscription(req)
			require.NoError(t, err)
			fired := false
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("prune_during_rebuild", func(tx *gorm.DB) {
				if _, ok := tx.Statement.Dest.(*[]CodingPlanReservation); !ok || fired {
					return
				}
				fired = true
				require.NoError(t, SettleCodingPlanReservation(req.RequestId, 3))
				deleted, err := PruneCodingPlanGateCompensations(0, 500)
				require.NoError(t, err)
				assert.Positive(t, deleted)
			}))
			require.NoError(t, RebuildCodingPlanGateState(sub.Id))
			require.NoError(t, db.Callback().Query().Remove("prune_during_rebuild"))
			require.True(t, fired)
			// The lease page was already read. Replay fixes the buckets during the
			// swap and the pending release removes that lease after the hold.
			assertCodingPlanGateUsage(t, sub.Id, 13, 13, 1)
			var pending CodingPlanGateCompensation
			require.NoError(t, db.Where("request_id = ? AND resolved_at = 0", req.RequestId).First(&pending).Error)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.Equal(t, sub.CodingWindowRev, pending.WindowRev)
			require.NoError(t, ApplyCodingPlanGateCompensations([]string{pending.EventKey}))
			assertCodingPlanGateUsage(t, sub.Id, 13, 13, 0)
			require.NoError(t, db.Where("seat_id = ?", b.Id).Delete(&CodingPlanSeatUsage{}).Error)
			require.ErrorContains(t, ReconcileCodingPlanLedger(sub.Id), "projection missing")
		})
	}
}

func TestCodingPlanArchiveWindowAndTaskMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := seedCodingPlanMatrixAdmission(t, db).sub
			now := common.GetTimestamp()
			old := now - 370*86400
			require.NoError(t, db.AutoMigrate(&Channel{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&Channel{})) })
			for _, long := range []int64{7 * 86400, 366 * 86400} {
				s := sub
				s.Id = 0
				s.CodingWindowLongSeconds = long
				s.CodingWindowRev = 8
				s.AmountUsed = 14
				require.NoError(t, db.Create(&s).Error)
				for i, stamp := range []int64{old, now - long + 3600, now - 60, now - max(30*86400, long+86400)} {
					id := fmt.Sprintf("%d-%d", s.Id, i)
					r := CodingPlanReservation{UserSubscriptionId: s.Id, RequestId: id, ReservedAt: stamp, UpdatedAt: stamp, SettledAt: stamp, Status: "settled", SettledQuota: int64(i + 2)}
					require.NoError(t, db.Create(&r).Error)
					require.NoError(t, db.Create(&CodingPlanUsageEvent{UserSubscriptionId: s.Id, RequestId: id, EventKey: id, SettledDelta: r.SettledQuota, PostedAt: stamp}).Error)
				}
				before, err := BuildCodingPlanLedgerReport(s.Id)
				require.NoError(t, err)
				require.True(t, before.Ok)
				for i := range 2 {
					if i == 1 {
						var page codingArchivePageCursor
						n, err := page.archive(db, &s, 7, now)
						require.NoError(t, err)
						require.Equal(t, 2, n)
						after, err := BuildCodingPlanLedgerReport(s.Id)
						require.NoError(t, err)
						assert.Equal(t, before, after)
					}
					require.NoError(t, RebuildCodingPlanGateState(s.Id))
					usage, err := GetCodingPlanGateUsage(s.Id, 18000, long)
					require.NoError(t, err)
					assert.EqualValues(t, 4, usage.Window5hUsed)
					assert.EqualValues(t, 7, usage.WindowWeekUsed)
					assert.Equal(t, fmt.Sprintf("8:%d", codingWindowCenter(codingWindowBucket(now-60))), common.RDB.Get(t.Context(), codingGateAppliedKey(s.Id)).Val())
					for j, stamp := range []int64{now - long + 3600, now - 60} {
						v, err := codingBucketAmount(t, codingPlanWindowLongQuotaKey(s.Id), strconv.FormatInt(codingWindowBucket(stamp), 10))
						require.NoError(t, err)
						assert.EqualValues(t, j+3, v)
					}
				}
			}
			for _, id := range []string{"reserved", "intent", "uncertain", "running", "pending", "refund", "terminal", "recent", "adjust", "late"} {
				r := CodingPlanReservation{UserId: sub.UserId, UserSubscriptionId: sub.Id, RequestId: id, ReservedAt: old, UpdatedAt: old, SettledAt: old, Status: "settled", SettledQuota: 5, ReservedQuota: 5}
				switch id {
				case "reserved":
					r.Status = "reserved"
				case "intent":
					r.SettlementPending = true
				case "uncertain":
					r.ExecutionState = codingExecutionUncertain
				case "adjust":
					r.UpdatedAt = now
				case "late":
					r.Status = "refunded"
					r.SettledAt = 0
					r.UpdatedAt = now
					r.SettledQuota = 0
				default:
					task := Task{TaskID: "task-" + id, UserId: sub.UserId, Quota: 5, UpdatedAt: old, Status: TaskStatusSuccess, PrivateData: TaskPrivateData{Execution: &TaskExecutionSnapshot{RequestID: id}, SubscriptionId: sub.Id, BillingSource: "subscription"}}
					switch id {
					case "running":
						task.Status = TaskStatusInProgress
					case "pending":
						task.BillingSettlePending = true
						task.BillingPendingTarget = 7
					case "refund":
						task.PrivateData.RefundPending = true
					case "recent":
						task.UpdatedAt = now
					}
					require.NoError(t, db.Create(&task).Error)
					if id == "running" {
						require.NoError(t, db.Table(db.NamingStrategy.TableName("Task")).Where("id = ?", task.ID).UpdateColumn("coding_request_id", nil).Error)
					}
				}
				require.NoError(t, db.Create(&r).Error)
				require.NoError(t, db.Create(&CodingPlanUsageEvent{EventKey: id, UserSubscriptionId: sub.Id, RequestId: id, PostedAt: old, SettledDelta: r.SettledQuota}).Error)
			}
			require.NoError(t, db.Model(&sub).UpdateColumn("amount_used", 45).Error)
			var scan CodingPlanArchiveScan
			_, err := scan.Run(t.Context(), time.Minute)
			require.NoError(t, err)
			for _, table := range []any{&CodingPlanReservation{}, &CodingPlanUsageEvent{}} {
				var held []string
				require.NoError(t, db.Model(table).Where("user_subscription_id = ?", sub.Id).Order("request_id").Pluck("request_id", &held).Error)
				assert.Equal(t, []string{"adjust", "intent", "late", "pending", "recent", "refund", "reserved", "running", "uncertain"}, held)
			}
			var task Task
			require.NoError(t, db.Where("coding_request_id = ?", "pending").First(&task).Error)
			delta, err := task.SettleQuota(t.Context(), 7)
			require.NoError(t, err)
			assert.Equal(t, 2, delta)
			delta, err = task.SettleQuota(t.Context(), 7)
			require.NoError(t, err)
			assert.Zero(t, delta)
			task = Task{}
			require.NoError(t, db.Where("coding_request_id = ?", "running").First(&task).Error)
			for range 2 {
				require.NoError(t, task.RefundFunding(t.Context()))
				require.NoError(t, SettleCodingPlanReservation("late", -1))
			}
			report, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.True(t, report.Ok)
			assert.EqualValues(t, 46, report.EventBalance)
			assert.EqualValues(t, 13, report.EventCount)
		})
	}
}

func TestCodingPlanRetentionConcurrentMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := UserSubscription{CodingEnabled: true, CodingWindowRev: 2}
			require.NoError(t, db.Create(&sub).Error)
			now := common.GetTimestamp()
			old := now - 8*86400
			for i, stamp := range []int64{old, old, old, 0, now - 3600, now} {
				e := CodingPlanGateCompensation{EventKey: fmt.Sprint(i), WindowRev: int64(i + 1), UserSubscriptionId: sub.Id, ResolvedAt: stamp, Attempts: 2, NextRetryAt: now + 300}
				if i >= 3 {
					e.WindowRev = 1
				}
				require.NoError(t, db.Create(&e).Error)
			}
			for _, id := range []string{"consumed", "refunded", "open", "intent", "unknown", "fresh", "refresh", "edge"} {
				status := "consumed"
				if id == "refunded" || id == "unknown" {
					status = id
				}
				stamp := old
				if id == "fresh" {
					stamp = now
				}
				if id == "edge" {
					stamp = now - 7*86400
				}
				require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(&SubscriptionPreConsumeRecord{RequestId: id, Status: status, UpdatedAt: stamp}).Error)
				if id == "open" || id == "intent" {
					r := CodingPlanReservation{RequestId: id, Status: "reserved", UpdatedAt: old}
					if id == "intent" {
						r.Status = "refunded"
						r.SettlementPending = true
					}
					require.NoError(t, db.Create(&r).Error)
				}
			}
			// Commit a concurrent writer between the candidate SELECT and DELETE.
			require.NoError(t, db.Callback().Query().After("gorm:query").Register("concurrent_writer", func(tx *gorm.DB) {
				switch tx.Statement.Table {
				case db.NamingStrategy.TableName("CodingPlanGateCompensation"):
					tx.AddError(db.Model(&CodingPlanGateCompensation{}).Where("event_key = ?", "0").UpdateColumn("resolved_at", 0).Error)
					tx.AddError(db.Create(&CodingPlanGateCompensation{EventKey: "concurrent"}).Error)
				case db.NamingStrategy.TableName("SubscriptionPreConsumeRecord"):
					tx.AddError(db.Model(&SubscriptionPreConsumeRecord{}).Where("request_id = ?", "refresh").UpdateColumn("updated_at", now).Error)
					tx.AddError(db.Create(&SubscriptionPreConsumeRecord{RequestId: "concurrent", Status: "consumed"}).Error)
				}
			}))
			var scan cleanupScan
			res, _ := scan.prune(db, &CodingPlanGateCompensation{}, "resolved_at", 3600, 500, now-3600)
			require.NoError(t, res.Error)
			assert.EqualValues(t, 1, res.RowsAffected)
			res, _ = scan.prune(db, &SubscriptionPreConsumeRecord{}, "updated_at", 7*86400, 500, now-7*86400)
			require.NoError(t, res.Error)
			assert.EqualValues(t, 2, res.RowsAffected)
			require.NoError(t, db.Callback().Query().Remove("concurrent_writer"))
			var ids []string
			require.NoError(t, db.Model(&CodingPlanGateCompensation{}).Order("event_key").Pluck("event_key", &ids).Error)
			assert.Equal(t, []string{"0", "2", "3", "4", "5", "concurrent"}, ids)
			require.NoError(t, db.Model(&SubscriptionPreConsumeRecord{}).Order("request_id").Pluck("request_id", &ids).Error)
			assert.Equal(t, []string{"concurrent", "edge", "fresh", "intent", "open", "refresh", "unknown"}, ids)
			res, _ = scan.prune(db, &SubscriptionPreConsumeRecord{}, "updated_at", 7*86400, 500, now-7*86400)
			require.NoError(t, res.Error)
			assert.Zero(t, res.RowsAffected)
		})
	}
}

func retentionPlan(t *testing.T, db *gorm.DB, query string) {
	t.Helper()
	prefix := "EXPLAIN "
	if db.Dialector.Name() == "sqlite" {
		prefix = "EXPLAIN QUERY PLAN "
	}
	rows, err := db.Raw(prefix + query).Rows()
	require.NoError(t, err)
	defer rows.Close()
	cols, err := rows.Columns()
	require.NoError(t, err)
	for rows.Next() {
		values := make([]sql.NullString, len(cols))
		ptr := make([]any, len(cols))
		for i := range values {
			ptr[i] = &values[i]
		}
		require.NoError(t, rows.Scan(ptr...))
		var fields []string
		for i, v := range values {
			if v.Valid {
				fields = append(fields, cols[i]+"="+v.String[:min(220, len(v.String))])
			}
		}
		t.Logf("PLAN %s %s", query[:min(48, len(query))], strings.Join(fields, " "))
	}
	require.NoError(t, rows.Err())
}

func TestCodingPlanRetentionThroughputMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			now := common.GetTimestamp()
			old := now - 40*86400
			batches := 6
			if os.Getenv("APIDUO_RETENTION_SCALE") == "1" {
				batches = 100
			}
			sub := UserSubscription{CodingEnabled: true, CodingWindowRev: int64(batches * 1000), AmountUsed: int64(batches * 500)}
			require.NoError(t, db.Create(&sub).Error)
			for batch := range batches {
				events := make([]CodingPlanUsageEvent, 1000)
				reservations := make([]CodingPlanReservation, 500)
				credits := make([]SubscriptionPreConsumeRecord, 500)
				gate := make([]CodingPlanGateCompensation, 1000)
				for i := range reservations {
					id := batch*500 + i
					request := strconv.Itoa(id)
					stamp := old + int64(id/1000)
					reservations[i] = CodingPlanReservation{RequestId: request, UserSubscriptionId: sub.Id, Status: "settled", SettledQuota: 1, UpdatedAt: stamp, ReservedAt: stamp, SettledAt: stamp}
					credits[i] = SubscriptionPreConsumeRecord{RequestId: request, UserSubscriptionId: sub.Id, UpdatedAt: stamp, Status: "consumed"}
					for j := range 2 {
						key := strconv.Itoa(2*id + j + 1)
						events[2*i+j] = CodingPlanUsageEvent{EventKey: key, RequestId: request, UserSubscriptionId: sub.Id, PostedAt: stamp, ReservedDelta: int64(1 - 2*j), SettledDelta: int64(j)}
						gate[2*i+j] = CodingPlanGateCompensation{EventKey: key, UserSubscriptionId: sub.Id, RequestId: request, Kind: gateSyncWindow, WindowRev: int64(2*id + j + 1), ResolvedAt: stamp}
					}
				}
				require.NoError(t, db.Create(&events).Error)
				require.NoError(t, db.Create(&gate).Error)
				require.NoError(t, db.Create(&reservations).Error)
				require.NoError(t, db.Session(&gorm.Session{SkipHooks: true}).Create(&credits).Error)
			}
			for i := range 5 {
				require.NoError(t, db.Create(&SubscriptionPreConsumeRecord{RequestId: fmt.Sprintf("new%d", i), Status: "consumed"}).Error)
				require.NoError(t, db.Create(&CodingPlanGateCompensation{EventKey: fmt.Sprintf("new%d", i), ResolvedAt: now}).Error)
			}
			before, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.True(t, before.Ok)
			if os.Getenv("APIDUO_RETENTION_SCALE") == "1" {
				for _, table := range []string{"coding_it_coding_plan_gate_compensations", "coding_it_subscription_pre_consume_records", "coding_it_coding_plan_reservations", "coding_it_coding_plan_usage_events"} {
					verb := "ANALYZE "
					if dialect == "mysql" {
						verb = "ANALYZE TABLE "
					}
					require.NoError(t, db.Exec(verb+table).Error)
				}
			}
			var cursor codingArchivePageCursor
			for _, tc := range []struct {
				name                string
				size, total, maxSQL int
				run                 func() (int64, error)
			}{
				{"gate", 2000, batches * 1000, 2, func() (int64, error) { return PruneCodingPlanGateCompensations(3600, 2000) }},
				{"pre", 1000, batches * 500, 3, func() (int64, error) { return CleanupSubscriptionPreConsumeRecords(0) }},
				{"archive", 1500, batches * 1500, 18, func() (int64, error) { n, err := cursor.archive(db, &sub, 7, now); return int64(n), err }},
			} {
				probe := &gateSQLProbe{Interface: db.Logger}
				db.Logger = probe
				var dur time.Duration
				peak := time.Duration(0)
				total, calls := 0, 0
				for range tc.total / tc.size {
					base := len(probe.queries)
					at := time.Now()
					n, err := tc.run()
					elapsed := time.Since(at)
					peak = max(peak, elapsed)
					dur += elapsed
					require.NoError(t, err)
					require.EqualValues(t, tc.size, n)
					total += int(n)
					calls++
					require.LessOrEqual(t, len(probe.queries)-base, tc.maxSQL)
					if calls == 1 && os.Getenv("APIDUO_RETENTION_SCALE") == "1" {
						plain := db.Session(&gorm.Session{Logger: probe.Interface})
						for _, query := range probe.queries {
							if strings.Contains(query, "ORDER BY") && strings.Contains(query, " LIMIT ") || strings.HasPrefix(query, "DELETE") {
								retentionPlan(t, plain, query)
							}
						}
					}
				}
				require.Equal(t, tc.total, total)
				db.Logger = probe.Interface
				t.Logf("RATE %s %s rows=%d batch=%d batches=%d SQL=%d duration=%s avg=%s max=%s rows/s=%.0f", dialect, tc.name, total, tc.size, calls, len(probe.queries), dur, dur/time.Duration(calls), peak, float64(total)/dur.Seconds())
				n, err := tc.run()
				require.NoError(t, err)
				assert.Zero(t, n)
			}
			for _, table := range []any{&CodingPlanGateCompensation{}, &SubscriptionPreConsumeRecord{}} {
				var n int64
				require.NoError(t, db.Model(table).Count(&n).Error)
				assert.EqualValues(t, 5, n)
			}
			report, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			assert.Equal(t, before, report)
		})
	}
}

func TestCodingPlanArchiveSplitRequestMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			sub := UserSubscription{CodingEnabled: true, AmountUsed: 11}
			require.NoError(t, db.Create(&sub).Error)
			now := common.GetTimestamp()
			old := now - 32*86400
			reservation := CodingPlanReservation{UserSubscriptionId: sub.Id, RequestId: "split", Status: "refunded", ReservedAt: old, UpdatedAt: old}
			require.NoError(t, db.Create(&reservation).Error)
			rows := make([]CodingPlanUsageEvent, 1001)
			for i := range rows {
				rows[i] = CodingPlanUsageEvent{UserSubscriptionId: sub.Id, EventKey: fmt.Sprintf("split-%d", i), RequestId: "split", PostedAt: old, ReservedDelta: 1}
			}
			rows[1000].ReservedDelta = -1000
			require.NoError(t, db.CreateInBatches(&rows, 500).Error)
			before, err := BuildCodingPlanLedgerReport(sub.Id)
			require.NoError(t, err)
			require.False(t, before.Ok)
			require.Len(t, before.Issues, 1)
			var page codingArchivePageCursor
			for _, want := range []int{1000, 2, 0} {
				n, err := page.archive(db, &sub, 7, now)
				require.NoError(t, err)
				require.Equal(t, want, n)
				var live int64
				require.NoError(t, db.Model(&CodingPlanReservation{}).Count(&live).Error)
				if want == 1000 {
					assert.EqualValues(t, 1, live)
					page = codingArchivePageCursor{} // restart between pages
				} else {
					assert.Zero(t, live)
				}
				after, err := BuildCodingPlanLedgerReport(sub.Id)
				require.NoError(t, err)
				assert.Equal(t, before, after)
			}
		})
	}
}
