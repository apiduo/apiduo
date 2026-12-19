package model

import (
	"context"
	"fmt"
	"net/url"
	"os"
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
			other := newCodingPlanTestSubscription(t, uid, nil)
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
			require.Len(t, usage.Tokens, 3)
			assert.Equal(t, "revoked", usage.Tokens[0].Status)
			assert.Equal(t, "gone", usage.Tokens[1].TokenName)
			assert.Equal(t, "revoked", usage.Tokens[1].Status)
			assert.Equal(t, "new name", usage.Tokens[2].TokenName)
			assert.Equal(t, token.TokenPrefix, usage.Tokens[2].TokenPrefix)
			assert.Equal(t, "active", usage.Tokens[2].Status)
			assert.Len(t, usage.Recent, 3)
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
				cursor = page.NextCursor
				assert.Equal(t, i == 2, cursor == "")
			}
			assert.ElementsMatch(t, []int{deleted, revoked.Id, token.Id}, got)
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
			assert.EqualValues(t, 40, personal.Summary.Consumed)
			expired, err := GetCodingPlanScopedUsage(ctx, &sub, p)
			require.NoError(t, err)
			assert.EqualValues(t, 74, expired.Summary.Consumed)
		})
	}
}
