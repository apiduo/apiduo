package controller

import (
	"context"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAdminResetCodingPlanRouteScopeRule(t *testing.T) {
	rule, ok := middleware.AccessTokenRouteRule("POST /api/apiduo/admin/coding/subscriptions/:id/reset")
	require.True(t, ok, "admin reset route must declare an access token rule")
	assert.Equal(t, "scope", rule.Kind())
	assert.Equal(t, "billing:write", rule.Scope())
}

func TestAdminResetCodingPlanSubscriptionHTTP(t *testing.T) {
	require.NoError(t, i18n.Init())
	previousDB, previousLogDB := model.DB, model.LOG_DB
	previousMain, previousLog := common.MainDatabaseType(), common.LogDatabaseType()
	previousMaster, previousSQLite := common.IsMasterNode, common.SQLitePath
	common.SQLitePath = filepath.Join(t.TempDir(), "reset.db")
	common.IsMasterNode = true
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	t.Setenv("SQL_DSN", "local")
	t.Setenv("LOG_SQL_DSN", "")
	t.Cleanup(func() {
		common.IsMasterNode, common.SQLitePath = previousMaster, previousSQLite
		common.SetDatabaseTypes(previousMain, previousLog)
		if sqlDB, err := model.DB.DB(); err == nil {
			_ = sqlDB.Close()
		}
		model.DB, model.LOG_DB = previousDB, previousLogDB
	})
	require.NoError(t, model.InitDB())
	require.NoError(t, model.InitLogDB())
	db := model.DB
	require.NoError(t, authz.Init(db))
	admin := model.User{Username: "reset-operator", Role: common.RoleAdminUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "resetop"}
	require.NoError(t, db.Create(&admin).Error)
	model.PurgeSubscriptionPlanCache()
	t.Cleanup(func() { _ = model.PurgeSubscriptionPlanCache() })
	require.NoError(t, model.SetCodingPlanEnabled(true))

	server := miniredis.RunT(t)
	client := redis.NewClient(&redis.Options{Addr: server.Addr()})
	previousRedisEnabled, previousRDB := common.RedisEnabled, common.RDB
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		_ = client.FlushAll(context.Background()).Err()
		common.RedisEnabled, common.RDB = previousRedisEnabled, previousRDB
		_ = client.Close()
	})
	require.NoError(t, client.Set(t.Context(), "coding:v4:gate:ready", "1", 0).Err())

	user := model.User{Username: "card-holder", Role: common.RoleCommonUser, Status: common.UserStatusEnabled, AuthVersion: 1, AffCode: "holder"}
	require.NoError(t, db.Create(&user).Error)
	_, ordinarySession := createAccessTokenTestSession(t, user.Id, "holder-browser")
	_, adminSession := createAccessTokenTestSession(t, admin.Id, "admin-browser")
	readPAT, _ := createScopedAccessToken(t, admin.Id, 0, "billing:read")
	walletPAT, _ := createScopedAccessToken(t, admin.Id, 0, "wallet:write")
	writePAT, _ := createScopedAccessToken(t, admin.Id, 0, "billing:write")

	const base = "/api/apiduo/admin/coding/subscriptions/"
	engine := gin.New()
	group := engine.Group(base, middleware.DisableCache(), middleware.AdminAuth())
	group.POST(":id/reset", AdminResetCodingPlanSubscription)
	group.POST(":id/resets", AdminGrantCodingPlanResets)

	newSub := func(mutate func(*model.UserSubscription)) model.UserSubscription {
		now := common.GetTimestamp()
		sub := model.UserSubscription{
			UserId: user.Id, PlanId: 7, AmountTotal: 10000, AmountUsed: 400,
			StartTime: now - 60, EndTime: now + 3600, Status: "active", CodingEnabled: true,
			CodingWindow5hQuota: 1000, CodingWindowWeekQuota: 2000,
			CodingConcurrencyLimit: 4, CodingTokenLimit: 4,
			CodingWindowShortSeconds: 18000, CodingWindowLongSeconds: 604800,
			CodingResetTotal: 1, CodingResetUsed: 0,
		}
		if mutate != nil {
			mutate(&sub)
		}
		require.NoError(t, db.Create(&sub).Error)
		return sub
	}
	seedWindows := func(subID int, shortUsed, longUsed int64) {
		nowMs := time.Now().UnixMilli()
		bucket := nowMs / 60000
		center := float64(bucket*60000 + 30000)
		ctx := t.Context()
		require.NoError(t, client.ZAdd(ctx, "coding:v4:window:short:subscription:"+strconv.Itoa(subID), &redis.Z{Score: center, Member: bucket}).Err())
		require.NoError(t, client.HSet(ctx, "coding:v4:window:short:quota:"+strconv.Itoa(subID), bucket, strconv.FormatInt(shortUsed, 10)+":0").Err())
		require.NoError(t, client.Set(ctx, "coding:v4:window:short:used:"+strconv.Itoa(subID), shortUsed, time.Hour).Err())
		require.NoError(t, client.ZAdd(ctx, "coding:v4:window:long:subscription:"+strconv.Itoa(subID), &redis.Z{Score: center, Member: bucket}).Err())
		require.NoError(t, client.HSet(ctx, "coding:v4:window:long:quota:"+strconv.Itoa(subID), bucket, strconv.FormatInt(longUsed, 10)+":0").Err())
		require.NoError(t, client.Set(ctx, "coding:v4:window:long:used:"+strconv.Itoa(subID), longUsed, time.Hour).Err())
	}
	windowKeysCount := func(subID int) int64 {
		return client.Exists(t.Context(),
			"coding:v4:window:short:subscription:"+strconv.Itoa(subID),
			"coding:v4:window:long:subscription:"+strconv.Itoa(subID),
			"coding:v4:window:long:used:"+strconv.Itoa(subID),
		).Val()
	}
	call := func(token, id, body string) codingPlanEnvelope {
		return decodeCodingPlanEnvelope(t, accessTokenRequest(engine, http.MethodPost, base+id+"/reset", token, "", body))
	}

	// 鉴权矩阵：匿名 401；普通用户 403；billing:read / wallet:write 均不能代客清窗。
	sub := newSub(nil)
	path := base + strconv.Itoa(sub.Id) + "/reset"
	anon := accessTokenRequest(engine, http.MethodPost, path, "", "", "")
	require.Equal(t, http.StatusUnauthorized, anon.Code)
	for _, tc := range []struct {
		token, code string
	}{
		{ordinarySession, "AUTH_INSUFFICIENT_PRIVILEGE"},
		{readPAT, "ACCESS_TOKEN_SCOPE_DENIED"},
		{walletPAT, "ACCESS_TOKEN_SCOPE_DENIED"},
	} {
		resp := accessTokenRequest(engine, http.MethodPost, path, tc.token, "", "")
		require.Equal(t, http.StatusForbidden, resp.Code, tc.code)
		assert.Equal(t, tc.code, decodeCodingPlanEnvelope(t, resp).Code)
	}
	// 订阅属主本人持有 wallet:write PAT 也不能借管理端绕过用户侧归属语义之外的能力（必须走 billing:write 管理员令牌）。
	ownerPAT, _ := createScopedAccessToken(t, user.Id, 0, "billing:write")
	ownerDenied := accessTokenRequest(engine, http.MethodPost, path, ownerPAT, "", "")
	// role=1 的用户即便 PAT 带 billing:write 也会被 AdminAuth 拒绝。
	require.Equal(t, http.StatusForbidden, ownerDenied.Code)

	// 参数与状态校验：全部失败且不写 coding_plan.reset_apply 审计、不清窗。
	seedWindows(sub.Id, 500, 900)
	for _, tc := range []struct{ id, body, code string }{
		{"abc", "", "invalid_subscription_id"},
		{"0", "", "invalid_subscription_id"},
		{"99999", "", "coding_subscription_missing"},
		{strconv.Itoa(sub.Id), "{", "invalid_reset_request"},
		{strconv.Itoa(sub.Id), `{"grant_if_empty":"yes"}`, "invalid_reset_request"},
		{strconv.Itoa(sub.Id), `{"grant_if_empty":1}`, "invalid_reset_request"},
		{strconv.Itoa(sub.Id), `{"grant_if_empty":null}`, "invalid_reset_request"},
		{strconv.Itoa(sub.Id), `{"reason":"` + strings.Repeat("字", 201) + `"}`, "invalid_reset_request"},
	} {
		env := call(writePAT, tc.id, tc.body)
		assert.False(t, env.Success, tc)
		assert.Equal(t, tc.code, env.Code, tc)
	}
	nonCoding := newSub(func(s *model.UserSubscription) { s.CodingEnabled = false })
	assert.Equal(t, "coding_subscription_missing", call(writePAT, strconv.Itoa(nonCoding.Id), "").Code)
	cancelled := newSub(func(s *model.UserSubscription) { s.Status = "cancelled" })
	assert.Equal(t, "coding_subscription_expired", call(writePAT, strconv.Itoa(cancelled.Id), "").Code)
	expiredSub := newSub(func(s *model.UserSubscription) { s.EndTime = common.GetTimestamp() - 1 })
	assert.Equal(t, "coding_subscription_expired", call(writePAT, strconv.Itoa(expiredSub.Id), "").Code)
	pendingSub := newSub(func(s *model.UserSubscription) { s.CodingResetPending = true })
	assert.Equal(t, "coding_gate_unavailable", call(writePAT, strconv.Itoa(pendingSub.Id), "").Code)

	var auditCount int64
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "coding_plan.reset_apply").Count(&auditCount).Error)
	assert.Zero(t, auditCount)
	assert.EqualValues(t, 3, windowKeysCount(sub.Id))

	// 第一次代客刷既有卡：无需 grant_if_empty，清空双窗、扣 1 次卡、不动总额度消耗。
	env := call(writePAT, strconv.Itoa(sub.Id), `{"reason":"  客服代客清周限  "}`)
	require.True(t, env.Success, env.Message)
	var result struct {
		Subscription struct {
			UserSubscriptionId int   `json:"user_subscription_id"`
			Window5hUsed       int64 `json:"window_5h_used"`
			WindowWeekUsed     int64 `json:"window_week_used"`
			AmountUsed         int64 `json:"amount_used"`
			ResetUsed          int   `json:"reset_used"`
			ResetRemaining     int   `json:"reset_remaining"`
		} `json:"subscription"`
		Granted          bool `json:"granted"`
		ResetTotal       int  `json:"reset_total"`
		ResetUsed        int  `json:"reset_used"`
		ResetRemaining   int  `json:"reset_remaining"`
		WindowGeneration int  `json:"window_generation"`
	}
	require.NoError(t, common.Unmarshal(env.Data, &result))
	assert.False(t, result.Granted)
	assert.Equal(t, sub.Id, result.Subscription.UserSubscriptionId)
	assert.Zero(t, result.Subscription.Window5hUsed)
	assert.Zero(t, result.Subscription.WindowWeekUsed)
	assert.EqualValues(t, 400, result.Subscription.AmountUsed)
	assert.Equal(t, 1, result.ResetUsed)
	assert.Zero(t, result.ResetRemaining)
	assert.Equal(t, 1, result.WindowGeneration)
	assert.Zero(t, windowKeysCount(sub.Id))

	var stored model.UserSubscription
	require.NoError(t, db.First(&stored, sub.Id).Error)
	assert.EqualValues(t, 400, stored.AmountUsed)
	assert.Equal(t, 1, stored.CodingWindowGeneration)
	assert.False(t, stored.CodingResetPending)

	// 无剩余卡且未开 grant_if_empty：返回稳定错误码，不扣减、不清新桶、不写审计。
	seedWindows(sub.Id, 120, 300)
	denied := call(writePAT, strconv.Itoa(sub.Id), `{"grant_if_empty":false}`)
	assert.False(t, denied.Success)
	assert.Equal(t, "coding_reset_unavailable", denied.Code)
	require.NoError(t, model.FlushAuditOutbox())
	require.NoError(t, db.Model(&model.AuditLog{}).Where("action = ?", "coding_plan.reset_apply").Count(&auditCount).Error)
	assert.EqualValues(t, 1, auditCount)
	assert.EqualValues(t, 3, windowKeysCount(sub.Id))

	// 开启 grant_if_empty：先补发 1 次再消耗，granted=true，终态卡数 total=2/used=2。
	env = call(writePAT, strconv.Itoa(sub.Id), `{"grant_if_empty":true,"reason":"auto"}`)
	require.True(t, env.Success, env.Message)
	require.NoError(t, common.Unmarshal(env.Data, &result))
	assert.True(t, result.Granted)
	assert.Equal(t, 2, result.ResetTotal)
	assert.Equal(t, 2, result.ResetUsed)
	assert.Zero(t, result.ResetRemaining)
	assert.Equal(t, 2, result.WindowGeneration)
	assert.Zero(t, windowKeysCount(sub.Id))

	// Team 订阅（10 席位）同样可代客清窗；浏览器会话也可调用。
	teamSub := newSub(func(s *model.UserSubscription) {
		s.CodingTeamSeats = 10
		s.CodingResetTotal = 0
	})
	env = call(adminSession, strconv.Itoa(teamSub.Id), `{"grant_if_empty":true}`)
	require.True(t, env.Success, env.Message)

	require.NoError(t, model.FlushAuditOutbox())
	var entries []model.AuditLog
	require.NoError(t, db.Where("action = ?", "coding_plan.reset_apply").Order("id").Find(&entries).Error)
	require.Len(t, entries, 3)
	assert.Equal(t, admin.Id, entries[0].UserId)
	assert.Contains(t, entries[0].Content, "Reset the rolling windows for Coding Plan subscription "+strconv.Itoa(sub.Id))
	require.NotNil(t, entries[0].Other.Op)
	params, err := common.Marshal(entries[0].Other.Op.Params)
	require.NoError(t, err)
	assert.Contains(t, string(params), `"reason":"客服代客清周限"`)
	assert.Contains(t, string(params), `"granted":false`)
	assert.Contains(t, string(params), `"target_user_id":`)
}
