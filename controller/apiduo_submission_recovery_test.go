package controller

import (
	"context"
	"database/sql"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// COMMIT 回执先返回错误。原数据库事务保持开放，第一次探测耗尽预算，第二次才能得到真实结果。
type submissionPool struct {
	gorm.ConnPool
	pool    *sql.DB
	pending chan *sql.Tx
	probes  atomic.Int32
	sent    atomic.Bool
	retry   chan struct{}
}
type submissionTx struct {
	*sql.Tx
	owner *submissionPool
	hold  bool
	sent  bool
}

func (p *submissionPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	if p.sent.Load() {
		switch p.probes.Add(1) {
		case 1:
			<-ctx.Done()
			return nil, ctx.Err()
		case 2:
			close(p.retry)
		}
	}
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &submissionTx{Tx: tx, owner: p}, nil
}
func (tx *submissionTx) Commit() error {
	if !tx.hold {
		return tx.Tx.Commit()
	}
	tx.sent = true
	tx.owner.sent.Store(true)
	tx.owner.pending <- tx.Tx
	return context.DeadlineExceeded
}
func (tx *submissionTx) Rollback() error {
	if tx.sent {
		return sql.ErrTxDone
	}
	return tx.Tx.Rollback()
}

func TestTaskSubmissionUnknownCommitMatrix(t *testing.T) {
	runSubmissionMatrix(t, false, 40)
}

// 真实退出流程会永久关闭进程内批量入口，为每一例启动独立测试进程。
func TestTaskSubmissionBatchHandoff(t *testing.T) {
	if child := os.Getenv("APIDUO_TEST_HANDOFF"); child != "" {
		var streamed bool
		var final int
		_, err := fmt.Sscanf(child, "%t-%d", &streamed, &final)
		require.NoError(t, err)
		runSubmissionMatrix(t, true, final)
		return
	}
	for _, mode := range []string{"false-40", "false-10", "false-0", "true-10", "true-0"} {
		t.Run(mode, func(t *testing.T) {
			cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestTaskSubmissionBatchHandoff$", "-test.count=1", "-test.timeout=30s")
			cmd.Env = append(os.Environ(), "APIDUO_TEST_HANDOFF="+mode)
			output, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", output)
		})
	}
}

func runSubmissionMatrix(t *testing.T, batch bool, final int) {
	require.NoError(t, i18n.Init())
	for _, dialect := range []struct {
		name, env string
		typ       common.DatabaseType
	}{
		{"sqlite", "", common.DatabaseTypeSQLite}, {"mysql", "AUDIT_MYSQL_DSN", common.DatabaseTypeMySQL}, {"postgres", "AUDIT_POSTGRES_DSN", common.DatabaseTypePostgreSQL},
	} {
		if batch && dialect.name != "sqlite" {
			continue
		}
		t.Run(dialect.name, func(t *testing.T) {
			if dialect.env != "" && os.Getenv(dialect.env) == "" {
				t.Skip(dialect.env)
			}
			for _, streamed := range []bool{false, true} {
				for _, commit := range []bool{false, true} {
					if batch && (commit || fmt.Sprintf("%t-%d", streamed, final) != os.Getenv("APIDUO_TEST_HANDOFF")) {
						continue
					}
					t.Run(fmt.Sprintf("streamed=%v/commit=%v", streamed, commit), func(t *testing.T) {
						db, _ := newAuditTestDatabase(t, dialect.name, os.Getenv(dialect.env))
						useLogExportDatabases(t, db, db, dialect.typ, dialect.typ)
						t.Setenv("LOG_SQL_DSN", "")
						t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
						t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
						require.NoError(t, model.InitLogDB())
						r, b, l, e := common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled
						common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = false, batch, true, false
						defer func() {
							common.RedisEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = r, b, l, e
						}()
						require.NoError(t, db.AutoMigrate(&model.User{}, &model.Channel{}, &model.Token{}, &model.Task{}, &model.Log{}, &model.TaskBillingLogOutbox{}))
						user := model.User{Id: 1, Username: "submission", Quota: 10000000, Status: common.UserStatusEnabled}
						ch := model.Channel{Id: 1, Name: "fixture", Type: constant.ChannelTypeTaskPlugin}
						token := model.Token{Id: 1, UserId: 1, Name: "token", Key: "submissionfixture", RemainQuota: 500, ExpiredTime: -1}
						for _, obj := range []any{&user, &ch, &token} {
							require.NoError(t, db.Create(obj).Error)
						}
						c := taskSubmissionTestContext()
						info := taskSubmissionRelayInfo(nil)
						info.TokenId, info.TokenKey, info.RequestId, info.PriceData.Quota = token.Id, token.Key, "held-submission", final
						info.UserSetting.BillingPreference = "wallet_only"
						info.ForcePreConsume = true
						c.Set(common.RequestIdKey, info.RequestId)
						c.Set("username", user.Username)
						require.Nil(t, service.PreConsumeBilling(c, 40, info))
						pool, err := db.DB()
						require.NoError(t, err)
						pool.SetMaxOpenConns(6)
						driver := &submissionPool{ConnPool: pool, pool: pool, pending: make(chan *sql.Tx, 1), retry: make(chan struct{})}
						model.DB = db.Session(&gorm.Session{NewDB: true, Context: t.Context()})
						model.DB.Statement.ConnPool = driver
						defer func() { model.DB = db }()
						require.NoError(t, db.Callback().Create().After("gorm:create").Register("hold_initial", func(tx *gorm.DB) {
							if _, ok := tx.Statement.Dest.(*model.TaskBillingLogOutbox); ok {
								if wrapped, ok := tx.Statement.ConnPool.(*submissionTx); ok && !driver.sent.Load() {
									wrapped.hold = true
								}
							}
						}))
						var outcome *taskSubmissionOutcome
						var taskErr *taskdto.TaskError
						done := make(chan struct{})
						go func() {
							defer close(done)
							outcome, taskErr = executeTaskSubmissionWith(c, info, func(c *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *taskdto.TaskError) {
								if streamed {
									_, _ = c.Writer.Write([]byte("data: accepted\n\n"))
								}
								result := &relay.TaskSubmitResult{Platform: "plugin", Quota: final, ReservedQuota: 40, UpstreamTaskID: "upstream"}
								if final == 0 {
									result.Immediate = relaycommon.FailTaskInfo("upstream failed")
								}
								return result, nil
							})
						}()
						var original *sql.Tx
						select {
						case original = <-driver.pending:
						case <-done:
							t.Fatalf("no held COMMIT: %v", taskErr)
						case <-time.After(6 * time.Second):
							t.Fatal("no task transaction")
						}
						defer original.Rollback()
						select {
						case <-driver.retry:
						case <-done:
							t.Fatal("returned while commit was unknown")
						case <-time.After(6 * time.Second):
							t.Fatal("no commit recheck")
						}
						var n int64
						for _, obj := range []any{&model.Task{}, &model.TaskBillingLogOutbox{}, &model.Log{}} {
							require.NoError(t, db.Model(obj).Count(&n).Error)
							require.Zero(t, n)
						}
						require.NoError(t, db.First(&user, 1).Error)
						require.Equal(t, 9999960, user.Quota)
						require.Zero(t, user.UsedQuota)
						require.NoError(t, db.First(&token, 1).Error)
						require.Equal(t, 460, token.RemainQuota)
						require.Positive(t, model.CountInFlightTaskBillingLogs(0, time.Now().Unix()+1))
						marker := filepath.Join(os.Getenv("LOG_WRITER_SPOOL_DIR"), "log-gap-submission-*.pending")
						paths, err := filepath.Glob(marker)
						require.NoError(t, err)
						require.Len(t, paths, 1)
						data, err := os.ReadFile(paths[0])
						require.NoError(t, err)
						require.Contains(t, string(data), "task_public")
						require.Contains(t, string(data), fmt.Sprintf("prepaid=40 token_prepaid=40 final=%d", final))
						require.Contains(t, string(data), "stage=commit_unknown")
						require.NotContains(t, string(data), token.Key)
						if commit {
							err = original.Commit()
						} else {
							err = original.Rollback()
						}
						require.NoError(t, err)
						select {
						case <-done:
						case <-time.After(8 * time.Second):
							t.Fatal("submission did not finish")
						}
						wantTasks := int64(0)
						if commit {
							require.Nil(t, taskErr)
							require.NotNil(t, outcome)
							require.Positive(t, outcome.Task.ID)
							wantTasks = 1
						} else {
							require.NotNil(t, taskErr)
							require.Equal(t, "task_insert_failed", taskErr.Code)
						}
						for range 2 {
							require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 10))
						}
						for _, obj := range []any{&model.Task{}, &model.TaskBillingLogOutbox{}} {
							require.NoError(t, db.Model(obj).Count(&n).Error)
							require.Equal(t, wantTasks, n)
						}
						quota, calls := 0, 0
						if commit || streamed {
							quota, calls = final, 1
						}
						require.NoError(t, db.First(&user, 1).Error)
						require.NoError(t, db.First(&token, 1).Error)
						require.NoError(t, db.First(&ch, 1).Error)
						require.Equal(t, 10000000-quota, user.Quota)
						require.Equal(t, 500-quota, token.RemainQuota)
						require.Equal(t, quota, token.UsedQuota)
						require.EqualValues(t, quota, user.UsedQuota)
						require.EqualValues(t, calls, user.RequestCount)
						require.EqualValues(t, quota, ch.UsedQuota)
						var logs []model.Log
						require.NoError(t, db.Where("type = ?", model.LogTypeConsume).Find(&logs).Error)
						require.Len(t, logs, calls)
						if calls > 0 {
							require.Equal(t, final, logs[0].Quota)
							require.Equal(t, info.RequestId, logs[0].RequestId)
						}
						paths, err = filepath.Glob(marker)
						require.NoError(t, err)
						require.Empty(t, paths)
						if batch {
							model.ShutdownLogWriter()
							require.NoError(t, model.ShutdownTokenQuotaBatches(t.Context()))
							require.NoError(t, db.First(&user, 1).Error)
							require.NoError(t, db.First(&token, 1).Error)
							require.Equal(t, 10000000-quota, user.Quota)
							require.Equal(t, 500-quota, token.RemainQuota)
						}
						require.Zero(t, model.CountInFlightTaskBillingLogs(0, time.Now().Unix()+1))
					})
				}
			}
		})
	}
}

func TestTaskSubmissionInitialReservationRetry(t *testing.T) {
	require.NoError(t, i18n.Init())
	plugin, err := pluginruntime.CompilePlugin(settlementTestPlugin, pluginruntime.Options{})
	require.NoError(t, err)
	for _, mode := range []string{"wallet-lost", "token-lost", "compensation-lost", "retry-500", "prior-supplement"} {
		t.Run(mode, func(t *testing.T) {
			isolatedWebSockets(t)
			db := setupTaskBillingDatabase(t)
			t.Setenv("LOG_SQL_DSN", "")
			require.NoError(t, model.InitLogDB())
			require.NoError(t, db.AutoMigrate(&model.Token{}, &model.Ability{}))
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(&model.Ability{}, &model.Token{})) })
			retry := common.RetryTimes
			common.RetryTimes = 1
			t.Cleanup(func() { common.RetryTimes = retry })
			withTieredBillingConfig(t, map[string]string{"document-model": "tiered_expr"}, map[string]string{"document-model": `tier("task",u("units") * 0.00005)`})
			user := model.User{Username: "submit-test", Quota: 1000, Status: common.UserStatusEnabled}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Name: "submit", Key: "testsubmitfixture", RemainQuota: 500, ExpiredTime: -1}
			require.NoError(t, db.Create(&token).Error)
			// APIDUO:billing-fix:BEGIN
			if mode == "prior-supplement" {
				common.BatchUpdateEnabled = true
				pool, err := db.DB()
				require.NoError(t, err)
				driver := &mjCommitPool{ConnPool: pool, pool: pool, allowProbe: true}
				model.DB = db.Session(&gorm.Session{Context: t.Context(), NewDB: true})
				model.DB.Statement.ConnPool = driver
				var lost atomic.Bool
				require.NoError(t, db.Callback().Update().After("gorm:update").Register("lose_prior", func(tx *gorm.DB) {
					if tx.Statement.Unscoped && tx.Statement.Table == db.NamingStrategy.TableName("Token") && lost.CompareAndSwap(false, true) {
						driver.lose.Store(true)
					}
				}))
			}
			// APIDUO:billing-fix:END
			var calls [2]atomic.Int32
			for i := range calls {
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls[i].Add(1)
					w.Header().Set("Content-Type", "application/json")
					// APIDUO:billing-fix:BEGIN
					if mode == "prior-supplement" {
						if err := model.SettleTokenDelta(user.Id, token.Id, token.Key, -30); err != nil {
							t.Error(err)
						}
						_, _ = io.WriteString(w, `{"status":"SUCCESS","usage":{"units":6}}`)
						return
					}
					// APIDUO:billing-fix:END
					if i == 0 {
						w.WriteHeader(500)
						_, _ = io.WriteString(w, `{"error":"retry"}`)
						return
					}
					_, _ = io.WriteString(w, `{"status":"SUCCESS","usage":{"units":4}}`)
				}))
				defer server.Close()
				priority := int64(2 - i)
				ch := model.Channel{Name: fmt.Sprintf("up-%d", i), Type: constant.ChannelTypeTaskPlugin, Key: "test", BaseURL: &server.URL, Group: "default", Models: "document-model", Status: common.ChannelStatusEnabled, Priority: &priority}
				require.NoError(t, db.Create(&ch).Error)
				require.NoError(t, db.Create(&model.Ability{Group: "default", ChannelId: ch.Id, Model: "document-model", Priority: &priority, Enabled: true}).Error)
			}
			c := taskSubmissionTestContext()
			c.Set("group", "default")
			c.Set("username", user.Username)
			c.Set("task_request", map[string]any{"model": "document-model"})
			c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "document-model")
			info := taskSubmissionRelayInfo(nil)
			info.LockedChannel = nil
			info.OriginModelName = "document-model"
			info.UserGroup, info.TokenGroup = "default", "default"
			info.UserId, info.TokenId, info.TokenKey = user.Id, token.Id, token.Key
			info.UserSetting.BillingPreference = "wallet_only"
			info.RequestId = "initial-" + mode
			info.PublicTaskID = model.GenerateTaskID()
			c.Set(common.RequestIdKey, info.RequestId)
			var wallets, tokens atomic.Int32
			require.NoError(t, db.Callback().Update().Before("gorm:update").Register("initial_reject", func(tx *gorm.DB) {
				if tx.Statement.Table == db.NamingStrategy.TableName("User") && mode == "compensation-lost" {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			require.NoError(t, db.Callback().Update().After("gorm:commit_or_rollback_transaction").Register("initial_lost", func(tx *gorm.DB) {
				switch tx.Statement.Table {
				case db.NamingStrategy.TableName("User"):
					if wallets.Add(1) == 1 && mode == "wallet-lost" {
						tx.AddError(context.DeadlineExceeded)
					}
				case db.NamingStrategy.TableName("Token"):
					n := tokens.Add(1)
					if n == 1 && mode == "token-lost" || n == 2 && mode == "compensation-lost" {
						tx.AddError(context.DeadlineExceeded)
					}
				}
			}))
			outcome, taskErr := executeTaskSubmission(c, info)
			wantWallet, wantToken := 1000, 500
			if mode == "prior-supplement" {
				require.Nil(t, outcome)
				require.NotNil(t, taskErr)
				require.Equal(t, 403, taskErr.StatusCode)
				require.Equal(t, 100, info.Billing.GetPreConsumedQuota())
				require.Equal(t, 150, info.PriceData.Quota)
				require.EqualValues(t, 1, calls[0].Load())
				require.Zero(t, calls[1].Load())
				var n int64
				require.NoError(t, db.Model(&model.Task{}).Count(&n).Error)
				require.Zero(t, n)
				require.Contains(t, assertLiveWSGap(t, info.RequestId), "batch_delta=-30 transaction=unknown")
				wantToken = 470
				require.Eventually(t, func() bool {
					var u model.User
					var tok model.Token
					return model.FlushSubmissionWallet(user.Id) == nil && model.FlushSubmissionToken(token.Id) == nil && db.First(&u, user.Id).Error == nil && db.First(&tok, token.Id).Error == nil && u.Quota == 1000 && tok.RemainQuota == 470 && tok.UsedQuota == 30
				}, 3*time.Second, 10*time.Millisecond)
				resolveSocketGap(t)
				require.NoError(t, model.FlushSubmissionToken(token.Id))
			} else if mode == "retry-500" {
				require.Nil(t, taskErr)
				require.NotNil(t, outcome)
				require.EqualValues(t, 1, calls[0].Load())
				require.EqualValues(t, 1, calls[1].Load())
				require.EqualValues(t, 1, tokens.Load())
				wantWallet, wantToken = 900, 400
			} else {
				require.NotNil(t, taskErr)
				require.ErrorIs(t, taskErr.Error, model.ErrQuotaCommitUnknown, "%+v", taskErr)
				require.True(t, taskErr.NoRetry && taskErr.LocalError)
				require.Zero(t, info.RetryIndex)
				require.Zero(t, calls[0].Load()+calls[1].Load())
				require.NotNil(t, info.Billing)
				require.ErrorIs(t, service.PreConsumeBilling(c, 100, info), model.ErrQuotaCommitUnknown)
				require.ErrorIs(t, info.Billing.Settle(100), model.ErrQuotaCommitUnknown)
				require.False(t, info.Billing.NeedsRefund())
				info.Billing.Refund(c)
				note := assertLiveWSGap(t, info.RequestId)
				require.Contains(t, note, "phase=reservation attempted=100")
				if mode == "token-lost" {
					wantToken = 400
					require.EqualValues(t, 1, tokens.Load())
					require.Zero(t, wallets.Load())
				} else {
					require.EqualValues(t, 2, tokens.Load())
					require.EqualValues(t, 1, wallets.Load())
					if mode == "wallet-lost" {
						wantWallet = 900
					} else {
						require.Contains(t, note, "compensation_unknown")
					}
				}
				resolveSocketGap(t)
			}
			require.NoError(t, db.First(&user, user.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			require.Equal(t, wantWallet, user.Quota)
			require.Equal(t, wantToken, token.RemainQuota)
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
		})
	}
}

type mjCommitPool struct {
	committed, release chan struct{}
	gorm.ConnPool
	pool                 *sql.DB
	lose, probe          atomic.Bool
	rollback, allowProbe bool
}
type mjCommitTx struct {
	*sql.Tx
	owner *mjCommitPool
}

func (p *mjCommitPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	if p.probe.CompareAndSwap(true, false) {
		return nil, context.DeadlineExceeded
	}
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &mjCommitTx{tx, p}, nil
}
func (tx *mjCommitTx) Commit() error {
	if tx.owner.rollback && tx.owner.lose.CompareAndSwap(true, false) {
		if err := tx.Tx.Rollback(); err != nil {
			return err
		}
		return context.DeadlineExceeded
	}
	if err := tx.Tx.Commit(); err != nil {
		return err
	}
	if tx.owner.lose.CompareAndSwap(true, false) {
		if tx.owner.committed != nil {
			close(tx.owner.committed)
			<-tx.owner.release
		}
		tx.owner.probe.Store(!tx.owner.allowProbe)
		return context.DeadlineExceeded
	}
	return nil
}

func TestBillingMidjourneySubmissionRecovery(t *testing.T) {
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	price, ratio, unit := ratio_setting.ModelPrice2JSONString(), ratio_setting.GroupRatio2JSONString(), common.QuotaPerUnit
	t.Cleanup(func() {
		common.QuotaPerUnit = unit
		require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(price))
		require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(ratio))
	})
	common.QuotaPerUnit = 500000
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"mj_imagine":0.0002,"swap_face":0.0002}`))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"default":1}`))
	for _, endpoint := range []struct{ path, model, body string }{
		{"/mj/submit/imagine", "mj_imagine", `{"prompt":"blue sky"}`},
		{"/mj/insight-face/swap", "swap_face", `{"sourceBase64":"QQ==","targetBase64":"Qg=="}`},
	} {
		for _, fault := range []string{"wallet-query", "token-query", "wallet-lost", "token-lost", "success", "insert-lost", "insert-confirmed", "insert-rollback"} {
			t.Run(endpoint.model+"/"+fault, func(t *testing.T) {
				isolatedWebSockets(t)
				u, tok := setupResponsesWSRequestTest(t)
				batch, logs, export := common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled
				common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = strings.HasSuffix(fault, "query"), true, false
				t.Cleanup(func() {
					common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = batch, logs, export
				})
				db := model.DB
				require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Log{}, &model.Midjourney{}, &model.TaskBillingLogOutbox{}))
				ch := model.Channel{Name: "mj", Type: constant.ChannelTypeMidjourneyPlus, Status: common.ChannelStatusEnabled}
				require.NoError(t, db.Create(&ch).Error)
				id := fmt.Sprintf("mj-test-%d", u.Id)
				taskID := id
				var logged strings.Builder
				if fault == "token-query" {
					taskID += "\r\n[SYS] continuation"
					common.LogWriterMu.Lock()
					prev := gin.DefaultErrorWriter
					gin.DefaultErrorWriter = &logged
					common.LogWriterMu.Unlock()
					t.Cleanup(func() {
						common.LogWriterMu.Lock()
						gin.DefaultErrorWriter = prev
						common.LogWriterMu.Unlock()
					})
				}
				var calls atomic.Int32
				up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					calls.Add(1)
					w.Header().Set("Content-Type", "application/json")
					_, _ = fmt.Fprintf(w, `{"code":1,"description":"submitted","result":%q}`, taskID)
				}))
				defer up.Close()
				pool, err := db.DB()
				require.NoError(t, err)
				driver := &mjCommitPool{ConnPool: pool, pool: pool}
				model.DB = db.Session(&gorm.Session{Context: t.Context(), NewDB: true})
				model.DB.Statement.ConnPool = driver
				defer func() { model.DB = db }()
				table := "users"
				if strings.HasPrefix(fault, "token") {
					table = "tokens"
				}
				var fired atomic.Bool
				if strings.HasPrefix(fault, "insert-") {
					driver.rollback = fault == "insert-rollback"
					driver.allowProbe = fault != "insert-lost"
					require.NoError(t, db.Callback().Create().After("gorm:create").Register("mj_first_commit", func(tx *gorm.DB) {
						if row, ok := tx.Statement.Dest.(*model.TaskBillingLogOutbox); ok && strings.HasPrefix(row.EventKey, "mj_pending:") && fired.CompareAndSwap(false, true) {
							driver.lose.Store(true)
						}
					}))
				} else if common.BatchUpdateEnabled {
					require.NoError(t, db.Callback().Query().Before("gorm:query").Register("mj_lookup", func(tx *gorm.DB) {
						if tx.Statement.Unscoped && tx.Statement.Table == table && fired.CompareAndSwap(false, true) {
							tx.AddError(context.DeadlineExceeded)
						}
					}))
				} else if fault != "success" {
					require.NoError(t, db.Callback().Update().After("gorm:update").Register("mj_lost", func(tx *gorm.DB) {
						if tx.Statement.Table == table && tx.RowsAffected == 1 && fired.CompareAndSwap(false, true) {
							driver.lose.Store(true)
						}
					}))
				}
				rec := httptest.NewRecorder()
				c, _ := gin.CreateTestContext(rec)
				c.Request = httptest.NewRequest(http.MethodPost, endpoint.path, strings.NewReader(endpoint.body))
				c.Request.Header.Set("Content-Type", "application/json")
				c.Set("id", u.Id)
				c.Set("token_id", tok.Id)
				c.Set("token_key", tok.Key)
				c.Set("group", "default")
				c.Set("channel_id", ch.Id)
				c.Set("channel_type", ch.Type)
				c.Set("base_url", up.URL)
				c.Set(common.RequestIdKey, "request-"+id)
				common.SetContextKey(c, constant.ContextKeyOriginalModel, endpoint.model)
				if fault == "insert-lost" {
					driver.committed, driver.release = make(chan struct{}), make(chan struct{})
					finished := make(chan struct{})
					go func() { defer close(finished); RelayMidjourney(c) }()
					select {
					case <-driver.committed:
						var n int64
						queryErr := db.Model(&model.TaskBillingLogOutbox{}).Where("event_key LIKE ?", "mj_pending:%").Count(&n).Error
						close(driver.release)
						<-finished
						require.NoError(t, queryErr)
						require.EqualValues(t, 1, n)
					case <-finished:
						t.Fatal("missing insert COMMIT")
					case <-time.After(10 * time.Second):
						close(driver.release)
						t.Fatal("insert did not commit")
					}
				} else {
					RelayMidjourney(c)
				}
				require.EqualValues(t, 1, calls.Load(), rec.Body.String())
				var task model.Midjourney
				require.NoError(t, db.Where("user_id=? AND mj_id=?", u.Id, taskID).Take(&task).Error, rec.Body.String())
				t.Cleanup(func() {
					require.NoError(t, db.Where("user_id=?", u.Id).Delete(&model.Log{}).Error)
					require.NoError(t, db.Where("task_id=?", -task.Id).Delete(&model.TaskBillingLogOutbox{}).Error)
					require.NoError(t, db.Delete(&task).Error)
					require.NoError(t, db.Delete(&ch).Error)
				})
				require.Equal(t, 100, task.Quota)
				require.Equal(t, tok.Id, task.TokenId)
				require.Equal(t, ch.Id, task.BillingChannelId)
				require.Equal(t, model.AccessTokenFingerprint(tok.Key), task.BillingTokenRef)
				require.NotContains(t, string(task.BillingIntent), tok.Key)
				check := func(charge, total, refund int) {
					t.Helper()
					require.NoError(t, db.First(u, u.Id).Error)
					require.NoError(t, db.First(tok, tok.Id).Error)
					require.NoError(t, db.First(&ch, ch.Id).Error)
					require.Equal(t, 1000-charge, u.Quota)
					require.Equal(t, 100-charge, tok.RemainQuota)
					require.Equal(t, charge, tok.UsedQuota)
					require.Equal(t, charge, u.UsedQuota)
					require.EqualValues(t, charge, ch.UsedQuota)
					var rows []model.Log
					require.NoError(t, db.Where("user_id=?", u.Id).Order("id").Find(&rows).Error)
					require.Len(t, rows, total+refund)
					if total > 0 {
						require.Equal(t, model.LogTypeConsume, rows[0].Type)
						require.Equal(t, 100, rows[0].Quota)
						require.Equal(t, "request-"+id, rows[0].RequestId)
					}
					if refund > 0 {
						require.Equal(t, model.LogTypeRefund, rows[1].Type)
						require.Equal(t, 100, rows[1].Quota)
					}
				}
				if fault != "success" {
					require.True(t, fired.Load(), rec.Body.String())
				}
				pendingGap := fault != "success" && !driver.allowProbe
				if pendingGap {
					require.Equal(t, 202, rec.Code, rec.Body.String())
					require.Equal(t, "pending", rec.Header().Get("X-Billing-Status"))
					require.Contains(t, rec.Body.String(), id)
					if fault == "token-query" {
						require.Contains(t, logged.String(), id+"\\r\\n[SYS] continuation")
						require.NotContains(t, logged.String(), "\n[SYS] continuation")
					}
					note := assertLiveWSGap(t, id)
					if fault == "insert-lost" {
						require.Contains(t, note, "phase=midjourney_insert")
						require.NotContains(t, note, "rolled_back")
					} else {
						require.Contains(t, note, "phase=midjourney_submission")
					}
					require.Contains(t, note, "expected=100")
					require.Contains(t, note, task.BillingTokenRef)
					require.NotContains(t, note, tok.Key)
					if common.BatchUpdateEnabled || fault == "insert-lost" {
						require.Contains(t, note, "funding=not_attempted token=not_attempted")
						if fault == "insert-lost" {
							require.Contains(t, note, "funding_attempt=0 token_attempt=0 transaction=unknown")
						} else {
							require.Contains(t, note, "funding_attempt=0 token_attempt=0 transaction=rolled_back")
						}
						require.NotEmpty(t, task.BillingIntent)
						pending, err := model.CountPendingTaskBillingLogs(t.Context(), 0, common.GetTimestamp()+1)
						require.NoError(t, err)
						require.EqualValues(t, 1, pending)
						require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 10))
						require.False(t, service.RefundMidjourneyQuota(t.Context(), &task, "before charge"))
						check(0, 0, 0)
					} else {
						require.Contains(t, note, "funding=unknown token=unknown")
						require.Contains(t, note, "funding_attempt=100 token_attempt=100 transaction=unknown")
						require.Empty(t, task.BillingIntent)
						check(100, 0, 0)
					}
				} else {
					require.Equal(t, 200, rec.Code, rec.Body.String())
					require.Empty(t, rec.Header().Get("X-Billing-Status"))
					check(100, 1, 0)
				}
				stale := task
				for range 2 {
					_, err := stale.ChargeWithLog(t.Context())
					require.NoError(t, err)
					require.NoError(t, model.FlushTaskBillingLogs(t.Context(), 10))
					stale = task
				}
				require.NoError(t, db.First(&task, task.Id).Error)
				require.Empty(t, task.BillingIntent)
				check(100, 1, 0)
				require.Equal(t, 1, u.RequestCount)
				require.NoError(t, model.ReconcileTaskBillingCommits(t.Context(), 0, common.GetTimestamp()+1))
				require.Zero(t, model.CountInFlightTaskBillingLogs(0, common.GetTimestamp()+1))
				pending, err := model.CountPendingTaskBillingLogs(t.Context(), 0, common.GetTimestamp()+1)
				require.NoError(t, err)
				require.Zero(t, pending)
				if pendingGap {
					resolveSocketGap(t)
				}
				require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
				require.True(t, service.RefundMidjourneyQuota(t.Context(), &task, "failed"))
				require.True(t, service.RefundMidjourneyQuota(t.Context(), &task, "again"))
				check(0, 1, 1)
			})
		}
	}
}

func TestBillingMidjourneyDelayedPoll(t *testing.T) {
	if service.GetHttpClient() == nil {
		service.InitHttpClient()
	}
	for _, scenario := range []string{"SUCCESS", "IN_PROGRESS", "UPLOAD", "channel-retry", "channel-duplicate"} {
		t.Run(scenario, func(t *testing.T) {
			status := scenario
			duplicate := scenario == "channel-duplicate"
			if scenario == "channel-retry" || duplicate {
				status = "SUCCESS"
			}
			isolatedWebSockets(t)
			u, tok := setupResponsesWSRequestTest(t)
			db := model.DB
			require.NoError(t, db.AutoMigrate(&model.Channel{}, &model.Midjourney{}, &model.TaskBillingLogOutbox{}, &model.Log{}))
			var polls atomic.Int32
			progress := "100%"
			if status == "IN_PROGRESS" {
				progress = "25%"
			}
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				polls.Add(1)
				_, _ = fmt.Fprintf(w, `[{"id":"poll-test","status":%q,"progress":%q,"imageUrl":"https://example.org/done.png"}]`, status, progress)
			}))
			defer server.Close()
			ch := model.Channel{Name: "mj", Type: constant.ChannelTypeMidjourney, BaseURL: &server.URL, Status: common.ChannelStatusEnabled}
			require.NoError(t, db.Create(&ch).Error)
			task := model.Midjourney{ChannelId: ch.Id, UserId: u.Id, MjId: "poll-test", Action: "IMAGINE", Progress: "0%", SubmitTime: time.Now().Add(-2 * time.Hour).UnixMilli()}
			if status == "UPLOAD" {
				task.MjId, task.Action, task.Progress, task.Status = "", "UPLOAD", "100%", "SUCCESS"
			}
			info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: tok.Id, TokenKey: tok.Key}
			prepared, err := service.PrepareMidjourneyTaskBilling(info, &task, 100, true)
			require.NoError(t, err)
			require.True(t, prepared)
			require.NoError(t, task.Insert())
			t.Cleanup(func() {
				require.NoError(t, db.Where("task_id=?", -task.Id).Delete(&model.TaskBillingLogOutbox{}).Error)
				require.NoError(t, db.Delete(&task).Error)
				require.NoError(t, db.Delete(&ch).Error)
				require.NoError(t, db.Where("user_id=?", u.Id).Delete(&model.Log{}).Error)
			})
			// APIDUO:billing-fix:BEGIN
			if scenario == "channel-retry" || duplicate {
				var second model.Midjourney
				if duplicate {
					require.NoError(t, db.Model(tok).Update("remain_quota", 200).Error)
					second = task
					second.Id = 0
					_, err = service.PrepareMidjourneyTaskBilling(info, &second, 100, true)
					require.NoError(t, err)
					require.NoError(t, second.Insert())
					require.NotEqual(t, task.Id, second.Id)
					t.Cleanup(func() {
						require.NoError(t, db.Where("task_id=?", -second.Id).Delete(&model.TaskBillingLogOutbox{}).Error)
						require.NoError(t, db.Delete(&second).Error)
					})
				}
				require.NoError(t, db.Callback().Query().Before("gorm:query").Register("channel_offline", func(tx *gorm.DB) {
					if tx.Statement.Unscoped && tx.Statement.Table == "tokens" {
						t.Error("charge attempted while channel unavailable")
					}
					if tx.Statement.Table == "channels" {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
				runMidjourneyTaskUpdateOnce(t.Context(), nil)
				require.NoError(t, db.Callback().Query().Remove("channel_offline"))
				require.Zero(t, polls.Load())
				require.NoError(t, db.First(&task, task.Id).Error)
				require.NotEqual(t, "FAILURE", task.Status)
				require.Equal(t, "0%", task.Progress)
				require.NotEmpty(t, task.BillingIntent)
				if duplicate {
					require.NoError(t, db.First(&second, second.Id).Error)
					require.NotEmpty(t, second.BillingIntent)
					require.NoError(t, db.First(u, u.Id).Error)
					require.Equal(t, 1000, u.Quota)
					for range 2 {
						runMidjourneyTaskUpdateOnce(t.Context(), nil)
					}
					require.Positive(t, polls.Load())
					for _, id := range []int{task.Id, second.Id} {
						var row model.Midjourney
						require.NoError(t, db.First(&row, id).Error)
						require.Empty(t, row.BillingIntent)
						var n int64
						require.NoError(t, db.Model(&model.Log{}).Where("task_event_key=? AND type=?", fmt.Sprintf("mj_submit:%d", id), model.LogTypeConsume).Count(&n).Error)
						require.EqualValues(t, 1, n)
					}
					require.NoError(t, db.First(u, u.Id).Error)
					require.NoError(t, db.First(tok, tok.Id).Error)
					require.Equal(t, 800, u.Quota)
					require.Zero(t, tok.RemainQuota)
					require.Equal(t, 200, tok.UsedQuota)
					require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
					return
				}
			}
			// APIDUO:billing-fix:END
			require.NoError(t, db.Callback().Query().Before("gorm:query").Register("mj_block_charge", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" && tx.Statement.Unscoped {
					if status != "UPLOAD" {
						require.Positive(t, polls.Load())
					}
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			runMidjourneyTaskUpdateOnce(t.Context(), nil)
			require.NoError(t, db.Callback().Query().Remove("mj_block_charge"))
			require.NoError(t, db.First(&task, task.Id).Error)
			require.NotEmpty(t, task.BillingIntent)
			if status == "SUCCESS" {
				require.Equal(t, status, task.Status)
				require.Equal(t, "100%", task.Progress)
				require.NotEmpty(t, task.ImageUrl)
			}
			for range 2 {
				runMidjourneyTaskUpdateOnce(t.Context(), nil)
			}
			require.NoError(t, db.First(&task, task.Id).Error)
			require.Empty(t, task.BillingIntent)
			require.Equal(t, "100%", task.Progress)
			want, refunds := 100, 0
			if status == "IN_PROGRESS" {
				want, refunds = 0, 1
				require.Equal(t, "FAILURE", task.Status)
				require.Contains(t, task.FailReason, "timed out")
			} else {
				require.Equal(t, "SUCCESS", task.Status)
			}
			if status == "UPLOAD" {
				require.Zero(t, polls.Load())
			} else {
				require.Positive(t, polls.Load())
			}
			require.NoError(t, db.First(u, u.Id).Error)
			require.NoError(t, db.First(tok, tok.Id).Error)
			require.Equal(t, 1000-want, u.Quota)
			require.Equal(t, 100-want, tok.RemainQuota)
			require.Equal(t, want, u.UsedQuota)
			var events []model.Log
			require.NoError(t, db.Where("user_id=?", u.Id).Order("id").Find(&events).Error)
			require.Len(t, events, 1+refunds)
			require.Equal(t, model.LogTypeConsume, events[0].Type)
			if refunds != 0 {
				require.Equal(t, model.LogTypeRefund, events[1].Type)
			}
			require.NoError(t, model.WaitLogWriterDrained(t.Context(), time.Second))
		})
	}
}

// 旧钱包批次由人工核对后重启；使用独立进程验证恢复，不在测试中清除资金冻结。
func TestBillingPriorBatchReservation(t *testing.T) {
	if phase := os.Getenv("APIDUO_BATCH_PHASE"); phase != "" {
		account := os.Getenv("APIDUO_BATCH_ACCOUNT")
		common.SQLitePath = os.Getenv("APIDUO_BATCH_DATABASE")
		common.IsMasterNode, common.RedisEnabled, common.BatchUpdateEnabled = false, false, true
		t.Setenv("SQL_DSN", "local")
		t.Setenv("LOG_SQL_DSN", "")
		require.NoError(t, model.InitDB())
		require.NoError(t, model.InitLogDB())
		db := model.DB
		pool, err := db.DB()
		require.NoError(t, err)
		defer pool.Close()
		require.NoError(t, db.AutoMigrate(&model.User{}, &model.Token{}))
		u := model.User{Id: 1, Username: "batch", Quota: 1000, Status: common.UserStatusEnabled}
		token := model.Token{Id: 1, UserId: 1, Key: "batch-test", RemainQuota: 500, ExpiredTime: -1}
		info := &relaycommon.RelayInfo{UserId: u.Id, TokenId: token.Id, TokenKey: token.Key, RequestId: "request-B", ForcePreConsume: true}
		info.UserSetting.BillingPreference = "wallet_only"
		c := taskSubmissionTestContext()
		c.Set(common.RequestIdKey, info.RequestId)
		wallet, remain := 1000, 500
		if account == "wallet" {
			wallet -= 30
		} else {
			remain -= 30
		}
		if phase == "lost" {
			require.NoError(t, db.Create(&u).Error)
			require.NoError(t, db.Create(&token).Error)
			if account == "wallet" {
				require.NoError(t, model.SettleWalletDelta(u.Id, -30))
			} else {
				require.NoError(t, model.SettleTokenDelta(u.Id, token.Id, token.Key, -30))
			}
			driver := &mjCommitPool{ConnPool: pool, pool: pool, allowProbe: true}
			model.DB = db.Session(&gorm.Session{Context: t.Context(), NewDB: true})
			model.DB.Statement.ConnPool = driver
			require.NoError(t, db.Callback().Update().After("gorm:update").Register("lose_old_batch", func(tx *gorm.DB) {
				if tx.Statement.Unscoped && (account == "wallet" && tx.Statement.Table == "users" || account == "token" && tx.Statement.Table == "tokens") {
					driver.lose.Store(true)
				}
			}))
			failure := service.PreConsumeBilling(c, 100, info)
			require.ErrorIs(t, failure, model.ErrQuotaCommitUnknown)
			require.Nil(t, info.Billing)
			note := assertLiveWSGap(t, "request-B")
			require.Contains(t, note, "phase=prior_batch account="+account)
			require.Contains(t, note, "batch_delta=-30")
			require.Contains(t, note, "reservation=not_attempted attempted=0")
			require.NotContains(t, note, "attempted=100")
			if account == "token" {
				require.NoError(t, model.FlushSubmissionToken(token.Id))
			}
		} else {
			require.NoError(t, model.StartLogWriter())
			require.ErrorContains(t, model.WaitLogWriterDrained(t.Context(), time.Second), "gap")
			require.NoError(t, db.First(&u, u.Id).Error)
			require.NoError(t, db.First(&token, token.Id).Error)
			require.Equal(t, wallet, u.Quota)
			require.Equal(t, remain, token.RemainQuota)
			resolveSocketGap(t)
			require.Nil(t, service.PreConsumeBilling(c, 100, info))
			require.NoError(t, info.Billing.Settle(100))
			wallet -= 100
			remain -= 100
		}
		require.NoError(t, db.First(&u, u.Id).Error)
		require.NoError(t, db.First(&token, token.Id).Error)
		require.Equal(t, wallet, u.Quota)
		require.Equal(t, remain, token.RemainQuota)
		return
	}
	for _, account := range []string{"token", "wallet"} {
		t.Run(account, func(t *testing.T) {
			root := t.TempDir()
			for _, phase := range []string{"lost", "recover"} {
				cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestBillingPriorBatchReservation$", "-test.timeout=25s")
				cmd.Env = append(os.Environ(), "APIDUO_BATCH_PHASE="+phase, "APIDUO_BATCH_ACCOUNT="+account, "APIDUO_BATCH_DATABASE="+filepath.Join(root, "batch.db"), "LOG_WRITER_SPOOL_DIR="+root, "LOG_SYNC_FALLBACK_SPOOL_DIR="+filepath.Join(root, "fallback"))
				output, err := cmd.CombinedOutput()
				require.NoError(t, err, "%s", output)
			}
		})
	}
}
