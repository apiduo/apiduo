package model

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestTokenBatchMetadataPreservesReservedQuota(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openCodingMigrationDB(t, dialect)
			require.NoError(t, DB.AutoMigrate(&Token{}))
			resetBatchUpdateTestState(t)
			common.BatchUpdateEnabled = true
			token := createReserveTestToken(t, 100)
			addr := os.Getenv("TEST_REDIS_ADDR")
			if addr == "" {
				server := useUserCacheMiniRedis(t)
				testTokenMetadataAndQuota(t, token, func() { server.FastForward(time.Hour) })
				return
			}
			host, _, err := net.SplitHostPort(addr)
			require.NoError(t, err)
			require.True(t, net.ParseIP(host).IsLoopback() || host == "localhost")
			oldRedis, oldClient := common.RedisEnabled, common.RDB
			common.RedisEnabled = true
			client := redis.NewClient(&redis.Options{Addr: addr})
			common.RDB = client
			info, err := client.Info(t.Context(), "server").Result()
			require.NoError(t, err)
			for line := range strings.SplitSeq(info, "\n") {
				if strings.HasPrefix(line, "redis_version:") {
					t.Logf("real Redis %s", strings.TrimSpace(line))
				}
			}
			t.Cleanup(func() {
				common.RedisEnabled, common.RDB = oldRedis, oldClient
				_ = client.Del(context.Background(), getTokenCacheKey(token.Key), tokenPublishKey(token.Key)).Err()
				_ = client.Close()
			})
			testTokenMetadataAndQuota(t, token, func() { require.NoError(t, client.Del(t.Context(), getTokenCacheKey(token.Key)).Err()) })
		})
	}
}

func testTokenMetadataAndQuota(t *testing.T, token Token, evict func()) {
	t.Helper()
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("PUT", "/api/token/", nil)
	c.Set("id", token.UserId)
	edit := func(change func(*Token)) error {
		before := getTokenFromDB(t, token.Id)
		next := before
		change(&next)
		return next.UpdateWithAudit(c, AuditFields{}, before, false, false, before.EditVersion(), 1000)
	}
	ok, err := TryReserveTokenQuota(token.Id, token.Key, 80, false)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 100, getTokenFromDB(t, token.Id).RemainQuota)
	require.NoError(t, edit(func(v *Token) { v.Name = "updated" }))
	ok, err = TryReserveTokenQuota(token.Id, token.Key, 50, false)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, edit(func(v *Token) {
		v.ModelLimitsEnabled = true
		v.ModelLimits = "only"
		v.Group = "vip"
		v.ModelMapping = `{"a":"only"}`
		v.ModelMappingPassthrough = true
	}))
	live, err := GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	require.Equal(t, 20, live.RemainQuota)
	require.Equal(t, 80, live.UsedQuota)
	require.Positive(t, live.AccessedTime)
	assert.Equal(t, "updated", live.Name)
	assert.True(t, live.ModelLimitsEnabled)
	assert.Equal(t, "only", live.ModelLimits)
	assert.Equal(t, "vip", live.Group)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	assert.Equal(t, `{"a":"only"}`, cached.ModelMapping)
	assert.True(t, cached.ModelMappingPassthrough)
	require.ErrorContains(t, edit(func(v *Token) { v.RemainQuota = 500 }), "Conflict")
	evict()
	ok, err = TryReserveTokenQuota(token.Id, token.Key, 50, false)
	require.NoError(t, err)
	require.False(t, ok)
	batchUpdate()
	saved := getTokenFromDB(t, token.Id)
	require.Equal(t, 20, saved.RemainQuota)
	require.Equal(t, 80, saved.UsedQuota)
	_, err = cacheApplyTokenQuotaDelta(token.Id, token.Key, -1)
	require.NoError(t, err)
	require.ErrorContains(t, edit(func(v *Token) { v.RemainQuota = 500 }), "Conflict")
	_, err = cacheApplyTokenQuotaDelta(token.Id, token.Key, 1)
	require.NoError(t, err)
	require.NoError(t, edit(func(v *Token) { v.RemainQuota = 500 }))
	live, err = GetTokenByKey(token.Key, false)
	require.NoError(t, err)
	assert.Equal(t, 500, live.RemainQuota)
	assert.Equal(t, 80, live.UsedQuota)
}

func TestTokenPublicationRejectsStaleReaders(t *testing.T) {
	for _, mode := range []string{"single", "batch", "rollback", "edit"} {
		t.Run(mode, func(t *testing.T) {
			truncateTables(t)
			resetBatchUpdateTestState(t)
			server := useUserCacheMiniRedis(t)
			token := createReserveTestToken(t, 100)
			stale := getTokenFromDB(t, token.Id)
			_, err := cacheInitToken(stale)
			require.NoError(t, err)
			ticket := "old-ticket"
			require.NoError(t, common.RDB.Set(t.Context(), tokenPublishKey(token.Key), ticket, time.Hour).Err())
			switch mode {
			case "single":
				require.NoError(t, token.Delete())
			case "batch", "rollback":
				other := createReserveTestToken(t, 50)
				require.NoError(t, DB.Callback().Delete().Before("gorm:delete").Register("pause_after_fence", func(tx *gorm.DB) {
					if tx.Statement.Table != "tokens" {
						return
					}
					server.FastForward(time.Minute)
					var beforeCommit Token
					if err := tx.Session(&gorm.Session{NewDB: true}).Where("id = ?", token.Id).Take(&beforeCommit).Error; err != nil {
						tx.AddError(err)
						return
					}
					code, err := cacheInitToken(beforeCommit)
					assert.NoError(t, err)
					assert.Zero(t, code)
					_, err = cacheGetTokenByKey(token.Key)
					assert.Error(t, err)
					if mode == "rollback" {
						tx.AddError(errors.New("rollback"))
					}
				}))
				n, err := BatchDeleteTokens([]int{token.Id, other.Id}, token.UserId)
				require.NoError(t, DB.Callback().Delete().Remove("pause_after_fence"))
				if mode == "rollback" {
					require.ErrorContains(t, err, "rollback")
				} else {
					require.NoError(t, err)
					require.Equal(t, 2, n)
				}
			case "edit":
				token.Name = "new metadata"
				require.NoError(t, token.Update())
			}
			server.FastForward(time.Minute)
			code, err := publishTokenCache(stale, ticket)
			require.NoError(t, err)
			require.Zero(t, code)
			code, err = cacheInitToken(stale)
			require.NoError(t, err)
			if mode == "rollback" {
				require.Positive(t, code)
				cached, err := cacheGetTokenByKey(token.Key)
				require.NoError(t, err)
				assert.Equal(t, stale.Id, cached.Id)
				return
			}
			require.Zero(t, code)
			_, err = cacheGetTokenByKey(token.Key)
			require.Error(t, err)
			if mode == "edit" {
				fresh, err := GetTokenByKey(token.Key, false)
				require.NoError(t, err)
				assert.Equal(t, "new metadata", fresh.Name)
				return
			}
			_, err = GetTokenByKey(token.Key, false)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			replacement := createReserveTestToken(t, 70)
			fresh, err := GetTokenByKey(replacement.Key, false)
			require.NoError(t, err)
			assert.Equal(t, replacement.Id, fresh.Id)
		})
	}
}

// 拦截真实驱动的提交回执。两个分支均执行真实事务，并让客户端收到相同的断连错误。
type lostCommitPool struct {
	gorm.ConnPool
	pool    *sql.DB
	applied bool
}
type lostCommitTx struct {
	*sql.Tx
	applied bool
}

func (p lostCommitPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	return &lostCommitTx{tx, p.applied}, nil
}

func (tx lostCommitTx) Commit() error {
	var err error
	if tx.applied {
		err = tx.Tx.Commit()
	} else {
		err = tx.Tx.Rollback()
	}
	if err != nil {
		return err
	}
	return context.DeadlineExceeded
}

func LoseCommitForTest(t *testing.T, applied bool, run func()) {
	t.Helper()
	before := DB
	pool, err := DB.DB()
	require.NoError(t, err)
	DB = before.Session(&gorm.Session{Context: t.Context(), NewDB: true})
	DB.Statement.ConnPool = lostCommitPool{pool, pool, applied}
	defer func() { DB = before }()
	run()
}

func TokenTestDB(t *testing.T, dialect string) {
	t.Helper()
	openCodingMigrationDB(t, dialect)
	resetBatchUpdateTestState(t)
	useUserCacheMiniRedis(t)
}

type failReserveHook struct {
	after bool
	fired atomic.Bool
}

func (h *failReserveHook) failure(cmd redis.Cmder, after bool) error {
	if h.after == after && cmd.Name() == "eval" && strings.Contains(fmt.Sprint(cmd.Args()[1]), "local remain =") && h.fired.CompareAndSwap(false, true) {
		return context.DeadlineExceeded
	}
	return nil
}

func (h *failReserveHook) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	return ctx, h.failure(cmd, false)
}

func (h *failReserveHook) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	return h.failure(cmd, true)
}

func (h *failReserveHook) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}

func (h *failReserveHook) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestTokenQuotaRedisRecovery(t *testing.T) {
	for _, after := range []bool{false, true} {
		t.Run(fmt.Sprintf("after=%t", after), func(t *testing.T) {
			TokenTestDB(t, "sqlite")
			require.NoError(t, DB.AutoMigrate(&Token{}))
			common.BatchUpdateEnabled = true
			token := createReserveTestToken(t, 100)
			_, err := GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			h := &failReserveHook{after: after}
			common.RDB.AddHook(h)
			ok, err := TryReserveTokenQuota(token.Id, token.Key, 80, false)
			require.True(t, h.fired.Load())
			require.NoError(t, err)
			require.True(t, ok)
			require.Equal(t, 20, getTokenFromDB(t, token.Id).RemainQuota)
			old, err := common.RDB.HGet(t.Context(), getTokenCacheKey(token.Key), "RemainQuota").Int()
			require.NoError(t, err)
			if after {
				require.Equal(t, 20, old)
			} else {
				require.Equal(t, 100, old)
			}
			_, err = cacheGetTokenByKey(token.Key)
			require.Error(t, err)
			ok, err = TryReserveTokenQuota(token.Id, token.Key, 50, false)
			require.NoError(t, err)
			require.False(t, ok)
			live, err := GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			require.Equal(t, 20, live.RemainQuota)
			require.Equal(t, 80, live.UsedQuota)
			require.Zero(t, pendingTokenQuota(token.Id))
		})
	}
}

func TestTokenHydrationCommitFailure(t *testing.T) {
	TokenTestDB(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&Token{}))
	token := createReserveTestToken(t, 100)
	for _, applied := range []bool{false, true} {
		LoseCommitForTest(t, applied, func() {
			_, err := cacheInitToken(token)
			require.ErrorIs(t, err, context.DeadlineExceeded)
			require.Zero(t, common.RDB.Exists(t.Context(), getTokenCacheKey(token.Key)).Val())
		})
	}
}

func TestTokenBatchCommitRecoveryMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			TokenTestDB(t, dialect)
			require.NoError(t, DB.AutoMigrate(&Token{}))
			common.BatchUpdateEnabled = true
			for _, failure := range []string{"rejected", "lost-commit", "lost-rollback"} {
				t.Run(failure, func(t *testing.T) {
					token := createReserveTestToken(t, 100)
					ok, err := TryReserveTokenQuota(token.Id, token.Key, 80, false)
					require.NoError(t, err)
					require.True(t, ok)
					if failure == "rejected" {
						require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("reject_token_batch", func(tx *gorm.DB) { tx.AddError(errors.New("batch rejected")) }))
						batchUpdate()
						require.NoError(t, DB.Callback().Update().Remove("reject_token_batch"))
					} else {
						LoseCommitForTest(t, failure == "lost-commit", func() { require.ErrorContains(t, flushTokenQuota(token.Id), "commit uncertain") })
					}
					require.Equal(t, -80, pendingTokenQuota(token.Id))
					if failure == "lost-commit" {
						require.Equal(t, 20, getTokenFromDB(t, token.Id).RemainQuota)
					} else {
						require.Equal(t, 100, getTokenFromDB(t, token.Id).RemainQuota)
					}
					require.NoError(t, common.RDB.Del(t.Context(), getTokenCacheKey(token.Key)).Err())
					ok, err = TryReserveTokenQuota(token.Id, token.Key, 50, false)
					require.NoError(t, err)
					require.False(t, ok)
					batchUpdate()
					batchUpdate()
					require.Zero(t, pendingTokenQuota(token.Id))
					stored := getTokenFromDB(t, token.Id)
					require.Equal(t, 20, stored.RemainQuota)
					require.Equal(t, 80, stored.UsedQuota)
				})
			}
		})
	}
}

func TestTokenBatchNoRedisAndShutdown(t *testing.T) {
	TokenTestDB(t, "sqlite")
	common.RedisEnabled = false
	common.BatchUpdateEnabled = true
	require.NoError(t, DB.AutoMigrate(&Token{}))
	token := createReserveTestToken(t, 100)
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 80))
	live, err := GetTokenByKey(token.Key, true)
	require.NoError(t, err)
	require.Equal(t, 20, live.RemainQuota)
	ok, err := TryReserveTokenQuota(token.Id, token.Key, 50, false)
	require.NoError(t, err)
	require.False(t, ok)
	require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 10))
	results := make(chan bool, 2)
	for range 2 {
		go func() {
			ok, err := TryReserveTokenQuota(token.Id, token.Key, 20, false)
			assert.NoError(t, err)
			results <- ok
		}()
	}
	require.NotEqual(t, <-results, <-results)
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 5))
	t.Cleanup(func() { tokenBatchesClosing.Store(false) })
	require.NoError(t, ShutdownTokenQuotaBatches(t.Context()))
	require.Zero(t, pendingTokenQuota(token.Id))
	require.Equal(t, 5, getTokenFromDB(t, token.Id).RemainQuota)
	require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 2))
	require.Equal(t, 7, getTokenFromDB(t, token.Id).RemainQuota)
}

func TestTokenTaskAdjustmentHydrationMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			TokenTestDB(t, dialect)
			require.NoError(t, DB.AutoMigrate(&Token{}, &User{}, &Task{}, &Channel{}, &TaskBillingLogOutbox{}))
			user := User{Id: 1, Username: "task-quota", Quota: 1000}
			require.NoError(t, DB.Create(&user).Error)
			for _, mode := range []string{"refund", "increase", "decrease"} {
				t.Run(mode, func(t *testing.T) {
					token := createReserveTestToken(t, 100)
					task := Task{TaskID: mode, UserId: 1, Quota: 80, PrivateData: TaskPrivateData{TokenId: token.Id, FundingRefunded: mode == "refund", RefundPending: mode == "refund"}}
					require.NoError(t, DB.Create(&task).Error)
					ready, resume := make(chan struct{}), make(chan struct{})
					firstRead := make(chan struct{}, 1)
					require.NoError(t, DB.Callback().Update().After("gorm:update").Register("pause_task_token", func(tx *gorm.DB) {
						if tx.Statement.Table == "tokens" {
							close(ready)
							<-resume
						}
					}))
					require.NoError(t, DB.Callback().Query().After("gorm:query").Register("observe_lookup", func(tx *gorm.DB) {
						if tx.Statement.Table == "tokens" {
							if _, ok := tx.Statement.ConnPool.(gorm.TxCommitter); !ok {
								select {
								case firstRead <- struct{}{}:
								default:
								}
							}
						}
					}))
					defer DB.Callback().Update().Remove("pause_task_token")
					defer DB.Callback().Query().Remove("observe_lookup")
					want, target := 80, 100
					if mode == "decrease" {
						want, target = 120, 60
					}
					if mode == "refund" {
						want = 180
					}
					done := make(chan error, 1)
					go func() {
						if mode == "refund" {
							_, err := task.CompleteRefundWithReason(t.Context(), "failed")
							done <- err
							return
						}
						_, err := task.SettleQuotaWithLog(t.Context(), target, nil)
						done <- err
					}()
					select {
					case <-ready:
					case err := <-done:
						t.Fatalf("task update did not run: %v", err)
					case <-time.After(5 * time.Second):
						t.Fatal("task update timeout")
					}
					observed := make(chan *Token, 1)
					go func() { v, err := GetTokenByKey(token.Key, false); assert.NoError(t, err); observed <- v }()
					select {
					case <-firstRead:
					case <-time.After(3 * time.Second):
						t.Error("cold read did not begin before commit")
					}
					if tokenStateLock(token.Id).TryLock() {
						tokenStateLock(token.Id).Unlock()
						t.Error("task did not own quota lock")
					}
					close(resume)
					require.NoError(t, <-done)
					live := <-observed
					require.NotNil(t, live)
					require.Equal(t, want, live.RemainQuota)
					require.Equal(t, want, getTokenFromDB(t, token.Id).RemainQuota)
					cached, err := cacheGetTokenByKey(token.Key)
					require.NoError(t, err)
					require.Equal(t, want, cached.RemainQuota)
					require.Equal(t, 100-want, cached.UsedQuota)
				})
			}
		})
	}
}

func TestTokenBatchAmbiguousBalanceBlocksSpending(t *testing.T) {
	TokenTestDB(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&Token{}))
	common.BatchUpdateEnabled = true
	token := createReserveTestToken(t, 100)
	t.Cleanup(func() { uncertainTokenBatches.Delete(token.Id) })
	ok, err := TryReserveTokenQuota(token.Id, token.Key, 80, false)
	require.NoError(t, err)
	require.True(t, ok)
	LoseCommitForTest(t, true, func() { require.ErrorContains(t, flushTokenQuota(token.Id), "commit uncertain") })
	require.NoError(t, DB.Model(&token).Update("remain_quota", 150).Error)
	ok, err = TryReserveTokenQuota(token.Id, token.Key, 50, false)
	require.ErrorContains(t, err, "requires reconciliation")
	require.ErrorIs(t, err, ErrQuotaCommitUnknown)
	require.False(t, ok)
	_, err = GetTokenByKey(token.Key, false)
	require.ErrorContains(t, err, "requires reconciliation")
	require.Equal(t, -80, pendingTokenQuota(token.Id))
	require.Equal(t, 150, getTokenFromDB(t, token.Id).RemainQuota)
	require.NoError(t, DB.Model(&token).Update("remain_quota", 20).Error)
	require.NoError(t, flushTokenQuota(token.Id))
	require.Zero(t, pendingTokenQuota(token.Id))
	require.Equal(t, 20, getTokenFromDB(t, token.Id).RemainQuota)
}

// 在真实 RESP 回复到达客户端时断开连接，迫使 go-redis 在一次 Eval 内重发相同命令。
type quotaReplyLoss struct {
	net.Conn
	armed   *atomic.Bool
	replies *atomic.Int32
	quota   bool
}

func (c *quotaReplyLoss) Write(p []byte) (int, error) {
	c.quota = bytes.Contains(p, []byte("local function applyQuota()"))
	return c.Conn.Write(p)
}

func (c *quotaReplyLoss) Read(p []byte) (int, error) {
	n, err := c.Conn.Read(p)
	if c.quota && n > 0 && p[0] == ':' {
		if c.armed.CompareAndSwap(true, false) {
			c.replies.Add(1)
			_ = c.Conn.Close()
			return 0, io.EOF
		}
		if c.replies.Load() > 0 {
			c.replies.Add(1)
		}
	}
	return n, err
}

func TestTokenQuotaLostRedisReply(t *testing.T) {
	for _, kind := range []string{"reserve", "refund", "extra", "task-refund", "task-extra"} {
		t.Run(kind, func(t *testing.T) {
			TokenTestDB(t, "sqlite")
			require.NoError(t, DB.AutoMigrate(&Token{}))
			common.BatchUpdateEnabled = true
			original := common.RDB
			addr := os.Getenv("TEST_REDIS_ADDR")
			if addr == "" {
				addr = original.Options().Addr
			}
			host, _, err := net.SplitHostPort(addr)
			require.NoError(t, err)
			require.True(t, net.ParseIP(host).IsLoopback() || host == "localhost")
			var armed atomic.Bool
			var replies atomic.Int32
			client := redis.NewClient(&redis.Options{Addr: addr, Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return &quotaReplyLoss{Conn: conn, armed: &armed, replies: &replies}, nil
			}})
			common.RDB = client
			token := createReserveTestToken(t, 100)
			defer func() {
				common.RDB = original
				client.Del(context.Background(), getTokenCacheKey(token.Key))
				client.Close()
			}()
			require.Positive(t, client.Options().MaxRetries)
			if os.Getenv("TEST_REDIS_ADDR") != "" {
				info, err := client.Info(t.Context(), "server").Result()
				require.NoError(t, err)
				t.Log(strings.Split(info, "\n")[1])
			}
			_, err = GetTokenByKey(token.Key, false)
			require.NoError(t, err)
			armed.Store(true)
			delta := -80
			switch kind {
			case "reserve":
				ok, err := TryReserveTokenQuota(token.Id, token.Key, 80, false)
				require.NoError(t, err)
				require.True(t, ok)
			case "refund":
				delta = 80
				require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 80))
			case "extra":
				require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 80))
			case "task-refund", "task-extra":
				require.NoError(t, DB.AutoMigrate(&User{}, &Channel{}, &Task{}, &TaskBillingLogOutbox{}))
				require.NoError(t, DB.Create(&User{Id: 1, Username: "quota-retry", Quota: 300}).Error)
				task := Task{TaskID: kind, UserId: 1, Quota: 80, PrivateData: TaskPrivateData{TokenId: token.Id, FundingRefunded: kind == "task-refund", RefundPending: kind == "task-refund"}}
				require.NoError(t, DB.Create(&task).Error)
				if kind == "task-refund" {
					delta = 80
					_, err = task.CompleteRefund(t.Context())
				} else {
					_, err = task.SettleQuota(t.Context(), 160)
				}
				require.NoError(t, err)
			}
			require.EqualValues(t, 2, replies.Load(), "the first integer reply was lost and the retry returned a second one")
			if strings.HasPrefix(kind, "task-") {
				require.Zero(t, pendingTokenQuota(token.Id))
				require.Equal(t, 100+delta, getTokenFromDB(t, token.Id).RemainQuota)
			} else {
				require.Equal(t, delta, pendingTokenQuota(token.Id))
				require.Equal(t, 100, getTokenFromDB(t, token.Id).RemainQuota)
			}
			cached, err := cacheGetTokenByKey(token.Key)
			require.NoError(t, err)
			require.Equal(t, 100+delta, cached.RemainQuota)
			require.Equal(t, -delta, cached.UsedQuota)
			batchUpdate()
			require.Zero(t, pendingTokenQuota(token.Id))
			db := getTokenFromDB(t, token.Id)
			require.Equal(t, cached.RemainQuota, db.RemainQuota)
			require.Equal(t, cached.UsedQuota, db.UsedQuota)
		})
	}
}

func TestTokenBatchDeferredSettlementMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			TokenTestDB(t, dialect)
			require.NoError(t, DB.AutoMigrate(&Token{}))
			common.BatchUpdateEnabled = true
			for _, applied := range []bool{false, true} {
				for _, delta := range []int{-30, 20} {
					t.Run(fmt.Sprintf("committed=%v/delta=%d", applied, delta), func(t *testing.T) {
						token := createReserveTestToken(t, 100)
						t.Cleanup(func() { uncertainTokenBatches.Delete(token.Id) })
						ok, err := TryReserveTokenQuota(token.Id, token.Key, 40, false)
						require.NoError(t, err)
						require.True(t, ok)
						LoseCommitForTest(t, applied, func() { require.ErrorContains(t, flushTokenQuota(token.Id), "commit uncertain") })
						require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("token_offline", func(tx *gorm.DB) {
							if tx.Statement.Table == "tokens" {
								tx.AddError(context.DeadlineExceeded)
							}
						}))
						if delta < 0 {
							err = DecreaseTokenQuota(token.Id, token.Key, -delta)
						} else {
							err = IncreaseTokenQuota(token.Id, token.Key, delta)
						}
						require.NoError(t, err)
						require.Equal(t, -40, pendingTokenQuota(token.Id))
						for _, unlimited := range []bool{false, true} {
							ok, err = TryReserveTokenQuota(token.Id, token.Key, 1, unlimited)
							require.Error(t, err)
							require.False(t, ok)
						}
						require.NoError(t, DB.Callback().Query().Remove("token_offline"))
						batchUpdate()
						batchUpdate()
						require.Zero(t, pendingTokenQuota(token.Id))
						db := getTokenFromDB(t, token.Id)
						require.Equal(t, 60+delta, db.RemainQuota)
						require.Equal(t, 40-delta, db.UsedQuota)
						cached, err := cacheGetTokenByKey(token.Key)
						require.NoError(t, err)
						require.Equal(t, db.RemainQuota, cached.RemainQuota)
						require.Equal(t, db.UsedQuota, cached.UsedQuota)
					})
				}
			}
		})
	}
}

func FlushTokenBatchForTest(id int) error { return flushTokenQuota(id) }
func FlushBatchForTest()                  { batchUpdate() }

func BillingTimeForTest(t *testing.T, at int64) {
	t.Helper()
	taskLogProducers.Lock()
	prev := taskLogProducers.now
	taskLogProducers.now = func() int64 { return at }
	taskLogProducers.Unlock()
	t.Cleanup(func() { taskLogProducers.Lock(); taskLogProducers.now = prev; taskLogProducers.Unlock() })
}

// 返回提交错误后仍让真实驱动事务留在数据库中，直到另一连接进入核对。
type delayedTaskPool struct {
	gorm.ConnPool
	pool    *sql.DB
	first   atomic.Bool
	pending chan *sql.Tx
	probing chan struct{}
}
type delayedTaskTx struct {
	*sql.Tx
	owner *delayedTaskPool
	sent  bool
}

func (p *delayedTaskPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	first := p.first.CompareAndSwap(false, true)
	if !first {
		select {
		case p.probing <- struct{}{}:
		default:
		}
	}
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	if first {
		return &delayedTaskTx{Tx: tx, owner: p}, nil
	}
	return tx, nil
}
func (tx *delayedTaskTx) Commit() error {
	tx.sent = true
	tx.owner.pending <- tx.Tx
	return context.DeadlineExceeded
}
func (tx *delayedTaskTx) Rollback() error {
	if tx.sent {
		return sql.ErrTxDone
	}
	return tx.Tx.Rollback()
}

func TaskCommitWindowForTest(t *testing.T, apply bool, mutate func() error, inspect func()) {
	t.Helper()
	before := DB
	pool, err := before.DB()
	require.NoError(t, err)
	driver := &delayedTaskPool{ConnPool: pool, pool: pool, pending: make(chan *sql.Tx, 1), probing: make(chan struct{}, 1)}
	DB = before.Session(&gorm.Session{Context: t.Context(), NewDB: true})
	DB.Statement.ConnPool = driver
	defer func() { DB = before }()
	done := make(chan error, 1)
	go func() { done <- mutate() }()
	var tx *sql.Tx
	select {
	case tx = <-driver.pending:
	case err := <-done:
		t.Fatalf("transaction did not reach commit: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("commit timeout")
	}
	defer tx.Rollback()
	select {
	case <-driver.probing:
	case <-time.After(3 * time.Second):
		t.Fatal("no receipt reconciliation")
	}
	inspect()
	if apply {
		err = tx.Commit()
	} else {
		err = tx.Rollback()
	}
	require.NoError(t, err)
	result := <-done
	state := TaskTransactionOutcome(result)
	if result != nil {
		require.ErrorIs(t, result, context.DeadlineExceeded)
	}
	if state == TaskCommitPending {
		var pending *pendingTaskCommit
		require.ErrorAs(t, result, &pending)
		state, err = pending.receipt.waitForCommit(t.Context())
		require.NoError(t, err)
	}
	if apply {
		require.Equal(t, TaskCommitted, state)
	} else {
		require.Equal(t, TaskRolledBack, state)
	}

}

func TestTokenBatchDeferredSecondCommitLost(t *testing.T) {
	TokenTestDB(t, "sqlite")
	common.BatchUpdateEnabled = true
	require.NoError(t, DB.AutoMigrate(&Token{}))
	token := createReserveTestToken(t, 100)
	t.Cleanup(func() { uncertainTokenBatches.Delete(token.Id) })
	ok, err := TryReserveTokenQuota(token.Id, token.Key, 40, false)
	require.NoError(t, err)
	require.True(t, ok)
	LoseCommitForTest(t, true, func() { require.ErrorContains(t, flushTokenQuota(token.Id), "commit uncertain") })
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("block_batch", func(tx *gorm.DB) { tx.AddError(context.DeadlineExceeded) }))
	require.NoError(t, DecreaseTokenQuota(token.Id, token.Key, 30))
	require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 7))
	require.NoError(t, DB.Callback().Query().Remove("block_batch"))
	// 第一个批次已核实，第二个实际提交后又丢回执，最后的退款仍须保留。
	var updates atomic.Int32
	require.NoError(t, DB.Callback().Update().After("gorm:update").Register("lose_deferred_ack", func(tx *gorm.DB) {
		if tx.Statement.Table == "tokens" && updates.Add(1) == 1 {
			// 真实提交后制造断连，让外层 COMMIT 不能再确认结果。
			if err := tx.Statement.ConnPool.(gorm.TxCommitter).Commit(); err != nil {
				tx.AddError(err)
			}
		}
	}))
	require.ErrorContains(t, flushTokenQuota(token.Id), "commit uncertain")
	require.NoError(t, DB.Callback().Update().Remove("lose_deferred_ack"))
	require.Equal(t, 30, getTokenFromDB(t, token.Id).RemainQuota)
	require.NoError(t, flushTokenQuota(token.Id))
	require.NoError(t, flushTokenQuota(token.Id))
	require.Equal(t, 37, getTokenFromDB(t, token.Id).RemainQuota)
	cached, err := cacheGetTokenByKey(token.Key)
	require.NoError(t, err)
	require.Equal(t, 37, cached.RemainQuota)
	require.Equal(t, 63, cached.UsedQuota)
}

// 回滚已经释放了数据库锁，但业务侧还没收到回执。让另一调用在该窗口真实提交。
type rollbackThenPool struct {
	commit bool
	gorm.ConnPool
	pool  *sql.DB
	after func()
	armed atomic.Bool
}
type rollbackThenTx struct {
	commit bool
	*sql.Tx
	after func()
}

func (p *rollbackThenPool) BeginTx(ctx context.Context, opts *sql.TxOptions) (gorm.ConnPool, error) {
	tx, err := p.pool.BeginTx(ctx, opts)
	if err != nil {
		return nil, err
	}
	if p.armed.CompareAndSwap(true, false) {
		return &rollbackThenTx{p.commit, tx, p.after}, nil
	}
	return tx, nil
}
func (tx *rollbackThenTx) Commit() error {
	if tx.commit {
		if err := tx.Tx.Commit(); err != nil {
			return err
		}
		tx.after()
		return nil
	}
	if err := tx.Tx.Rollback(); err != nil {
		return err
	}
	tx.after()
	return context.DeadlineExceeded
}

func rollbackBeforeReceipt(t *testing.T, run func() error, after func()) error {
	t.Helper()
	prev := DB
	pool, err := prev.DB()
	require.NoError(t, err)
	driver := &rollbackThenPool{ConnPool: pool, pool: pool, after: after}
	driver.armed.Store(true)
	DB = prev.Session(&gorm.Session{Context: t.Context(), NewDB: true})
	DB.Statement.ConnPool = driver
	defer func() { DB = prev }()
	return run()
}

func TestBillingTaskSubmissionReusedSQLiteID(t *testing.T) {
	for _, enabled := range []bool{true, false} {
		for _, shift := range []int64{0, 5} {
			t.Run(fmt.Sprintf("consume=%t/shift=%d", enabled, shift), func(t *testing.T) {
				TokenTestDB(t, "sqlite")
				require.NoError(t, DB.AutoMigrate(&User{}, &Channel{}, &Task{}, &TaskBillingLogOutbox{}))
				old := common.LogConsumeEnabled
				common.LogConsumeEnabled = enabled
				defer func() { common.LogConsumeEnabled = old }()
				at := time.Now().Unix()
				BillingTimeForTest(t, at)
				for _, u := range []User{{Id: 1, Username: "one", AffCode: "first"}, {Id: 2, Username: "two", AffCode: "second"}} {
					require.NoError(t, DB.Create(&u).Error)
				}
				a := Task{TaskID: "task-a", UserId: 1, Quota: 40, PrivateData: TaskPrivateData{Execution: &TaskExecutionSnapshot{RequestID: "first"}}}
				b := Task{TaskID: "task-b", UserId: 2, Quota: 40, PrivateData: TaskPrivateData{Execution: &TaskExecutionSnapshot{RequestID: "second"}}}
				err := rollbackBeforeReceipt(t, a.Insert, func() {
					BillingTimeForTest(t, at+shift)
					require.NoError(t, b.Insert())
				})
				require.Positive(t, a.ID)
				require.Equal(t, a.ID, b.ID)
				require.Equal(t, at, a.PrivateData.SubmissionTime)
				require.Equal(t, at+shift, b.PrivateData.SubmissionTime)
				require.ErrorIs(t, err, ErrTaskReceiptConflict)
				require.Equal(t, TaskCommitConflict, TaskTransactionOutcome(err))
				require.False(t, a.SubmissionCommitted())
				require.Equal(t, b.ID, a.ID)
				require.True(t, b.SubmissionCommitted())
				require.NotEqual(t, a.PrivateData.SubmissionAttempt, b.PrivateData.SubmissionAttempt)
				decision := SubmissionDecision{task: &a, disputed: true}
				require.Equal(t, TaskCommitConflict, decision.Resolve(&a, err))
				require.Equal(t, b.ID, a.ID)
				var users []User
				require.NoError(t, DB.Order("id").Find(&users).Error)
				require.Zero(t, users[0].RequestCount)
				require.EqualValues(t, 1, users[1].RequestCount)
				var rows []TaskBillingLogOutbox
				require.NoError(t, DB.Find(&rows).Error)
				if enabled {
					require.Len(t, rows, 1)
					var payload taskBillingPayload
					require.NoError(t, common.UnmarshalJsonStr(string(rows[0].Payload), &payload))
					require.Equal(t, "second", payload.InitialRequestID)
					require.Equal(t, "task-b", payload.PublicTaskID)
					require.Equal(t, b.PrivateData.SubmissionAttempt, payload.Attempt)
					require.EqualValues(t, at+shift, payload.Delta.CreatedAt)
					// 仅尝试号相符，但初始请求归属不符，也不能签收。
					payload.InitialRequestID = "first"
					body, err := common.Marshal(payload)
					require.NoError(t, err)
					require.NoError(t, DB.Model(&rows[0]).Update("payload", string(body)).Error)
					require.False(t, b.SubmissionCommitted())
					require.Positive(t, b.ID)
				} else {
					require.Empty(t, rows)
				}
			})
		}
	}
}

func TestBillingRefundAttemptOwnershipMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, cold := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/cold=%t", dialect, cold), func(t *testing.T) {
				TokenTestDB(t, dialect)
				require.NoError(t, DB.AutoMigrate(&Task{}, &User{}))
				id := 903221
				if addr := os.Getenv("TEST_REDIS_ADDR"); addr != "" {
					host, _, err := net.SplitHostPort(addr)
					require.NoError(t, err)
					require.True(t, net.ParseIP(host).IsLoopback() || host == "localhost")
					client := redis.NewClient(&redis.Options{Addr: addr})
					old := common.RDB
					common.RDB = client
					version, err := client.Info(t.Context(), "server").Result()
					require.NoError(t, err)
					t.Log(strings.Split(version, "\n")[1])
					defer func() {
						client.Del(context.Background(), getUserCacheKey(id), getUserAuthVersionKey(id), getUserAuthFenceKey(id))
						client.Close()
						common.RDB = old
					}()
				}
				user := User{Id: id, Username: "credit", Quota: 60, AuthVersion: 1}
				require.NoError(t, DB.Create(&user).Error)
				a := Task{TaskID: "refund-task", UserId: id, Quota: 40, BillingSettleRevision: 7, PrivateData: TaskPrivateData{RefundPending: true}}
				require.NoError(t, DB.Create(&a).Error)
				b := a
				require.NoError(t, populateUserCache(user))
				err := rollbackBeforeReceipt(t, func() error { return a.RefundFunding(t.Context()) }, func() {
					if cold {
						require.NoError(t, invalidateUserCache(id))
					}
					require.NoError(t, b.RefundFunding(t.Context()))
					require.NotEmpty(t, b.PrivateData.BillingAttempt)
				})
				require.ErrorIs(t, err, ErrTaskReceiptConflict)
				require.Equal(t, 100, getUserQuotaFromDB(t, id))
				cached, err := cacheGetUserBase(id)
				require.NoError(t, err)
				require.Equal(t, 100, cached.Quota)
				require.NoError(t, a.RefundFunding(t.Context()))
				ok, err := TryReserveUserQuota(id, 101)
				require.NoError(t, err)
				require.False(t, ok)
				require.Equal(t, 100, getUserQuotaFromDB(t, id))
				cached, err = cacheGetUserBase(id)
				require.NoError(t, err)
				require.Equal(t, 100, cached.Quota)
			})
		}
	}
}

func TestBillingTaskRetrySupersedesReceipt(t *testing.T) {
	for _, kind := range []string{"delta", "funding"} {
		for _, recovery := range []string{"retry", "restart-retry", "restart-recheck"} {
			t.Run(kind+"/"+recovery, func(t *testing.T) {
				db, _, _ := setupIsolatedClickHouseLogs(t)
				require.NoError(t, migrateClickHouseLogDB())
				require.NoError(t, DB.AutoMigrate(&User{}, &Task{}, &Channel{}, &TaskBillingLogOutbox{}, &BillingStatement{}, &BillingCompletionReceipt{}))
				old := common.LogConsumeEnabled
				common.LogConsumeEnabled = true
				defer func() { common.LogConsumeEnabled = old }()
				t.Setenv("LOG_WRITER_ASYNC", "false")
				require.NoError(t, StartLogWriter())
				at := time.Now().Unix() - 5
				BillingTimeForTest(t, at)
				user := User{Id: 1, Username: "retry", Quota: 60, UsedQuota: 40}
				require.NoError(t, DB.Create(&user).Error)
				task := Task{TaskID: "receipt-retry", Quota: 40, UserId: 1, BillingSettleRevision: 7}
				if kind == "funding" {
					task.PrivateData.RefundPending = true
				} else {
					task.BillingSettlePending = true
					task.BillingPendingTarget = 70
				}
				require.NoError(t, DB.Create(&task).Error)
				run := func() error {
					if kind == "funding" {
						return task.RefundFunding(t.Context())
					}
					_, err := task.SettleQuota(t.Context(), 70)
					return err
				}
				require.NoError(t, DB.Callback().Create().Before("gorm:create").Register("block_delta_probe", func(tx *gorm.DB) {
					if _, ok := tx.Statement.Clauses["ON CONFLICT"]; ok {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
				require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("block_revision_probe", func(tx *gorm.DB) {
					if kind == "funding" && tx.Statement.Table == "tasks" && tx.Statement.Context.Value(taskBillingReceiptKey{}) == nil {
						tx.AddError(context.DeadlineExceeded)
					}
				}))
				LoseCommitForTest(t, false, func() { require.Equal(t, TaskCommitPending, TaskTransactionOutcome(run())) })
				if recovery != "retry" {
					ShutdownLogWriter()
					files := pendingGapFiles(t)
					require.Len(t, files, 1)
					require.Contains(t, files[0], taskCheckpointPrefix)
					taskLogProducers.Lock()
					for id, r := range taskLogProducers.unresolved {
						if r.taskID == task.ID {
							delete(taskLogProducers.unresolved, id)
						}
					}
					taskLogProducers.Unlock()
					require.NoError(t, StartLogWriter())
					require.ErrorContains(t, WaitLogWriterDrained(t.Context(), time.Second), "gap")
				}
				require.NoError(t, DB.Callback().Create().Remove("block_delta_probe"))
				require.NoError(t, DB.Callback().Query().Remove("block_revision_probe"))
				require.EqualValues(t, 1, CountInFlightTaskBillingLogs(0, at+1))
				taskLogProducers.Lock()
				var first taskBillingReceipt
				for _, r := range taskLogProducers.unresolved {
					if r.taskID == task.ID {
						first = r
					}
				}
				taskLogProducers.Unlock()
				require.NotEmpty(t, first.attempt)
				if recovery == "restart-recheck" {
					require.NoError(t, ReconcileTaskBillingCommits(t.Context(), at+1, at+5))
					require.Empty(t, pendingGapFiles(t))
					require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
				}
				BillingTimeForTest(t, at+2)
				require.NoError(t, run())
				require.Zero(t, CountInFlightTaskBillingLogs(0, at+1))
				if kind == "funding" {
					_, err := task.CompleteRefund(t.Context())
					require.NoError(t, err)
				}
				state, err := first.waitForCommit(t.Context())
				require.NoError(t, err)
				require.Equal(t, TaskCommitConflict, state)
				require.NoError(t, FlushTaskBillingLogs(t.Context(), 5))
				require.NoError(t, ReconcileTaskBillingCommits(t.Context(), 0, at+5))
				ShutdownLogWriter()
				require.Empty(t, pendingGapFiles(t))
				require.NoError(t, StartLogWriter())
				require.NoError(t, WaitLogWriterDrained(t.Context(), time.Second))
				var rows []Log
				require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&rows).Error)
				require.Len(t, rows, 1)
				require.EqualValues(t, at+2, rows[0].CreatedAt)
				if kind == "funding" {
					require.Equal(t, 100, getUserQuotaFromDB(t, 1))
					require.Equal(t, LogTypeRefund, rows[0].Type)
				} else {
					require.Equal(t, 30, getUserQuotaFromDB(t, 1))
					require.Equal(t, LogTypeConsume, rows[0].Type)
				}
			})
		}
	}
}

func TestBillingSubmissionCheckpointFailure(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			TokenTestDB(t, dialect)
			t.Setenv("LOG_WRITER_SPOOL_DIR", t.TempDir())
			t.Setenv("LOG_SYNC_FALLBACK_SPOOL_DIR", t.TempDir())
			common.RedisEnabled, common.BatchUpdateEnabled = false, true
			require.NoError(t, DB.AutoMigrate(&User{}, &Token{}))
			user := createReserveTestUser(t, 100)
			token := createReserveTestToken(t, 100)
			ok, err := TryReserveUserQuota(user.Id, 40)
			require.NoError(t, err)
			require.True(t, ok)
			ok, err = TryReserveTokenQuota(token.Id, token.Key, 40, false)
			require.NoError(t, err)
			require.True(t, ok)
			task := &Task{ID: 2, TaskID: "retry-handoff", UserId: user.Id, Quota: 10, PrivateData: TaskPrivateData{TokenId: token.Id, BillingSource: "wallet"}}
			d := SubmissionDecision{task: task, requestID: "checkpoint"}
			d.SetReservation(40, 40)
			d.retain(taskBillingReceipt{attempt: "attempt", key: "task_initial:2", at: time.Now().Unix()})
			path := d.marker
			require.FileExists(t, path)
			require.NoError(t, IncreaseUserQuota(user.Id, 40, false))
			require.NoError(t, IncreaseTokenQuota(token.Id, token.Key, 40))
			require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("stop_token_flush", func(tx *gorm.DB) {
				if tx.Statement.Table == "tokens" {
					tx.AddError(context.DeadlineExceeded)
				}
			}))
			d.Complete()
			body, err := os.ReadFile(path)
			require.NoError(t, err)
			require.Contains(t, string(body), "stage=funding_confirmed")
			require.Contains(t, string(body), "stage=token_unconfirmed")
			require.NotContains(t, string(body), "stage=complete")
			require.NotContains(t, string(body), token.Key)
			require.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
			require.Equal(t, 60, getTokenFromDB(t, token.Id).RemainQuota)
			require.NoError(t, DB.Callback().Update().Remove("stop_token_flush"))
			d.Complete()
			d.Complete()
			require.NoFileExists(t, path)
			batchUpdate()
			require.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
			require.Equal(t, 100, getTokenFromDB(t, token.Id).RemainQuota)
			require.Zero(t, getTokenFromDB(t, token.Id).UsedQuota)
		})
	}
}

func TestBillingRefundUnknownWalletRecovery(t *testing.T) {
	openCodingMigrationDB(t, "sqlite")
	resetBatchUpdateTestState(t)
	server := useUserCacheMiniRedis(t)
	require.NoError(t, DB.AutoMigrate(&User{}, &Task{}))
	user := createReserveTestUser(t, 60)
	task := Task{TaskID: "refund-unknown", UserId: user.Id, Quota: 40, PrivateData: TaskPrivateData{RefundPending: true}}
	require.NoError(t, DB.Create(&task).Error)
	require.NoError(t, populateUserCache(user))
	server.SetError("redis temporarily unavailable")
	require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("probe_unavailable", func(tx *gorm.DB) {
		if tx.Statement.Table == "tasks" && tx.Statement.Context.Value(taskBillingReceiptKey{}) == nil {
			tx.AddError(context.DeadlineExceeded)
		}
	}))
	LoseCommitForTest(t, true, func() {
		require.Equal(t, TaskCommitPending, TaskTransactionOutcome(task.RefundFunding(t.Context())))
	})
	require.NoError(t, DB.Callback().Query().Remove("probe_unavailable"))
	require.Equal(t, 100, getUserQuotaFromDB(t, user.Id))
	ok, err := TryReserveUserQuota(user.Id, 80)
	require.Error(t, err)
	require.False(t, ok)
	server.SetError("")
	require.NoError(t, ReconcileTaskBillingCommits(t.Context(), 0, time.Now().Unix()+1))
	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, 100, cached.Quota)
	ok, err = TryReserveUserQuota(user.Id, 80)
	require.NoError(t, err)
	require.True(t, ok)
	require.Equal(t, 20, getUserQuotaFromDB(t, user.Id))
	cached, err = cacheGetUserBase(user.Id)
	require.NoError(t, err)
	require.Equal(t, 20, cached.Quota)
}

func TestBillingWalletCreditDuringRefundRebuild(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		for _, mode := range []string{"topup", "checkin", "batch", "offline"} {
			t.Run(dialect+"/"+mode, func(t *testing.T) {
				TokenTestDB(t, dialect)
				require.NoError(t, DB.AutoMigrate(&User{}, &TopUp{}, &Task{}, &Checkin{}, &Log{}))
				user := createReserveTestUser(t, 60)
				task := Task{TaskID: "refund-with-credit", UserId: user.Id, Quota: 40, BillingSettleRevision: 7, PrivateData: TaskPrivateData{RefundPending: true}}
				require.NoError(t, DB.Create(&task).Error)
				if mode == "offline" {
					common.RedisEnabled = false
				} else if addr := os.Getenv("TEST_REDIS_ADDR"); addr != "" {
					host, _, err := net.SplitHostPort(addr)
					require.NoError(t, err)
					require.True(t, host == "localhost" || net.ParseIP(host).IsLoopback())
					old := common.RDB
					client := redis.NewClient(&redis.Options{Addr: addr})
					common.RDB = client
					defer func() {
						client.Del(context.Background(), getUserCacheKey(user.Id), getUserAuthVersionKey(user.Id), getUserAuthFenceKey(user.Id))
						client.Close()
						common.RDB = old
					}()
					version, err := client.Info(t.Context(), "server").Result()
					require.NoError(t, err)
					t.Log(strings.Split(version, "\n")[1])
				}
				before := common.QuotaPerUnit
				common.QuotaPerUnit = 25
				defer func() { common.QuotaPerUnit = before }()
				require.NoError(t, populateUserCache(user))
				common.BatchUpdateEnabled = mode == "batch" || mode == "offline"
				if common.BatchUpdateEnabled {
					require.NoError(t, DecreaseUserQuota(user.Id, 10, false))
				}
				order := createEpayTestOrder(t, user.Id, "credit-overlap", PaymentProviderEpay, common.TopUpStatusPending)
				prev := DB
				pool, err := DB.DB()
				require.NoError(t, err)
				called := false
				driver := &rollbackThenPool{commit: true, ConnPool: pool, pool: pool, after: func() {
					called = true
					require.Equal(t, 110, getUserQuotaFromDB(t, user.Id))
					require.NoError(t, task.RefundFunding(t.Context()))
					require.Equal(t, 150, getUserQuotaFromDB(t, user.Id))
				}}
				driver.armed.Store(true)
				DB = prev.Session(&gorm.Session{Context: t.Context(), NewDB: true})
				DB.Statement.ConnPool = driver
				defer func() { DB = prev }()
				if mode == "checkin" {
					_, err = userCheckinWithTransaction(&Checkin{UserId: user.Id, CheckinDate: "2025-11-10", QuotaAwarded: 50}, user.Id, 50)
				} else {
					_, err = RechargeEpay(order.TradeNo, "alipay", "127.0.0.1")
				}
				require.NoError(t, err)
				require.True(t, called)
				want := 150
				if common.BatchUpdateEnabled {
					want -= 10
				}
				if common.RedisEnabled {
					base, err := cacheGetUserBase(user.Id)
					require.NoError(t, err)
					require.Equal(t, want, base.Quota)
				}
				ok, err := TryReserveUserQuota(user.Id, want+1)
				require.NoError(t, err)
				require.False(t, ok)
				_, err = AdjustUserQuota(user.Id, common.RoleRootUser, "subtract", 20)
				require.NoError(t, err)
				batchUpdate()
				require.Equal(t, want-20, getUserQuotaFromDB(t, user.Id))
				if common.RedisEnabled {
					base, err := cacheGetUserBase(user.Id)
					require.NoError(t, err)
					require.Equal(t, want-20, base.Quota)
				}
			})
		}
	}
}

func TestBillingWalletFallbackInvalidatesHotBalance(t *testing.T) {
	openCodingMigrationDB(t, "sqlite")
	resetBatchUpdateTestState(t)
	redisServer := useUserCacheMiniRedis(t)
	require.NoError(t, DB.AutoMigrate(&User{}))
	user := createReserveTestUser(t, 100)
	require.NoError(t, populateUserCache(user))
	redisServer.SetError("unavailable")
	ok, err := TryReserveUserQuota(user.Id, 80)
	require.NoError(t, err)
	require.True(t, ok)
	redisServer.SetError("")
	ok, err = TryReserveUserQuota(user.Id, 50)
	require.NoError(t, err)
	require.False(t, ok)
	cached, err := GetUserCache(user.Id)
	require.NoError(t, err)
	require.Equal(t, 20, cached.Quota)
	require.Equal(t, 20, getUserQuotaFromDB(t, user.Id))
}

func TestBillingWalletLostRedisReply(t *testing.T) {
	for _, kind := range []string{"reserve", "credit", "debit"} {
		t.Run(kind, func(t *testing.T) {
			TokenTestDB(t, "sqlite")
			require.NoError(t, DB.AutoMigrate(&User{}))
			common.BatchUpdateEnabled = true
			u := createReserveTestUser(t, 100)
			previous := common.RDB
			addr := os.Getenv("TEST_REDIS_ADDR")
			if addr == "" {
				addr = previous.Options().Addr
			}
			host, _, err := net.SplitHostPort(addr)
			require.NoError(t, err)
			require.True(t, host == "localhost" || net.ParseIP(host).IsLoopback())
			var armed atomic.Bool
			var replies atomic.Int32
			client := redis.NewClient(&redis.Options{Addr: addr, Dialer: func(ctx context.Context, network, addr string) (net.Conn, error) {
				conn, err := new(net.Dialer).DialContext(ctx, network, addr)
				if err != nil {
					return nil, err
				}
				return &quotaReplyLoss{Conn: conn, armed: &armed, replies: &replies}, nil
			}})
			common.RDB = client
			defer func() {
				common.RDB = previous
				client.Del(context.Background(), getUserCacheKey(u.Id), getUserAuthVersionKey(u.Id), getUserAuthFenceKey(u.Id))
				client.Close()
			}()
			if os.Getenv("TEST_REDIS_ADDR") != "" {
				info, err := client.Info(t.Context(), "server").Result()
				require.NoError(t, err)
				t.Log(strings.Split(info, "\n")[1])
			}
			require.NoError(t, invalidateUserCache(u.Id))
			require.NoError(t, populateUserCache(u))
			armed.Store(true)
			want := 60
			switch kind {
			case "reserve":
				ok, err := TryReserveUserQuota(u.Id, 40)
				require.NoError(t, err)
				require.True(t, ok)
			case "debit":
				require.NoError(t, DecreaseUserQuota(u.Id, 40, false))
			case "credit":
				want = 140
				require.NoError(t, IncreaseUserQuota(u.Id, 40, false))
			}
			require.EqualValues(t, 2, replies.Load())
			require.Equal(t, want-100, walletDelta(u.Id))
			batchUpdate()
			require.Equal(t, want, getUserQuotaFromDB(t, u.Id))
			base, err := cacheGetUserBase(u.Id)
			require.NoError(t, err)
			require.Equal(t, want, base.Quota)
		})
	}
}

func TestBillingWalletDebitBeforeCacheRefresh(t *testing.T) {
	TokenTestDB(t, "sqlite")
	require.NoError(t, DB.AutoMigrate(&User{}, &Task{}, &Channel{}, &TaskBillingLogOutbox{}))
	user := createReserveTestUser(t, 100)
	require.NoError(t, populateUserCache(user))
	task := Task{UserId: user.Id, TaskID: "debit-handoff", Quota: 10}
	require.NoError(t, DB.Create(&task).Error)
	prev := DB
	pool, err := DB.DB()
	require.NoError(t, err)
	atCommit := make(chan struct{})
	resume := make(chan struct{})
	driver := &rollbackThenPool{ConnPool: pool, pool: pool, commit: true, after: func() { close(atCommit); <-resume }}
	driver.armed.Store(true)
	DB = prev.Session(&gorm.Session{Context: t.Context(), NewDB: true})
	DB.Statement.ConnPool = driver
	defer func() { DB = prev }()
	done := make(chan error, 1)
	go func() { _, err := task.SettleQuota(t.Context(), 90); done <- err }()
	select {
	case err := <-done:
		t.Fatalf("no debit commit: %v", err)
	case <-atCommit:
	case <-time.After(5 * time.Second):
		t.Fatal("no debit commit")
	}
	// 主库只剩 20，旧缓存仍为 100，预扣必须等到余额校准。
	guard := walletLock(user.Id)
	if guard.TryLock() {
		guard.Unlock()
		t.Error("wallet released before debit handoff")
	}
	ready := make(chan struct{})
	charged := make(chan bool, 1)
	go func() {
		close(ready)
		ok, err := TryReserveUserQuota(user.Id, 50)
		assert.NoError(t, err)
		charged <- ok
	}()
	<-ready
	close(resume)
	require.NoError(t, <-done)
	require.False(t, <-charged)
	require.Equal(t, 20, getUserQuotaFromDB(t, user.Id))
	cached, err := cacheGetUserBase(user.Id)
	require.NoError(t, err)
	require.Equal(t, 20, cached.Quota)
}

func TestBillingRevokedSettlementMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			TokenTestDB(t, dialect)
			require.NoError(t, DB.AutoMigrate(&User{}, &Token{}, &Task{}, &Channel{}, &Log{}, &TaskBillingLogOutbox{}, &UserSession{}, &UserAccessToken{}))
			u := createReserveTestUser(t, 1000)
			token := createReserveTestToken(t, 1000)
			require.Equal(t, u.Id, token.UserId)
			task := Task{TaskID: "soft-owner", UserId: u.Id, Quota: 100, PrivateData: TaskPrivateData{TokenId: token.Id, BillingTokenRef: AccessTokenFingerprint(token.Key)}}
			require.NoError(t, DB.Create(&task).Error)
			common.BatchUpdateEnabled = true
			ok, err := TryReserveUserQuota(u.Id, 100)
			require.NoError(t, err)
			require.True(t, ok)
			ok, err = TryReserveTokenQuota(token.Id, token.Key, 100, false)
			require.NoError(t, err)
			require.True(t, ok)
			UpdateUserUsedQuotaAndRequestCount(u.Id, 100)
			require.NoError(t, token.Delete())
			_, err = u.Delete()
			require.NoError(t, err)
			require.ErrorIs(t, SettleTokenDelta(u.Id+1, token.Id, token.Key, -10), gorm.ErrRecordNotFound)
			require.ErrorIs(t, SettleTokenDelta(u.Id, token.Id, token.Key+"other", -10), gorm.ErrRecordNotFound)
			require.NoError(t, SettleWalletDelta(u.Id, -40))
			require.NoError(t, SettleTokenDelta(u.Id, token.Id, token.Key, -40))
			UpdateUserUsedQuota(u.Id, 40)
			batchUpdate()
			common.BatchUpdateEnabled = false
			require.ErrorIs(t, DecreaseUserQuota(u.Id, 1, true), gorm.ErrRecordNotFound)
			require.ErrorIs(t, IncreaseUserQuota(u.Id, 1, true), gorm.ErrRecordNotFound)
			require.NoError(t, DecreaseUserQuota(u.Id, 0, true))
			require.NoError(t, IncreaseUserQuota(u.Id, 0, true))
			delta, err := task.SettleQuota(t.Context(), 120)
			require.NoError(t, err)
			require.Equal(t, 20, delta)
			var stored User
			var original Token
			require.NoError(t, DB.Unscoped().First(&stored, u.Id).Error)
			require.NoError(t, DB.Unscoped().First(&original, token.Id).Error)
			require.True(t, stored.DeletedAt.Valid)
			require.True(t, original.DeletedAt.Valid)
			require.Equal(t, 840, stored.Quota)
			require.Equal(t, 160, stored.UsedQuota)
			require.EqualValues(t, 1, stored.RequestCount)
			require.Equal(t, 840, original.RemainQuota)
			require.Equal(t, 160, original.UsedQuota)
			require.NoError(t, task.RefundFunding(t.Context()))
			refunded, err := task.CompleteRefund(t.Context())
			require.NoError(t, err)
			require.Equal(t, 120, refunded)
			require.NoError(t, DB.Unscoped().First(&stored, u.Id).Error)
			require.NoError(t, DB.Unscoped().First(&original, token.Id).Error)
			require.Equal(t, 960, stored.Quota)
			require.Equal(t, 40, stored.UsedQuota)
			require.Equal(t, 960, original.RemainQuota)
			require.Equal(t, 40, original.UsedQuota)
			_, err = GetTokenByKey(token.Key, false)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
			_, err = GetUserCache(u.Id)
			require.ErrorIs(t, err, gorm.ErrRecordNotFound)
		})
	}
}

func TestBillingSubscriptionRefundReceiptMatrix(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			openCodingMigrationDB(t, dialect)
			require.NoError(t, DB.AutoMigrate(&UserSubscription{}, &SubscriptionPreConsumeRecord{}))
			db, err := DB.DB()
			require.NoError(t, err)
			db.SetMaxOpenConns(1)
			for _, mode := range []string{"marker-failure", "lost-commit", "lost-rollback", "unresolved"} {
				t.Run(mode, func(t *testing.T) {
					sub := UserSubscription{UserId: 9, AmountUsed: 620, AmountTotal: 2000, Status: "active"}
					require.NoError(t, DB.Create(&sub).Error)
					record := SubscriptionPreConsumeRecord{UserId: 9, UserSubscriptionId: sub.Id, RequestId: mode, PreConsumed: 100, Status: "consumed"}
					require.NoError(t, DB.Create(&record).Error)
					refund := func() error { return RefundSubscriptionReservation(mode, 20) }
					switch mode {
					case "marker-failure":
						var adjusted bool
						markerErr := errors.New("marker refused")
						require.NoError(t, DB.Callback().Update().Before("gorm:update").Register("reject_refund_marker", func(tx *gorm.DB) {
							if _, ok := tx.Statement.Model.(*SubscriptionPreConsumeRecord); ok {
								var balance int64
								if err := tx.Session(&gorm.Session{NewDB: true}).Model(&UserSubscription{}).Where("id=?", sub.Id).Pluck("amount_used", &balance).Error; err != nil {
									tx.AddError(err)
									return
								}
								adjusted = balance == 500
								tx.AddError(markerErr)
							}
						}))
						// rc.53 起数据库错误经 protectDatabaseError 包装：对外文案是安全提示，
						// 原始 cause 仍在 Unwrap 链里，用 errors.Is 识别。
						refundErr := refund()
						require.ErrorIs(t, refundErr, markerErr)
						require.ErrorContains(t, refundErr, "Database error, please contact the administrator")
						require.NoError(t, DB.Callback().Update().Remove("reject_refund_marker"))
						require.True(t, adjusted)
					case "lost-commit", "lost-rollback":
						LoseCommitForTest(t, mode == "lost-commit", func() {
							err := refund()
							if mode == "lost-commit" {
								require.NoError(t, err)
							} else {
								require.Error(t, err)
								require.NotErrorIs(t, err, ErrQuotaCommitUnknown)
							}
						})
					case "unresolved":
						reads := 0
						require.NoError(t, DB.Callback().Query().Before("gorm:query").Register("probe_error", func(tx *gorm.DB) {
							if _, ok := tx.Statement.Dest.(*SubscriptionPreConsumeRecord); ok {
								reads++
								if reads == 2 {
									tx.AddError(context.DeadlineExceeded)
								}
							}
						}))
						LoseCommitForTest(t, true, func() { require.ErrorIs(t, refund(), ErrQuotaCommitUnknown) })
						require.NoError(t, DB.Callback().Query().Remove("probe_error"))
					}
					require.NoError(t, DB.First(&sub, sub.Id).Error)
					require.NoError(t, DB.First(&record, record.Id).Error)
					if mode == "marker-failure" || mode == "lost-rollback" {
						require.EqualValues(t, 620, sub.AmountUsed)
						require.Equal(t, "consumed", record.Status)
					} else {
						require.EqualValues(t, 500, sub.AmountUsed)
						require.Equal(t, "refunded", record.Status)
					}
					require.NoError(t, refund())
					require.NoError(t, RefundSubscriptionPreConsume(mode))
					require.NoError(t, DB.First(&sub, sub.Id).Error)
					require.EqualValues(t, 500, sub.AmountUsed)
					require.NoError(t, DB.First(&record, record.Id).Error)
					require.Equal(t, "refunded", record.Status)
				})
			}
		})
	}
}

func TestBillingMidjourneySubmissionClickHouse(t *testing.T) {
	db, _, _ := setupIsolatedClickHouseLogs(t)
	require.NoError(t, migrateClickHouseLogDB())
	require.NoError(t, DB.AutoMigrate(&Midjourney{}, &Token{}, &Channel{}, &TaskBillingLogOutbox{}))
	old, export, redisEnabled := common.LogConsumeEnabled, common.DataExportEnabled, common.RedisEnabled
	common.LogConsumeEnabled, common.DataExportEnabled, common.RedisEnabled = true, false, false
	t.Cleanup(func() {
		common.LogConsumeEnabled, common.DataExportEnabled, common.RedisEnabled = old, export, redisEnabled
	})
	t.Setenv("LOG_WRITER_ASYNC", "false")
	require.NoError(t, StartLogWriter())
	defer ShutdownLogWriter()
	u := User{Username: "accepted", Quota: 500}
	require.NoError(t, DB.Create(&u).Error)
	tok := Token{UserId: u.Id, Key: "midjourney-test", RemainQuota: 300}
	require.NoError(t, DB.Create(&tok).Error)
	ch := Channel{Name: "mj"}
	require.NoError(t, DB.Create(&ch).Error)
	for _, applied := range []bool{false, true} {
		task := Midjourney{UserId: u.Id, ChannelId: ch.Id, TokenId: tok.Id, BillingTokenRef: AccessTokenFingerprint(tok.Key), MjId: fmt.Sprintf("mj-%t", applied), Quota: 100}
		require.NoError(t, task.FreezeSubmissionLog(nil, RecordConsumeLogParams{ModelName: "mj_imagine"}))
		require.NoError(t, task.Insert())
		stale := task
		LoseCommitForTest(t, applied, func() {
			charged, err := task.ChargeWithLog(t.Context())
			require.Equal(t, applied, charged)
			if applied {
				require.NoError(t, err)
			} else {
				require.Error(t, err)
			}
		})
		charged, err := stale.ChargeWithLog(t.Context())
		require.NoError(t, err)
		require.Equal(t, !applied, charged)
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.Equal(t, 400, u.Quota)
		require.NoError(t, stale.RefundWithLog(t.Context(), nil, "mj_imagine", "failed"))
		stale.DeliverRefundLog()
		if applied {
			// 故障同时丢失了消费日志认领的回执，模拟租约和退款退避到期。
			pending, err := CountPendingTaskBillingLogs(t.Context(), 0, common.GetTimestamp()+1)
			require.NoError(t, err)
			require.EqualValues(t, 2, pending)
			require.NoError(t, DB.Model(&TaskBillingLogOutbox{}).Where("task_id=? AND delivered_at=0", -int64(task.Id)).Updates(map[string]any{"claim_until": 0, "next_retry_at": 0}).Error)
		}
		for range 2 {
			require.NoError(t, FlushTaskBillingLogs(t.Context(), 20))
		}
		require.NoError(t, DB.First(&u, u.Id).Error)
		require.Equal(t, 500, u.Quota)
		require.NoError(t, DB.First(&tok, tok.Id).Error)
		require.Equal(t, 300, tok.RemainQuota)
	}
	var rows []Log
	require.NoError(t, db.Raw("SELECT * FROM logs FINAL").Scan(&rows).Error)
	require.Len(t, rows, 4)
	counts := map[int]int{}
	for _, row := range rows {
		counts[row.Type]++
		require.Equal(t, 100, row.Quota)
		require.Equal(t, tok.Id, row.TokenId)
	}
	require.Equal(t, map[int]int{LogTypeConsume: 2, LogTypeRefund: 2}, counts)
	require.Empty(t, pendingGapFiles(t))
}

func TestBillingMidjourneyOptionSnapshot(t *testing.T) {
	db := newLogStatsTestDB(t)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()
	require.NoError(t, db.AutoMigrate(&Channel{}, &Midjourney{}, &TaskBillingLogOutbox{}))
	user := User{Username: "snapshot", Quota: 1000}
	channel := Channel{Name: "snapshot"}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&channel).Error)
	old := taskLogOptionsSnapshot()
	set := func(consume, export bool) {
		common.OptionMapRWMutex.Lock()
		common.LogConsumeEnabled, common.DataExportEnabled = consume, export
		common.OptionMapRWMutex.Unlock()
	}
	defer set(old.consume, old.export)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest("POST", "/mj/submit/imagine", nil)
	c.Set("username", user.Username)
	c.Set(common.UpstreamRequestIdKey, "original-reply")
	var billed int64
	for i, mode := range []string{"on", "off", "concurrent", "concurrent"} {
		task := Midjourney{UserId: user.Id, MjId: fmt.Sprintf("snapshot-%d", i), Action: "IMAGINE", ChannelId: channel.Id, Quota: 10}
		c.Set(common.RequestIdKey, task.MjId)
		set(mode == "on", mode != "on")
		start, done := make(chan struct{}), make(chan struct{})
		go func() {
			defer close(done)
			<-start
			if mode == "concurrent" {
				set(true, false)
				set(false, true)
			}
		}()
		close(start)
		err := task.FreezeSubmissionLog(c, RecordConsumeLogParams{ModelName: "mj_imagine", TokenName: "original-token", Other: NewLogOther()})
		<-done
		require.NoError(t, err)
		require.NoError(t, task.Insert())
		var frozen taskBillingPayload
		require.NoError(t, common.UnmarshalJsonStr(string(task.BillingIntent), &frozen))
		require.Equal(t, frozen.ConsumeDisabled, frozen.Export)
		if mode != "concurrent" {
			require.Equal(t, mode == "off", frozen.ConsumeDisabled)
		}
		if frozen.ConsumeDisabled {
			require.Empty(t, frozen.Delta.UpstreamRequestId)
		} else {
			billed++
			require.Equal(t, "original-reply", frozen.Delta.UpstreamRequestId)
			require.Equal(t, "original-token", frozen.Delta.TokenName)
		}
		set(frozen.ConsumeDisabled, !frozen.Export)
		charged, err := task.ChargeWithLog(t.Context())
		require.NoError(t, err)
		require.True(t, charged)
		var n int64
		require.NoError(t, db.Model(&Log{}).Where("type=?", LogTypeConsume).Count(&n).Error)
		require.Equal(t, billed, n)
	}
}
