package controller

import (
	"net/http/httptest"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
)

// 投影是安全边界：默认必须给客户投影，只有管理员显式 internal=1 才多给字段。
func TestBillingProjectionFor(t *testing.T) {
	gin.SetMode(gin.TestMode)

	cases := []struct {
		name   string
		role   int
		query  string
		expect service.BillingProjection
	}{
		{"普通用户默认", common.RoleCommonUser, "", service.BillingProjectionCustomer},
		{"普通用户带 internal 也不行", common.RoleCommonUser, "?internal=1", service.BillingProjectionCustomer},
		{"管理员默认客户投影", common.RoleAdminUser, "", service.BillingProjectionCustomer},
		{"管理员显式内部视图", common.RoleAdminUser, "?internal=1", service.BillingProjectionAdmin},
		{"根用户显式内部视图", common.RoleRootUser, "?internal=1", service.BillingProjectionAdmin},
		{"internal 只认 1", common.RoleAdminUser, "?internal=true", service.BillingProjectionCustomer},
	}
	for _, item := range cases {
		t.Run(item.name, func(t *testing.T) {
			recorder := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(recorder)
			c.Request = httptest.NewRequest("GET", "/api/billing/statement"+item.query, nil)
			c.Set("role", item.role)
			assert.Equal(t, item.expect, billingProjectionFor(c))
		})
	}
}

func TestBillingPeriodParamRequiresValidMonth(t *testing.T) {
	gin.SetMode(gin.TestMode)

	valid := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(valid)
	c.Request = httptest.NewRequest("GET", "/?period=2026-10", nil)
	period, ok := billingPeriodParam(c)
	assert.True(t, ok)
	assert.Equal(t, "2026-10", period)

	for _, bad := range []string{"", "2026-13", "2026/10", "202610", "2026-10-01"} {
		recorder := httptest.NewRecorder()
		context, _ := gin.CreateTestContext(recorder)
		context.Request = httptest.NewRequest("GET", "/?period="+bad, nil)
		_, ok := billingPeriodParam(context)
		assert.False(t, ok, "period %q must be rejected", bad)
		assert.Equal(t, 200, recorder.Code, "业务错误保持 HTTP 200 + success:false")
	}
}

// 探测失败不等于「查无此人」。
//
// 线上 ClickHouse 服务端内存被聚合查询打满时，存在性探测会在十几毫秒内被拒
// （Code: 241），而旧代码把 err 和 !exists 一起当成 404，运营就会看到「这个
// 老客户的账单不存在」——一次瞬时故障变成一条业务结论。现在失败放行，让
// 后面真正读数据的步骤去决定成败。
func TestBillingTargetUserAllowsWhenProbeFails(t *testing.T) {
	gin.SetMode(gin.TestMode)

	primary, err := gorm.Open(sqlite.Open("file:billing-target-user?mode=memory&cache=shared"),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	require.NoError(t, primary.AutoMigrate(&model.BillingCompletionReceipt{}, &model.BillingStatement{}, &model.Log{}))

	// 一个立刻报错的日志库：模拟 ClickHouse 拒绝查询。
	broken, err := gorm.Open(sqlite.Open("file:billing-broken?mode=memory&cache=shared"),
		&gorm.Config{Logger: logger.Default.LogMode(logger.Silent)})
	require.NoError(t, err)
	brokenSQL, err := broken.DB()
	require.NoError(t, err)
	require.NoError(t, brokenSQL.Close())

	previousDB, previousLogDB := model.DB, model.LOG_DB
	model.DB, model.LOG_DB = primary, broken
	previousRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = previousDB, previousLogDB
		common.RedisEnabled = previousRedis
		if sqlDB, err := primary.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})

	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("GET", "/api/billing/statement?period=2026-11&user_id=64", nil)
	c.Set("id", 1)
	c.Set("role", common.RoleAdminUser)

	target, ok := billingTargetUser(c, "2026-11")
	assert.True(t, ok, "探测失败必须放行")
	assert.Equal(t, 64, target.id)
	assert.Equal(t, "user#64", target.username)

	// 反过来：探测成功且确实没有账单时仍然要拒绝，否则「放行」就退化成
	// 「谁来都行」，管理员能凭空看任意 id 的空账单。
	model.LOG_DB = primary
	recorder = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest("GET", "/api/billing/statement?period=2026-11&user_id=64", nil)
	c.Set("id", 1)
	c.Set("role", common.RoleAdminUser)
	_, ok = billingTargetUser(c, "2026-11")
	assert.False(t, ok, "没有任何账单的 id 仍然必须拒绝")
}

func TestBillingIssueAndBuildingVisibility(t *testing.T) {
	master := common.IsMasterNode
	common.IsMasterNode = true
	t.Cleanup(func() { common.IsMasterNode = master })
	period := service.CurrentBillingPeriod(time.Now())
	result := callLogHandler(t, IssueBillingStatement, 1, common.RoleAdminUser, "period="+period)[0]
	assert.Equal(t, false, result["success"])
	assert.Contains(t, result["message"], "period ends")
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.BillingCompletionReceipt{}, &model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}))
	head := model.BillingStatement{Period: period, UserId: 1, Status: model.BillingStatusBuilding}
	require.NoError(t, db.Create(&head).Error)
	require.NoError(t, db.Create(&model.BillingStatementLine{StatementId: head.Id, RequestId: "partial"}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, CreatedAt: time.Now().Unix(), Type: model.LogTypeConsume, RequestId: "live"}).Error)
	page := callLogHandler(t, ListBillingStatementLines, 1, common.RoleCommonUser, "period="+period)[0]
	require.Equal(t, true, page["success"])
	data := page["data"].(map[string]any)
	assert.Equal(t, false, data["is_final"])
	assert.Equal(t, "live", data["items"].([]any)[0].(map[string]any)["request_id"])
	t.Setenv(service.ExportFileDirEnv, t.TempDir())
	t.Setenv("BILLING_DRAFT_EXPORT_MAX_ROWS", "0")
	result = callLogHandler(t, ExportBillingStatement, 1, common.RoleCommonUser, "period="+period)[0]
	assert.Equal(t, false, result["success"])
	assert.Contains(t, result["message"], "too many rows")
	t.Setenv("BILLING_DRAFT_EXPORT_MAX_ROWS", "10")
	result = callLogHandler(t, ExportBillingStatement, 1, common.RoleCommonUser, "period="+period)[0]
	require.Equal(t, true, result["success"], result["message"])
	assert.Equal(t, true, result["data"].(map[string]any)["is_draft"])
}

func TestBillingUserSummariesPartialResponse(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.BillingCompletionReceipt{}, &model.BillingStatement{}))
	start, _, err := service.BillingPeriodBounds("2025-10")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.BillingStatement{Period: "2025-10", UserId: 1, Status: model.BillingStatusIssued}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 2, CreatedAt: start, Type: model.LogTypeConsume, Quota: 10}).Error)
	for _, count := range []int{2, 1} {
		result := callLogHandler(t, ListBillingStatements, 1, common.RoleAdminUser, "period=2025-10")[0]
		require.Equal(t, true, result["success"])
		data := result["data"].(map[string]any)
		assert.Equal(t, true, data["partial"])
		assert.Equal(t, false, data["is_draft"])
		assert.Len(t, data["items"], count)
		if count == 2 {
			require.NoError(t, db.Migrator().RenameTable("logs", "unavailable"))
		}
	}
}

func TestBillingRetiredArchiveDoesNotBecomeDraft(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.Log{}, &model.BillingCompletionReceipt{}, &model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}))
	start, _, err := service.BillingPeriodBounds("2025-10")
	require.NoError(t, err)
	require.NoError(t, db.Create(&model.BillingCompletionReceipt{Period: "2025-10", StatementId: 22, UserId: 1, Status: "paid", TotalQuota: 300}).Error)
	require.NoError(t, db.Create(&model.Log{UserId: 1, CreatedAt: start, Quota: 1, Type: model.LogTypeConsume}).Error)
	_, err = service.LoadDraftBillingReport(t.Context(), "2025-10", 1, "old", service.CurrentBillingSnapshot(), service.BillingProjectionCustomer)
	require.ErrorIs(t, err, model.ErrBillingStatementRetired)
	for _, handler := range []gin.HandlerFunc{GetBillingStatement, ListBillingStatementLines, ExportBillingStatement} {
		result := callLogHandler(t, handler, 1, common.RoleCommonUser, "period=2025-10")[0]
		require.Equal(t, false, result["success"])
		assert.Equal(t, "The billing statement archive has expired.", result["message_key"])
	}
	result := callLogHandler(t, ListBillingStatements, 1, common.RoleAdminUser, "period=2025-10")[0]
	require.Equal(t, true, result["success"])
	data := result["data"].(map[string]any)
	assert.Equal(t, false, data["is_draft"])
	items := data["items"].([]any)
	require.Len(t, items, 1)
	item := items[0].(map[string]any)
	assert.Equal(t, "retired", item["status"])
	assert.Equal(t, true, item["is_issued"])
	assert.EqualValues(t, 300, item["quota"])
	assert.Empty(t, item["amount"])
}

func TestBillingHTTPExportHoldsSnapshotFromLookup(t *testing.T) {
	db, _ := newAuditTestDatabase(t, "sqlite", "")
	useLogExportDatabases(t, db, db, common.DatabaseTypeSQLite, common.DatabaseTypeSQLite)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.Log{}, &model.BillingCompletionReceipt{}, &model.BillingStatement{}, &model.BillingStatementLine{}, &model.BillingStatementExport{}, &model.TaskBillingLogOutbox{}))
	t.Setenv(service.ExportFileDirEnv, t.TempDir())
	start, end, err := service.BillingPeriodBounds("2025-10")
	require.NoError(t, err)
	head := model.BillingStatement{Period: "2025-10", PeriodStart: start, PeriodEnd: end, UserId: 1, Status: model.BillingStatusIssued, Requests: 1, TotalQuota: 21, TotalAmount: "0.000042"}
	require.NoError(t, db.Create(&head).Error)
	require.NoError(t, db.Create(&model.BillingStatementLine{StatementId: head.Id, UserId: 1, Type: model.LogTypeConsume, Quota: 21, CreatedAt: start, RequestId: "only", Amount: head.TotalAmount}).Error)
	lookup, resume := make(chan struct{}), make(chan struct{})
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("hold_export_lookup", func(tx *gorm.DB) {
		if tx.Statement.Table == "billing_statements" {
			select {
			case <-lookup:
				return
			default:
				close(lookup)
				<-resume
			}
		}
	}))
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest("GET", "/api/billing/export?period=2025-10", nil)
	c.Set("id", 1)
	c.Set("role", common.RoleCommonUser)
	done := make(chan struct{})
	go func() { defer close(done); ExportBillingStatement(c) }()
	select {
	case <-lookup:
	case <-done:
		t.Fatal("export did not read the statement")
	}
	_, err = service.PurgeBillingBefore(t.Context(), "2025-11")
	assert.ErrorContains(t, err, "in progress")
	close(resume)
	<-done
	require.NoError(t, db.Callback().Query().Remove("hold_export_lookup"))
	var result struct {
		Success bool
		Data    struct {
			Rows  int64
			Draft bool `json:"is_draft"`
		}
	}
	require.NoError(t, common.Unmarshal(rec.Body.Bytes(), &result))
	require.True(t, result.Success)
	assert.False(t, result.Data.Draft)
	assert.EqualValues(t, 1, result.Data.Rows)
	func() {
		for range cap(logExportSlots) {
			logExportSlots <- struct{}{}
			defer func() { <-logExportSlots }()
		}
		reply := callLogHandler(t, ExportBillingStatement, 1, common.RoleCommonUser, "period=2025-10")[0]
		require.Equal(t, false, reply["success"])
		require.Contains(t, reply["message"], "Too many exports")
	}()
	purged, err := service.PurgeBillingBefore(t.Context(), "2025-11")
	require.NoError(t, err)
	assert.Equal(t, 1, purged.Exports)
	assert.Equal(t, 1, purged.Files)
}

func TestBillingDraftSourceAndSheetLimits(t *testing.T) {
	t.Setenv("BILLING_DRAFT_EXPORT_MAX_ROWS", "")
	head := model.BillingStatement{Requests: 1_050_000, Errors: 10_000, Refunds: 8_575}
	require.Equal(t, 2_000_000, billingDraftExportMaxRows())
	require.Less(t, head.Requests+head.Refunds, billingDraftExportMaxRows())
	require.EqualValues(t, service.XLSXMaxDetailRows, draftDetailRows(&head))
	head.Refunds++
	require.Greater(t, draftDetailRows(&head), int64(service.XLSXMaxDetailRows))
}
