package controller

import (
	"fmt"
	"net/http/httptest"
	"os"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestSystemTaskLogCleanupPreviewAndConfirm(t *testing.T) {
	for _, confirmed := range []bool{false, true} {
		t.Run(fmt.Sprint(confirmed), func(t *testing.T) {
			db, _ := newAuditTestDatabase(t, "sqlite", "")
			useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.SystemTask{}, &model.TaskBillingLogOutbox{}))
			now := time.Now()
			target, _, err := service.BillingPeriodBounds(service.CurrentBillingPeriod(now))
			require.NoError(t, err)
			for _, at := range []int64{target - 2, target - 1, target} {
				require.NoError(t, db.Create(&model.Log{Type: model.LogTypeError, CreatedAt: at}).Error)
			}
			call := func(method, q string) map[string]any {
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				route := "/api/system-task/log-cleanup"
				handler := CreateLogCleanupSystemTask
				if method == "GET" {
					route += "/estimate"
					handler = EstimateLogCleanupSystemTask
				}
				c.Request = httptest.NewRequest(method, route, nil)
				c.Request.URL.RawQuery = q
				handler(c)
				require.Equal(t, 200, rec.Code)
				var result map[string]any
				require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
				return result
			}
			for _, raw := range []string{"", "target_timestamp=x", "target_timestamp=0", "target_timestamp=-2", "target_timestamp=9999999999999999999999", fmt.Sprint("target_timestamp=", now.Unix()+3600), fmt.Sprint("target_timestamp=", now.Unix()*1000)} {
				for _, method := range []string{"POST", "GET"} {
					assert.Equal(t, false, call(method, raw)["success"], raw)
				}
			}
			t.Setenv("LOG_CLEANUP_CONFIRM_THRESHOLD", "1")
			query := fmt.Sprintf("target_timestamp=%d", target)
			for _, suffix := range []string{"&dry_run", "&dry_run=", "&dry_run=1", "&dry_run=0", "&dry_run=true", "&dry_run=garbage", "&dry_run=0&dry_run=1", "&confirm=maybe", "&extra=1", "&bad=%zz", "&confirm=0&confirm=1", "&" + query} {
				for _, method := range []string{"GET", "POST"} {
					require.Equal(t, false, call(method, query+suffix)["success"], suffix)
				}
			}
			for _, raw := range []string{"%2B1", "+1", "%ZZ", "1%00"} {
				require.Equal(t, false, call("GET", "target_timestamp="+raw)["success"])
			}
			require.Equal(t, false, call("GET", query+"&confirm=true")["success"])
			result := call("GET", query)
			require.Equal(t, true, result["success"])
			assert.Equal(t, map[string]any{"estimated_rows": float64(2), "confirm_required": true, "threshold": float64(1)}, result["data"])
			result = call("POST", query)
			require.Equal(t, false, result["success"])
			assert.Contains(t, result["message"], "2 log entries")
			var n int64
			require.NoError(t, db.Model(&model.SystemTask{}).Count(&n).Error)
			assert.Zero(t, n)
			require.NoError(t, db.Model(&model.Log{}).Count(&n).Error)
			assert.EqualValues(t, 3, n)
			if confirmed {
				query += "&confirm=true"
			} else {
				t.Setenv("LOG_CLEANUP_CONFIRM_THRESHOLD", "2")
			}
			require.Equal(t, true, call("POST", query)["success"])
			require.NoError(t, db.Model(&model.SystemTask{}).Count(&n).Error)
			assert.EqualValues(t, 1, n)
		})
	}
}

func TestLogCleanupBillingDatabaseMatrix(t *testing.T) {
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite}, {"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL}, {"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env + " is not configured")
			}
			db, _ := newAuditTestDatabase(t, tc.kind, dsn)
			useLogExportDatabases(t, db, db, tc.typ, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.SystemTask{}, &model.TaskBillingLogOutbox{}, &model.Log{}, &model.BillingCompletionReceipt{}, &model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}))
			target, _, err := service.BillingPeriodBounds(service.CurrentBillingPeriod(time.Now()))
			require.NoError(t, err)
			period := service.CurrentBillingPeriod(time.Unix(target-1, 0))
			require.NoError(t, db.Create(&model.Log{UserId: 1, CreatedAt: target - 1, Type: model.LogTypeConsume, RequestId: "live", Quota: 50}).Error)
			head := model.BillingStatement{Period: period, UserId: 1, Status: model.BillingStatusBuilding, TotalQuota: 999}
			require.NoError(t, db.Create(&head).Error)
			require.NoError(t, db.Create(&model.BillingStatementLine{StatementId: head.Id, RequestId: "partial"}).Error)
			intent := model.TaskBillingLogOutbox{EventKey: "pending", CreatedAt: target + 1, Payload: model.LongText(fmt.Sprintf(`{"delta":{"created_at":%d}}`, target-1))}
			require.NoError(t, db.Create(&intent).Error)
			_, err = service.StartLogCleanupTask(target)
			require.ErrorContains(t, err, "1 undelivered")
			require.NoError(t, db.Model(&intent).Update("delivered_at", target).Error)
			_, err = service.StartLogCleanupTask(target)
			require.ErrorContains(t, err, period)
			issued, created, err := service.BuildBillingStatement(t.Context(), period, 1, "viewer", service.CurrentBillingSnapshot())
			require.NoError(t, err)
			require.True(t, created)
			assert.Equal(t, head.Id, issued.Id)
			stored, err := model.GetBillingStatement(period, 1)
			require.NoError(t, err)
			require.True(t, stored.IsIssued())
			assert.EqualValues(t, 50, stored.TotalQuota)
			lines, err := model.ListBillingStatementLines(head.Id, model.BillingLineFilter{}, 0, 5)
			require.NoError(t, err)
			require.Len(t, lines, 1)
			assert.Equal(t, "live", lines[0].RequestId)
			first, err := service.StartLogCleanupTask(target)
			require.NoError(t, err)
			require.Equal(t, model.SystemTaskStatusPending, first.Status)
			require.NoError(t, db.Model(first).Updates(map[string]any{"status": model.SystemTaskStatusFailed, "active_key": nil}).Error)
			purged, err := service.PurgeBillingBefore(t.Context(), service.CurrentBillingPeriod(time.Now()))
			require.NoError(t, err)
			require.Equal(t, 1, purged.Statements)
			var proof model.BillingCompletionReceipt
			require.NoError(t, db.First(&proof).Error)
			assert.Equal(t, head.Id, proof.StatementId)
			assert.Equal(t, period, proof.Period)
			assert.Equal(t, 1, proof.UserId)
			assert.EqualValues(t, 50, proof.TotalQuota)
			assert.Equal(t, model.BillingStatusIssued, proof.Status)
			require.Positive(t, proof.RetiredAt)
			proof.Id = 0
			require.Error(t, db.Create(&proof).Error)
			_, _, err = service.BuildBillingStatement(t.Context(), period, 1, "viewer", service.CurrentBillingSnapshot())
			require.ErrorIs(t, err, model.ErrBillingStatementRetired)
			task, err := service.StartLogCleanupTask(target)
			require.NoError(t, err)
			assert.Equal(t, model.SystemTaskStatusPending, task.Status)
			assert.NotEqual(t, first.TaskID, task.TaskID)
		})
	}
}

func TestBillingRejectsIncompleteIssuedMatrix(t *testing.T) {
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite}, {"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL}, {"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env)
			}
			db, _ := newAuditTestDatabase(t, tc.kind, dsn)
			useLogExportDatabases(t, db, db, tc.typ, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.SystemTask{}, &model.TaskBillingLogOutbox{}, &model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}, &model.BillingCompletionReceipt{}))
			start, end, err := service.BillingPeriodBounds("2025-10")
			require.NoError(t, err)
			h := model.BillingStatement{Period: "2025-10", UserId: 5, Status: model.BillingStatusIssued, PeriodStart: start, PeriodEnd: end}
			require.NoError(t, db.Create(&h).Error)
			require.NoError(t, db.Create(&model.Log{UserId: 5, Type: model.LogTypeConsume, Quota: 17, CreatedAt: start}).Error)
			reject := func() {
				t.Helper()
				_, err := service.StartLogCleanupTask(end)
				require.ErrorContains(t, err, "incomplete")
				_, err = service.PurgeBillingBefore(t.Context(), "2025-11")
				require.ErrorContains(t, err, "incomplete")
				var count int64
				require.NoError(t, db.Model(&model.BillingCompletionReceipt{}).Count(&count).Error)
				require.Zero(t, count)
				require.NoError(t, db.Model(&model.BillingStatement{}).Count(&count).Error)
				require.EqualValues(t, 1, count)
			}
			reject()
			require.NoError(t, db.Create(&model.BillingStatementLine{StatementId: h.Id, UserId: 5, Type: model.LogTypeConsume, Quota: 17, CreatedAt: start}).Error)
			reject()
			require.NoError(t, db.Model(&h).Updates(map[string]any{"status": "paid", "requests": 1, "errors": 1, "total_quota": 17}).Error)
			reject()
			require.NoError(t, db.Model(&h).Updates(map[string]any{"errors": 0, "total_quota": 16}).Error)
			reject()
			require.NoError(t, db.Model(&h).Update("total_quota", 17).Error)
			_, err = service.PurgeBillingBefore(t.Context(), "2025-11")
			require.NoError(t, err)
			_, err = service.StartLogCleanupTask(end)
			require.NoError(t, err)
		})
	}
}

func TestBillingLegacyIssuedIntegrityMatrix(t *testing.T) {
	for _, tc := range []struct {
		kind, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite}, {"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL}, {"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		t.Run(tc.kind, func(t *testing.T) {
			dsn := os.Getenv(tc.env)
			if tc.env != "" && dsn == "" {
				t.Skip(tc.env)
			}
			db, _ := newAuditTestDatabase(t, tc.kind, dsn)
			useLogExportDatabases(t, db, db, tc.typ, tc.typ)
			require.NoError(t, db.AutoMigrate(&model.Log{}, &model.SystemTask{}, &model.TaskBillingLogOutbox{}, &model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}, &model.BillingCompletionReceipt{}))
			start, end, err := service.BillingPeriodBounds("2025-09")
			require.NoError(t, err)
			head := model.BillingStatement{Period: "2025-09", UserId: 4, Status: model.BillingStatusPaid, Requests: 2, Errors: 1, Refunds: 1, TotalQuota: 6, PeriodStart: start, PeriodEnd: end}
			require.NoError(t, db.Create(&head).Error)
			require.NoError(t, db.Create(&model.Log{UserId: 4, Type: model.LogTypeConsume, Quota: 10, CreatedAt: start}).Error)
			require.NoError(t, db.Create(&[]model.BillingStatementLine{{UserId: 4, StatementId: head.Id, Type: model.LogTypeConsume, Quota: 10, CreatedAt: start}, {UserId: 4, StatementId: head.Id, Type: model.LogTypeError, CreatedAt: start}, {UserId: 4, StatementId: head.Id, Type: model.LogTypeRefund, Quota: 4, CreatedAt: start}}).Error)
			_, err = service.StartLogCleanupTask(end)
			require.ErrorContains(t, err, "incomplete")
			_, err = service.PurgeBillingBefore(t.Context(), "2025-10")
			require.ErrorContains(t, err, "incomplete")
			require.NoError(t, db.Model(&model.BillingStatementLine{}).Where("statement_id = ? AND type = ?", head.Id, model.LogTypeRefund).Update("quota", -4).Error)
			_, err = service.PurgeBillingBefore(t.Context(), "2025-10")
			require.NoError(t, err)
			_, err = service.StartLogCleanupTask(end)
			require.NoError(t, err)
		})
	}
}
