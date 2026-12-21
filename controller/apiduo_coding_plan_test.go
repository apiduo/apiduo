package controller

import (
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func setupCodingPlanAdminAPI(t *testing.T) *gin.Engine {
	return setupCodingPlanAdminAPIWithDialect(t, "sqlite", "")
}

func setupCodingPlanAdminAPIWithDialect(t *testing.T, kind, dsn string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)

	// 走真实的 InitDB 路径：options 查询依赖 initCol 设置的列引用。
	db := modelManagementDB(t, kind, dsn)
	// 每个测试用独立 SQLite 库，计划 ID 会重复；清掉进程级计划缓存避免读到上一个测试的计划。
	model.PurgeSubscriptionPlanCache()
	t.Cleanup(func() { _ = model.PurgeSubscriptionPlanCache() })
	require.NoError(t, db.AutoMigrate(
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.CodingPlanToken{},
		&model.AuditOutbox{}, &model.CodingPlanGateRebuildOp{}, &model.CodingPlanSeat{}, &model.CodingPlanSeatUsage{},
		&model.Option{},
		&model.SystemTask{},
		&model.SystemTaskLock{},
	))

	// 与上游订阅计划管理一致：未确认支付合规条款时计划变更被锁定。
	paymentSetting := operation_setting.GetPaymentSetting()
	previousConfirmed, previousVersion := paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion
	paymentSetting.ComplianceConfirmed = true
	paymentSetting.ComplianceTermsVersion = operation_setting.CurrentComplianceTermsVersion
	t.Cleanup(func() {
		paymentSetting.ComplianceConfirmed, paymentSetting.ComplianceTermsVersion = previousConfirmed, previousVersion
	})

	engine := gin.New()
	engine.GET("/readiness", AdminGetCodingPlanReadiness)
	engine.DELETE("/plans/:id", AdminDeleteCodingPlan)
	engine.GET("/plans", AdminListCodingPlans)
	engine.POST("/plans", AdminCreateCodingPlan)
	engine.PUT("/plans/:id", AdminUpdateCodingPlan)
	engine.PUT("/settings", AdminUpdateCodingPlanSettings)
	engine.GET("/coding-plans", asTestUser(UserListCodingPlans))
	engine.GET("/coding-plan", func(c *gin.Context) {
		userId, _ := strconv.Atoi(c.GetHeader("X-Test-User-Id"))
		c.Set("id", userId)
		UserGetCodingPlanStatus(c)
	})
	engine.GET("/coding-plan/usage", asTestUser(UserGetCodingPlanUsage))
	engine.GET("/coding-plan/tokens", asTestUser(UserListCodingPlanTokens))
	engine.POST("/coding-plan/tokens", asTestUser(UserCreateCodingPlanToken))
	engine.PATCH("/coding-plan/tokens/:id", asTestUser(UserUpdateCodingPlanToken))
	engine.POST("/coding-plan/tokens/:id/revoke", asTestUser(UserRevokeCodingPlanToken))
	engine.POST("/coding-plan/subscriptions/:id/reset", asTestUser(UserResetCodingPlanSubscription))
	engine.GET("/coding-plan/subscriptions/:id/usage", asTestUser(UserGetCodingPlanSubscriptionUsage))
	engine.GET("/coding-plan/subscriptions/:id/usage/logs", asTestUser(UserGetCodingPlanSubscriptionUsageLogs))
	engine.GET("/coding-plan/subscriptions/:id/usage/export", asTestUser(func(c *gin.Context) {
		c.Set("session_id", "coding-usage-test")
		c.Set("auth_version", int64(1))
		c.Set("session_version", int64(1))
		UserGetCodingPlanSubscriptionUsageExport(c)
	}))
	engine.GET("/coding-plan/subscriptions/:id/seats", asTestUser(UserListCodingPlanSeats))
	engine.POST("/coding-plan/subscriptions/:id/seats", asTestUser(UserCreateCodingPlanSeat))
	engine.PATCH("/coding-plan/subscriptions/:id/seats/:seatId", asTestUser(UserUpdateCodingPlanSeat))
	engine.POST("/coding-plan/subscriptions/:id/seats/:seatId/suspend", asTestUser(UserSuspendCodingPlanSeat))
	engine.POST("/coding-plan/subscriptions/:id/seats/:seatId/resume", asTestUser(UserResumeCodingPlanSeat))
	engine.POST("/coding-plan/subscriptions/:id/seats/:seatId/archive", asTestUser(UserArchiveCodingPlanSeat))

	engine.POST("/subscriptions/:id/resets", AdminGrantCodingPlanResets)
	engine.PATCH("/subscriptions/:id/concurrency", AdminUpdateCodingPlanConcurrency)
	return engine
}

// asTestUser 用请求头 X-Test-User-Id 注入登录用户，替代 UserAuth 中间件。
func asTestUser(handler gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		userId, _ := strconv.Atoi(c.GetHeader("X-Test-User-Id"))
		c.Set("id", userId)
		handler(c)
	}
}

func codingPlanRequest(engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	return codingPlanRequestRaw(engine, method, path, codingPlanBodyWithCurrentVersion(method, path, body))
}

// 管理端配置页每次保存都会带上读取时的 coding_version；调用管理端更新接口的测试请求
// 默认补上当前计划版本，只有专门验证「缺失/陈旧版本」的用例直接调用 codingPlanRequestRaw。
func codingPlanBodyWithCurrentVersion(method, path string, body any) any {
	if method != http.MethodPut || !strings.HasPrefix(path, "/plans/") {
		return body
	}
	var fields map[string]any
	switch typed := body.(type) {
	case map[string]any:
		fields = typed
	case gin.H:
		fields = map[string]any(typed)
	default:
		return body
	}
	if _, explicit := fields["coding_version"]; explicit {
		return body
	}
	idText, _, _ := strings.Cut(strings.TrimPrefix(path, "/plans/"), "/")
	id, err := strconv.Atoi(idText)
	if err != nil || id <= 0 || model.DB == nil {
		return body
	}
	var plan model.SubscriptionPlan
	version := ""
	if err := model.DB.Select("coding_version").Where("id = ?", id).First(&plan).Error; err == nil {
		version = plan.CodingVersion
	}
	copied := make(map[string]any, len(fields)+1)
	for key, value := range fields {
		copied[key] = value
	}
	copied["coding_version"] = version
	return copied
}

func codingPlanRequestRaw(engine *gin.Engine, method, path string, body any) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, _ := json.Marshal(body)
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

type codingPlanEnvelope struct {
	Success bool            `json:"success"`
	Message string          `json:"message"`
	Code    string          `json:"code"`
	Data    json.RawMessage `json:"data"`
}

func decodeCodingPlanEnvelope(t *testing.T, recorder *httptest.ResponseRecorder) codingPlanEnvelope {
	t.Helper()
	var envelope codingPlanEnvelope
	require.NoError(t, json.Unmarshal(recorder.Body.Bytes(), &envelope), recorder.Body.String())
	return envelope
}

func validCodingPlanBody() map[string]any {
	return map[string]any{
		"title":                    "Pro",
		"price_amount":             99,
		"total_amount":             120,
		"coding_enabled":           true,
		"coding_protocols":         []string{"/v1/messages", "/v1/responses"},
		"coding_model_prefixes":    []string{"claude-sonnet-*", "codex*"},
		"coding_window_5h_quota":   12,
		"coding_window_week_quota": 45,
		"coding_concurrency_limit": 4,
		"coding_token_limit":       4,
		"coding_rpm_limit":         60,
	}
}

func TestAdminListCodingPlansReturnsFieldsAndSwitch(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(plan).Error)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success, envelope.Message)

	var payload struct {
		Enabled      bool                  `json:"enabled"`
		Plans        []CodingPlanAdminView `json:"plans"`
		ModelOptions []string              `json:"model_options"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	assert.False(t, payload.Enabled, "开关未写入时按关闭处理")
	require.NotNil(t, payload.ModelOptions, "配置页模型选择器依赖 model_options 字段（无可用模型时为空数组）")
	require.Len(t, payload.Plans, 1)
	view := payload.Plans[0]
	assert.Equal(t, "Pro", view.Title)
	assert.True(t, view.CodingEnabled)
	assert.Equal(t, []string{"/v1/messages"}, view.CodingProtocols)
	assert.Equal(t, []string{"claude-sonnet-*"}, view.CodingModelPrefixes)
	assert.EqualValues(t, 12, view.CodingWindow5hQuota)
	assert.EqualValues(t, 45, view.CodingWindowWeekQuota)
	assert.Equal(t, 4, view.CodingConcurrencyLimit)
	assert.Equal(t, 4, view.CodingTokenLimit)
	assert.Equal(t, 0, view.CodingRPMLimit)
	assert.Equal(t, "v1", view.CodingVersion)

	require.NoError(t, model.SetCodingPlanEnabled(true))
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success)
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	assert.True(t, payload.Enabled)
}

func TestAdminUpdateCodingPlanNormalizesAndForcesWalletOff(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	allowOverflow := true
	plan := &model.SubscriptionPlan{
		Title:               "Old",
		PriceAmount:         10,
		DurationUnit:        model.SubscriptionDurationMonth,
		DurationValue:       1,
		TotalAmount:         5,
		AllowWalletOverflow: &allowOverflow,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	body := validCodingPlanBody()
	// 协议由网关决定：请求里旧的 coding_protocols 字段（哪怕含非法值）一律忽略。
	body["coding_protocols"] = []string{"/v1/messages", "/v1/embeddings"}
	body["coding_model_prefixes"] = []string{" Claude-Sonnet-* ", "claude-sonnet-*", "codex*", ""}

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(plan.Id), body))
	require.True(t, envelope.Success, envelope.Message)

	var view CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &view))
	assert.Equal(t, "Pro", view.Title)
	assert.Equal(t, []string{"/v1/messages", "/v1/responses", "/v1/chat/completions"}, view.CodingProtocols)
	assert.Equal(t, []string{"claude-sonnet-*", "codex*"}, view.CodingModelPrefixes)
	assert.Equal(t, 60, view.CodingRPMLimit)
	assert.True(t, view.CodingEnabled)
	assert.Equal(t, model.EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}), reloadCodingPlan(t, plan.Id).CodingModelPrefixes)
	assert.Equal(t, "v"+strings.TrimPrefix(view.CodingVersion, "v"), view.CodingVersion)
	assert.True(t, strings.HasPrefix(view.CodingVersion, "v"))

	reloaded := reloadCodingPlan(t, plan.Id)
	assert.True(t, reloaded.CodingEnabled)
	require.NotNil(t, reloaded.AllowWalletOverflow)
	assert.False(t, *reloaded.AllowWalletOverflow, "Coding Plan 必须把允许钱包回退钉死为 false")
	assert.Equal(t, "Pro", reloaded.Title)
	assert.Equal(t, model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses", "/v1/chat/completions"}), reloaded.CodingProtocols)
	assert.InDelta(t, 99.0, reloaded.PriceAmount, 0.0001)
	assert.EqualValues(t, 120, reloaded.TotalAmount)
	assert.EqualValues(t, 12, reloaded.CodingWindow5hQuota)
	assert.EqualValues(t, 45, reloaded.CodingWindowWeekQuota)
	assert.Equal(t, 4, reloaded.CodingConcurrencyLimit)
	assert.Equal(t, 4, reloaded.CodingTokenLimit)
	assert.Equal(t, 60, reloaded.CodingRPMLimit)
}

func TestAdminUpdateCodingPlanValidation(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:         "Pro",
		PriceAmount:   99,
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   120,
	}
	require.NoError(t, model.DB.Create(plan).Error)
	path := "/plans/" + codingPlanID(plan.Id)

	cases := []struct {
		name    string
		mutate  func(body map[string]any)
		wantSub string
	}{
		{"empty title", func(b map[string]any) { b["title"] = "  " }, "Subscription plan title cannot be empty"},
		{"negative price", func(b map[string]any) { b["price_amount"] = -1 }, "Price cannot be negative"},
		{"price too high", func(b map[string]any) { b["price_amount"] = 10000 }, "Price cannot exceed 9999"},
		{"negative total", func(b map[string]any) { b["total_amount"] = -1 }, "Total quota cannot be negative"},
		{"zero monthly quota when coding on", func(b map[string]any) { b["total_amount"] = 0 }, "monthly quota greater than 0"},
		{"empty prefixes", func(b map[string]any) { b["coding_model_prefixes"] = []string{} }, "at least one model prefix"},
		{"bare wildcard", func(b map[string]any) { b["coding_model_prefixes"] = []string{"*"} }, `model prefix "*"`},
		{"long window zero", func(b map[string]any) { b["coding_window_week_quota"] = 0 }, "long window quota"},
		{"short wider than long", func(b map[string]any) { b["coding_window_5h_quota"] = 50 }, "cannot exceed long window quota"},
		{"zero concurrency", func(b map[string]any) { b["coding_concurrency_limit"] = 0 }, "concurrency limit"},
		{"zero token limit", func(b map[string]any) { b["coding_token_limit"] = 0 }, "token limit"},
		{"zero short window seconds", func(b map[string]any) { b["coding_window_short_seconds"] = 0 }, "Window duration must be greater than 0"},
		{"short window too small", func(b map[string]any) { b["coding_window_short_seconds"] = 59 }, "short window duration must be at least"},
		{"long window too large", func(b map[string]any) { b["coding_window_long_seconds"] = 367 * 24 * 60 * 60 }, "long window duration cannot exceed"},
		{"windows inverted", func(b map[string]any) {
			b["coding_window_short_seconds"] = 86400
			b["coding_window_long_seconds"] = 3600
		}, "shorter than long window"},
		{"reset limit negative", func(b map[string]any) { b["coding_reset_limit"] = -1 }, "reset limit cannot be negative"},
		{"reset limit too high", func(b map[string]any) { b["coding_reset_limit"] = 101 }, "reset limit cannot exceed"},
		{"rate limit negative", func(b map[string]any) { b["coding_rpm_limit"] = -1 }, "requests per minute limit"},
		{"rate limit too high", func(b map[string]any) { b["coding_rpm_limit"] = 100001 }, "requests per minute limit"},
		{"model prefix too long", func(b map[string]any) { b["coding_model_prefixes"] = []string{strings.Repeat("a", 129)} }, "model prefix must be 128 characters or fewer"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			body := validCodingPlanBody()
			tc.mutate(body)
			envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
			assert.False(t, envelope.Success)
			assert.Contains(t, envelope.Message, tc.wantSub)
		})
	}

	t.Run("missing plan", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/99999", validCodingPlanBody()))
		assert.False(t, envelope.Success)
		assert.Equal(t, "Subscription plan not found", envelope.Message)
	})
}

func TestAdminUpdateCodingPlanDisabledSkipsValidation(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	allowOverflow := true
	plan := &model.SubscriptionPlan{
		Title:               "Standard",
		PriceAmount:         10,
		DurationUnit:        model.SubscriptionDurationMonth,
		DurationValue:       1,
		TotalAmount:         100,
		AllowWalletOverflow: &allowOverflow,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(plan.Id), map[string]any{
		"title":        "Standard",
		"price_amount": 10,
		"total_amount": 100,
		// coding_enabled=false：空配置合法，关闭态不校验
	}))
	require.True(t, envelope.Success, envelope.Message)

	reloaded := reloadCodingPlan(t, plan.Id)
	assert.False(t, reloaded.CodingEnabled)
	assert.False(t, reloaded.CodingVersion == "", "关闭保存也刷新版本戳，便于审计")
	require.NotNil(t, reloaded.AllowWalletOverflow)
	assert.True(t, *reloaded.AllowWalletOverflow, "关闭态不改普通订阅的钱包回退开关")
}

func TestAdminCreateCodingPlanCreatesDraftAndCanBeEnabled(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)

	// 新计划是草稿：未上架、未开启 Coding，不能出现在在售列表。
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": "  Max  "}))
	require.True(t, envelope.Success, envelope.Message)
	var created CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &created))
	assert.Equal(t, "Max", created.Title)
	assert.False(t, created.Enabled)
	assert.False(t, created.CodingEnabled)
	assert.Equal(t, "USD", created.Currency)
	assert.True(t, created.AllowBalancePay)
	assert.Equal(t, 0, created.MaxPurchasePerUser)
	assert.True(t, strings.HasPrefix(created.CodingVersion, "v"))
	assert.NotZero(t, created.Id)

	draft := reloadCodingPlan(t, created.Id)
	assert.False(t, draft.Enabled, "enabled 列有 default:true，草稿创建后必须显式写回 false")
	assert.Equal(t, model.SubscriptionDurationMonth, draft.DurationUnit)
	assert.EqualValues(t, 1, draft.DurationValue)
	require.NotNil(t, draft.AllowBalancePay)
	assert.True(t, *draft.AllowBalancePay)
	require.NotNil(t, draft.AllowWalletOverflow)
	assert.True(t, *draft.AllowWalletOverflow)

	require.NoError(t, model.SetCodingPlanEnabled(true))
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, envelope.Success)
	var catalog struct {
		Plans []CodingPlanPublicView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
	assert.Empty(t, catalog.Plans, "草稿未上架前不得出现在在售列表")

	// 补齐 Coding 配置与销售配置并上架。
	body := validCodingPlanBody()
	body["title"] = "Max"
	body["subtitle"] = "For heavy usage"
	body["enabled"] = true
	body["sort_order"] = 7
	body["allow_balance_pay"] = false
	body["stripe_price_id"] = " price_123 "
	body["creem_product_id"] = " prod_456 "
	body["waffo_pancake_product_id"] = " PROD_789 "
	body["max_purchase_per_user"] = 2
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(created.Id), body))
	require.True(t, envelope.Success, envelope.Message)
	var saved CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &saved))
	assert.True(t, saved.Enabled)
	assert.True(t, saved.CodingEnabled)
	assert.Equal(t, "Max", saved.Title)
	assert.Equal(t, "For heavy usage", saved.Subtitle)
	assert.Equal(t, 7, saved.SortOrder)
	assert.False(t, saved.AllowBalancePay)
	assert.Equal(t, "price_123", saved.StripePriceId)
	assert.Equal(t, "prod_456", saved.CreemProductId)
	assert.Equal(t, "PROD_789", saved.WaffoPancakeProductId)
	assert.Equal(t, 2, saved.MaxPurchasePerUser)

	reloaded := reloadCodingPlan(t, created.Id)
	assert.True(t, reloaded.Enabled)
	require.NotNil(t, reloaded.AllowBalancePay)
	assert.False(t, *reloaded.AllowBalancePay)
	assert.Equal(t, "price_123", reloaded.StripePriceId)
	assert.Equal(t, "prod_456", reloaded.CreemProductId)
	assert.Equal(t, "PROD_789", reloaded.WaffoPancakeProductId)
	assert.Equal(t, 2, reloaded.MaxPurchasePerUser)

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, envelope.Success)
	require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
	require.Len(t, catalog.Plans, 1)
	assert.Equal(t, "Max", catalog.Plans[0].Title)
	assert.False(t, catalog.Plans[0].AllowBalancePay)
	assert.True(t, catalog.Plans[0].SupportsStripe)
	assert.Equal(t, 2, catalog.Plans[0].MaxPurchasePerUser)
}

func TestAdminCreateCodingPlanValidation(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)

	t.Run("empty title", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": "  "}))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Subscription plan title cannot be empty")
	})

	t.Run("title too long", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": strings.Repeat("字", 129)}))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "must be 128 characters or fewer")
	})

	t.Run("payment compliance required", func(t *testing.T) {
		paymentSetting := operation_setting.GetPaymentSetting()
		paymentSetting.ComplianceConfirmed = false
		t.Cleanup(func() { paymentSetting.ComplianceConfirmed = true })
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": "Pro"}))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "compliance")
	})
}

func TestAdminUpdateCodingPlanSaleSwitches(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(plan).Error)
	path := "/plans/" + codingPlanID(plan.Id)

	t.Run("negative max purchase per user is rejected", func(t *testing.T) {
		body := validCodingPlanBody()
		body["max_purchase_per_user"] = -1
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Purchase limit cannot be negative")
	})

	t.Run("subtitle too long is rejected", func(t *testing.T) {
		body := validCodingPlanBody()
		body["subtitle"] = strings.Repeat("字", 257)
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "must be 256 characters or fewer")
	})

	t.Run("legacy draft cannot be put on sale", func(t *testing.T) {
		legacy := &model.SubscriptionPlan{
			Title:         "Legacy Draft",
			DurationUnit:  model.SubscriptionDurationMonth,
			DurationValue: 1,
		}
		require.NoError(t, model.DB.Create(legacy).Error)
		require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", legacy.Id).Update("enabled", false).Error)
		body := validCodingPlanBody()
		body["coding_enabled"] = false
		body["enabled"] = true
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(legacy.Id), body))
		assert.False(t, envelope.Success)
		assert.Contains(t, envelope.Message, "Only Coding Plan plans can be enabled")
		assert.False(t, reloadCodingPlan(t, legacy.Id).Enabled)
	})

	t.Run("turning coding off takes the plan off sale", func(t *testing.T) {
		body := map[string]any{
			"title":          "Pro",
			"price_amount":   99,
			"total_amount":   120,
			"coding_enabled": false,
		}
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		require.True(t, envelope.Success, envelope.Message)
		reloaded := reloadCodingPlan(t, plan.Id)
		assert.False(t, reloaded.CodingEnabled)
		assert.False(t, reloaded.Enabled, "关闭 Coding 的计划不能保持上架")
		require.NotNil(t, reloaded.AllowWalletOverflow)
		assert.True(t, *reloaded.AllowWalletOverflow)
	})

	t.Run("coding plan can be taken off sale and back on", func(t *testing.T) {
		body := validCodingPlanBody()
		body["enabled"] = false
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		require.True(t, envelope.Success, envelope.Message)
		reloaded := reloadCodingPlan(t, plan.Id)
		assert.True(t, reloaded.CodingEnabled)
		assert.False(t, reloaded.Enabled)

		body["enabled"] = true
		envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
		require.True(t, envelope.Success, envelope.Message)
		assert.True(t, reloadCodingPlan(t, plan.Id).Enabled)
	})
}

func TestAdminUpdateCodingPlanSettings(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var list struct {
		Enabled         bool                            `json:"enabled"`
		DisplayName     string                          `json:"display_name"`
		DisplayCurrency model.CodingPlanCurrencySetting `json:"display_currency"`
		SiteBranding    model.CodingPlanSiteBranding    `json:"site_branding"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &list))
	assert.Equal(t, "Token Plan", list.DisplayName, "未配置时默认显示 Token Plan")
	assert.Equal(t, model.CodingPlanCurrencyInherit, list.DisplayCurrency.Mode, "未配置时默认跟随站点币种")

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{"enabled": true}))
	require.True(t, envelope.Success, envelope.Message)
	assert.True(t, model.IsCodingPlanEnabled())
	var settings struct {
		Enabled         bool                            `json:"enabled"`
		DisplayName     string                          `json:"display_name"`
		DisplayCurrency model.CodingPlanCurrencySetting `json:"display_currency"`
		SiteBranding    model.CodingPlanSiteBranding    `json:"site_branding"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &settings))
	assert.Equal(t, "Token Plan", settings.DisplayName)
	assert.Equal(t, model.CodingPlanCurrencyInherit, settings.DisplayCurrency.Mode)

	// 单独改显示名，不影响开关。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{"display_name": "  Agent Plan  "}))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &settings))
	assert.True(t, settings.Enabled)
	assert.Equal(t, "Agent Plan", settings.DisplayName)
	assert.Equal(t, "Agent Plan", model.GetCodingPlanDisplayName())

	// 空名与超长被拒，且保留原值。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{"display_name": "   "}))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Display name cannot be empty")
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{"display_name": strings.Repeat("字", 41)}))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Display name must be 40 characters or fewer")
	assert.Equal(t, "Agent Plan", model.GetCodingPlanDisplayName())

	// 公开列表与状态接口都带出显示名。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, envelope.Success)
	var catalog struct {
		DisplayName string `json:"display_name"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
	assert.Equal(t, "Agent Plan", catalog.DisplayName)

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{"enabled": false}))
	require.True(t, envelope.Success)
	assert.False(t, model.IsCodingPlanEnabled())
	assert.Equal(t, "Agent Plan", model.GetCodingPlanDisplayName())

	// 独立页面展示币种可单独保存，不影响开关与显示名。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"display_currency": map[string]any{"mode": "CNY", "rate": 7.3},
	}))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &settings))
	assert.False(t, settings.Enabled)
	assert.Equal(t, "Agent Plan", settings.DisplayName)
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3}, settings.DisplayCurrency)
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "CNY", Rate: 7.3}, model.GetCodingPlanCurrencySetting())

	// 列表接口带出保存后的展示币种；自定义币种支持符号与汇率。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"display_currency": map[string]any{"mode": "custom", "symbol": " HK$ ", "rate": 8},
	}))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &settings))
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "CUSTOM", Symbol: "HK$", Rate: 8}, settings.DisplayCurrency)
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success)
	require.NoError(t, json.Unmarshal(envelope.Data, &list))
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "CUSTOM", Symbol: "HK$", Rate: 8}, list.DisplayCurrency)

	// 非法展示币种被拒且保留原值。
	for _, body := range []map[string]any{
		{"display_currency": map[string]any{"mode": "EUR"}},
		{"display_currency": map[string]any{"mode": "CUSTOM", "rate": 8}},
		{"display_currency": map[string]any{"mode": "CUSTOM", "symbol": "HK$", "rate": 0}},
		{"display_currency": map[string]any{"mode": "CNY", "rate": -1}},
	} {
		envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", body))
		assert.False(t, envelope.Success, "应拒绝非法展示币种：%v", body)
	}
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "CUSTOM", Symbol: "HK$", Rate: 8}, model.GetCodingPlanCurrencySetting())

	// 恢复跟随站点。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"display_currency": map[string]any{"mode": "inherit"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	assert.Equal(t, model.CodingPlanCurrencySetting{Mode: "inherit"}, model.GetCodingPlanCurrencySetting())

	// 独立门面品牌可单独保存，不影响其它设置。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success)
	require.NoError(t, json.Unmarshal(envelope.Data, &list))
	assert.Equal(t, model.CodingPlanSiteBranding{}, list.SiteBranding, "未配置时品牌为空（继承全局）")

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"site_branding": map[string]any{"site_name": " Code Site ", "logo": " https://cdn.example.com/logo.png "},
	}))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &settings))
	assert.False(t, settings.Enabled)
	assert.Equal(t, "Agent Plan", settings.DisplayName)
	assert.Equal(t, model.CodingPlanSiteBranding{SiteName: "Code Site", Logo: "https://cdn.example.com/logo.png"}, settings.SiteBranding)
	assert.Equal(t, settings.SiteBranding, model.GetCodingPlanSiteBranding())

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success)
	require.NoError(t, json.Unmarshal(envelope.Data, &list))
	assert.Equal(t, settings.SiteBranding, list.SiteBranding)

	// 非法名称 / Logo 被拒且保留原值。
	for _, body := range []map[string]any{
		{"site_branding": map[string]any{"site_name": strings.Repeat("字", 41)}},
		{"site_branding": map[string]any{"logo": "javascript:alert(1)"}},
		{"site_branding": map[string]any{"logo": "//evil.example.com/logo.png"}},
	} {
		envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", body))
		assert.False(t, envelope.Success, "应拒绝非法品牌配置：%v", body)
	}
	assert.Equal(t, settings.SiteBranding, model.GetCodingPlanSiteBranding())

	// 只改 Logo 不影响名称；清空两个字段恢复继承全局。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"site_branding": map[string]any{"site_name": "Code Site", "logo": "/logo.png"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	assert.Equal(t, model.CodingPlanSiteBranding{SiteName: "Code Site", Logo: "/logo.png"}, model.GetCodingPlanSiteBranding())
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"site_branding": map[string]any{"site_name": "", "logo": ""},
	}))
	require.True(t, envelope.Success, envelope.Message)
	assert.Equal(t, model.CodingPlanSiteBranding{}, model.GetCodingPlanSiteBranding())

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{}))
	assert.False(t, envelope.Success)
}

func TestAdminUpdateCodingPlanRequiresPaymentCompliance(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:         "Pro",
		PriceAmount:   99,
		DurationUnit:  model.SubscriptionDurationMonth,
		DurationValue: 1,
		TotalAmount:   120,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	paymentSetting := operation_setting.GetPaymentSetting()
	paymentSetting.ComplianceConfirmed = false

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(plan.Id), validCodingPlanBody()))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "compliance")

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{"enabled": true}))
	assert.False(t, envelope.Success)
	assert.False(t, model.IsCodingPlanEnabled())
}

func TestUserListCodingPlansFiltersAndRespectsSwitch(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	visible := &model.SubscriptionPlan{
		Title:                  "Pro",
		Subtitle:               "For full-time coding",
		PriceAmount:            99,
		Currency:               "USD",
		TotalAmount:            120,
		Enabled:                true,
		SortOrder:              20,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingTeamSeats:        3,
		CodingSeatTokenLimit:   2, CodingSeatConcurrencyLimit: 1,
		CodingVersion: "v-internal",
	}
	require.NoError(t, model.DB.Create(visible).Error)
	disabled := &model.SubscriptionPlan{
		Title: "Disabled plan", Enabled: false, CodingEnabled: true, TotalAmount: 100,
		CodingProtocols:     model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"codex*"}),
	}
	require.NoError(t, model.DB.Create(disabled).Error)
	// Enabled 列有 gorm default:true，Create 里的 false 会被默认值覆盖，必须显式落一次。
	require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", disabled.Id).Update("enabled", false).Error)
	require.NoError(t, model.DB.Create(&model.SubscriptionPlan{
		Title: "Ordinary plan", Enabled: true, CodingEnabled: false, TotalAmount: 100,
	}).Error)

	t.Run("switch off closes the shelf", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
		require.True(t, envelope.Success, envelope.Message)
		var payload struct {
			Enabled bool                   `json:"enabled"`
			Plans   []CodingPlanPublicView `json:"plans"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		assert.False(t, payload.Enabled)
		assert.Empty(t, payload.Plans)
	})

	require.NoError(t, model.SetCodingPlanEnabled(true))

	t.Run("only enabled coding plans are listed", func(t *testing.T) {
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
		require.True(t, envelope.Success, envelope.Message)
		var payload struct {
			Enabled bool                   `json:"enabled"`
			Plans   []CodingPlanPublicView `json:"plans"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		require.True(t, payload.Enabled)
		require.Len(t, payload.Plans, 1)
		view := payload.Plans[0]
		assert.Equal(t, visible.Id, view.Id)
		assert.Equal(t, "Pro", view.Title)
		assert.Equal(t, "For full-time coding", view.Subtitle)
		assert.InDelta(t, 99.0, view.PriceAmount, 0.0001)
		assert.EqualValues(t, 120, view.TotalAmount)
		assert.Equal(t, []string{"/v1/messages", "/v1/responses"}, view.CodingProtocols)
		assert.Equal(t, []string{"claude-sonnet-*", "codex*"}, view.CodingModelPrefixes)
		assert.EqualValues(t, 12, view.CodingWindow5hQuota)
		assert.EqualValues(t, 45, view.CodingWindowWeekQuota)
		assert.Equal(t, 4, view.CodingConcurrencyLimit)
		assert.Equal(t, 4, view.CodingTokenLimit)
		assert.Equal(t, 3, view.CodingTeamSeats)
		assert.Equal(t, 2, view.CodingSeatTokenLimit)
		assert.Equal(t, 1, view.CodingSeatConcurrencyLimit)
		assert.NotContains(t, string(envelope.Data), "coding_version", "用户侧不暴露运营内部字段")
	})

	t.Run("payment compliance hides the shelf", func(t *testing.T) {
		paymentSetting := operation_setting.GetPaymentSetting()
		previous := paymentSetting.ComplianceConfirmed
		paymentSetting.ComplianceConfirmed = false
		defer func() { paymentSetting.ComplianceConfirmed = previous }()

		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
		require.True(t, envelope.Success, envelope.Message)
		var payload struct {
			Enabled bool                   `json:"enabled"`
			Plans   []CodingPlanPublicView `json:"plans"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		assert.True(t, payload.Enabled)
		assert.Empty(t, payload.Plans)
	})
}

func TestUserListCodingPlansBatchesPurchases(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))
	plans := []model.SubscriptionPlan{{Title: "A", Enabled: true, CodingEnabled: true, MaxPurchasePerUser: 2}, {Title: "B", Enabled: true, CodingEnabled: true}}
	require.NoError(t, model.DB.Create(&plans).Error)
	now := model.GetDBTimestamp()
	for _, row := range []struct {
		user, plan int
		status     string
		end        int64
	}{
		{42, 0, "active", now + 3600}, {42, 0, "active", now + 7200}, {42, 1, "active", now + 3600},
		{42, 1, "active", now}, {42, 1, "cancelled", now + 3600}, {43, 1, "active", now + 3600},
	} {
		require.NoError(t, model.DB.Create(&model.UserSubscription{UserId: row.user, PlanId: plans[row.plan].Id, Status: row.status, EndTime: row.end}).Error)
	}
	const hook = "count_purchases"
	reads := 0
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "user_subscriptions" {
			reads++
		}
	}))
	envelope := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodGet, "/coding-plans", 42, nil))
	require.NoError(t, model.DB.Callback().Query().Remove(hook))
	assert.Equal(t, 1, reads)
	require.True(t, envelope.Success)
	var data struct{ Plans []CodingPlanPublicView }
	require.NoError(t, common.Unmarshal(envelope.Data, &data))
	require.Len(t, data.Plans, 2)
	assert.Equal(t, plans[1].Id, data.Plans[0].Id)
	assert.Equal(t, 1, data.Plans[0].PurchasedCount)
	assert.Equal(t, 2, data.Plans[1].PurchasedCount)
	assert.Equal(t, 2, data.Plans[1].MaxPurchasePerUser)
}

func TestUserGetCodingPlanStatusReturnsActiveSnapshot(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:         "Pro",
		PriceAmount:   99,
		TotalAmount:   999,
		Enabled:       true,
		CodingEnabled: true,
	}
	require.NoError(t, model.DB.Create(plan).Error)

	now := common.GetTimestamp()
	earlierEnd := now + 3600
	laterEnd := now + 7200
	active := &model.UserSubscription{
		UserId:                 42,
		PlanId:                 plan.Id,
		AmountTotal:            120,
		AmountUsed:             30,
		StartTime:              now - 60,
		EndTime:                earlierEnd,
		Status:                 "active",
		AllowWalletOverflow:    false,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingTeamSeats:        3,
		CodingSeatTokenLimit:   2, CodingSeatConcurrencyLimit: 1,
		CodingVersion: "v-snapshot",
	}
	require.NoError(t, model.DB.Create(active).Error)
	// 更晚到期的生效订阅：状态接口应展示先被扣减的那条（最早到期）。
	require.NoError(t, model.DB.Create(&model.UserSubscription{
		UserId: 42, PlanId: plan.Id, AmountTotal: 260, EndTime: laterEnd, Status: "active",
		CodingEnabled: true, CodingProtocols: model.EncodeCodingStringList([]string{"/v1/responses"}),
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"codex*"}),
		CodingWindow5hQuota: 30, CodingWindowWeekQuota: 100, CodingConcurrencyLimit: 8, CodingTokenLimit: 8,
	}).Error)
	// 已过期的 Coding 订阅不出现；生效中的普通订阅也不算 Coding Plan。
	require.NoError(t, model.DB.Create(&model.UserSubscription{
		UserId: 42, PlanId: plan.Id, AmountTotal: 500, EndTime: now - 1, Status: "active", CodingEnabled: true,
	}).Error)
	require.NoError(t, model.DB.Create(&model.UserSubscription{
		UserId: 42, PlanId: plan.Id, AmountTotal: 800, EndTime: now + 10, Status: "active", CodingEnabled: false,
	}).Error)

	t.Run("active coding subscription snapshot wins", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/coding-plan", nil)
		request.Header.Set("X-Test-User-Id", "42")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		envelope := decodeCodingPlanEnvelope(t, recorder)
		require.True(t, envelope.Success, envelope.Message)

		var payload struct {
			Enabled bool                   `json:"enabled"`
			Current *CodingPlanCurrentView `json:"current"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		assert.False(t, payload.Enabled, "开关未打开不影响已购用户看到自己的订阅")
		require.NotNil(t, payload.Current)
		assert.Equal(t, active.Id, payload.Current.UserSubscriptionId)
		assert.Equal(t, plan.Id, payload.Current.PlanId)
		assert.Equal(t, "Pro", payload.Current.PlanTitle)
		assert.EqualValues(t, 120, payload.Current.AmountTotal, "读购买时快照，不读计划当前值 999")
		assert.EqualValues(t, 30, payload.Current.AmountUsed)
		assert.Equal(t, earlierEnd, payload.Current.EndTime)
		assert.Equal(t, []string{"/v1/messages", "/v1/responses"}, payload.Current.CodingProtocols)
		assert.Equal(t, []string{"claude-sonnet-*"}, payload.Current.CodingModelPrefixes)
		assert.EqualValues(t, 12, payload.Current.CodingWindow5hQuota)
		assert.EqualValues(t, 45, payload.Current.CodingWindowWeekQuota)
		assert.Equal(t, 4, payload.Current.CodingConcurrencyLimit)
		assert.Equal(t, 4, payload.Current.CodingTokenLimit)
		assert.Equal(t, 3, payload.Current.CodingTeamSeats)
		assert.Equal(t, 2, payload.Current.CodingSeatTokenLimit)
		assert.Equal(t, 1, payload.Current.CodingSeatConcurrencyLimit)
		assert.Equal(t, "v-snapshot", payload.Current.CodingVersion)
	})

	t.Run("ordinary subscription is not coding plan", func(t *testing.T) {
		request := httptest.NewRequest(http.MethodGet, "/coding-plan", nil)
		request.Header.Set("X-Test-User-Id", "7")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		envelope := decodeCodingPlanEnvelope(t, recorder)
		require.True(t, envelope.Success, envelope.Message)

		var payload struct {
			Enabled bool                   `json:"enabled"`
			Current *CodingPlanCurrentView `json:"current"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		assert.Nil(t, payload.Current)
	})
}

func codingPlanUserRequest(engine *gin.Engine, method, path string, userId int, body any) *httptest.ResponseRecorder {
	var reader *bytes.Reader
	if body == nil {
		reader = bytes.NewReader(nil)
	} else {
		encoded, _ := json.Marshal(body)
		reader = bytes.NewReader(encoded)
	}
	request := httptest.NewRequest(method, path, reader)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Test-User-Id", strconv.Itoa(userId))
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	return recorder
}

func createCodingTestSubscription(t *testing.T, userId int, tokenLimit int) model.UserSubscription {
	t.Helper()
	now := common.GetTimestamp()
	sub := model.UserSubscription{
		UserId:                 userId,
		PlanId:                 1,
		AmountTotal:            120,
		StartTime:              now - 60,
		EndTime:                now + 3600,
		Status:                 "active",
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages", "/v1/responses"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*", "codex*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       tokenLimit,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(&sub).Error)
	return sub
}

func TestUserCodingPlanTokensCreateListAndRedemption(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	sub := createCodingTestSubscription(t, 42, 2)

	// 创建：明文只在此响应里出现一次。
	recorder := codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/tokens", 42, map[string]any{
		"name": "Laptop",
	})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var created CodingPlanTokenView
	require.NoError(t, json.Unmarshal(envelope.Data, &created))
	assert.True(t, strings.HasPrefix(created.Plaintext, "sk-coding-"))
	assert.Equal(t, sub.Id, created.UserSubscriptionId)
	assert.Equal(t, "Laptop", created.Name)
	assert.Equal(t, model.CodingPlanTokenStatusActive, created.Status)
	assert.Equal(t, []string{"/v1/messages", "/v1/responses", "/v1/chat/completions"}, created.Protocols)
	assert.True(t, strings.HasPrefix(created.TokenPrefix, "sk-coding-"))
	assert.Less(t, len(created.TokenPrefix), len(created.Plaintext))
	assert.Greater(t, created.Id, 0)
	assert.NotContains(t, string(envelope.Data), "token_hash")

	// 收窄协议范围。
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/tokens", 42, map[string]any{
		"name":      "CI",
		"protocols": []string{"/v1/messages", " /v1/messages "},
	})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var narrowed CodingPlanTokenView
	require.NoError(t, json.Unmarshal(envelope.Data, &narrowed))
	assert.Equal(t, []string{"/v1/messages"}, narrowed.Protocols)

	// 列表：只给掩码前缀，不含明文与摘要。
	recorder = codingPlanUserRequest(engine, http.MethodGet, "/coding-plan/tokens", 42, nil)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	assert.NotContains(t, string(envelope.Data), "plaintext")
	assert.NotContains(t, string(envelope.Data), created.Plaintext)
	assert.NotContains(t, string(envelope.Data), "token_hash")
	var listed struct {
		Tokens []CodingPlanTokenView `json:"tokens"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &listed))
	require.Len(t, listed.Tokens, 2)
	assert.Equal(t, narrowed.Id, listed.Tokens[0].Id, "新的在前")

	// 上限：超过订阅快照的令牌数上限。
	recorder = codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/tokens", 42, map[string]any{"name": "Third"})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "token limit reached")

	// 另一个用户看不到、也改不了这个令牌。
	recorder = codingPlanUserRequest(engine, http.MethodGet, "/coding-plan/tokens", 7, nil)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success)
	require.NoError(t, json.Unmarshal(envelope.Data, &listed))
	assert.Empty(t, listed.Tokens)

	recorder = codingPlanUserRequest(engine, http.MethodPatch, "/coding-plan/tokens/"+codingPlanID(created.Id), 7, map[string]any{"name": "Stolen"})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Equal(t, "Coding Plan token not found", envelope.Message)
}

func TestUserCodingPlanTokenUpdateAndRevoke(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	sub := createCodingTestSubscription(t, 43, 4)

	recorder := codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/tokens", 43, map[string]any{
		"name": "Laptop", "protocols": []string{"/v1/messages"},
	})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var created CodingPlanTokenView
	require.NoError(t, json.Unmarshal(envelope.Data, &created))

	path := "/coding-plan/tokens/" + codingPlanID(created.Id)
	recorder = codingPlanUserRequest(engine, http.MethodPatch, path, 43, map[string]any{
		"name": "Workstation", "status": "suspended", "expires_at": common.GetTimestamp() + 7200,
	})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var updated CodingPlanTokenView
	require.NoError(t, json.Unmarshal(envelope.Data, &updated))
	assert.Equal(t, "Workstation", updated.Name)
	assert.Equal(t, model.CodingPlanTokenStatusSuspended, updated.Status)
	assert.NotEmpty(t, updated.ExpiresAt)
	assert.NotContains(t, string(envelope.Data), "plaintext")

	// 不能通过 PATCH 改成 revoked，必须走 revoke 接口。
	recorder = codingPlanUserRequest(engine, http.MethodPatch, path, 43, map[string]any{"status": "revoked"})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Unsupported Coding Plan token status")

	// 吊销：幂等，且吊销后不可更新。
	recorder = codingPlanUserRequest(engine, http.MethodPost, path+"/revoke", 43, nil)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var revoked CodingPlanTokenView
	require.NoError(t, json.Unmarshal(envelope.Data, &revoked))
	assert.Equal(t, model.CodingPlanTokenStatusRevoked, revoked.Status)
	assert.Greater(t, revoked.RevokedAt, int64(0))

	recorder = codingPlanUserRequest(engine, http.MethodPost, path+"/revoke", 43, nil)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var reRevoked CodingPlanTokenView
	require.NoError(t, json.Unmarshal(envelope.Data, &reRevoked))
	assert.Equal(t, revoked.RevokedAt, reRevoked.RevokedAt)

	recorder = codingPlanUserRequest(engine, http.MethodPatch, path, 43, map[string]any{"name": "Nope"})
	envelope = decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "has been revoked")

	// 订阅已过期后，仍可查看与吊销既有令牌（令牌管理不依赖订阅在途状态）。
	require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).
		Update("end_time", common.GetTimestamp()-10).Error)
	recorder = codingPlanUserRequest(engine, http.MethodPost, path+"/revoke", 43, nil)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
}

func TestUserCreateCodingPlanTokenWithoutSubscription(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)

	recorder := codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/tokens", 99, map[string]any{"name": "Laptop"})
	envelope := decodeCodingPlanEnvelope(t, recorder)
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "subscription not found")
}

func reloadCodingPlan(t *testing.T, id int) model.SubscriptionPlan {
	t.Helper()
	var plan model.SubscriptionPlan
	require.NoError(t, model.DB.Where("id = ?", id).First(&plan).Error)
	return plan
}

func codingPlanID(value int) string { return strconv.Itoa(value) }

func TestUserGetCodingPlanStatusIncludesLiveGateUsage(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	useCodingPlanIntegrationRedis(t)

	plan := &model.SubscriptionPlan{Title: "Pro", PriceAmount: 99, TotalAmount: 999, Enabled: true, CodingEnabled: true}
	require.NoError(t, model.DB.Create(plan).Error)
	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId: 42, PlanId: plan.Id, AmountTotal: 120, AmountUsed: 30,
		StartTime: now - 60, EndTime: now + 3600, Status: "active",
		CodingEnabled: true, CodingProtocols: model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes: model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota: 1000000, CodingWindowWeekQuota: 5000000,
		CodingConcurrencyLimit: 4, CodingTokenLimit: 4, CodingVersion: "v1",
	}
	require.NoError(t, model.DB.Create(sub).Error)

	// 按闸门真实语义写入占用：
	// 窗口 ZSET score = 分钟桶中心时间（活跃区间 score > now - window）；
	// 并发 ZSET score = 租约到期时间（活跃区间 score > now）。
	nowMs := time.Now().UnixMilli()
	id := strconv.Itoa(sub.Id)
	ctx := common.RDB.Context()
	require.NoError(t, common.RDB.ZAdd(ctx, "coding:v4:window:short:subscription:"+id,
		&redis.Z{Score: float64(nowMs/60000*60000 + 30000), Member: nowMs / 60000},
		&redis.Z{Score: float64((nowMs/60000-301)*60000 + 30000), Member: nowMs/60000 - 301},
	).Err())
	require.NoError(t, common.RDB.HSet(ctx, "coding:v4:window:short:quota:"+id,
		nowMs/60000, "300000:0", nowMs/60000-301, "900000:0").Err())
	require.NoError(t, common.RDB.ZAdd(ctx, "coding:v4:window:long:subscription:"+id,
		&redis.Z{Score: float64(nowMs/60000*60000 + 30000), Member: nowMs / 60000},
		&redis.Z{Score: float64((nowMs/60000-10081)*60000 + 30000), Member: nowMs/60000 - 10081},
	).Err())
	require.NoError(t, common.RDB.HSet(ctx, "coding:v4:window:long:quota:"+id,
		nowMs/60000, "400000:0", nowMs/60000-10081, "900000:0").Err())
	require.NoError(t, common.RDB.ZAdd(ctx, "concurrency:v2:subscription:"+id,
		&redis.Z{Score: float64(nowMs + 60000), Member: "req-live"},
		&redis.Z{Score: float64(nowMs - 60000), Member: "req-expired"},
	).Err())

	queryCurrent := func(t *testing.T) *CodingPlanCurrentView {
		t.Helper()
		request := httptest.NewRequest(http.MethodGet, "/coding-plan", nil)
		request.Header.Set("X-Test-User-Id", "42")
		recorder := httptest.NewRecorder()
		engine.ServeHTTP(recorder, request)
		envelope := decodeCodingPlanEnvelope(t, recorder)
		require.True(t, envelope.Success, envelope.Message)
		var payload struct {
			Enabled bool                   `json:"enabled"`
			Current *CodingPlanCurrentView `json:"current"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		require.NotNil(t, payload.Current)
		return payload.Current
	}

	t.Run("returns live window and concurrency usage", func(t *testing.T) {
		current := queryCurrent(t)
		assert.True(t, current.GateAvailable)
		assert.EqualValues(t, 300000, current.Window5hUsed, "只计 5h 窗口内活跃成员")
		assert.EqualValues(t, 400000, current.WindowWeekUsed, "只计周窗口内活跃成员")
		assert.Equal(t, 1, current.ConcurrencyActive, "过期并发租约不计入")
		assert.EqualValues(t, 30, current.AmountUsed)
		nowSec := nowMs/60000*60 + 30
		assert.Equal(t, nowSec+18000, current.Window5hReleaseAt)
		assert.Equal(t, nowSec+18000, current.Window5hResetAt)
		assert.Equal(t, nowSec+604800, current.WindowWeekReleaseAt)
		assert.Equal(t, nowSec+604800, current.WindowWeekResetAt)
	})

	t.Run("degrades to zero when Redis is unavailable", func(t *testing.T) {
		previous := common.RedisEnabled
		common.RedisEnabled = false
		t.Cleanup(func() { common.RedisEnabled = previous })

		current := queryCurrent(t)
		assert.False(t, current.GateAvailable)
		assert.Zero(t, current.RPMUsed)
		assert.EqualValues(t, 0, current.Window5hUsed)
		assert.EqualValues(t, 0, current.WindowWeekUsed)
		assert.Equal(t, 0, current.ConcurrencyActive)
		assert.Zero(t, current.Window5hReleaseAt)
		assert.Zero(t, current.Window5hResetAt)
		assert.Zero(t, current.WindowWeekReleaseAt)
		assert.Zero(t, current.WindowWeekResetAt)
		assert.EqualValues(t, 30, current.AmountUsed, "Redis 故障不影响快照字段")
	})
}

func TestUserGetCodingPlanStatusReturnsAllActiveSubscriptions(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	useCodingPlanIntegrationRedis(t)

	plan := &model.SubscriptionPlan{Title: "Pro", PriceAmount: 99, TotalAmount: 999, Enabled: true, CodingEnabled: true}
	require.NoError(t, model.DB.Create(plan).Error)
	now := common.GetTimestamp()
	buildSub := func(endTime int64) *model.UserSubscription {
		return &model.UserSubscription{
			UserId: 43, PlanId: plan.Id, AmountTotal: 120, AmountUsed: 30,
			StartTime: now - 60, EndTime: endTime, Status: "active",
			CodingEnabled: true, CodingProtocols: model.EncodeCodingStringList([]string{"/v1/messages"}),
			CodingModelPrefixes: model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
			CodingWindow5hQuota: 1000000, CodingWindowWeekQuota: 5000000,
			CodingConcurrencyLimit: 4, CodingTokenLimit: 4, CodingVersion: "v1",
		}
	}
	earliest := buildSub(now + 3600)
	later := buildSub(now + 7200)
	other := model.SubscriptionPlan{Title: "Other", Enabled: true, CodingEnabled: true}
	require.NoError(t, model.DB.Create(&other).Error)
	later.PlanId = other.Id
	expired := buildSub(now - 10)
	expired.Status = "active" // end_time 已过：即使 status 尚未被后台任务改掉也不算生效
	for _, sub := range []*model.UserSubscription{later, earliest, expired} {
		require.NoError(t, model.DB.Create(sub).Error)
	}

	nowMs := time.Now().UnixMilli()
	ctx := common.RDB.Context()
	for _, item := range []struct {
		sub    *model.UserSubscription
		quota  int64
		member string
	}{
		{sub: earliest, quota: 111, member: "req-early"},
		{sub: later, quota: 222, member: "req-late"},
	} {
		id := strconv.Itoa(item.sub.Id)
		require.NoError(t, common.RDB.ZAdd(ctx, "coding:v4:window:short:subscription:"+id, &redis.Z{Score: float64(nowMs/60000*60000 + 30000), Member: nowMs / 60000}).Err())
		require.NoError(t, common.RDB.HSet(ctx, "coding:v4:window:short:quota:"+id, nowMs/60000, strconv.FormatInt(item.quota, 10)+":0").Err())
		require.NoError(t, common.RDB.ZAdd(ctx, "coding:v4:window:long:subscription:"+id, &redis.Z{Score: float64(nowMs/60000*60000 + 30000), Member: nowMs / 60000}).Err())
		require.NoError(t, common.RDB.HSet(ctx, "coding:v4:window:long:quota:"+id, nowMs/60000, strconv.FormatInt(item.quota, 10)+":0").Err())
		require.NoError(t, common.RDB.ZAdd(ctx, "concurrency:v2:subscription:"+id, &redis.Z{Score: float64(nowMs + 60000), Member: item.member}).Err())
	}

	const hook = "count_plan_titles"
	reads := 0
	require.NoError(t, model.DB.Callback().Query().Before("gorm:query").Register(hook, func(tx *gorm.DB) {
		if tx.Statement.Table == "subscription_plans" {
			reads++
		}
	}))
	request := httptest.NewRequest(http.MethodGet, "/coding-plan", nil)
	request.Header.Set("X-Test-User-Id", "43")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	require.NoError(t, model.DB.Callback().Query().Remove(hook))
	assert.Equal(t, 1, reads)
	envelope := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	var payload struct {
		Enabled       bool                    `json:"enabled"`
		Current       *CodingPlanCurrentView  `json:"current"`
		Subscriptions []CodingPlanCurrentView `json:"subscriptions"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &payload))
	require.NotNil(t, payload.Current)
	require.Len(t, payload.Subscriptions, 2, "只返回两条生效中的 Coding 订阅")
	assert.Equal(t, earliest.Id, payload.Subscriptions[0].UserSubscriptionId, "按 end_time asc 排序")
	assert.Equal(t, later.Id, payload.Subscriptions[1].UserSubscriptionId)
	assert.Equal(t, earliest.Id, payload.Current.UserSubscriptionId, "current 保留最早到期的一条")
	assert.EqualValues(t, 111, payload.Subscriptions[0].Window5hUsed)
	assert.EqualValues(t, 222, payload.Subscriptions[1].Window5hUsed)
	assert.EqualValues(t, 111, payload.Subscriptions[0].WindowWeekUsed)
	assert.EqualValues(t, 222, payload.Subscriptions[1].WindowWeekUsed)
	assert.Equal(t, 1, payload.Subscriptions[0].ConcurrencyActive)
	assert.Equal(t, 1, payload.Subscriptions[1].ConcurrencyActive)

	assert.True(t, payload.Subscriptions[0].GateAvailable)
	assert.True(t, payload.Subscriptions[1].GateAvailable)
	assert.Equal(t, "Pro", payload.Subscriptions[0].PlanTitle)
	assert.Equal(t, "Other", payload.Subscriptions[1].PlanTitle)
	require.NoError(t, common.RDB.Set(ctx, "concurrency:v2:subscription:"+strconv.Itoa(earliest.Id), "wrong-type", time.Minute).Err())
	envelope = decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodGet, "/coding-plan", 43, nil))
	require.True(t, envelope.Success)
	require.NoError(t, common.Unmarshal(envelope.Data, &payload))
	require.Len(t, payload.Subscriptions, 2)
	assert.False(t, payload.Current.GateAvailable)
	assert.Zero(t, payload.Subscriptions[0].Window5hUsed)
	assert.True(t, payload.Subscriptions[1].GateAvailable)
	assert.EqualValues(t, 222, payload.Subscriptions[1].Window5hUsed)

	// 无订阅用户：subscriptions 必须是空数组 []，current 为 null。
	request = httptest.NewRequest(http.MethodGet, "/coding-plan", nil)
	request.Header.Set("X-Test-User-Id", "44")
	recorder = httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	envelope = decodeCodingPlanEnvelope(t, recorder)
	require.True(t, envelope.Success, envelope.Message)
	assert.Contains(t, string(envelope.Data), `"subscriptions":[]`)
	assert.Contains(t, string(envelope.Data), `"current":null`)
}

func TestAdminUpdateCodingPlanDurationFields(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(plan).Error)
	path := "/plans/" + codingPlanID(plan.Id)

	body := validCodingPlanBody()
	body["duration_unit"] = "day"
	body["duration_value"] = 7
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
	require.True(t, envelope.Success, envelope.Message)
	var saved CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &saved))
	assert.Equal(t, "day", saved.DurationUnit)
	assert.Equal(t, 7, saved.DurationValue)
	stored := reloadCodingPlan(t, plan.Id)
	assert.Equal(t, model.SubscriptionDurationDay, stored.DurationUnit)
	assert.Equal(t, 7, stored.DurationValue)

	// 公开视图按计划时长返回，供购买弹窗显示有效期。
	require.NoError(t, model.SetCodingPlanEnabled(true))
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var catalog struct {
		Plans []CodingPlanPublicView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
	require.Len(t, catalog.Plans, 1)
	assert.Equal(t, "day", catalog.Plans[0].DurationUnit)
	assert.Equal(t, 7, catalog.Plans[0].DurationValue)

	// 自定义秒数时长。
	body = validCodingPlanBody()
	body["duration_unit"] = "custom"
	body["custom_seconds"] = 7200
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &saved))
	assert.Equal(t, "custom", saved.DurationUnit)
	assert.EqualValues(t, 7200, saved.CustomSeconds)

	// 非法单位与零时长被拒绝且不覆盖原值。
	body = validCodingPlanBody()
	body["duration_unit"] = "week"
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Invalid subscription duration unit")

	body = validCodingPlanBody()
	body["duration_unit"] = "day"
	body["duration_value"] = 0
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
	assert.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "Subscription duration must be greater than 0")
	stored = reloadCodingPlan(t, plan.Id)
	assert.Equal(t, model.SubscriptionDurationCustom, stored.DurationUnit)
	assert.EqualValues(t, 7200, stored.CustomSeconds)

	// 省略时长字段时保持库中原值。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, validCodingPlanBody()))
	require.True(t, envelope.Success, envelope.Message)
	stored = reloadCodingPlan(t, plan.Id)
	assert.Equal(t, model.SubscriptionDurationCustom, stored.DurationUnit)
	assert.EqualValues(t, 7200, stored.CustomSeconds)
}

func TestAdminUpdateCodingPlanWindowAndResetFields(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	plan := &model.SubscriptionPlan{
		Title:                  "Pro",
		PriceAmount:            99,
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(plan).Error)

	body := validCodingPlanBody()
	body["coding_window_short_seconds"] = 3600
	body["coding_window_long_seconds"] = 86400
	body["coding_reset_limit"] = 2
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(plan.Id), body))
	require.True(t, envelope.Success, envelope.Message)
	var saved CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &saved))
	assert.EqualValues(t, 3600, saved.CodingWindowShortSeconds)
	assert.EqualValues(t, 86400, saved.CodingWindowLongSeconds)
	assert.Equal(t, 2, saved.CodingResetLimit)

	stored := reloadCodingPlan(t, plan.Id)
	assert.EqualValues(t, 3600, stored.CodingWindowShortSeconds)
	assert.EqualValues(t, 86400, stored.CodingWindowLongSeconds)
	assert.Equal(t, 2, stored.CodingResetLimit)

	// 省略窗口字段时保持库中自定义值，不被重置成默认 5h/7d。
	body = validCodingPlanBody()
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(plan.Id), body))
	require.True(t, envelope.Success, envelope.Message)
	stored = reloadCodingPlan(t, plan.Id)
	assert.EqualValues(t, 3600, stored.CodingWindowShortSeconds)
	assert.EqualValues(t, 86400, stored.CodingWindowLongSeconds)
	assert.Equal(t, 2, stored.CodingResetLimit)

	// 公开视图与用户状态视图带出窗口时长与重置次数快照。
	require.NoError(t, model.SetCodingPlanEnabled(true))
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, envelope.Success)
	var catalog struct {
		Plans []CodingPlanPublicView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
	require.Len(t, catalog.Plans, 1)
	assert.EqualValues(t, 3600, catalog.Plans[0].CodingWindowShortSeconds)
	assert.EqualValues(t, 86400, catalog.Plans[0].CodingWindowLongSeconds)
	assert.Equal(t, 2, catalog.Plans[0].CodingResetLimit)

	// 历史未配置窗口的计划（全 0）在视图里展示默认 5h / 7d，保存时落默认值。
	legacyPlan := &model.SubscriptionPlan{
		Title:                  "LegacyPro",
		PriceAmount:            99,
		DurationUnit:           model.SubscriptionDurationMonth,
		DurationValue:          1,
		TotalAmount:            120,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    12,
		CodingWindowWeekQuota:  45,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(legacyPlan).Error)
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, envelope.Success)
	var adminList struct {
		Plans []CodingPlanAdminView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &adminList))
	var legacyView *CodingPlanAdminView
	for i := range adminList.Plans {
		if adminList.Plans[i].Id == legacyPlan.Id {
			legacyView = &adminList.Plans[i]
		}
	}
	require.NotNil(t, legacyView)
	assert.EqualValues(t, 5*60*60, legacyView.CodingWindowShortSeconds)
	assert.EqualValues(t, 7*24*60*60, legacyView.CodingWindowLongSeconds)
}

func TestUserResetCodingPlanSubscriptionAndAdminGrant(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	useCodingPlanIntegrationRedis(t)
	require.NoError(t, model.SetCodingPlanEnabled(true))

	plan := &model.SubscriptionPlan{Title: "Pro", PriceAmount: 99, TotalAmount: 120, Enabled: true, CodingEnabled: true}
	require.NoError(t, model.DB.Create(plan).Error)
	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:                 42,
		PlanId:                 plan.Id,
		AmountTotal:            120,
		AmountUsed:             10,
		StartTime:              now - 60,
		EndTime:                now + 3600,
		Status:                 "active",
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"claude-sonnet-*"}),
		CodingWindow5hQuota:    1000,
		CodingWindowWeekQuota:  5000,
		CodingConcurrencyLimit: 4,
		CodingTokenLimit:       4,
		CodingVersion:          "v1",
		CodingResetTotal:       1,
	}
	require.NoError(t, model.DB.Create(sub).Error)

	// 预置两个窗口的 Redis 占用。
	ctx := context.Background()
	id := strconv.Itoa(sub.Id)
	nowMs := time.Now().UnixMilli()
	require.NoError(t, common.RDB.ZAdd(ctx, "coding:v4:window:short:subscription:"+id, &redis.Z{Score: float64(nowMs/60000*60000 + 30000), Member: nowMs / 60000}).Err())
	require.NoError(t, common.RDB.HSet(ctx, "coding:v4:window:short:quota:"+id, nowMs/60000, "300:0").Err())
	require.NoError(t, common.RDB.ZAdd(ctx, "coding:v4:window:long:subscription:"+id, &redis.Z{Score: float64(nowMs/60000*60000 + 30000), Member: nowMs / 60000}).Err())
	require.NoError(t, common.RDB.HSet(ctx, "coding:v4:window:long:quota:"+id, nowMs/60000, "300:0").Err())

	// 订单状态接口看到重置次数与自定义/默认窗口时长。
	statusEnvelope := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodGet, "/coding-plan", sub.UserId, nil))
	require.True(t, statusEnvelope.Success, statusEnvelope.Message)
	var status struct {
		DisplayName   string                  `json:"display_name"`
		Subscriptions []CodingPlanCurrentView `json:"subscriptions"`
	}
	require.NoError(t, json.Unmarshal(statusEnvelope.Data, &status))
	assert.Equal(t, "Token Plan", status.DisplayName)
	require.Len(t, status.Subscriptions, 1)
	assert.Equal(t, 1, status.Subscriptions[0].ResetTotal)
	assert.Equal(t, 0, status.Subscriptions[0].ResetUsed)
	assert.Equal(t, 1, status.Subscriptions[0].ResetRemaining)
	assert.EqualValues(t, 5*60*60, status.Subscriptions[0].CodingWindowShortSeconds)
	assert.EqualValues(t, 7*24*60*60, status.Subscriptions[0].CodingWindowLongSeconds)

	// 用户消耗 1 次重置。
	resetEnvelope := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/subscriptions/"+id+"/reset", sub.UserId, nil))
	require.True(t, resetEnvelope.Success, resetEnvelope.Message)
	var view CodingPlanCurrentView
	require.NoError(t, json.Unmarshal(resetEnvelope.Data, &view))
	assert.Equal(t, 1, view.ResetUsed)
	assert.Zero(t, view.ResetRemaining)
	assert.Positive(t, view.LastResetAt)
	assert.Zero(t, view.Window5hUsed)
	assert.Zero(t, view.WindowWeekUsed)
	shortCount, err := common.RDB.ZCard(ctx, "coding:v4:window:short:subscription:"+id).Result()
	require.NoError(t, err)
	assert.Zero(t, shortCount)

	var stored model.UserSubscription
	require.NoError(t, model.DB.First(&stored, sub.Id).Error)
	assert.EqualValues(t, 10, stored.AmountUsed, "重置不改月额度")

	// 没有次数后再次重置返回稳定错误码。
	denied := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/subscriptions/"+id+"/reset", sub.UserId, nil))
	assert.False(t, denied.Success)
	assert.Equal(t, "No Coding Plan reset credits available", denied.Message)
	assert.Equal(t, "coding_reset_unavailable", denied.Code)

	// 他人不能重置。
	otherEnvelope := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/subscriptions/"+id+"/reset", 99, nil))
	assert.False(t, otherEnvelope.Success)
	assert.Equal(t, "coding_subscription_missing", otherEnvelope.Code)

	// 管理端赠送 2 次重置。
	grantEnvelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscriptions/"+id+"/resets", map[string]any{"count": 2}))
	require.True(t, grantEnvelope.Success, grantEnvelope.Message)
	var grant struct {
		UserSubscriptionId int `json:"user_subscription_id"`
		ResetTotal         int `json:"reset_total"`
		ResetUsed          int `json:"reset_used"`
		ResetRemaining     int `json:"reset_remaining"`
	}
	require.NoError(t, json.Unmarshal(grantEnvelope.Data, &grant))
	assert.Equal(t, sub.Id, grant.UserSubscriptionId)
	assert.Equal(t, 3, grant.ResetTotal)
	assert.Equal(t, 1, grant.ResetUsed)
	assert.Equal(t, 2, grant.ResetRemaining)

	// 赠送后可再次重置。
	resetAgain := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/coding-plan/subscriptions/"+id+"/reset", sub.UserId, nil))
	require.True(t, resetAgain.Success, resetAgain.Message)

	// 参数与目标校验。
	badCount := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscriptions/"+id+"/resets", map[string]any{"count": 0}))
	assert.False(t, badCount.Success)
	tooMany := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscriptions/"+id+"/resets", map[string]any{"count": 101}))
	assert.False(t, tooMany.Success)
	assert.Contains(t, tooMany.Message, "Reset count must be between 1 and 100")
	missing := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/subscriptions/99999/resets", map[string]any{"count": 1}))
	assert.False(t, missing.Success)
	assert.Equal(t, "coding_subscription_missing", missing.Code)
}

func TestCodingPlanAdminOperations(t *testing.T) {
	for _, d := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(d.kind, func(t *testing.T) {
			dsn := os.Getenv(d.env)
			if d.env != "" && dsn == "" {
				t.Skip(d.env + " is not configured")
			}
			engine := setupCodingPlanAdminAPIWithDialect(t, d.kind, dsn)
			require.NoError(t, model.DB.AutoMigrate(&model.SubscriptionOrder{}))
			testCodingPlanPartialUpdate(t, engine)
			testCodingPlanDeletion(t, engine)
			testCodingPlanReadiness(t, engine)
		})
	}
}

func testCodingPlanPartialUpdate(t *testing.T, engine *gin.Engine) {
	t.Helper()
	plan := model.SubscriptionPlan{Title: "Draft"}
	require.NoError(t, model.DB.Create(&plan).Error)
	path := "/plans/" + strconv.Itoa(plan.Id)
	put := func(body gin.H) codingPlanEnvelope {
		return decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, path, body))
	}
	body := validCodingPlanBody()
	for key, value := range (gin.H{"enabled": true, "subtitle": "Team", "sort_order": 7, "allow_balance_pay": false, "max_purchase_per_user": 3, "stripe_price_id": "price", "creem_product_id": "product", "waffo_pancake_product_id": "pancake", "duration_unit": "month", "duration_value": 2, "coding_window_short_seconds": 3600, "coding_window_long_seconds": 86400, "coding_reset_limit": 2}) {
		body[key] = value
	}
	result := put(body)
	require.True(t, result.Success, result.Message)
	want := reloadCodingPlan(t, plan.Id)
	require.True(t, want.Enabled && want.CodingEnabled)
	for _, bad := range []gin.H{{"title": "  "}, {"price_amount": 0}} {
		result = put(bad)
		require.False(t, result.Success)
		if bad["title"] != nil {
			assert.Equal(t, "Subscription plan title cannot be empty", result.Message)
		}
		assert.Equal(t, want, reloadCodingPlan(t, plan.Id))
	}
	check := func(patch gin.H) {
		t.Helper()
		response := put(patch)
		require.True(t, response.Success, response.Message)
		got := reloadCodingPlan(t, plan.Id)
		assert.NotEqual(t, want.CodingVersion, got.CodingVersion)
		want.CodingVersion, want.UpdatedAt = got.CodingVersion, got.UpdatedAt
		require.Equal(t, want, got)
		var view CodingPlanAdminView
		require.NoError(t, common.Unmarshal(response.Data, &view))
		assert.Equal(t, codingPlanAdminView(got), view)
	}
	result = put(gin.H{"price_amount": 0.0000001})
	require.False(t, result.Success)
	assert.Equal(t, "Coding Plan price must be greater than 0", result.Message)
	assert.Equal(t, want, reloadCodingPlan(t, plan.Id))
	want.PriceAmount = 0.000001
	check(gin.H{"price_amount": 0.000001})
	want.PriceAmount = 129
	check(gin.H{"price_amount": 129})
	want.Subtitle = ""
	check(gin.H{"subtitle": ""})
	want.CodingModelPrefixes = model.EncodeCodingStringList([]string{"qwen3*"})
	check(gin.H{"coding_model_prefixes": []string{"qwen3*"}})
	want.Enabled = false
	check(gin.H{"enabled": false})
	want.Enabled = true
	check(gin.H{"enabled": true, "coding_enabled": nil, "stripe_price_id": nil})
	want.SortOrder = 0
	want.StripePriceId = ""
	check(gin.H{"sort_order": 0, "stripe_price_id": ""})
	want.Enabled, want.CodingEnabled = false, false
	want.AllowWalletOverflow = common.GetPointer(true)
	check(gin.H{"coding_enabled": false})

	want.CodingWindowShortSeconds, want.CodingWindowLongSeconds = 86400, 3600
	check(gin.H{"coding_window_short_seconds": 86400, "coding_window_long_seconds": 3600})
	result = put(validCodingPlanBody())
	require.False(t, result.Success)
	assert.Contains(t, result.Message, "shorter than long window")
	require.Equal(t, want, reloadCodingPlan(t, plan.Id))
	want.CodingWindowLongSeconds = 172800
	check(gin.H{"coding_window_long_seconds": 172800})
}

func testCodingPlanDeletion(t *testing.T, engine *gin.Engine) {
	t.Helper()
	remove := func(id string) codingPlanEnvelope {
		return decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodDelete, "/plans/"+id, nil))
	}
	for id, message := range map[string]string{"bad": "Invalid ID", "0": "Invalid ID", "99999": "Subscription plan not found"} {
		result := remove(id)
		assert.False(t, result.Success)
		assert.Equal(t, message, result.Message)
	}
	for _, kind := range []string{"draft", "active", "expired", "failed-order", "expired-order"} {
		plan := model.SubscriptionPlan{Title: kind}
		require.NoError(t, model.DB.Create(&plan).Error)
		id := strconv.Itoa(plan.Id)
		switch kind {
		case "active", "expired":
			require.NoError(t, model.DB.Create(&model.UserSubscription{PlanId: plan.Id, UserId: 1, Status: kind}).Error)
		case "failed-order", "expired-order":
			require.NoError(t, model.DB.Create(&model.SubscriptionOrder{PlanId: plan.Id, TradeNo: kind, Status: strings.TrimSuffix(kind, "-order")}).Error)
		}
		result := remove(id)
		if kind == "draft" {
			require.True(t, result.Success, result.Message)
			assert.JSONEq(t, `{"id":`+id+`}`, string(result.Data))
			var count int64
			require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", plan.Id).Count(&count).Error)
			assert.Zero(t, count)
			continue
		}
		assert.False(t, result.Success)
		assert.Equal(t, "Subscription plan has subscriptions or orders and cannot be deleted", result.Message)
		assert.Equal(t, kind, reloadCodingPlan(t, plan.Id).Title)
	}
}

func testCodingPlanReadiness(t *testing.T, engine *gin.Engine) {
	t.Helper()
	oldRatio := ratio_setting.GroupRatio2JSONString()
	enabled, rdb := common.RedisEnabled, common.RDB
	client := redis.NewClient(&redis.Options{})
	t.Cleanup(func() {
		common.RedisEnabled, common.RDB = enabled, rdb
		assert.NoError(t, client.Close())
		assert.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(oldRatio))
	})
	common.RedisEnabled, common.RDB = true, nil
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString("{}"))
	get := func() string {
		response := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/readiness", nil))
		require.True(t, response.Success, response.Message)
		return string(response.Data)
	}
	assert.JSONEq(t, `{"ready":false,"issues":["coding_plan_disabled","redis_disabled","group_ratio_missing","no_on_sale_plans","no_coding_channels"],"checks":{"payment_compliance_confirmed":true,"coding_plan_enabled":false,"redis_ready":false,"group_ratio_coding":false,"on_sale_plans":0,"coding_channels":0}}`, get())
	operation_setting.GetPaymentSetting().ComplianceConfirmed = false
	assert.Contains(t, get(), `"issues":["payment_compliance_unconfirmed","coding_plan_disabled"`)
	operation_setting.GetPaymentSetting().ComplianceConfirmed = true
	require.NoError(t, model.DB.Create(&model.SubscriptionPlan{Title: "Live", Enabled: true, CodingEnabled: true}).Error)
	for _, ch := range []model.Channel{
		{Group: "default,coding", Status: 1},
		{Group: "coding,coding", Status: 1},
		{Group: "default, coding", Status: 1},
		{Group: "coding ", Status: 1},
		{Group: "coding2", Status: 1},
		{Group: "coding", Status: 2},
	} {
		require.NoError(t, model.DB.Create(&ch).Error)
	}
	require.NoError(t, model.SetCodingPlanEnabled(true))
	require.NoError(t, ratio_setting.UpdateGroupRatioByJSONString(`{"coding":1}`))
	common.RDB = client
	assert.JSONEq(t, `{"ready":true,"issues":[],"checks":{"payment_compliance_confirmed":true,"coding_plan_enabled":true,"redis_ready":true,"group_ratio_coding":true,"on_sale_plans":1,"coding_channels":2}}`, get())
}

func TestCodingPlanModelsForPrefixes(t *testing.T) {
	catalog := []string{"claude-sonnet-4-5", "glm-5-4", "gpt-4o", "qwen3.8-max", "qwen3.8-max-agent"}
	assert.Equal(t, []string{"glm-5-4"}, codingPlanModelsForPrefixes([]string{"glm-5-4"}, catalog), "精确名仅命中同名模型")
	assert.Equal(t, []string{"qwen3.8-max", "qwen3.8-max-agent"}, codingPlanModelsForPrefixes([]string{"QWEN3*"}, catalog), "通配按规范化前缀匹配并保持目录顺序")
	assert.Equal(t, []string{"glm-5-4", "qwen3.8-max", "qwen3.8-max-agent"}, codingPlanModelsForPrefixes([]string{"qwen4*", "glm-5*", "qwen3*"}, catalog), "多个前缀按模型聚合")
	assert.Equal(t, []string{}, codingPlanModelsForPrefixes([]string{"missing*"}, catalog), "无命中时返回空数组而非 null")
	assert.Equal(t, []string{}, codingPlanModelsForPrefixes(nil, catalog))
}

func TestCodingPlanViewsResolveModelNames(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	channel := &model.Channel{Name: "coding-models", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "coding"}
	require.NoError(t, model.DB.Create(channel).Error)
	for _, name := range []string{"qwen3.8-max", "glm-5-4", "gpt-4o"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: name, ChannelId: channel.Id, Enabled: true}).Error)
	}
	// 其他分组的模型即便命中前缀也不可路由，不得出现在套餐模型列表里。
	openai := &model.Channel{Name: "default-only", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(openai).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "glm-5-9", ChannelId: openai.Id, Enabled: true}).Error)
	plan := &model.SubscriptionPlan{
		Title:                  "Lite",
		PriceAmount:            39,
		TotalAmount:            1000,
		Enabled:                true,
		CodingEnabled:          true,
		CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
		CodingModelPrefixes:    model.EncodeCodingStringList([]string{"qwen3*", "glm-5-4"}),
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  200,
		CodingConcurrencyLimit: 1,
		CodingTokenLimit:       1,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(plan).Error)
	want := []string{"qwen3.8-max", "glm-5-4"}

	admin := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
	require.True(t, admin.Success, admin.Message)
	var adminPayload struct {
		Plans []CodingPlanAdminView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(admin.Data, &adminPayload))
	require.Len(t, adminPayload.Plans, 1)
	assert.Equal(t, want, adminPayload.Plans[0].CodingModels)

	require.NoError(t, model.SetCodingPlanEnabled(true))
	t.Cleanup(func() { _ = model.SetCodingPlanEnabled(false) })
	catalog := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, catalog.Success, catalog.Message)
	var catalogPayload struct {
		Plans []CodingPlanPublicView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(catalog.Data, &catalogPayload))
	require.Len(t, catalogPayload.Plans, 1)
	assert.Equal(t, want, catalogPayload.Plans[0].CodingModels)

	now := common.GetTimestamp()
	sub := &model.UserSubscription{
		UserId:                 7,
		PlanId:                 plan.Id,
		AmountTotal:            1000,
		StartTime:              now - 60,
		EndTime:                now + 3600,
		Status:                 "active",
		CodingEnabled:          true,
		CodingProtocols:        plan.CodingProtocols,
		CodingModelPrefixes:    plan.CodingModelPrefixes,
		CodingWindow5hQuota:    100,
		CodingWindowWeekQuota:  200,
		CodingConcurrencyLimit: 1,
		CodingTokenLimit:       1,
		CodingVersion:          "v1",
	}
	require.NoError(t, model.DB.Create(sub).Error)
	request := httptest.NewRequest(http.MethodGet, "/coding-plan", nil)
	request.Header.Set("X-Test-User-Id", "7")
	recorder := httptest.NewRecorder()
	engine.ServeHTTP(recorder, request)
	status := decodeCodingPlanEnvelope(t, recorder)
	require.True(t, status.Success, status.Message)
	var statusPayload struct {
		Current *CodingPlanCurrentView `json:"current"`
	}
	require.NoError(t, json.Unmarshal(status.Data, &statusPayload))
	require.NotNil(t, statusPayload.Current)
	assert.Equal(t, want, statusPayload.Current.CodingModels, "当前订阅按购买快照前缀解析展示模型")
}

func TestAdminUpdateCodingPlanVersion(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{{"sqlite", ""}, {"mysql", "TEST_MYSQL_DSN"}, {"postgres", "TEST_POSTGRES_DSN"}} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := os.Getenv(dialect.env)
			if dialect.env != "" && dsn == "" {
				t.Skip(dialect.env + " is not configured")
			}
			engine := setupCodingPlanAdminAPIWithDialect(t, dialect.kind, dsn)
			plan := model.SubscriptionPlan{Title: "Original", CodingVersion: "v-original"}
			require.NoError(t, model.DB.Create(&plan).Error)
			path := "/plans/" + codingPlanID(plan.Id)

			recorder := codingPlanRequest(engine, http.MethodPut, path, gin.H{"title": "Current", "coding_version": plan.CodingVersion})
			envelope := decodeCodingPlanEnvelope(t, recorder)
			require.True(t, envelope.Success, envelope.Message)
			var view CodingPlanAdminView
			require.NoError(t, common.Unmarshal(envelope.Data, &view))
			assert.NotEmpty(t, view.CodingVersion)
			assert.NotEqual(t, plan.CodingVersion, view.CodingVersion)
			current := reloadCodingPlan(t, plan.Id)
			assert.Equal(t, "Current", current.Title)
			assert.Equal(t, view.CodingVersion, current.CodingVersion)

			recorder = codingPlanRequest(engine, http.MethodPut, path, gin.H{"title": "Stale", "coding_version": plan.CodingVersion})
			assert.Equal(t, http.StatusOK, recorder.Code)
			envelope = decodeCodingPlanEnvelope(t, recorder)
			assert.False(t, envelope.Success)
			assert.Equal(t, "coding_plan_version_conflict", envelope.Code)
			assert.Equal(t, current, reloadCodingPlan(t, plan.Id))

			for _, version := range []string{"", "  "} {
				recorder = codingPlanRequest(engine, http.MethodPut, path, gin.H{"title": "Blank", "coding_version": version})
				assert.Equal(t, http.StatusOK, recorder.Code)
				envelope = decodeCodingPlanEnvelope(t, recorder)
				assert.False(t, envelope.Success)
				assert.Equal(t, "coding_plan_version_conflict", envelope.Code)
				assert.Equal(t, current, reloadCodingPlan(t, plan.Id))
			}

			legacy := model.SubscriptionPlan{Title: "Legacy"}
			require.NoError(t, model.DB.Create(&legacy).Error)
			legacyPath := "/plans/" + codingPlanID(legacy.Id)
			recorder = codingPlanRequest(engine, http.MethodPut, legacyPath, gin.H{"title": "Updated legacy", "coding_version": ""})
			envelope = decodeCodingPlanEnvelope(t, recorder)
			require.True(t, envelope.Success, envelope.Message)
			updatedLegacy := reloadCodingPlan(t, legacy.Id)
			assert.Equal(t, "Updated legacy", updatedLegacy.Title)
			assert.NotEmpty(t, updatedLegacy.CodingVersion)

			for _, body := range []gin.H{
				{"title": "Omitted"},
				{"title": "Null", "coding_version": nil},
			} {
				envelope = decodeCodingPlanEnvelope(t, codingPlanRequestRaw(engine, http.MethodPut, path, body))
				assert.False(t, envelope.Success, "缺少版本号的保存必须拒绝")
				assert.Equal(t, "coding_plan_version_conflict", envelope.Code)
				assert.Equal(t, current, reloadCodingPlan(t, plan.Id), "省略或 null 版本号不得写回")
			}
		})
	}
}

func TestCodingPlanCommonModels(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.Channel{}, &model.Ability{}))
	engine.GET("/public-plans", UserListPublicCodingPlans)

	vendor := &model.Vendor{Name: "Alibaba", Icon: "Qwen.Color"}
	require.NoError(t, model.DB.Create(vendor).Error)
	require.NoError(t, model.DB.Create(&model.Model{
		ModelName:   "qwen4-max",
		Description: "新一代旗舰模型",
		Icon:        "Qwen.Color",
		VendorID:    vendor.Id,
		Status:      1,
		Kind:        "model",
	}).Error)

	channel := &model.Channel{Name: "coding-pool", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "coding"}
	require.NoError(t, model.DB.Create(channel).Error)
	for _, name := range []string{"qwen4-max", "qwen3.8-max", "gpt-5-codex", "glm-5-4"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: name, ChannelId: channel.Id, Enabled: true}).Error)
	}
	// 非 coding 分组的模型不进目录。
	other := &model.Channel{Name: "default-pool", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "default"}
	require.NoError(t, model.DB.Create(other).Error)
	require.NoError(t, model.DB.Create(&model.Ability{Group: "default", Model: "glm-5-9", ChannelId: other.Id, Enabled: true}).Error)

	readAdmin := func() (string, []string, []string, []CodingPlanAdminView) {
		t.Helper()
		envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/plans", nil))
		require.True(t, envelope.Success, envelope.Message)
		var payload struct {
			CommonModelPrefixes []string              `json:"common_model_prefixes"`
			CommonModels        []string              `json:"common_models"`
			ModelOptions        []string              `json:"model_options"`
			Plans               []CodingPlanAdminView `json:"plans"`
		}
		require.NoError(t, json.Unmarshal(envelope.Data, &payload))
		return strings.Join(payload.CommonModelPrefixes, "|"), payload.CommonModels, payload.ModelOptions, payload.Plans
	}

	common, commonModels, modelOptions, _ := readAdmin()
	assert.Empty(t, common)
	assert.Empty(t, commonModels)
	assert.Equal(t, []string{"qwen4-max", "qwen3.8-max", "gpt-5-codex", "glm-5-4"}, modelOptions, "目录只含 coding 分组启用模型并按版本从新到旧")

	// 非法前缀被拒，不覆盖已保存值。
	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"common_model_prefixes": []string{"*"},
	}))
	require.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, `model prefix "*"`)

	// 保存通用模型：所有套餐默认包含。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"common_model_prefixes": []string{"glm-5*", "qwen4*"},
	}))
	require.True(t, envelope.Success, envelope.Message)
	var settings struct {
		CommonModelPrefixes []string `json:"common_model_prefixes"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &settings))
	assert.Equal(t, []string{"glm-5*", "qwen4*"}, settings.CommonModelPrefixes)

	common, commonModels, _, _ = readAdmin()
	assert.Equal(t, "glm-5*|qwen4*", common)
	assert.Equal(t, []string{"qwen4-max", "glm-5-4"}, commonModels)

	// 新建套餐：只配置额外模型前缀，生效模型 = 通用 ∪ 额外，落库仍只存额外前缀。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": "Lite"}))
	require.True(t, envelope.Success, envelope.Message)
	var created CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &created))
	planPath := "/plans/" + strconv.Itoa(created.Id)
	body := validCodingPlanBody()
	body["title"] = "Lite"
	body["enabled"] = true
	body["coding_model_prefixes"] = []string{"gpt-5-codex"}
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, planPath, body))
	require.True(t, envelope.Success, envelope.Message)
	var view CodingPlanAdminView
	require.NoError(t, json.Unmarshal(envelope.Data, &view))
	assert.Equal(t, []string{"gpt-5-codex"}, view.CodingModelPrefixes, "计划列只存额外前缀")
	assert.Equal(t, []string{"qwen4-max", "gpt-5-codex", "glm-5-4"}, view.CodingModels, "管理视图展示生效模型")
	assert.Equal(t, []string{"gpt-5-codex"}, view.CodingExtraModels)
	// 再存一次且不传前缀：通用模型仍在，额外前缀保持不变。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, planPath, map[string]any{"subtitle": "lite"}))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &view))
	assert.Equal(t, []string{"gpt-5-codex"}, view.CodingModelPrefixes)
	assert.Equal(t, []string{"qwen4-max", "gpt-5-codex", "glm-5-4"}, view.CodingModels)

	// 显式清空额外前缀：通用模型仍在，保存通过。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, planPath, map[string]any{"coding_model_prefixes": []string{}}))
	require.True(t, envelope.Success, envelope.Message)
	require.NoError(t, json.Unmarshal(envelope.Data, &view))
	assert.Empty(t, view.CodingModelPrefixes)
	assert.Equal(t, []string{"qwen4-max", "glm-5-4"}, view.CodingModels)
	assert.Equal(t, []string{}, view.CodingExtraModels)
	stored := reloadCodingPlan(t, created.Id)
	assert.Equal(t, "[]", strings.TrimSpace(stored.CodingModelPrefixes))

	// 公开落地页：通用模型、生效模型、额外模型与模型元数据。
	require.NoError(t, model.SetCodingPlanEnabled(true))
	t.Cleanup(func() { _ = model.SetCodingPlanEnabled(false) })
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, planPath, map[string]any{"coding_model_prefixes": []string{"gpt-5-codex"}}))
	require.True(t, envelope.Success, envelope.Message)

	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/public-plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var landing struct {
		CommonModelPrefixes []string                         `json:"common_model_prefixes"`
		CommonModels        []string                         `json:"common_models"`
		ModelDetails        map[string]CodingPlanModelDetail `json:"model_details"`
		Plans               []CodingPlanLandingView          `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &landing))
	assert.Equal(t, []string{"glm-5*", "qwen4*"}, landing.CommonModelPrefixes)
	assert.Equal(t, []string{"qwen4-max", "glm-5-4"}, landing.CommonModels)
	require.Len(t, landing.Plans, 1)
	assert.Equal(t, []string{"qwen4-max", "gpt-5-codex", "glm-5-4"}, landing.Plans[0].CodingModels)
	assert.Equal(t, []string{"gpt-5-codex"}, landing.Plans[0].CodingExtraModels)
	detail := landing.ModelDetails["qwen4-max"]
	assert.Equal(t, "新一代旗舰模型", detail.Description)
	assert.Equal(t, "Alibaba", detail.VendorName)
	assert.Equal(t, "Qwen.Color", detail.Icon)

	// 用户侧在售列表同样带额外模型列表（用于控制台预览与标记）。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var catalog struct {
		Plans []CodingPlanPublicView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
	require.Len(t, catalog.Plans, 1)
	assert.Equal(t, []string{"qwen4-max", "gpt-5-codex", "glm-5-4"}, catalog.Plans[0].CodingModels)
	assert.Equal(t, []string{"gpt-5-codex"}, catalog.Plans[0].CodingExtraModels)

	// 清空通用模型后，空额外前缀的计划保存被拒（至少一个前缀）。
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/settings", map[string]any{
		"common_model_prefixes": []string{},
	}))
	require.True(t, envelope.Success, envelope.Message)
	envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, planPath, map[string]any{"coding_model_prefixes": []string{}}))
	require.False(t, envelope.Success)
	assert.Contains(t, envelope.Message, "at least one model prefix is required")
	assert.Equal(t, model.EncodeCodingStringList([]string{"gpt-5-codex"}), reloadCodingPlan(t, created.Id).CodingModelPrefixes, "校验失败不写库")
}

func TestCodingPlanCommonModelsDeriveSharedWhenUnconfigured(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	require.NoError(t, model.DB.AutoMigrate(&model.Model{}, &model.Vendor{}, &model.Channel{}, &model.Ability{}))
	engine.GET("/public-plans", UserListPublicCodingPlans)
	channel := &model.Channel{Name: "coding-pool", Key: "test-key", Status: common.ChannelStatusEnabled, Group: "coding"}
	require.NoError(t, model.DB.Create(channel).Error)
	for _, name := range []string{"qwen4-max", "gpt-5-codex", "glm-5-4"} {
		require.NoError(t, model.DB.Create(&model.Ability{Group: "coding", Model: name, ChannelId: channel.Id, Enabled: true}).Error)
	}
	require.NoError(t, model.SetCodingPlanEnabled(true))
	t.Cleanup(func() { _ = model.SetCodingPlanEnabled(false) })

	// 两个在售套餐：通用未配置时，两者模型列表的交集视为通用模型，其余为各自额外模型。
	makePlan := func(title string, prefixes []string, sort int) int {
		t.Helper()
		plan := &model.SubscriptionPlan{
			Title:                  title,
			PriceAmount:            10,
			TotalAmount:            1000,
			Enabled:                true,
			CodingEnabled:          true,
			CodingProtocols:        model.EncodeCodingStringList([]string{"/v1/messages"}),
			CodingModelPrefixes:    model.EncodeCodingStringList(prefixes),
			CodingWindow5hQuota:    100,
			CodingWindowWeekQuota:  200,
			CodingConcurrencyLimit: 1,
			CodingTokenLimit:       1,
			CodingVersion:          "v1",
			SortOrder:              sort,
			DurationUnit:           "month",
			DurationValue:          1,
		}
		require.NoError(t, model.DB.Create(plan).Error)
		return plan.Id
	}
	makePlan("Lite", []string{"qwen4*", "glm-5*"}, 2)
	makePlan("Pro", []string{"qwen4*", "glm-5*", "gpt-5-codex"}, 1)

	envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/public-plans", nil))
	require.True(t, envelope.Success, envelope.Message)
	var landing struct {
		CommonModels []string                `json:"common_models"`
		Plans        []CodingPlanLandingView `json:"plans"`
	}
	require.NoError(t, json.Unmarshal(envelope.Data, &landing))
	assert.Equal(t, []string{"qwen4-max", "glm-5-4"}, landing.CommonModels, "未配置通用模型时取在售套餐交集")
	require.Len(t, landing.Plans, 2)
	// 默认按 sort_order desc：Pro(1) 在前，Lite(2) 在后。
	assert.Equal(t, "Lite", landing.Plans[0].Title)
	assert.Equal(t, []string{}, landing.Plans[0].CodingExtraModels)
	assert.Equal(t, "Pro", landing.Plans[1].Title)
	assert.Equal(t, []string{"gpt-5-codex"}, landing.Plans[1].CodingExtraModels)
}

func TestCodingPlanTeamFieldsPartialUpdate(t *testing.T) {
	engine := setupCodingPlanAdminAPI(t)
	env := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "POST", "/plans", gin.H{"title": "draft", "coding_team_seats": 2}))
	require.False(t, env.Success, "非 Coding 草稿不得写入 Team 字段")
	body := validCodingPlanBody()
	body["coding_team_seats"] = 3
	body["coding_seat_token_limit"] = 2
	body["coding_seat_concurrency_limit"] = 1
	env = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "POST", "/plans", body))
	require.True(t, env.Success, env.Message)
	var plan CodingPlanAdminView
	require.NoError(t, common.Unmarshal(env.Data, &plan))
	assert.False(t, plan.Enabled)
	assert.True(t, plan.CodingEnabled)
	assert.Equal(t, 3, plan.CodingTeamSeats)
	assert.Equal(t, 2, plan.CodingSeatTokenLimit)
	assert.Equal(t, 1, plan.CodingSeatConcurrencyLimit)
	path := "/plans/" + strconv.Itoa(plan.Id)
	for _, req := range []map[string]any{body, {"coding_team_seats": nil}, {"coding_seat_token_limit": nil}, {"coding_seat_concurrency_limit": nil}, {"title": "renamed"}} {
		env = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "PUT", path, req))
		require.True(t, env.Success, env.Message)
		var view CodingPlanAdminView
		require.NoError(t, common.Unmarshal(env.Data, &view))
		assert.Equal(t, 3, view.CodingTeamSeats)
		assert.Equal(t, 2, view.CodingSeatTokenLimit)
		assert.Equal(t, 1, view.CodingSeatConcurrencyLimit)
	}
	env = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "PUT", path, map[string]any{"coding_enabled": false}))
	require.False(t, env.Success)
	env = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, "PUT", path, map[string]any{"coding_team_seats": 0, "coding_seat_token_limit": 0, "coding_seat_concurrency_limit": 0}))
	require.True(t, env.Success, env.Message)
	stored := reloadCodingPlan(t, plan.Id)
	assert.Zero(t, stored.CodingTeamSeats)
	assert.Zero(t, stored.CodingSeatTokenLimit)
	assert.Zero(t, stored.CodingSeatConcurrencyLimit)
}
