package model

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func setupStudioCompensationTestDB(t *testing.T, name string) *gorm.DB {
	t.Helper()
	db, err := gorm.Open(sqlite.Open(fmt.Sprintf("file:%s?mode=memory&cache=shared", name)), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	sqlDB.SetMaxOpenConns(1)
	t.Cleanup(func() { _ = sqlDB.Close() })

	require.NoError(t, db.Exec(`CREATE TABLE users (id INTEGER PRIMARY KEY, identity_realm TEXT, external_id TEXT)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE quota_grants (
		id INTEGER PRIMARY KEY AUTOINCREMENT, site_id TEXT NOT NULL, user_id INTEGER NOT NULL,
		grant_type TEXT NOT NULL, unit_code TEXT NOT NULL, pool_tier TEXT NOT NULL,
		amount_total INTEGER NOT NULL, amount_used INTEGER NOT NULL DEFAULT 0, amount_held INTEGER NOT NULL DEFAULT 0,
		start_at DATETIME, expires_at DATETIME, source_type TEXT, source_id TEXT, status TEXT, created_at DATETIME
	)`).Error)
	require.NoError(t, db.Exec(`CREATE TABLE ledger_entries (
		id INTEGER PRIMARY KEY AUTOINCREMENT, site_id TEXT NOT NULL, user_id INTEGER NOT NULL,
		change_type TEXT NOT NULL, grant_id INTEGER, unit_code TEXT NOT NULL, delta_amount INTEGER NOT NULL,
		ref_type TEXT, ref_id TEXT, idempotency_key TEXT NOT NULL, detail_json TEXT, created_at DATETIME
	)`).Error)
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX uk_idem ON ledger_entries(idempotency_key)`).Error)
	require.NoError(t, db.AutoMigrate(&AuditLog{}, &UserSubscription{}))

	studioExt.mu.Lock()
	prevDB, prevDSN, prevFail, prevLastFail := studioExt.db, studioExt.dsn, studioExt.consecutiveFail, studioExt.lastFailureAt
	studioExt.db, studioExt.dsn, studioExt.consecutiveFail, studioExt.lastFailureAt = db, "test-review-studio", 0, time.Time{}
	studioExt.mu.Unlock()
	prevLogDB := LOG_DB
	LOG_DB = db
	t.Cleanup(func() {
		studioExt.mu.Lock()
		studioExt.db, studioExt.dsn, studioExt.consecutiveFail, studioExt.lastFailureAt = prevDB, prevDSN, prevFail, prevLastFail
		studioExt.mu.Unlock()
		LOG_DB = prevLogDB
	})
	return db
}

func TestStudioCompensationReviewFixes(t *testing.T) {
	db := setupStudioCompensationTestDB(t, "review_comp")
	t.Setenv("APIDUO_STUDIO_DB_DSN", "test-review-studio")
	t.Setenv("APIDUO_STUDIO_ENABLE_COMPENSATION", "true")
	t.Setenv("APIDUO_STUDIO_IDENTITY_REALMS", "default")

	// default realm 下：用户 10 绑定 apiduo 101，用户 20 绑定 apiduo 102；用户 30 external_id='103' 在 default 与 legacy 各一行（配置单 realm 不冲突）
	require.NoError(t, db.Exec(`INSERT INTO users (id, identity_realm, external_id) VALUES
		(10, 'default', '101'), (20, 'default', '102'), (30, 'default', '103'), (31, 'legacy', '103')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO quota_grants (site_id,user_id,grant_type,unit_code,pool_tier,amount_total,source_type,source_id,status,created_at)
		VALUES ('hub_future', 10, 'paid_point', 'point', '*', 1000, 'order', 'o-seed', 'active', ?)`, time.Now()).Error)

	p := &studioSiteDomainProvider{site: studioSiteConfig{SiteID: "hub_future", Name: "未来工作台", UnitCode: "point"}}

	// 1. 前缀极长的不同 request_id 不会截断碰撞（旧代码 96 字节截断可能截掉尾部差异）
	longPrefix := strings.Repeat("a", 90)
	for i, reqID := range []string{longPrefix + "-0001", longPrefix + "-0002"} {
		_, err := p.ExecuteAction(context.Background(), &UserDomainActionContext{
			UserID: 101, ActionKey: "grant_compensation", Reason: "前端重试验证测试",
			Params:  map[string]any{"unit_code": "point", "amount": 100 + i, "request_id": reqID},
			ActorID: 1, ActorRole: 100,
		})
		require.NoError(t, err, "request_id=%s 不应被误判为重复", reqID)
	}
	// 相同 request_id 重发同一请求被幂等拦截
	_, err := p.ExecuteAction(context.Background(), &UserDomainActionContext{
		UserID: 101, ActionKey: "grant_compensation", Reason: "前端重试验证测试",
		Params:  map[string]any{"unit_code": "point", "amount": 100, "request_id": longPrefix + "-0001"},
		ActorID: 1, ActorRole: 100,
	})
	require.NoError(t, err)
	var user101Ledger int64
	require.NoError(t, db.Table("ledger_entries").Where("user_id = ?", 10).Count(&user101Ledger).Error)
	assert.EqualValues(t, 2, user101Ledger, "相同前缀不同 request_id 各发一次，同 request_id 重发被拦截")

	// 2. 非法参数拒绝：小数 amount、小数 expires_days、超长 pool_tier(>24 字符)
	for name, extra := range map[string]map[string]any{
		"fractional amount": {"amount": 50.5},
		"long pool_tier":    {"pool_tier": strings.Repeat("x", 25)},
		"float days":        {"expires_days": 1.5},
	} {
		params := map[string]any{"unit_code": "point", "amount": 10, "request_id": "bad-" + strings.ReplaceAll(name, " ", "-")}
		for k, v := range extra {
			params[k] = v
		}
		_, err := p.ExecuteAction(context.Background(), &UserDomainActionContext{
			UserID: 101, ActionKey: "grant_compensation", Reason: "参数边界校验测试",
			Params: params, ActorID: 1, ActorRole: 100,
		})
		require.ErrorIs(t, err, ErrDomainActionInvalidParam, name)
	}

	// 3. 自增主键精确回查：人为插入一条相同 source_id 的旧批次，ledger_entries.grant_id 必须指向本次新插入的批次而非旧批次
	_, err = p.ExecuteAction(context.Background(), &UserDomainActionContext{
		UserID: 101, ActionKey: "grant_compensation", Reason: "验证新批次主键归属",
		Params: map[string]any{"unit_code": "point", "amount": 777, "request_id": "req-pk-check"}, ActorID: 1, ActorRole: 100,
	})
	require.NoError(t, err)
	var lastLedger struct {
		GrantID     int64
		DeltaAmount int64
	}
	require.NoError(t, db.Table("ledger_entries").Order("id DESC").Limit(1).Scan(&lastLedger).Error)
	var lastGrant struct {
		ID          int64
		AmountTotal int64
	}
	require.NoError(t, db.Table("quota_grants").Where("id = ?", lastLedger.GrantID).Scan(&lastGrant).Error)
	assert.EqualValues(t, lastLedger.GrantID, lastGrant.ID)
	assert.EqualValues(t, 777, lastLedger.DeltaAmount)
	assert.EqualValues(t, 777, lastGrant.AmountTotal)

	// 4. 跨 realm 映射冲突：配置允许 default + legacy 时，external_id='103' 匹配两个 Studio 账号，补偿拒绝、Summaries 标记 error 且不影响他人
	t.Setenv("APIDUO_STUDIO_IDENTITY_REALMS", "default,legacy")
	idMap, conflicted, err := studioExt.lookupStudioUserIDs(context.Background(), db, []int{101, 103})
	require.NoError(t, err)
	assert.EqualValues(t, 10, idMap[101])
	assert.True(t, conflicted[103])
	_, err = p.ExecuteAction(context.Background(), &UserDomainActionContext{
		UserID: 103, ActionKey: "grant_compensation", Reason: "冲突账号拒绝测试",
		Params: map[string]any{"unit_code": "point", "amount": 100, "request_id": "req-conflict-1"}, ActorID: 1, ActorRole: 100,
	})
	require.ErrorIs(t, err, ErrDomainActionInvalidParam)

	sums := p.Summaries(context.Background(), []int{101, 103})
	require.NotNil(t, sums[101])
	assert.NotEqual(t, "error", sums[101].Status)
	require.NotNil(t, sums[103])
	assert.Equal(t, "error", sums[103].Status)
}

func TestAdminApplyCodingPlanResetAtomicGrantAndPendingGuard(t *testing.T) {
	// 复用 coding admission fixture（内含 miniredis + 订阅表）
	fx := seedCodingAdmissionFixture(t, func(s *UserSubscription, _ *SubscriptionPlan) {
		s.CodingResetTotal = 0
		s.CodingResetUsed = 0
	})

	// 1) grantIfEmpty=true：卡数为 0 时在同事务内补 1 张并消耗，终态 total=1, used=1, remaining=0
	updated, granted, err := AdminApplyCodingPlanReset(fx.sub.Id, true)
	require.NoError(t, err)
	assert.True(t, granted)
	assert.Equal(t, 1, updated.CodingResetTotal)
	assert.Equal(t, 1, updated.CodingResetUsed)
	assert.Zero(t, updated.CodingResetRemaining())

	// 2) 并发 grantIfEmpty=true：多个并发请求共享 gate hold，部分请求可在锁竞争超时后安全失败（503），
	// 但卡数必须严格守恒：每个成功请求恰好「补 1 用 1」（total 增量 == used 增量 == 成功次数），
	// 绝不出现「A 请求补了卡但清窗失败/被别人用掉，导致 remaining 残留或凭空多发卡」。
	const N = 8
	var okCount int64
	var wg sync.WaitGroup
	for i := 0; i < N; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			if _, _, err := AdminApplyCodingPlanReset(fx.sub.Id, true); err == nil {
				atomic.AddInt64(&okCount, 1)
			}
		}()
	}
	wg.Wait()
	ok := int(okCount)
	require.Positive(t, ok, "至少应有一笔并发请求成功")
	var after UserSubscription
	require.NoError(t, DB.First(&after, fx.sub.Id).Error)
	assert.Equal(t, 1+ok, after.CodingResetTotal, "total 增量必须等于成功请求数（绝不虚增卡）")
	assert.Equal(t, 1+ok, after.CodingResetUsed, "used 增量必须等于成功请求数（绝不重复扣卡）")
	assert.Zero(t, after.CodingResetRemaining(), "绝不残留白送的未用卡")
	assert.False(t, after.CodingResetPending)

	// 3) pending 状态下管理员清窗明确返回 gate 不可用错误且不扣卡不补卡
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).Update("coding_reset_pending", true).Error)
	_, _, err = AdminApplyCodingPlanReset(fx.sub.Id, true)
	assertCodingGateError(t, err, codingplan.CodeGateUnavailable, 503)
	require.NoError(t, DB.First(&after, fx.sub.Id).Error)
	assert.Equal(t, 1+ok, after.CodingResetTotal)
	assert.Equal(t, 1+ok, after.CodingResetUsed)
	require.NoError(t, DB.Model(&UserSubscription{}).Where("id = ?", fx.sub.Id).Update("coding_reset_pending", false).Error)
}

func TestDomainValidationErrorCarriesCommonMessage(t *testing.T) {
	minV := int64(10)
	desc := UserDomainActionDescriptor{
		Fields: []UserDomainActionField{
			{Name: "amount", Label: "Amount", Type: "integer", Required: true, Min: &minV},
		},
	}
	err := ValidateDomainAction(desc, map[string]any{"amount": "12.5"}, "abcd")
	require.ErrorIs(t, err, ErrDomainActionInvalidParam)
	var msg *common.Message
	require.True(t, errors.As(err, &msg))
	assert.Equal(t, "Field {{field}} must be a valid number", msg.Key)
}

func TestWalletDomainSummarySplitsUsedQuota(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:"+t.Name()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(&User{}, &UserSubscription{}))

	prevDB := DB
	DB = db
	defer func() { DB = prevDB }()

	require.NoError(t, db.Create(&User{Id: 9001, Username: "w_plain", AffCode: "wpa1", Role: 1, Status: 1, Quota: 5_000_000, UsedQuota: 3_000_000}).Error)
	require.NoError(t, db.Create(&User{Id: 9002, Username: "w_mix", AffCode: "wmx1", Role: 1, Status: 1, Quota: 2_000_000, UsedQuota: 1_000_000}).Error)
	require.NoError(t, db.Create(&User{Id: 9003, Username: "w_zero", AffCode: "wzr1", Role: 1, Status: 1, Quota: 0, UsedQuota: 0}).Error)
	require.NoError(t, db.Create(&UserSubscription{UserId: 9002, PlanId: 4, AmountTotal: 25_000_000, AmountUsed: 600_000, Status: "active", StartTime: 1, EndTime: 9e9, CodingEnabled: true}).Error)

	sums := (&walletDomainProvider{}).Summaries(context.Background(), []int{9001, 9002, 9003})
	require.Contains(t, sums, 9001)
	require.Contains(t, sums, 9002)
	require.Contains(t, sums, 9003)

	raw1, ok := sums[9001].Raw.(map[string]int64)
	require.True(t, ok)
	assert.Equal(t, int64(5_000_000), raw1["balance"])
	assert.Equal(t, int64(3_000_000), raw1["used"], "纯按量用户 used 必须等于 used_quota，不能因列名别名缺失变成 0")

	raw2, ok := sums[9002].Raw.(map[string]int64)
	require.True(t, ok)
	assert.Equal(t, int64(400_000), raw2["used"], "有套餐用户钱包已用 = used_quota - coding_used = 1,000,000 - 600,000")
	assert.Equal(t, int64(600_000), raw2["coding_used"])

	assert.Equal(t, "exhausted", sums[9003].Status)
	assert.Equal(t, "ok", sums[9001].Status)
}
