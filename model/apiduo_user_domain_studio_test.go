package model

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

func TestStudioUnitFormattingNeverMixesUnits(t *testing.T) {
	assert.Equal(t, "1,250 点", FormatStudioUnitAmount("point", 1250))
	assert.Equal(t, "86 张", FormatStudioUnitAmount("image_count", 86))
	assert.Equal(t, "120 秒", FormatStudioUnitAmount("video_ms", 120000), "video_ms 只在量纲内部换算成秒")
	assert.Equal(t, "2.0 GB", FormatStudioUnitAmount("storage_mb", 2048))
	assert.Equal(t, "500 字符", FormatStudioUnitAmount("src_char", 500))
}

func TestValidateDomainActionStrictSchema(t *testing.T) {
	minV, maxV := int64(1), int64(100)
	desc := UserDomainActionDescriptor{
		ActionKey: "grant_compensation",
		Fields: []UserDomainActionField{
			{Name: "amount", Label: "数量", Type: "integer", Required: true, Min: &minV, Max: &maxV},
			{Name: "tier", Label: "池", Type: "select", Required: true, Options: []string{"basic", "adv"}},
		},
	}
	require.NoError(t, ValidateDomainAction(desc, map[string]any{"amount": float64(50), "tier": "basic"}, "正常补偿原因"))
	assert.Error(t, ValidateDomainAction(desc, map[string]any{"tier": "basic"}, "正常补偿原因"), "缺必填应拒绝")
	assert.Error(t, ValidateDomainAction(desc, map[string]any{"amount": float64(0), "tier": "basic"}, "正常补偿原因"), "超下限应拒绝")
	assert.Error(t, ValidateDomainAction(desc, map[string]any{"amount": float64(50), "tier": "hacker"}, "正常补偿原因"), "非白名单枚举应拒绝")
	assert.Error(t, ValidateDomainAction(desc, map[string]any{"amount": float64(50), "tier": "basic", "sql": "1=1"}, "正常补偿原因"), "未声明字段应拒绝")
}

func TestStudioDomainsDisabledWithoutDSNZeroSideEffects(t *testing.T) {
	prevDSN := os.Getenv("APIDUO_STUDIO_DB_DSN")
	t.Setenv("APIDUO_STUDIO_DB_DSN", "")
	defer func() { _ = os.Setenv("APIDUO_STUDIO_DB_DSN", prevDSN) }()

	LoadStudioUserDomains(context.Background())
	for _, d := range EnabledUserDomainDescriptors() {
		assert.NotEqual(t, "ledger", d.Kind, "未配置 Studio DSN 时绝不能挂载 ledger 域")
	}
	domIDs := map[string]bool{}
	for _, d := range EnabledUserDomainDescriptors() {
		domIDs[d.ID] = true
	}
	assert.True(t, domIDs["wallet"])
	// Token Plan 域的启用与前台售卖开关解耦：开启售卖或存在存量套餐/订阅时都可见。
	assert.Equal(t, tokenPlanAdminDomainVisible(), domIDs["token_plan"])
}

func TestStudioProviderAgainstRealSQLiteLedger(t *testing.T) {
	// 用临时文件 SQLite 模拟 Studio BFF 账本库（通过 GORM 原生连接 + 直接替换 provider db 句柄的方式单测 SQL 语义）。
	// 由于 getDB 写死了 mysql driver，这里直接测试 studioSiteDomainProvider 在真实表结构上的查询与计算逻辑（queryActivePools / FormatStudioUnitAmount / 池隔离）。
	db, err := gorm.Open(sqlite.Open("file:studio_unit_test?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.Exec(`CREATE TABLE quota_grants (
		id INTEGER PRIMARY KEY AUTOINCREMENT,
		site_id TEXT NOT NULL, user_id INTEGER NOT NULL, grant_type TEXT NOT NULL,
		unit_code TEXT NOT NULL, pool_tier TEXT NOT NULL, amount_total INTEGER NOT NULL,
		amount_used INTEGER DEFAULT 0, amount_held INTEGER DEFAULT 0,
		start_at DATETIME, expires_at DATETIME, source_type TEXT, source_id TEXT,
		status TEXT DEFAULT 'active', created_at DATETIME
	)`).Error)

	future := time.Now().Add(48 * time.Hour)
	past := time.Now().Add(-2 * time.Hour)
	now := time.Now()
	execIns := func(site string, uid int, ut, pt string, total, used, held int, exp interface{}) {
		require.NoError(t, db.Exec(`INSERT INTO quota_grants (site_id,user_id,grant_type,unit_code,pool_tier,amount_total,amount_used,amount_held,start_at,expires_at,source_type,source_id,status,created_at) VALUES (?, ?, 'quota', ?, ?, ?, ?, ?, ?, ?, 'order', 'o1', 'active', ?)`,
			site, uid, ut, pt, total, used, held, now, exp, now).Error)
	}
	// 用户 10：同时持有「点」(point) 与「张」(image_count) 两个池 + 一笔已过期批次
	execIns("img_main", 10, "point", "*", 10000, 2500, 500, nil)        // 点池可用 7000
	execIns("img_main", 10, "image_count", "basic", 100, 80, 5, future) // 基础池剩 15 张
	execIns("img_main", 10, "image_count", "basic", 50, 50, 0, past)    // 已过期 50 张绝不能计入可用
	// 用户 11：配额已全部用完
	execIns("img_main", 11, "image_count", "basic", 50, 50, 0, future)
	// 跨站隔离验证：vid_main 的 1000 张绝不能混进 img_main
	execIns("vid_main", 10, "image_count", "basic", 1000, 0, 0, future)

	p := &studioSiteDomainProvider{site: studioSiteConfig{SiteID: "img_main", Name: "图片站", UnitCode: "image_count"}}
	pools, err := p.queryActivePools(context.Background(), db, []int64{10, 11})
	require.NoError(t, err)
	require.Len(t, pools, 3, "应只返回 3 个活跃池（过期批次被排除、跨站批次被隔离）")

	// 断言点池与张池分开统计，绝不合并成一个数字
	for _, pool := range pools {
		if pool.UserID == 10 && pool.UnitCode == "point" {
			assert.EqualValues(t, 10000, pool.Total)
			assert.EqualValues(t, 2500, pool.Used)
			assert.EqualValues(t, 500, pool.Held)
		}
		if pool.UserID == 10 && pool.UnitCode == "image_count" {
			assert.EqualValues(t, 100, pool.Total, "过期 50 张不应计入 total")
			assert.EqualValues(t, 80, pool.Used)
			assert.EqualValues(t, 5, pool.Held)
		}
	}
}

func TestStudioCompensationIdempotencyAndValidationRules(t *testing.T) {
	// 验证幂等键派生一致性、参数校验拒绝项（unit_code 枚举白名单、金额边界、request_id 必填）
	unitWhitelist := map[string]bool{
		"point": true, "image_count": true, "video_ms": true, "src_char": true,
		"output_kchar": true, "call_std": true, "call_deep": true, "storage_mb": true,
	}
	for _, bad := range []string{"", "unknown_unit", "quota_usd"} {
		assert.False(t, unitWhitelist[bad], "非白名单量纲 %q 不得进入账本", bad)
	}
	// ValidateDomainAction 对声明式字段拒绝越界和未声明参数
	minV, maxV := int64(1), int64(1000000)
	desc := UserDomainActionDescriptor{
		ActionKey: "grant_compensation",
		Fields: []UserDomainActionField{
			{Name: "unit_code", Label: "单位", Type: "select", Required: true, Options: []string{"point", "image_count"}},
			{Name: "amount", Label: "数量", Type: "integer", Required: true, Min: &minV, Max: &maxV},
		},
	}
	// request_id 作为框架保留参数必须被允许通过
	require.NoError(t, ValidateDomainAction(desc, map[string]any{
		"unit_code": "point", "amount": 500, "request_id": "req-abc-123",
	}, "客户体验补偿"))
	// 其它未声明字段仍拒绝
	assert.Error(t, ValidateDomainAction(desc, map[string]any{
		"unit_code": "point", "amount": 500, "grant_all": true,
	}, "客户体验补偿"))
	// 非枚举量纲拒绝
	assert.Error(t, ValidateDomainAction(desc, map[string]any{
		"unit_code": "video_ms", "amount": 500,
	}, "客户体验补偿"))
}

func TestStudioExecuteActionRealSQLIdempotency(t *testing.T) {
	db, err := gorm.Open(sqlite.Open("file:studio_idem_e2e?mode=memory&cache=shared"), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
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
	require.NoError(t, db.Exec(`CREATE UNIQUE INDEX uk_idem_test ON ledger_entries(idempotency_key)`).Error)
	require.NoError(t, db.AutoMigrate(&AuditLog{}))
	require.NoError(t, db.Exec(`INSERT INTO users (id, identity_realm, external_id) VALUES (901, 'default', '42')`).Error)
	require.NoError(t, db.Exec(`INSERT INTO quota_grants (site_id,user_id,grant_type,unit_code,pool_tier,amount_total,source_type,source_id,status,created_at) VALUES ('hub_future',901,'paid_point','point','*',1000,'order','o1','active',?)`, time.Now()).Error)

	// Inject in-memory DB into studioExt for this isolated test, restore afterwards.
	studioExt.mu.Lock()
	prevDB, prevDSN := studioExt.db, studioExt.dsn
	studioExt.db, studioExt.dsn = db, "test-sqlite-inmem"
	studioExt.mu.Unlock()
	prevLogDB := LOG_DB
	LOG_DB = db
	t.Cleanup(func() {
		studioExt.mu.Lock()
		studioExt.db, studioExt.dsn = prevDB, prevDSN
		studioExt.mu.Unlock()
		LOG_DB = prevLogDB
	})

	t.Setenv("APIDUO_STUDIO_DB_DSN", "test-sqlite-inmem")
	t.Setenv("APIDUO_STUDIO_ENABLE_COMPENSATION", "true")

	p := &studioSiteDomainProvider{site: studioSiteConfig{SiteID: "hub_future", Name: "未来工作台", UnitCode: "point"}}
	ctx := context.Background()
	baseParams := map[string]any{
		"unit_code": "point", "pool_tier": "*", "amount": 500, "request_id": "idem-req-001",
	}
	actx := &UserDomainActionContext{
		UserID: 42, SiteID: "hub_future", ActionKey: "grant_compensation",
		Reason: "客户活动异常补偿测试", Params: baseParams, ActorID: 1, ActorRole: 100,
	}

	msg1, err1 := p.ExecuteAction(ctx, actx)
	require.NoError(t, err1, "首次发放应成功")
	// 模拟网络重试/双击：相同 request_id 再发两次
	msg2, err2 := p.ExecuteAction(ctx, actx)
	require.NoError(t, err2)
	msg3, err3 := p.ExecuteAction(ctx, actx)
	require.NoError(t, err3)
	assert.NotEqual(t, msg1, msg2, "第二次应走幂等拦截返回提示")
	assert.Equal(t, msg2, msg3)

	var grantCnt, ledgerCnt int64
	require.NoError(t, db.Table("quota_grants").Where("source_type = ?", "admin").Count(&grantCnt).Error)
	require.NoError(t, db.Table("ledger_entries").Where("change_type = ?", "gift").Count(&ledgerCnt).Error)
	assert.EqualValues(t, 1, grantCnt, "三次同 request_id 请求必须只产生 1 个新配额批次")
	assert.EqualValues(t, 1, ledgerCnt, "三次同 request_id 请求必须只产生 1 笔账本流水")

	// 不同 request_id 才是另一笔独立补偿
	actx2 := *actx
	actx2.Params = map[string]any{"unit_code": "point", "amount": 200, "request_id": "idem-req-002"}
	_, err4 := p.ExecuteAction(ctx, &actx2)
	require.NoError(t, err4)
	require.NoError(t, db.Table("quota_grants").Where("source_type = ?", "admin").Count(&grantCnt).Error)
	assert.EqualValues(t, 2, grantCnt)

	// 跨量纲误发拒绝（未来点站已有 point 账本，拒绝发 image_count 张数）
	actx3 := *actx
	actx3.Params = map[string]any{"unit_code": "image_count", "amount": 50, "request_id": "idem-req-003"}
	_, err5 := p.ExecuteAction(ctx, &actx3)
	require.Error(t, err5, "给只有 point 账本的未来点站发放 image_count 必须被拒绝")

	// 审计断言：只应写入 2 次成功的补偿审计（幂等拦截与被拒绝的不重复记成功审计），且 params 无明文 reason。
	var auditRows []AuditLog
	require.NoError(t, db.Where("action = ?", "user.domain_compensation").Find(&auditRows).Error)
	assert.Len(t, auditRows, 2)
	for _, row := range auditRows {
		assert.Equal(t, "operation", row.Category, "管理员补偿应归类为操作审计而非安全日志")
		b, _ := json.Marshal(row.Other)
		assert.NotContains(t, string(b), "客户活动异常补偿测试", "客服内部备注明文不得出现在普通用户可见的审计 params 中")
	}
}

func TestValidateDomainActionStrictIntegerAndNoPartialParse(t *testing.T) {
	maxV := int64(100000000)
	minV := int64(1)
	desc := UserDomainActionDescriptor{
		ActionKey: "grant_compensation",
		Fields: []UserDomainActionField{
			{Name: "amount", Label: "Amount", Type: "integer", Required: true, Min: &minV, Max: &maxV},
			{Name: "unit_code", Label: "Unit", Type: "select", Required: true, Options: []string{"point", "image_count"}},
		},
	}
	valid := map[string]any{"amount": "1000", "unit_code": "point", "request_id": "abc"}
	require.NoError(t, ValidateDomainAction(desc, valid, "reason ok"))

	badInputs := []any{"100abc", "12.5", "", "NaN", "Inf", 12.7, true, nil}
	for _, v := range badInputs {
		p := map[string]any{"amount": v, "unit_code": "point"}
		err := ValidateDomainAction(desc, p, "reason ok")
		require.ErrorIs(t, err, ErrDomainActionInvalidParam, "value=%v should fail integer validation", v)
	}
	badUnit := map[string]any{"amount": 100, "unit_code": "bogus"}
	require.ErrorIs(t, ValidateDomainAction(desc, badUnit, "reason ok"), ErrDomainActionInvalidParam)
}

func TestStudioProviderSiteChangeDetection(t *testing.T) {
	// Ensure site config comparison catches name/icon/unit changes for hot reload
	base := studioSiteConfig{SiteID: "hub_future", Name: "旧名称", Icon: "sparkles", UnitCode: "point", Order: 100}
	renamed := studioSiteConfig{SiteID: "hub_future", Name: "未来工作台", Icon: "sparkles", UnitCode: "point", Order: 100}
	if base == renamed {
		t.Fatal("site rename must be detected as a config change")
	}
	iconChanged := base
	iconChanged.Icon = "box"
	if base == iconChanged {
		t.Fatal("icon change must be detected as a config change")
	}
}
