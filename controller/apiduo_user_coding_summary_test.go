package controller

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type userCodingListResp struct {
	Success bool `json:"success"`
	Data    struct {
		Items []struct {
			Id             int                      `json:"id"`
			Username       string                   `json:"username"`
			GrowthQuota30d int                      `json:"growth_quota_30d"`
			Coding         *model.UserCodingSummary `json:"coding"`
		} `json:"items"`
		Total int `json:"total"`
	} `json:"data"`
}

func setupAdminUserCodingTest(t *testing.T) (*gin.Engine, *gorm.DB, *miniredis.Miniredis) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	db := modelManagementDB(t, "sqlite", "")
	model.LOG_DB = db
	prevRedisEnabled, prevRDB := common.RedisEnabled, common.RDB

	mr := miniredis.RunT(t)
	rdb := redis.NewClient(&redis.Options{Addr: mr.Addr()})
	common.RedisEnabled = true
	common.RDB = rdb
	common.SetDatabaseTypes(common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)

	require.NoError(t, db.AutoMigrate(
		&model.User{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.CodingPlanToken{},
		&model.CodingPlanSeat{},
		&model.Log{},
		&model.GrowthUserBoard{},
		&model.Option{},
	))
	model.PurgeSubscriptionPlanCache()
	common.RedisEnabled = false
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = prevRedisEnabled, prevRDB
		_ = rdb.Close()
	})

	r := gin.New()
	r.Use(func(c *gin.Context) { c.Set("id", 1); c.Set("role", common.RoleRootUser); c.Next() })
	r.GET("/users", AdminListUsersWithCoding)
	r.GET("/users/:id/coding", AdminGetUserCodingDetail)
	return r, db, mr
}

var testAffSeq int

func seedUserForCodingList(t *testing.T, db *gorm.DB, username string, usedQuota int) model.User {
	t.Helper()
	testAffSeq++
	u := model.User{Username: username, DisplayName: username, Password: "password123", AffCode: fmt.Sprintf("aff%d", testAffSeq), Group: "default", Status: common.UserStatusEnabled, Role: common.RoleCommonUser, UsedQuota: usedQuota, RequestCount: 12}
	require.NoError(t, db.Create(&u).Error)
	return u
}

func seedCodingSubForUser(t *testing.T, db *gorm.DB, userID, planID int, status string, endTime int64, total, used, wShort, wLong int64) model.UserSubscription {
	t.Helper()
	sub := model.UserSubscription{
		UserId: userID, PlanId: planID, Status: status, Source: "order",
		StartTime: common.GetTimestamp() - 3600, EndTime: endTime,
		AmountTotal: total, AmountUsed: used,
		CodingEnabled: true, CodingWindow5hQuota: wShort, CodingWindowWeekQuota: wLong,
		CodingWindowShortSeconds: 18000, CodingWindowLongSeconds: 604800,
		CodingConcurrencyLimit: 4, CodingTokenLimit: 8,
	}
	require.NoError(t, db.Create(&sub).Error)
	return sub
}

func getUserCodingList(t *testing.T, r *gin.Engine, query string) userCodingListResp {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/users"+query, nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var out userCodingListResp
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &out))
	require.True(t, out.Success, "body=%s", rec.Body.String())
	return out
}

func TestAdminListUsersWithCodingSeparatesWalletAndSubscriptionUsage(t *testing.T) {
	r, db, _ := setupAdminUserCodingTest(t)
	now := time.Now().Unix()
	plan := model.SubscriptionPlan{Title: "Max", PriceAmount: 199, CodingEnabled: true, Enabled: true, TotalAmount: 500, DurationUnit: "month", DurationValue: 1}
	require.NoError(t, db.Create(&plan).Error)

	// u1: 同时持有一份 Max（生效）和一份 Lite（已过期），且同时在用钱包按量。
	u1 := seedUserForCodingList(t, db, "multi-sub-user", 1000)
	seedCodingSubForUser(t, db, u1.Id, plan.Id, "active", now+30*86400, 5000, 1200, 1000, 3000)
	seedCodingSubForUser(t, db, u1.Id, plan.Id, "expired", now-86400, 2000, 2000, 500, 1000)
	// u2: 只有过期订阅。
	u2 := seedUserForCodingList(t, db, "expired-only-user", 500)
	seedCodingSubForUser(t, db, u2.Id, plan.Id, "expired", now-86400, 2000, 800, 500, 1000)
	// u3: 无订阅。
	u3 := seedUserForCodingList(t, db, "pure-wallet-user", 700)

	all := getUserCodingList(t, r, "?p=1&page_size=20")
	assert.Equal(t, 3, all.Data.Total)
	byName := map[string]int{}
	for i, item := range all.Data.Items {
		byName[item.Username] = i
	}
	c1 := all.Data.Items[byName["multi-sub-user"]].Coding
	require.NotNil(t, c1)
	assert.Equal(t, 1, c1.ActiveCount)
	assert.Equal(t, 2, c1.TotalCount)
	assert.Equal(t, "Max", c1.PlanTitles)
	assert.EqualValues(t, 5000, c1.AmountTotal)
	assert.EqualValues(t, 1200, c1.AmountUsed)
	assert.EqualValues(t, 3200, c1.AllTimeUsedQuota)           // 1200 + 2000
	assert.EqualValues(t, 1000-3200, 1000-c1.AllTimeUsedQuota) // 净额可以为负（历史预扣与日志口径差），前端按 max(0,...) 展示

	c2 := all.Data.Items[byName["expired-only-user"]].Coding
	require.NotNil(t, c2)
	assert.Equal(t, 0, c2.ActiveCount)
	assert.True(t, c2.HasAnySub)
	assert.Nil(t, all.Data.Items[byName["pure-wallet-user"]].Coding)

	// 筛选：生效 / 已过期 / 无生效订阅
	assert.Equal(t, 1, getUserCodingList(t, r, "?coding_status=active").Data.Total)
	assert.Equal(t, 1, getUserCodingList(t, r, "?coding_status=expired_only").Data.Total)
	// none = 当前无生效订阅（含已过期）；never = 从未有过 Coding 订阅（纯按量客户）。
	assert.Equal(t, 2, getUserCodingList(t, r, "?coding_status=none").Data.Total)
	never := getUserCodingList(t, r, "?coding_status=never")
	assert.Equal(t, 1, never.Data.Total)
	assert.Equal(t, "pure-wallet-user", never.Data.Items[0].Username)
	// 软删用户默认不出现在列表中，status=-1 可见。
	require.NoError(t, db.Delete(&u3).Error)
	assert.Equal(t, 2, getUserCodingList(t, r, "").Data.Total)
	deleted := getUserCodingList(t, r, "?status=-1")
	assert.Equal(t, 1, deleted.Data.Total)
	assert.Equal(t, "pure-wallet-user", deleted.Data.Items[0].Username)
	_ = u2
}

func TestAdminListUsersWithCodingWindowHighAndGateUnavailable(t *testing.T) {
	r, db, mr := setupAdminUserCodingTest(t)
	now := time.Now().Unix()
	plan := model.SubscriptionPlan{Title: "Pro", PriceAmount: 49, CodingEnabled: true, Enabled: true, TotalAmount: 1000, DurationUnit: "month", DurationValue: 1}
	require.NoError(t, db.Create(&plan).Error)
	u := seedUserForCodingList(t, db, "window-user", 0)
	sub := seedCodingSubForUser(t, db, u.Id, plan.Id, "active", now+86400, 10000, 100, 1000, 5000)

	// Redis 无窗口 key：GetCodingPlanGateUsages 返回未就绪错误，窗口不可用但订阅额度仍可见。
	res := getUserCodingList(t, r, "?coding_status=active")
	require.Len(t, res.Data.Items, 1)
	require.NotNil(t, res.Data.Items[0].Coding)
	assert.False(t, res.Data.Items[0].Coding.WindowAvailable)
	assert.EqualValues(t, 100, res.Data.Items[0].Coding.AmountUsed)

	// 人为把 Redis used 键写好并触发脚本所需结构较繁琐，这里验证无 gate 时 window_high 不误伤为 0 命中之外的假阳性：
	high := getUserCodingList(t, r, "?coding_status=window_high")
	assert.Equal(t, 0, high.Data.Total)
	_ = sub

	// 详情接口：窗口不可用标记透传、订阅与历史记录齐全。
	req := httptest.NewRequest(http.MethodGet, fmt.Sprintf("/users/%d/coding", u.Id), nil)
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	require.Equal(t, http.StatusOK, rec.Code)
	var detailResp struct {
		Success bool                   `json:"success"`
		Data    model.UserCodingDetail `json:"data"`
	}
	require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &detailResp))
	require.True(t, detailResp.Success)
	assert.Equal(t, 1, detailResp.Data.ActiveCount)
	require.Len(t, detailResp.Data.Subscriptions, 1)
	assert.Equal(t, "active", detailResp.Data.Subscriptions[0].EffectiveStatus)
	assert.False(t, detailResp.Data.Subscriptions[0].GateAvailable)
	_ = mr
}

func TestAdminListUsersWithCodingFilterPlanID(t *testing.T) {
	r, db, _ := setupAdminUserCodingTest(t)
	now := time.Now().Unix()
	u1 := seedUserForCodingList(t, db, "plan-a-user", 0)
	u2 := seedUserForCodingList(t, db, "plan-b-user", 0)
	seedCodingSubForUser(t, db, u1.Id, 101, "active", now+3600, 100, 10, 50, 80)
	seedCodingSubForUser(t, db, u2.Id, 102, "active", now+3600, 100, 10, 50, 80)

	out := getUserCodingList(t, r, "?coding_status=active&plan_id=101")
	assert.Equal(t, 1, out.Data.Total)
	assert.Equal(t, "plan-a-user", out.Data.Items[0].Username)
}
