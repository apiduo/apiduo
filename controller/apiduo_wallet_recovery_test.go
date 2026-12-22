package controller

import (
	"context"
	"fmt"
	"net"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/require"
)

func walletRecoveryFixture(t *testing.T) (*model.User, *model.Token, *redis.Client) {
	t.Helper()
	u, tok := setupResponsesWSRequestTest(t)
	// APIDUO:wallet-test:BEGIN
	notify := common.QuotaRemindEnabled
	common.QuotaRemindEnabled = false
	t.Cleanup(func() { common.QuotaRemindEnabled = notify })
	// APIDUO:wallet-test:END
	addr := os.Getenv("TEST_REDIS_ADDR")
	if addr == "" {
		addr = miniredis.RunT(t).Addr()
	}
	host, _, err := net.SplitHostPort(addr)
	require.NoError(t, err)
	require.True(t, host == "localhost" || net.ParseIP(host).IsLoopback())
	client := redis.NewClient(&redis.Options{Addr: addr, DB: 11, MaxRetries: -1})
	if os.Getenv("TEST_REDIS_ADDR") != "" {
		version, err := client.Info(t.Context(), "server").Result()
		require.NoError(t, err)
		t.Log(strings.Split(version, "\n")[1])
	}
	prev := common.BatchUpdateEnabled
	common.RedisEnabled, common.RDB, common.BatchUpdateEnabled = true, client, false
	t.Cleanup(func() {
		common.BatchUpdateEnabled = prev
		k := fmt.Sprintf("user:%d", u.Id)
		_ = client.Del(context.Background(), k, "auth:user:fence:{"+k+"}", "auth:user:version:{"+k+"}", "token:"+common.GenerateHMAC(tok.Key)).Err()
		_ = client.Close()
	})
	return u, tok, client
}

func TestBillingWalletContinuousRedisFailure(t *testing.T) {
	for _, mode := range []string{"reserved", "zero", "trusted", "mid-request"} {
		t.Run(mode, func(t *testing.T) { runWalletOutage(t, mode) })
	}
}
func runWalletOutage(t *testing.T, mode string) {
	u, tok, client := walletRecoveryFixture(t)
	start, tokenStart, pre := 1000, 100, 30
	if mode == "trusted" {
		start, tokenStart = 20000000, 20000000
		require.NoError(t, model.DB.Model(u).Update("quota", start).Error)
		require.NoError(t, model.DB.Model(tok).Update("remain_quota", tokenStart).Error)
	}
	if mode == "zero" {
		pre = 0
	}
	offline := redis.NewClient(&redis.Options{Addr: "127.0.0.1:0", MaxRetries: -1})
	require.Error(t, offline.Ping(t.Context()).Err())
	defer offline.Close()
	router := gin.New()
	router.GET("/spend", middleware.TokenAuth(), func(c *gin.Context) {
		info := &relaycommon.RelayInfo{UserId: c.GetInt("id"), TokenId: c.GetInt("token_id"), TokenKey: c.GetString("token_key"), ForcePreConsume: mode != "trusted"}
		info.UserSetting.BillingPreference = "wallet_only"
		if err := service.PreConsumeBilling(c, pre, info); err != nil {
			c.String(500, "%v", err)
			return
		}
		// APIDUO:wallet-test:BEGIN
		if mode == "trusted" || mode == "zero" {
			require.Zero(t, info.Billing.GetPreConsumedQuota())
		} else {
			require.Equal(t, 30, info.Billing.GetPreConsumedQuota())
		}
		if mode == "mid-request" {
			common.RDB = offline
		}
		// APIDUO:wallet-test:END
		if err := service.SettleBilling(c, info, 40); err != nil {
			c.String(500, "%v", err)
			return
		}
		c.Status(204)
	})
	run := func(want int) {
		w := httptest.NewRecorder()
		r := httptest.NewRequest("GET", "/spend", nil)
		r.Header.Set("Authorization", "Bearer sk-"+tok.Key)
		router.ServeHTTP(w, r)
		require.Equal(t, want, w.Code, w.Body.String())
	}
	_, err := model.GetUserCache(u.Id)
	require.NoError(t, err)
	_, err = model.GetTokenByKey(tok.Key, false)
	require.NoError(t, err)
	if mode != "mid-request" {
		common.RDB = offline
	}
	run(204)
	run(204)
	require.NoError(t, model.DB.Model(u).Updates(map[string]any{"status": common.UserStatusDisabled, "auth_version": 2}).Error)
	run(403)
	require.NoError(t, model.DB.Model(u).Updates(map[string]any{"status": common.UserStatusEnabled, "auth_version": 3}).Error)
	common.RDB = client
	hot := start
	if mode == "mid-request" {
		hot -= 30
	}
	require.Equal(t, fmt.Sprint(hot), client.HGet(t.Context(), fmt.Sprintf("user:%d", u.Id), "Quota").Val())
	ok, err := model.TryReserveUserQuota(u.Id, start-79)
	require.NoError(t, err)
	require.False(t, ok)
	user, err := model.GetUserCache(u.Id)
	require.NoError(t, err)
	require.Equal(t, start-80, user.Quota)
	require.EqualValues(t, 3, user.AuthVersion)
	require.NoError(t, model.DB.First(tok, tok.Id).Error)
	require.Equal(t, tokenStart-80, tok.RemainQuota)
	require.NoError(t, model.DB.First(u, u.Id).Error)
	require.Equal(t, start-80, u.Quota)
	require.NoError(t, model.SetUserAuthVersionFence(u.Id, 4))
	_, err = model.GetUserCache(u.Id)
	require.ErrorIs(t, err, model.ErrUserAuthCachePending)
}

type walletPublicationPause struct {
	armed          atomic.Bool
	drop, executed atomic.Bool
	paused, resume chan struct{}
}

func (h *walletPublicationPause) BeforeProcess(ctx context.Context, cmd redis.Cmder) (context.Context, error) {
	a := cmd.Args()
	if cmd.Name() == "eval" && len(a) > 15 && fmt.Sprint(a[15]) == "1" && strings.Contains(fmt.Sprint(a[1]), "CacheMAC") && h.armed.CompareAndSwap(true, false) {
		close(h.paused)
		select {
		case <-h.resume:
		case <-time.After(8 * time.Second):
			return ctx, context.DeadlineExceeded
		}
	}
	return ctx, nil
}
func (h *walletPublicationPause) AfterProcess(_ context.Context, cmd redis.Cmder) error {
	a := cmd.Args()
	if cmd.Name() == "eval" && len(a) > 15 && fmt.Sprint(a[15]) == "1" && strings.Contains(fmt.Sprint(a[1]), "CacheMAC") && cmd.Err() == nil && h.drop.CompareAndSwap(true, false) {
		h.executed.Store(true)
		return context.DeadlineExceeded
	}
	return nil
}
func (*walletPublicationPause) BeforeProcessPipeline(ctx context.Context, _ []redis.Cmder) (context.Context, error) {
	return ctx, nil
}
func (*walletPublicationPause) AfterProcessPipeline(context.Context, []redis.Cmder) error { return nil }

func TestBillingWalletDiscountCancellationDuringRebuild(t *testing.T) {
	testWalletDiscountPublication(t, false)
}
func TestBillingWalletColdPublicationLostAck(t *testing.T) {
	testWalletDiscountPublication(t, true)
}
func testWalletDiscountPublication(t *testing.T, cold bool) {
	u, _, client := walletRecoveryFixture(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Task{}, &model.AuditLog{}))
	settings := u.GetSetting()
	settings.ApiduoDiscounts = []byte(`[{"groups":"*","models":"*","rate":0.4}]`)
	require.NoError(t, model.UpdateUserSetting(u.Id, settings))
	price := func(base *model.UserBase) float64 {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		info := &relaycommon.RelayInfo{UserId: u.Id, UserSetting: base.GetSetting(), UsingGroup: "default", UserGroup: "default", OriginModelName: "test"}
		return helper.HandleGroupRatio(c, info).GroupRatio
	}
	initial, err := model.GetUserCache(u.Id)
	require.NoError(t, err)
	require.Equal(t, 0.4, price(initial))
	common.BatchUpdateEnabled = !cold
	ok, err := model.TryReserveUserQuota(u.Id, 20)
	require.NoError(t, err)
	require.True(t, ok)
	task := model.Task{TaskID: "setting-refresh", Quota: 40, UserId: u.Id, PrivateData: model.TaskPrivateData{RefundPending: true}}
	require.NoError(t, model.DB.Create(&task).Error)
	h := &walletPublicationPause{paused: make(chan struct{}), resume: make(chan struct{})}
	client.AddHook(h)
	h.armed.Store(true)
	done := make(chan error, 1)
	if cold {
		require.NoError(t, client.Del(t.Context(), fmt.Sprintf("user:%d", u.Id)).Err())
		h.drop.Store(true)
		go func() {
			fresh, err := model.GetUserCache(u.Id)
			if err == nil && len(fresh.GetSetting().ApiduoDiscounts) > 0 {
				err = fmt.Errorf("stale discount served on failed publication")
			}
			done <- err
		}()
	} else {
		go func() { done <- task.RefundFunding(t.Context()) }()
	}
	select {
	case <-h.paused:
	case err := <-done:
		t.Fatalf("publication not paused: %v", err)
	case <-time.After(6 * time.Second):
		t.Fatal("no publication")
	}
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Set("id", u.Id+1)
	c.Set("role", common.RoleRootUser)
	c.Set("username", "operator")
	c.Params = gin.Params{{Key: "id", Value: fmt.Sprint(u.Id)}}
	c.Request = httptest.NewRequest("PUT", "/api/user/discounts", strings.NewReader(`{"rules":[]}`))
	c.Request.Header.Set("Content-Type", "application/json")
	UpdateUserDiscounts(c)
	close(h.resume)
	require.NoError(t, <-done)
	require.Contains(t, w.Body.String(), `"success":true`)
	want := 1020
	if cold {
		require.True(t, h.executed.Load())
		require.Zero(t, client.Exists(t.Context(), fmt.Sprintf("user:%d", u.Id)).Val())
		want = 980
	}
	current, err := model.GetUserCache(u.Id)
	require.NoError(t, err)
	require.Empty(t, current.GetSetting().ApiduoDiscounts)
	require.Equal(t, 1.0, price(current))
	require.Equal(t, want, current.Quota)
	require.Equal(t, initial.AuthVersion, current.AuthVersion)
	require.NoError(t, model.FlushSubmissionWallet(u.Id))
	require.NoError(t, model.DB.First(u, u.Id).Error)
	require.Equal(t, want, u.Quota)
	require.Equal(t, fmt.Sprint(want), client.HGet(t.Context(), fmt.Sprintf("user:%d", u.Id), "Quota").Val())
}
