package model_test

import (
	"context"
	"fmt"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestBillingIncompleteInFlight(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	old, logs := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = db, db
	t.Cleanup(func() { model.DB, model.LOG_DB = old, logs; sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&model.TaskBillingLogOutbox{}, &model.Log{}, &model.BillingStatement{}))
	start, end, err := service.BillingPeriodBounds("2025-11")
	require.NoError(t, err)
	// 用未提交的主库事务固定月末事件，超时必须发生在查询 outbox 之前。
	tx := db.Begin()
	require.NoError(t, tx.Error)
	defer tx.Rollback()
	release := model.BeginTaskBillingLogProducerForTest(end - 1)
	defer func() {
		if release != nil {
			release()
		}
	}()
	require.NoError(t, tx.Create(&model.TaskBillingLogOutbox{EventKey: "in-flight", Payload: model.LongText(fmt.Sprintf(`{"delta":{"created_at":%d}}`, end-1))}).Error)
	require.Zero(t, model.CountInFlightTaskBillingLogs(end, end+1))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Millisecond)
	defer cancel()
	_, err = service.RunBillingIssueForPeriod(ctx, "2025-11")
	require.ErrorContains(t, err, "producers still in flight")
	_, err = service.StartLogCleanupTask(end)
	require.ErrorContains(t, err, "to commit")
	var count int64
	require.NoError(t, tx.Model(&model.BillingStatement{}).Count(&count).Error)
	require.Zero(t, count)
	done := make(chan error, 1)
	go func() { _, err := service.RunBillingIssueForPeriod(t.Context(), "2025-11"); done <- err }()
	require.EqualValues(t, 1, model.CountInFlightTaskBillingLogs(start, end))
	require.NoError(t, tx.Rollback().Error)
	release()
	release = nil
	require.NoError(t, <-done)
}

func TestTokenAuthPendingDuringCacheRepair(t *testing.T) {
	model.TokenTestDB(t, "sqlite")
	require.NoError(t, i18n.Init())
	require.NoError(t, model.DB.AutoMigrate(&model.User{}, &model.Token{}))
	common.BatchUpdateEnabled = true
	const balance = 20000000
	require.Greater(t, float64(balance), operation_setting.GetQuotaSetting().TrustQuotaUSD*common.QuotaPerUnit)
	user := model.User{Username: "wallet", Status: common.UserStatusEnabled, Quota: balance, Group: "default"}
	require.NoError(t, model.DB.Create(&user).Error)
	token := model.Token{UserId: user.Id, Key: "quotaAuthExample", Status: common.TokenStatusEnabled, ExpiredTime: -1, RemainQuota: balance}
	require.NoError(t, model.DB.Create(&token).Error)
	router := gin.New()
	router.GET("/v1/models", middleware.TokenAuth(), func(c *gin.Context) {
		c.String(200, "%d", c.GetInt("token_quota"))
	})
	request := func() *httptest.ResponseRecorder {
		r := httptest.NewRequest("GET", "/v1/models", nil)
		r.Header.Set("Authorization", "Bearer sk-"+token.Key)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, r)
		return rec
	}
	first := request()
	require.Equal(t, 200, first.Code, first.Body.String())
	require.Equal(t, fmt.Sprint(balance), first.Body.String())
	ok, err := model.TryReserveTokenQuota(token.Id, token.Key, balance, false)
	require.NoError(t, err)
	require.True(t, ok)
	token.Name = "renamed"
	require.NoError(t, token.Update())
	entered, resume, second := make(chan struct{}), make(chan struct{}), make(chan struct{}, 1)
	var repairing atomic.Bool
	require.NoError(t, model.DB.Callback().Query().After("gorm:query").Register("pause_token_repair", func(tx *gorm.DB) {
		if tx.Statement.Table != "tokens" {
			return
		}
		if _, inTx := tx.Statement.ConnPool.(gorm.TxCommitter); inTx && repairing.CompareAndSwap(false, true) {
			close(entered)
			<-resume
		} else if !inTx && repairing.Load() {
			select {
			case second <- struct{}{}:
			default:
			}
		}
	}))
	defer model.DB.Callback().Query().Remove("pause_token_repair")
	done := make(chan error, 1)
	go func() { _, err := model.GetTokenByKey(token.Key, false); done <- err }()
	select {
	case <-entered:
	case err := <-done:
		t.Fatalf("cache repair missing: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("cache repair timeout")
	}
	response := make(chan *httptest.ResponseRecorder, 1)
	go func() { response <- request() }()
	select {
	case <-second:
	case <-time.After(3 * time.Second):
		t.Error("second authentication did not reach database")
	}
	close(resume)
	require.NoError(t, <-done)
	rec := <-response
	require.Equal(t, 401, rec.Code, rec.Body.String())
	live, err := model.GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	require.Zero(t, live.RemainQuota)
	require.Equal(t, balance, live.UsedQuota)
}

func TestBillingExportCommitRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			model.TokenTestDB(t, dialect)
			require.NoError(t, model.DB.AutoMigrate(&model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}))
			for _, applied := range []bool{true, false} {
				t.Run(fmt.Sprintf("applied=%v", applied), func(t *testing.T) {
					root := t.TempDir()
					t.Setenv(service.ExportFileDirEnv, root)
					id := 7
					if applied {
						id++
					}
					head := &model.BillingStatement{Period: "2025-10", UserId: id, Username: "archive", Requests: 1, TotalQuota: 70, TotalAmount: "1.000000", Status: model.BillingStatusIssued, QuotaPerUnit: 70, SettleRate: 1}
					require.NoError(t, model.DB.Create(head).Error)
					require.NoError(t, model.DB.Create(&model.BillingStatementLine{StatementId: head.Id, UserId: id, Type: model.LogTypeConsume, Quota: 70, CreatedAt: 1759430000, Amount: "1.000000"}).Error)
					report, err := service.LoadIssuedBillingReport(t.Context(), head, service.BillingProjectionAdmin)
					require.NoError(t, err)
					model.LoseCommitForTest(t, applied, func() {
						_, err := service.GenerateBillingExport(t.Context(), report)
						require.ErrorIs(t, err, model.ErrBillingExportCommitUnknown)
					})
					pattern := filepath.Join(root, "billing", head.Period, "*.xlsx")
					pending, err := filepath.Glob(pattern)
					require.NoError(t, err)
					require.Len(t, pending, 1)
					if applied {
						registered, err := model.GetBillingStatementExport(head.Id, string(report.Projection))
						require.NoError(t, err)
						require.Equal(t, pending[0], filepath.Join(root, registered.ObjectKey))
					}
					result, err := service.GenerateBillingExport(t.Context(), report)
					require.NoError(t, err)
					files, err := filepath.Glob(pattern)
					require.NoError(t, err)
					require.Equal(t, []string{filepath.Join(root, result.ObjectKey)}, files)
					require.Equal(t, applied, pending[0] == files[0])
					markers, err := filepath.Glob(filepath.Join(root, "billing", head.Period, "pending-*"))
					require.NoError(t, err)
					require.Empty(t, markers)
				})
			}
		})
	}
}

func TestBillingTaskCommitVisibilityMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			model.TokenTestDB(t, dialect)
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.User{}, &model.Channel{}, &model.TaskBillingLogOutbox{}, &model.BillingStatement{}, &model.SystemTask{}))
			old := common.LogConsumeEnabled
			common.LogConsumeEnabled = true
			defer func() { common.LogConsumeEnabled = old }()
			start, end, err := service.BillingPeriodBounds("2025-11")
			require.NoError(t, err)
			model.BillingTimeForTest(t, end-1)
			user := model.User{Username: "task-commit", Quota: 1000}
			require.NoError(t, db.Create(&user).Error)
			for _, op := range []string{"submission", "delta", "refund"} {
				for _, apply := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/commit=%v", op, apply), func(t *testing.T) {
						task := model.Task{UserId: user.Id, TaskID: fmt.Sprintf("%s-%t", op, apply), Quota: 40}
						if op != "submission" {
							task.PrivateData.RefundPending = op == "refund"
							task.PrivateData.FundingRefunded = op == "refund"
							require.NoError(t, db.Create(&task).Error)
						}
						model.TaskCommitWindowForTest(t, apply, func() error {
							switch op {
							case "submission":
								return task.Insert()
							case "delta":
								_, err := task.SettleQuota(t.Context(), 70)
								return err
							default:
								_, err := task.CompleteRefund(t.Context())
								return err
							}
						}, func() {
							n, err := model.CountPendingTaskBillingLogs(t.Context(), start, end)
							require.NoError(t, err)
							require.Zero(t, n, "ordinary snapshot must still miss the uncommitted intent")
							require.Positive(t, model.CountInFlightTaskBillingLogs(start, end))
							ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
							defer cancel()
							_, err = service.RunBillingIssueForPeriod(ctx, "2025-11")
							require.Error(t, err)
							var count int64
							require.NoError(t, db.Model(&model.BillingStatement{}).Count(&count).Error)
							require.Zero(t, count)
						})
						require.NoError(t, model.WaitTaskBillingLogProducersIdle(t.Context(), start, end, 3*time.Second))
						require.Zero(t, model.CountInFlightTaskBillingLogs(start, end))
						n, err := model.CountPendingTaskBillingLogs(t.Context(), start, end)
						require.NoError(t, err)
						if apply {
							require.EqualValues(t, 1, n)
							_, err = service.RunBillingIssueForPeriod(t.Context(), "2025-11")
							require.ErrorContains(t, err, "1 undelivered")
							_, err = service.StartLogCleanupTask(end)
							require.ErrorContains(t, err, "1 undelivered")
							require.NoError(t, db.Model(&model.TaskBillingLogOutbox{}).Where("task_id = ?", task.ID).Update("delivered_at", time.Now().Unix()).Error)
						} else {
							require.Zero(t, n)
						}
					})
				}
			}
		})
	}
}

func TestAuditTokenLostCommitIdentity(t *testing.T) {
	model.TokenAuditClickHouseForTest(t)
	logs := model.LOG_DB
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			model.TokenTestDB(t, dialect)
			model.LOG_DB = logs
			common.SetLogDatabaseType(common.DatabaseTypeClickHouse)
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.AuditOutbox{}))
			checkTokenAuditCommit(t)
		})
	}
}

func checkTokenAuditCommit(t *testing.T) {
	router := gin.New()
	var frozen model.AuditLog
	router.POST("/api/token/", middleware.RequestId(), func(c *gin.Context) {
		c.Set("id", 1)
		c.Set("username", "owner")
		c.Set("role", common.RoleCommonUser)
	}, middleware.TokenOperationAudit(), func(c *gin.Context) {
		value, _ := c.Get(model.TokenAuditEntryKey)
		frozen = value.(model.AuditLog)
		controller.AddToken(c)
	})
	for _, committed := range []bool{true, false} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest("POST", "/api/token/", strings.NewReader(`{"name":"commit-proof","unlimited_quota":true,"expired_time":-1}`))
		req.Header.Set("Content-Type", "application/json")
		model.LoseCommitForTest(t, committed, func() { router.ServeHTTP(rec, req) })
		var resp struct {
			Success bool
			Message string
		}
		require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &resp))
		require.Equal(t, committed, resp.Success, resp.Message)
		require.NotEmpty(t, frozen.EventId)
		var count int64
		require.NoError(t, model.DB.Model(&model.Token{}).Count(&count).Error)
		require.EqualValues(t, 1, count)
		require.NoError(t, model.FlushAuditOutbox())
		require.NoError(t, model.FlushAuditOutbox())
		entries, n, err := model.GetAuditLogs(model.AuditLogFilter{RequestId: rec.Header().Get(common.RequestIdKey)}, 0, 10, common.RoleRootUser)
		require.NoError(t, err)
		require.EqualValues(t, 1, n)
		require.Len(t, entries, 1)
		entry := entries[0]
		require.Equal(t, frozen.EventId, entry.EventId)
		require.Equal(t, frozen.CreatedAt, entry.CreatedAt)
		require.Equal(t, committed, entry.Success)
		require.Equal(t, "token.create", entry.Action)
		data, err := common.Marshal(entry.Other.Op.Params)
		require.NoError(t, err)
		if committed {
			var stored model.Token
			require.NoError(t, model.DB.First(&stored).Error)
			require.JSONEq(t, fmt.Sprintf(`{"name":"commit-proof","id":%d}`, stored.Id), string(data))
		} else {
			require.JSONEq(t, `{"name":"commit-proof"}`, string(data))
		}
	}
}

func TestBillingSessionDeferredTokenAdjustment(t *testing.T) {
	for _, actual := range []int{70, 20} {
		t.Run(fmt.Sprint(actual), func(t *testing.T) {
			model.TokenTestDB(t, "sqlite")
			common.BatchUpdateEnabled = true
			require.NoError(t, model.DB.AutoMigrate(&model.Token{}, &model.User{}))
			user := model.User{Username: "deferred", Quota: 1000, Status: common.UserStatusEnabled, Group: "default"}
			require.NoError(t, model.DB.Create(&user).Error)
			token := model.Token{Key: "deferredtest", UserId: user.Id, RemainQuota: 100, ExpiredTime: -1, Status: common.TokenStatusEnabled}
			require.NoError(t, model.DB.Create(&token).Error)
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest("POST", "/v1/chat/completions", nil)
			info := &relaycommon.RelayInfo{UserId: user.Id, TokenId: token.Id, TokenKey: token.Key, ForcePreConsume: true}
			info.UserSetting.BillingPreference = "wallet_only"
			session, apiErr := service.NewBillingSession(c, info, 40)
			require.Nil(t, apiErr)
			model.LoseCommitForTest(t, true, func() { require.ErrorContains(t, model.FlushTokenBatchForTest(token.Id), "commit uncertain") })
			require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register("deferred_offline", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			require.NoError(t, session.Settle(actual))
			require.NoError(t, session.Settle(actual))
			require.True(t, session.SettlementCommitted())
			require.NoError(t, model.DB.Callback().Query().Remove("deferred_offline"))
			model.FlushBatchForTest()
			model.FlushBatchForTest()
			var stored model.Token
			require.NoError(t, model.DB.First(&stored, token.Id).Error)
			require.Equal(t, 100-actual, stored.RemainQuota)
			require.Equal(t, actual, stored.UsedQuota)
			cached, err := model.GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			require.Equal(t, stored.RemainQuota, cached.RemainQuota)
			require.NoError(t, model.DB.First(&user, user.Id).Error)
			require.Equal(t, 1000-actual, user.Quota)
		})
	}
}

func TestBillingTaskUnresolvedCommitBlocksUntilRechecked(t *testing.T) {
	model.TokenTestDB(t, "sqlite")
	db := model.DB
	require.NoError(t, db.AutoMigrate(&model.Task{}, &model.User{}, &model.Channel{}, &model.TaskBillingLogOutbox{}, &model.BillingStatement{}, &model.SystemTask{}))
	start, end, err := service.BillingPeriodBounds("2025-11")
	require.NoError(t, err)
	model.BillingTimeForTest(t, end-1)
	old := common.LogConsumeEnabled
	common.LogConsumeEnabled = true
	defer func() { common.LogConsumeEnabled = old }()
	user := model.User{Username: "probe-unavailable", Quota: 200}
	require.NoError(t, db.Create(&user).Error)
	task := model.Task{UserId: user.Id, TaskID: "probe-unavailable", Quota: 35}
	require.NoError(t, db.Callback().Create().Before("gorm:create").Register("reject_receipt_probe", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Clauses["ON CONFLICT"]; ok && tx.Statement.Table == "task_billing_log_outbox" {
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	model.LoseCommitForTest(t, true, func() { require.ErrorIs(t, task.Insert(), context.DeadlineExceeded) })
	require.EqualValues(t, 1, model.CountInFlightTaskBillingLogs(start, end))
	require.Zero(t, model.CountInFlightTaskBillingLogs(end, end+1))
	_, err = service.RunBillingIssueForPeriod(t.Context(), "2025-11")
	require.ErrorContains(t, err, "commit still unresolved")
	_, err = service.StartLogCleanupTask(end)
	require.ErrorContains(t, err, "commit still unresolved")
	require.NoError(t, db.Callback().Create().Remove("reject_receipt_probe"))
	require.NoError(t, model.WaitTaskBillingLogProducersIdle(t.Context(), start, end, time.Second))
	require.Zero(t, model.CountInFlightTaskBillingLogs(start, end))
	n, err := model.CountPendingTaskBillingLogs(t.Context(), start, end)
	require.NoError(t, err)
	require.EqualValues(t, 1, n)
}

func TestBillingMidjourneyAtomicRefundMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, fault := range []string{"wallet-query", "token-query", "wallet-write", "token-write", "lost-commit", "lost-rollback"} {
			t.Run(dialect+"/"+fault, func(t *testing.T) {
				model.TokenTestDB(t, dialect)
				t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
				t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
				db := model.DB
				require.NoError(t, db.AutoMigrate(&model.Midjourney{}, &model.User{}, &model.Token{}, &model.Channel{}, &model.Log{}, &model.TaskBillingLogOutbox{}))
				u := model.User{Username: "mj", Quota: 900, UsedQuota: 100, AuthVersion: 1}
				require.NoError(t, db.Create(&u).Error)
				token := model.Token{UserId: u.Id, Key: "legacy-credit", RemainQuota: 900, UsedQuota: 100}
				require.NoError(t, db.Create(&token).Error)
				channel := model.Channel{Type: 1, Name: "mj", UsedQuota: 100}
				require.NoError(t, db.Create(&channel).Error)
				task := model.Midjourney{MjId: "atomic-refund", Action: "IMAGINE", Status: "RUNNING", UserId: u.Id, TokenId: token.Id, ChannelId: channel.Id, Quota: 100, Progress: "25%"}
				require.NoError(t, db.Create(&task).Error)
				from := task.Status
				task.Status, task.Progress = "FAILURE", "100%"
				stale := task
				common.BatchUpdateEnabled = strings.HasSuffix(fault, "query")
				refund := func() bool { return service.RefundMidjourneyAfterPoll(t.Context(), &task, &from, "composition failed") }
				// APIDUO:refund-replay-test:BEGIN
				loser := task
				other := "QUEUED"
				require.True(t, service.RefundMidjourneyAfterPoll(t.Context(), &loser, &other, "stale"))
				require.Equal(t, 100, loser.Quota)
				require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
				// APIDUO:refund-replay-test:END
				if strings.HasPrefix(fault, "lost") {
					model.LoseCommitForTest(t, fault == "lost-commit", func() { require.Equal(t, fault == "lost-commit", refund()) })
				} else {
					table := "users"
					if strings.HasPrefix(fault, "token") {
						table = "tokens"
					}
					fail := func(tx *gorm.DB) {
						if tx.Statement.Table == table {
							tx.AddError(context.DeadlineExceeded)
						}
					}
					if common.BatchUpdateEnabled {
						require.NoError(t, db.Callback().Query().Before("gorm:query").Register("reject_mj", fail))
						require.False(t, refund())
						require.NoError(t, db.Callback().Query().Remove("reject_mj"))
					} else {
						require.NoError(t, db.Callback().Update().After("gorm:update").Register("reject_mj", fail))
						require.False(t, refund())
						require.NoError(t, db.Callback().Update().Remove("reject_mj"))
					}
				}
				if fault != "lost-commit" {
					var row model.Midjourney
					require.NoError(t, db.First(&row, task.Id).Error)
					require.Equal(t, "25%", row.Progress)
					require.Equal(t, 100, row.Quota)
					require.NoError(t, db.First(&u, u.Id).Error)
					require.NoError(t, db.First(&token, token.Id).Error)
					require.Equal(t, 900, u.Quota)
					require.Equal(t, 900, token.RemainQuota)
					var count int64
					require.NoError(t, db.Model(&model.Log{}).Count(&count).Error)
					require.Zero(t, count)
					files, err := filepath.Glob(filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-*.pending"))
					require.NoError(t, err)
					require.Len(t, files, 1)
					data, err := os.ReadFile(files[0])
					require.NoError(t, err)
					require.Contains(t, string(data), "phase=midjourney_refund")
					require.Contains(t, string(data), "funding_flush=rolled_back token_flush=rolled_back")
					switch fault {
					case "wallet-query", "token-query":
						require.Contains(t, string(data), "funding=not_attempted token=not_attempted")
					case "wallet-write":
						require.Contains(t, string(data), "funding=rolled_back token=not_attempted")
					default:
						require.Contains(t, string(data), "funding=rolled_back token=rolled_back")
					}
					require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
					require.True(t, refund())
					require.NoError(t, os.Rename(files[0], files[0]+".resolved"))
					require.NoError(t, model.StartLogWriter())
				}
				// APIDUO:refund-replay-test:BEGIN
				if fault == "lost-commit" {
					// 夹具同时丢失首轮投递认领回执，模拟租约到期再重投。
					var intent model.TaskBillingLogOutbox
					require.NoError(t, db.First(&intent).Error)
					require.Zero(t, intent.DeliveredAt)
					require.Positive(t, intent.ClaimUntil)
					require.NoError(t, db.Model(&intent).Update("claim_until", 0).Error)
				}
				// APIDUO:refund-replay-test:END
				require.True(t, service.RefundMidjourneyAfterPoll(t.Context(), &stale, &from, "duplicate"))
				require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 10))
				require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
				require.NoError(t, db.First(&u, u.Id).Error)
				require.NoError(t, db.First(&token, token.Id).Error)
				require.NoError(t, db.First(&channel, channel.Id).Error)
				require.NoError(t, db.First(&task, task.Id).Error)
				require.Equal(t, "100%", task.Progress)
				require.Zero(t, task.Quota)
				require.Equal(t, 1000, u.Quota)
				require.Zero(t, u.UsedQuota)
				require.Equal(t, 1000, token.RemainQuota)
				require.Zero(t, token.UsedQuota)
				require.Zero(t, channel.UsedQuota)
				var logs []model.Log
				require.NoError(t, db.Find(&logs).Error)
				require.Len(t, logs, 1)
				require.Equal(t, 100, logs[0].Quota)
				require.Equal(t, model.LogTypeRefund, logs[0].Type)
			})
		}
	}
}
