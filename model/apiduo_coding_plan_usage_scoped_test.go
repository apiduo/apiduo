package model

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCodingPlanScopedUsageDatabaseMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres", "clickhouse"} {
		t.Run(dialect, func(t *testing.T) {
			truncateTables(t)
			now := time.Date(2030, 3, 1, 9, 0, 0, 0, time.UTC)
			fixCodingPlanUsageNow(t, now)
			const uid = 657
			sub := newCodingPlanTestSubscription(t, uid, map[string]any{"coding_team_seats": 2, "amount_used": 51, "start_time": now.Add(-49 * time.Hour).Unix(), "end_time": now.Add(7 * 24 * time.Hour).Unix()})
			other := newCodingPlanTestSubscription(t, uid, map[string]any{"start_time": sub.StartTime, "end_time": sub.EndTime})
			epoch := now.Unix()
			require.NoError(t, SetOptionRaw(codingPlanLogAttributionEpochKey, strconv.FormatInt(epoch, 10)))
			a, err := CreateCodingPlanSeat(uid, sub.Id, CodingPlanSeatCreate{Name: "Desk", Kind: "project", BudgetMode: "soft", BudgetQuota: 111})
			require.NoError(t, err)
			b, err := CreateCodingPlanSeat(uid, sub.Id, CodingPlanSeatCreate{Name: "Other", Kind: "service"})
			require.NoError(t, err)
			token, _, err := CreateCodingPlanToken(uid, sub.Id, a.Id, "new name", 0, nil)
			require.NoError(t, err)
			revoked, _, err := CreateCodingPlanToken(uid, sub.Id, b.Id, "revoked", 0, nil)
			require.NoError(t, err)
			_, err = ArchiveCodingPlanSeat(uid, sub.Id, b.Id)
			require.NoError(t, err)
			deleted := revoked.Id + 100
			midnight := time.Date(2030, 2, 28, 16, 0, 0, 0, time.UTC).Unix()
			base := Log{UserId: uid, Group: CodingPlanLogGroup, CreatedAt: midnight - 1, Type: LogTypeConsume, CodingSubscriptionId: sub.Id, CodingTokenId: token.Id, CodingSeatId: a.Id, TokenName: "before", ModelName: "m", Quota: 20, CodingEventKind: 1}
			rows := make([]*Log, 11)
			for i := range rows {
				r := base
				r.RequestId = fmt.Sprintf("scoped-%d-%d", sub.Id, i)
				r.CodingOriginRequestId = r.RequestId
				rows[i] = &r
			}
			rows[0].PromptTokens, rows[0].CompletionTokens = 12, 5
			rows[1].Quota, rows[1].Type, rows[1].CodingEventKind = 8, LogTypeRefund, 2
			rows[2].Quota, rows[2].Other, rows[2].CodingEventKind = 2, `{"task_billing_adjustment":true}`, 2
			rows[1].CodingOriginRequestId, rows[2].CodingOriginRequestId = rows[0].RequestId, rows[0].RequestId
			rows[1].TokenName, rows[2].TokenName = "", ""
			rows[3].CreatedAt, rows[3].CodingTokenId, rows[3].TokenName, rows[3].UseTime = midnight, deleted, "gone", 2
			rows[4].CreatedAt, rows[4].CodingTokenId, rows[4].CodingSeatId, rows[4].ModelName = midnight, revoked.Id, b.Id, "other"
			rows[5].CodingSubscriptionId, rows[5].CodingSeatId, rows[5].CodingTokenId = other.Id, 0, 0
			rows[6].UserId++
			rows[7].Group = "normal"
			rows[8].CodingSubscriptionId, rows[8].CodingSeatId, rows[8].CodingTokenId = 0, 0, 0
			rows[9].CreatedAt = sub.StartTime - 1
			rows[10].CreatedAt = now.Unix() + 24*3600
			ctx := t.Context()
			previousLog, previousType := LOG_DB, common.LogDatabaseType()
			t.Cleanup(func() { LOG_DB = previousLog; common.SetLogDatabaseType(previousType); initCol() })
			if dialect == "clickhouse" {
				dsn := os.Getenv("TEST_CLICKHOUSE_DSN")
				if dsn == "" {
					t.Skip("TEST_CLICKHOUSE_DSN is not configured")
				}
				admin, err := newClickHouseLogInserter(dsn)
				require.NoError(t, err)
				name := fmt.Sprintf("coding_usage_%d", time.Now().UnixNano())
				require.NoError(t, admin.conn.Exec(ctx, "CREATE DATABASE "+name))
				t.Cleanup(func() {
					assert.NoError(t, admin.conn.Exec(context.Background(), "DROP DATABASE "+name))
					_ = admin.Close()
				})
				target, err := url.Parse(dsn)
				require.NoError(t, err)
				target.Path = "/" + name
				dsn = target.String()
				t.Setenv("LOG_SQL_DSN", dsn)
				db, kind, err := chooseDB("LOG_SQL_DSN", true)
				require.NoError(t, err)
				require.Equal(t, common.DatabaseTypeClickHouse, kind)
				LOG_DB = db
				common.SetLogDatabaseType(kind)
				initCol()
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlDB.Close() })
				// 普通视图可读但不可补列，必须同时报告 ALTER 失败和实际缺列。
				require.NoError(t, db.Exec("CREATE VIEW logs AS SELECT 1 AS id").Error)
				err = migrateClickHouseLogDB()
				require.ErrorContains(t, err, "clickhouse log column migration failed")
				assert.ErrorContains(t, err, "ADD COLUMN IF NOT EXISTS use_time_ms")
				assert.ErrorContains(t, err, "ADD COLUMN IF NOT EXISTS coding_event_kind")
				assert.ErrorContains(t, err, "missing required columns: user_id")
				require.NoError(t, db.Exec("RENAME TABLE logs TO unmigratable_logs").Error)
				// 模拟 use_time_ms 在末尾补列的历史 MergeTree，验证升级不会按位置错写。
				var oldDDL strings.Builder
				for line := range strings.SplitSeq(clickHouseLogCreateTableSQL(0), "\n") {
					if strings.HasPrefix(strings.TrimSpace(line), "coding_") || strings.Contains(line, "use_time_ms") {
						continue
					}
					oldDDL.WriteString(line + "\n")
				}
				require.NoError(t, db.Exec(oldDDL.String()).Error)
				require.NoError(t, db.Exec("ALTER TABLE logs ADD COLUMN use_time_ms Int32 DEFAULT 0").Error)
				require.NoError(t, db.Exec("INSERT INTO logs (request_id, created_at, use_time_ms, other) VALUES ('old', ?, 222, 'previous')", midnight).Error)
				t.Run("non-master-before-upgrade", func(t *testing.T) {
					previousMaster := common.IsMasterNode
					common.IsMasterNode = false
					t.Cleanup(func() { common.IsMasterNode, LOG_DB = previousMaster, db })
					require.ErrorContains(t, InitLogDB(), "coding_subscription_id")
					conn, err := LOG_DB.DB()
					require.NoError(t, err)
					require.NoError(t, conn.Close())
				})
				require.NoError(t, migrateClickHouseLogDB())
				require.NoError(t, migrateClickHouseLogDB())
				var kept int64
				require.NoError(t, db.Raw("SELECT count(*) FROM logs FINAL WHERE request_id = 'old' AND use_time_ms = 222 AND other = 'previous' AND coding_subscription_id = 0 AND coding_event_kind = 0").Scan(&kept).Error)
				require.EqualValues(t, 1, kept)
				writer, err := newClickHouseLogInserter(dsn)
				require.NoError(t, err)
				defer writer.Close()
				require.NoError(t, writer.Insert(ctx, append(rows, rows[0])))
				var written Log
				require.NoError(t, db.Raw("SELECT coding_event_kind, coding_origin_request_id FROM logs FINAL WHERE request_id = ?", rows[0].RequestId).Scan(&written).Error)
				assert.Equal(t, rows[0].CodingOriginRequestId, written.CodingOriginRequestId)
				assert.Equal(t, 1, written.CodingEventKind)
			} else {
				dsn, path := createCodingMigrationDSN(t, dialect)
				t.Setenv("LOG_SQL_DSN", dsn)
				if path != "" {
					prev := common.SQLitePath
					common.SQLitePath = path
					t.Cleanup(func() { common.SQLitePath = prev })
				}
				db, kind, err := chooseDB("LOG_SQL_DSN", true)
				require.NoError(t, err)
				LOG_DB = db
				common.SetLogDatabaseType(kind)
				initCol()
				sqlDB, err := db.DB()
				require.NoError(t, err)
				t.Cleanup(func() { _ = sqlDB.Close() })
				require.NoError(t, db.AutoMigrate(&Log{}))
				require.NoError(t, db.Create(rows).Error)
			}
			p := CodingPlanUsageParams{Range: "cycle", TzOffsetMinutes: 480}
			usage, err := GetCodingPlanScopedUsage(ctx, &sub, p)
			require.NoError(t, err)
			assert.Equal(t, CodingPlanUsageSummary{Requests: 3, PromptTokens: 12, CompletionTokens: 5, Consumed: 54}, usage.Summary)
			assert.Equal(t, sub.StartTime, usage.StartTime)
			assert.Equal(t, midnight+86400, usage.EndTime)
			assert.Equal(t, sub.EndTime, usage.Cycle.EndTime)
			require.Len(t, usage.Series, 3)
			assert.Zero(t, usage.Series[0].Consumed)
			assert.Equal(t, "2030-02-28", usage.Series[1].Date)
			assert.EqualValues(t, 14, usage.Series[1].Consumed)
			assert.Equal(t, "2030-03-01", usage.Series[2].Date)
			assert.EqualValues(t, 40, usage.Series[2].Consumed)
			require.Len(t, usage.Models, 2)
			assert.EqualValues(t, 34, usage.Models[0].Consumed)
			require.Len(t, usage.Seats, 2)
			assert.Equal(t, "Desk", usage.Seats[0].SeatName)
			assert.EqualValues(t, 34, usage.Seats[0].Consumed)
			assert.EqualValues(t, 111, usage.Seats[0].BudgetQuota)
			assert.EqualValues(t, 34, usage.Seats[0].CycleConsumed)
			require.Len(t, usage.Options.Seats, 3)
			assert.Equal(t, CodingSeatKindLegacy, usage.Options.Seats[2].Kind)
			assert.Equal(t, "archived", usage.Options.Seats[1].Status)
			require.Len(t, usage.Options.Tokens, 3)
			require.Len(t, usage.Tokens, 3)
			assert.Equal(t, "revoked", usage.Tokens[0].Status)
			assert.Equal(t, "gone", usage.Tokens[1].TokenName)
			assert.Equal(t, "revoked", usage.Tokens[1].Status)
			assert.Equal(t, "new name", usage.Tokens[2].TokenName)
			assert.Equal(t, token.TokenPrefix, usage.Tokens[2].TokenPrefix)
			assert.Equal(t, "active", usage.Tokens[2].Status)
			require.Len(t, usage.Recent, 3)
			assert.EqualValues(t, 22, usage.Recent[2].GrossConsumed)
			assert.EqualValues(t, 14, usage.Recent[2].Consumed)
			assert.Equal(t, "before", usage.Recent[2].TokenName)
			assert.True(t, usage.Recent[2].HasAdjustment)
			assert.False(t, usage.Recent[0].HasAdjustment)
			assert.Equal(t, CodingPlanUsageCoverage{AttributionEpoch: epoch, UnattributedRequests: 1, UnattributedConsumed: 20}, usage.Coverage)
			assert.EqualValues(t, 51, usage.Budget.CycleConsumed)
			assert.EqualValues(t, 10, usage.Budget.DaysTotal)
			assert.EqualValues(t, 3, usage.Budget.DaysElapsed)
			assert.EqualValues(t, 17, usage.Budget.DailyAvg)
			assert.EqualValues(t, 4, usage.Budget.EstimatedDaysLeft)
			assert.EqualValues(t, 13, usage.Budget.PaceDiff)
			list, err := ListCodingPlanSeats(uid, sub.Id)
			require.NoError(t, err)
			assert.EqualValues(t, 34, list.Seats[0].UsedQuota)
			assert.EqualValues(t, 20, list.Seats[1].UsedQuota)
			var got []int
			cursor := "bad:cursor"
			for i := range 3 {
				page, err := ListCodingPlanScopedUsageLogs(ctx, &sub, p, 1, cursor)
				require.NoError(t, err)
				require.Len(t, page.Rows, 1)
				got = append(got, page.Rows[0].TokenId)
				if page.Rows[0].TokenId == deleted {
					assert.EqualValues(t, 2000, page.Rows[0].UseTimeMs)
				}
				assert.Equal(t, usage.Recent[i], page.Rows[0])
				if i < 2 {
					assert.Equal(t, fmt.Sprintf("%d:%s", midnight, rows[4-i].RequestId), page.NextCursor)
				}
				cursor = page.NextCursor
				assert.Equal(t, i == 2, cursor == "")
			}
			assert.Equal(t, []int{revoked.Id, deleted, token.Id}, got)
			for _, bad := range []string{"1:", "+1:a", "1:+a", "1:a:b", "0:a", "1:" + strings.Repeat("x", 129)} {
				page, err := ListCodingPlanScopedUsageLogs(ctx, &sub, p, 1, bad)
				require.NoError(t, err)
				assert.Equal(t, usage.Recent[:1], page.Rows, bad)
			}
			for _, tc := range []struct {
				filter   CodingPlanUsageFilters
				consumed int64
			}{
				{CodingPlanUsageFilters{SeatId: a.Id}, 34}, {CodingPlanUsageFilters{Model: "other"}, 20}, {CodingPlanUsageFilters{TokenId: token.Id}, 14},
				{CodingPlanUsageFilters{TokenId: deleted, SeatId: a.Id, Model: "m"}, 20}, {CodingPlanUsageFilters{SeatId: b.Id, Model: "m"}, 0},
			} {
				p.Filters = tc.filter
				filtered, err := GetCodingPlanScopedUsage(ctx, &sub, p)
				require.NoError(t, err)
				assert.Equal(t, tc.consumed, filtered.Summary.Consumed)
				assert.Equal(t, usage.Budget, filtered.Budget)
				if tc.filter.TokenId > 0 {
					require.Len(t, filtered.Tokens, 1)
					assert.Equal(t, tc.filter.TokenId, filtered.Tokens[0].TokenId)
				}
			}
			p = CodingPlanUsageParams{Range: "7d", TzOffsetMinutes: 480}
			personal, err := GetCodingPlanScopedUsage(ctx, &other, p)
			require.NoError(t, err)
			assert.EqualValues(t, 20, personal.Summary.Consumed)
			assert.Empty(t, personal.Seats)
			require.NoError(t, DB.Model(&sub).Update("status", "expired").Error)
			personal, err = GetCodingPlanScopedUsage(ctx, &other, p)
			require.NoError(t, err)
			assert.EqualValues(t, 20, personal.Summary.Consumed)
			assert.Equal(t, usage.Coverage, personal.Coverage)
			newCodingPlanTestSubscription(t, uid, map[string]any{"start_time": epoch})
			after, err := GetCodingPlanScopedUsage(ctx, &other, p)
			require.NoError(t, err)
			assert.Equal(t, personal.Summary, after.Summary)
			assert.Equal(t, personal.Coverage, after.Coverage)
			expired, err := GetCodingPlanScopedUsage(ctx, &sub, p)
			require.NoError(t, err)
			assert.EqualValues(t, 74, expired.Summary.Consumed)
		})
	}
}

func TestCodingPlanScopedUsageAttributionEpoch(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			truncateTables(t)
			db := openCodingPlanMatrixDB(t, dialect)
			migrateCodingPlanMatrixTables(t, db)
			const uid = 689
			now := time.Date(2030, 3, 1, 9, 0, 0, 0, time.UTC)
			fixCodingPlanUsageNow(t, now)
			epoch := now.Unix() - 100
			start := epoch - 100
			sub := newCodingPlanTestSubscription(t, uid, map[string]any{"start_time": start, "end_time": epoch + 100})
			other := newCodingPlanTestSubscription(t, uid, map[string]any{"start_time": epoch})
			var rows []Log
			for i, at := range []int64{start - 1, start, epoch - 1, epoch, epoch + 1, epoch + 2} {
				rows = append(rows, Log{UserId: uid, Group: CodingPlanLogGroup, Type: LogTypeConsume, CreatedAt: at,
					ModelName: "m", Quota: 10, RequestId: fmt.Sprintf("legacy-%d", i)})
			}
			rows[3].ModelName = "other"
			rows[4].Other, rows[4].Quota = `{"task_billing_adjustment":true}`, 3
			rows[5].Type, rows[5].Quota = LogTypeRefund, 8
			require.NoError(t, LOG_DB.Create(&rows).Error)
			p := CodingPlanUsageParams{Range: "7d"}
			usage, err := GetCodingPlanScopedUsage(t.Context(), &sub, p)
			require.NoError(t, err)
			assert.Zero(t, usage.Summary)
			assert.Equal(t, CodingPlanUsageCoverage{UnattributedRequests: 4, UnattributedConsumed: 35}, usage.Coverage)

			require.NoError(t, EnsureCodingPlanLogAttributionEpoch())
			assert.Positive(t, CodingPlanLogAttributionEpoch())
			require.NoError(t, SetOptionRaw(codingPlanLogAttributionEpochKey, strconv.FormatInt(epoch, 10)))
			require.NoError(t, EnsureCodingPlanLogAttributionEpoch())
			require.Equal(t, epoch, CodingPlanLogAttributionEpoch())
			usage, err = GetCodingPlanScopedUsage(t.Context(), &sub, p)
			require.NoError(t, err)
			assert.EqualValues(t, 20, usage.Summary.Consumed)
			require.Len(t, usage.Recent, 2)
			assert.Equal(t, CodingPlanUsageCoverage{LegacyFallback: true, AttributionEpoch: epoch, UnattributedRequests: 2, UnattributedConsumed: 15}, usage.Coverage)
			assert.Equal(t, epoch-1, usage.Recent[0].CreatedAt)
			assert.Equal(t, start, usage.Recent[1].CreatedAt)
			late, err := GetCodingPlanScopedUsage(t.Context(), &other, p)
			require.NoError(t, err)
			assert.Zero(t, late.Summary)
			assert.False(t, late.Coverage.LegacyFallback)
			assert.EqualValues(t, 35, late.Coverage.UnattributedConsumed)

			p.Filters.Model = "m"
			sub.EndTime = epoch - 1
			require.NoError(t, DB.Model(&sub).Update("end_time", sub.EndTime).Error)
			usage, err = GetCodingPlanScopedUsage(t.Context(), &sub, p)
			require.NoError(t, err)
			assert.EqualValues(t, 10, usage.Summary.Consumed)
			assert.Equal(t, CodingPlanUsageCoverage{LegacyFallback: true, AttributionEpoch: epoch, UnattributedRequests: 2, UnattributedConsumed: 15}, usage.Coverage)
			p.Filters.SeatId, p.Filters.TokenId = 1, 2
			empty, err := GetCodingPlanScopedUsage(t.Context(), &sub, p)
			require.NoError(t, err)
			assert.Zero(t, empty.Summary)
			assert.Equal(t, CodingPlanUsageCoverage{LegacyFallback: true, AttributionEpoch: epoch}, empty.Coverage)
			for _, value := range []string{"0", "-1", "not-a-time", "99999999999999999999999"} {
				require.NoError(t, SetOptionRaw(codingPlanLogAttributionEpochKey, value))
				assert.Zero(t, CodingPlanLogAttributionEpoch())
			}
		})
	}
}

func TestCodingPlanScopedUsageNetByOrigin(t *testing.T) {
	truncateTables(t)
	now := time.Date(2030, 3, 1, 9, 0, 0, 0, time.UTC)
	fixCodingPlanUsageNow(t, now)
	midnight := now.Truncate(24 * time.Hour).Unix()
	sub := newCodingPlanTestSubscription(t, 690, map[string]any{"start_time": midnight, "end_time": midnight + 86400})
	var rows []Log
	for i, origin := range []string{"extra", "partial", "full", "yesterday"} {
		original := Log{UserId: sub.UserId, CodingSubscriptionId: sub.Id, Group: CodingPlanLogGroup, Type: LogTypeConsume,
			CreatedAt: midnight + 1, Quota: 100, RequestId: origin, CodingOriginRequestId: origin, PromptTokens: 4, CompletionTokens: 2, UseTimeMs: 230}
		if i == 3 {
			original.CreatedAt = midnight - 1
		}
		change := original
		change.CreatedAt = midnight + int64(i) + 2
		change.RequestId += "-adjust"
		change.Quota = []int{20, 80, 100, 50}[i]
		if i == 0 {
			change.Other = `{"task_billing_adjustment":true}`
			change.PromptTokens, change.CompletionTokens = 1, 1
		} else {
			change.Type = LogTypeRefund
			change.UseTimeMs = 999
		}
		rows = append(rows, original, change)
	}
	require.NoError(t, DB.Create(&rows).Error)
	for _, tc := range []struct {
		period            string
		first, gross, net int64
	}{
		{"7d", midnight - 1, 100, 50}, {"cycle", midnight + 5, 0, -50},
	} {
		p := CodingPlanUsageParams{Range: tc.period}
		usage, err := GetCodingPlanScopedUsage(t.Context(), &sub, p)
		require.NoError(t, err)
		require.Len(t, usage.Recent, 4)
		assert.Equal(t, tc.first, usage.Recent[0].CreatedAt)
		assert.EqualValues(t, 5, usage.Recent[3].PromptTokens)
		assert.EqualValues(t, 3, usage.Recent[3].CompletionTokens)
		assert.EqualValues(t, 230, usage.Recent[2].UseTimeMs)
		var sum int64
		cursor := ""
		for i, row := range usage.Recent {
			page, err := ListCodingPlanScopedUsageLogs(t.Context(), &sub, p, 1, cursor)
			require.NoError(t, err)
			require.Len(t, page.Rows, 1)
			assert.Equal(t, row, page.Rows[0])
			assert.True(t, row.HasAdjustment)
			assert.Equal(t, []int64{tc.gross, 100, 100, 120}[i], row.GrossConsumed)
			assert.Equal(t, []int64{tc.net, 0, 20, 120}[i], row.Consumed)
			sum += row.Consumed
			cursor = page.NextCursor
			if i == 0 {
				assert.Equal(t, fmt.Sprintf("%d:yesterday", midnight+5), cursor)
			}
		}
		assert.Empty(t, cursor)
		assert.Equal(t, usage.Summary.Consumed, sum)
	}
}

func TestCodingPlanLongCycleAndOptions(t *testing.T) {
	for _, days := range []int{32, 90} {
		t.Run(strconv.Itoa(days), func(t *testing.T) {
			truncateTables(t)
			now := time.Date(2030, 3, 1, 11, 45, 0, 0, time.UTC)
			fixCodingPlanUsageNow(t, now)
			sub := newCodingPlanTestSubscription(t, 658, map[string]any{"coding_team_seats": 2, "start_time": now.AddDate(0, 0, -days).Unix(), "end_time": now.AddDate(0, 0, 5).Unix()})
			seat, err := CreateCodingPlanSeat(658, sub.Id, CodingPlanSeatCreate{Name: "a", Kind: "project"})
			require.NoError(t, err)
			second, err := CreateCodingPlanSeat(658, sub.Id, CodingPlanSeatCreate{Name: "b", Kind: "service"})
			require.NoError(t, err)
			token, _, err := CreateCodingPlanToken(658, sub.Id, seat.Id, "a", 0, nil)
			require.NoError(t, err)
			other, _, err := CreateCodingPlanToken(658, sub.Id, second.Id, "b", 0, nil)
			require.NoError(t, err)
			_, err = ArchiveCodingPlanSeat(658, sub.Id, second.Id)
			require.NoError(t, err)
			base := Log{UserId: 658, Group: CodingPlanLogGroup, CodingSubscriptionId: sub.Id, CodingSeatId: seat.Id, CodingTokenId: token.Id, Type: LogTypeConsume, CreatedAt: now.Unix() - 5, ModelName: "m", Quota: 1}
			for i := range 12 {
				r := base
				r.ModelName = fmt.Sprintf("z%02d", i)
				r.CodingTokenId = other.Id
				r.CodingSeatId = second.Id
				r.RequestId = r.ModelName
				require.NoError(t, DB.Create(&r).Error)
			}
			r := base
			r.CreatedAt = sub.StartTime + 5
			r.Type = LogTypeRefund
			r.Quota = 3
			r.RequestId = "early"
			require.NoError(t, DB.Create(&r).Error)
			var prev int64 = -3
			for _, total := range []int64{79, 80, 95, 100, 105, 70} {
				r := base
				r.RequestId = strconv.FormatInt(total, 10)
				r.Quota = int(total - prev)
				if r.Quota < 0 {
					r.Type = LogTypeRefund
					r.Quota = -r.Quota
				}
				prev = total
				require.NoError(t, DB.Create(&r).Error)
				for _, period := range []string{"cycle", "7d", "14d", "30d"} {
					p := CodingPlanUsageParams{Range: period, TzOffsetMinutes: 480, Filters: CodingPlanUsageFilters{SeatId: seat.Id, TokenId: token.Id, Model: "m"}}
					usage, err := GetCodingPlanScopedUsage(t.Context(), &sub, p)
					require.NoError(t, err)
					require.Len(t, usage.Seats, 1)
					assert.Equal(t, total, usage.Seats[0].CycleConsumed)
					if period == "cycle" {
						assert.EqualValues(t, -3, usage.SeriesBaselineConsumed)
						assert.Equal(t, total, usage.Seats[0].Consumed)
					} else {
						assert.Zero(t, usage.SeriesBaselineConsumed)
						assert.Equal(t, total+3, usage.Seats[0].Consumed)
					}
					sum := usage.SeriesBaselineConsumed
					for _, d := range usage.Series {
						sum += d.Consumed
					}
					assert.Equal(t, usage.Summary.Consumed, sum)
					assert.False(t, usage.Budget.GateAvailable)
					require.Len(t, usage.Options.Models, 13)
					assert.Equal(t, "z11", usage.Options.Models[12])
					require.Len(t, usage.Options.Tokens, 2)
					assert.Equal(t, other.Id, usage.Options.Tokens[1].TokenId)
					assert.Equal(t, "revoked", usage.Options.Tokens[1].Status)
					require.Len(t, usage.Options.Seats, 3)
					assert.Equal(t, CodingSeatKindLegacy, usage.Options.Seats[2].Kind)
					assert.Equal(t, "archived", usage.Options.Seats[1].Status)
				}
			}
		})
	}
}
