package controller

import (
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
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/service"
	"github.com/alicebob/miniredis/v2"
	"github.com/gin-gonic/gin"
	"github.com/go-redis/redis/v8"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// useCodingPlanIntegrationRedis 启用测试 Redis：设置 TEST_REDIS_ADDR 时用真实服务器（每例清空当前 DB），
// 否则启动 miniredis。
func useCodingPlanIntegrationRedis(t *testing.T) {
	t.Helper()
	previousEnabled, previousRDB := common.RedisEnabled, common.RDB
	var client *redis.Client
	if addr := strings.TrimSpace(os.Getenv("TEST_REDIS_ADDR")); addr != "" {
		options := &redis.Options{Addr: addr}
		if dbIndex := strings.TrimSpace(os.Getenv("TEST_REDIS_DB")); dbIndex != "" {
			if parsed, err := strconv.Atoi(dbIndex); err == nil {
				options.DB = parsed
			}
		}
		client = redis.NewClient(options)
		require.NoError(t, client.FlushDB(context.Background()).Err())
		t.Logf("redis backend: real server %s (db %d)", addr, options.DB)
	} else {
		server := miniredis.RunT(t)
		client = redis.NewClient(&redis.Options{Addr: server.Addr()})
	}
	common.RedisEnabled, common.RDB = true, client
	t.Cleanup(func() {
		_ = client.FlushDB(context.Background()).Err()
		common.RedisEnabled, common.RDB = previousEnabled, previousRDB
		_ = client.Close()
	})
	require.NoError(t, client.Set(t.Context(), "coding:v4:gate:ready", "1", 0).Err())
}

// 普通订阅退场 + Coding 购买 + 管理端校验在三种数据库上的 HTTP 层端到端验证；
// 同时覆盖全局开关关闭后的列表/购买入口拦截与在途订单放行。
func TestCodingPlanRetireAndPurchaseDatabaseMatrix(t *testing.T) {
	previousQuotaPerUnit := common.QuotaPerUnit
	common.QuotaPerUnit = 500000
	t.Cleanup(func() { common.QuotaPerUnit = previousQuotaPerUnit })

	for _, dialect := range []struct{ kind, env string }{
		{"sqlite", ""},
		{"mysql", "TEST_MYSQL_DSN"},
		{"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := strings.TrimSpace(os.Getenv(dialect.env))
			if dialect.env != "" && dsn == "" {
				t.Skip(dialect.env + " is not configured")
			}
			engine := setupSubscriptionRetireAPIWithDialect(t, dialect.kind, dsn)
			require.NoError(t, model.SetCodingPlanEnabled(true))

			createUser := func(username string, quota int) *model.User {
				user := &model.User{
					Username:    username,
					Password:    "unused-password-hash",
					Role:        common.RoleCommonUser,
					Status:      common.UserStatusEnabled,
					Group:       "default",
					Quota:       quota,
					AffCode:     "aff-" + username,
					AuthVersion: 1,
				}
				require.NoError(t, model.DB.Create(user).Error)
				return user
			}

			ordinary := retiredTestPlan(nil)
			require.NoError(t, model.DB.Create(ordinary).Error)
			coding := retiredTestPlan(map[string]any{"coding_enabled": true})
			coding.Title = "Pro"
			coding.PriceAmount = 99
			coding.MaxPurchasePerUser = 1
			require.NoError(t, model.DB.Create(coding).Error)

			// 公开列表只返回启用的 Coding 计划。
			envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/subscription/plans", nil))
			require.True(t, envelope.Success, envelope.Message)
			var listed []SubscriptionPlanDTO
			require.NoError(t, jsonUnmarshalFirst(envelope.Data, &listed))
			require.Len(t, listed, 1)
			assert.Equal(t, coding.Id, listed[0].Plan.Id)

			// 余额购买成功：扣款、订阅快照、订单成功。
			// 99 USD 对应 ceil(99 * 500000) = 49,500,000 quota。
			const expectedPriceQuota = 49500000
			payer := createUser("matrix-ctl-payer", 120000000)
			envelope = decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", payer.Id, map[string]any{"plan_id": coding.Id}))
			require.True(t, envelope.Success, envelope.Message)

			var reloadedUser model.User
			require.NoError(t, model.DB.First(&reloadedUser, payer.Id).Error)
			assert.Equal(t, 120000000-expectedPriceQuota, reloadedUser.Quota)
			assert.Equal(t, "default", reloadedUser.Group)

			var subs []model.UserSubscription
			require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", payer.Id, coding.Id).Find(&subs).Error)
			require.Len(t, subs, 1)
			assert.True(t, subs[0].CodingEnabled)
			assert.EqualValues(t, 12, subs[0].CodingWindow5hQuota)
			assert.EqualValues(t, 45, subs[0].CodingWindowWeekQuota)
			assert.Equal(t, 4, subs[0].CodingConcurrencyLimit)
			assert.False(t, subs[0].AllowWalletOverflow)
			assert.Equal(t, "", subs[0].UpgradeGroup)
			assert.Equal(t, "active", subs[0].Status)

			var orders []model.SubscriptionOrder
			require.NoError(t, model.DB.Where("user_id = ? AND plan_id = ?", payer.Id, coding.Id).Find(&orders).Error)
			require.Len(t, orders, 1)
			assert.Equal(t, common.TopUpStatusSuccess, orders[0].Status)

			// 限购 1 再次购买被拒绝且不重复扣款。
			envelope = decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", payer.Id, map[string]any{"plan_id": coding.Id}))
			assert.False(t, envelope.Success)
			assert.Contains(t, envelope.Message, "Purchase limit for this plan has been reached")
			reloadedUser = model.User{}
			require.NoError(t, model.DB.First(&reloadedUser, payer.Id).Error)
			assert.Equal(t, 120000000-expectedPriceQuota, reloadedUser.Quota)

			// 全局开关关闭：列表为空，五个购买入口全部拒绝且不产生新订单。
			require.NoError(t, model.SetCodingPlanEnabled(false))
			envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/subscription/plans", nil))
			require.True(t, envelope.Success, envelope.Message)
			listed = nil
			require.NoError(t, jsonUnmarshalFirst(envelope.Data, &listed))
			assert.Empty(t, listed)

			var ordersBefore int64
			require.NoError(t, model.DB.Model(&model.SubscriptionOrder{}).Count(&ordersBefore).Error)
			entries := []struct {
				name string
				path string
				body map[string]any
			}{
				{"balance", "/subscription/balance/pay", map[string]any{"plan_id": coding.Id}},
				{"epay", "/subscription/epay/pay", map[string]any{"plan_id": coding.Id, "payment_method": "alipay"}},
				{"stripe", "/subscription/stripe/pay", map[string]any{"plan_id": coding.Id}},
				{"creem", "/subscription/creem/pay", map[string]any{"plan_id": coding.Id}},
				{"waffo-pancake", "/subscription/waffo-pancake/pay", map[string]any{"plan_id": coding.Id}},
			}
			buyer := createUser("matrix-ctl-switch-off", 120000000)
			for _, entry := range entries {
				t.Run("switch_off_"+entry.name, func(t *testing.T) {
					envelope := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, entry.path, buyer.Id, entry.body))
					assert.False(t, envelope.Success)
					assert.Contains(t, envelope.Message, "Coding Plan is not on sale right now.")
				})
			}
			var ordersAfter int64
			require.NoError(t, model.DB.Model(&model.SubscriptionOrder{}).Count(&ordersAfter).Error)
			assert.EqualValues(t, ordersBefore, ordersAfter, "开关关闭时不得创建新订单")

			// 在途订单：开关关闭后 CompleteSubscriptionOrder 仍可完成，且幂等。
			inflightUser := createUser("matrix-ctl-inflight", 0)
			inflightOrder := &model.SubscriptionOrder{
				UserId:          inflightUser.Id,
				PlanId:          coding.Id,
				Money:           coding.PriceAmount,
				TradeNo:         "matrix-ctl-inflight-order",
				PaymentMethod:   model.PaymentMethodStripe,
				PaymentProvider: model.PaymentProviderStripe,
				Status:          common.TopUpStatusPending,
			}
			require.NoError(t, inflightOrder.Insert())
			require.NoError(t, model.CompleteSubscriptionOrder(inflightOrder.TradeNo, `{"event":"checkout.completed"}`, model.PaymentProviderStripe, ""))
			require.NoError(t, model.CompleteSubscriptionOrder(inflightOrder.TradeNo, `{"event":"checkout.completed"}`, model.PaymentProviderStripe, ""))
			var inflightCount int64
			require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("user_id = ? AND plan_id = ?", inflightUser.Id, coding.Id).Count(&inflightCount).Error)
			assert.EqualValues(t, 1, inflightCount)

			// 开关打开：历史普通计划仍被拒绝。
			require.NoError(t, model.SetCodingPlanEnabled(true))
			envelope = decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodPost, "/subscription/balance/pay", buyer.Id, map[string]any{"plan_id": ordinary.Id}))
			assert.False(t, envelope.Success)
			assert.Contains(t, envelope.Message, "Only Coding Plan plans can be purchased")

			// 启用计划必须通过完整 Coding 配置校验。
			incomplete := retiredTestPlan(map[string]any{"coding_enabled": true, "enabled": false})
			incomplete.Title = "Incomplete"
			incomplete.CodingProtocols = ""
			incomplete.CodingModelPrefixes = ""
			incomplete.CodingWindow5hQuota = 0
			incomplete.CodingWindowWeekQuota = 0
			incomplete.CodingConcurrencyLimit = 0
			incomplete.CodingTokenLimit = 0
			require.NoError(t, model.DB.Create(incomplete).Error)
			require.NoError(t, model.DB.Model(&model.SubscriptionPlan{}).Where("id = ?", incomplete.Id).Update("enabled", false).Error)
			statusPath := "/subscription/admin/plans/" + codingPlanID(incomplete.Id)
			envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPatch, statusPath, map[string]any{"enabled": true}))
			assert.False(t, envelope.Success)
			// 协议由网关决定后，缺失的必填项首先是模型白名单。
			assert.Contains(t, envelope.Message, "at least one model prefix is required")

			// 编辑 Coding 计划同样校验：0 价、0 月额度、周窗口超月额度都被拒绝。
			editPath := "/subscription/admin/plans/" + codingPlanID(coding.Id)
			editBody := func(overrides map[string]any) map[string]any {
				plan := map[string]any{
					"title":           "Pro",
					"price_amount":    99,
					"duration_unit":   "month",
					"duration_value":  1,
					"enabled":         true,
					"total_amount":    120,
					"upgrade_group":   "",
					"downgrade_group": "",
				}
				for k, v := range overrides {
					plan[k] = v
				}
				return map[string]any{"plan": plan}
			}
			for _, tc := range []struct {
				name string
				body map[string]any
				want string
			}{
				{"zero_price", editBody(map[string]any{"price_amount": 0}), "Coding Plan price must be greater than 0"},
				{"zero_total", editBody(map[string]any{"total_amount": 0}), "Coding Plan requires a monthly quota greater than 0"},
				{"week_above_total", editBody(map[string]any{"total_amount": 10}), "Coding Plan long window cannot exceed the monthly quota"},
			} {
				t.Run("edit_"+tc.name, func(t *testing.T) {
					envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, editPath, tc.body))
					assert.False(t, envelope.Success)
					assert.Contains(t, envelope.Message, tc.want)
				})
			}
			envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, editPath, editBody(nil)))
			require.True(t, envelope.Success, envelope.Message)
		})
	}
}

// 状态接口实时用量（5h/周窗口 + 并发）在三种数据库与真实或模拟 Redis 上的验证，以及 Redis 不可用时的降级。
func TestCodingPlanStatusLiveUsageDatabaseMatrix(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{
		{"sqlite", ""},
		{"mysql", "TEST_MYSQL_DSN"},
		{"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := strings.TrimSpace(os.Getenv(dialect.env))
			if dialect.env != "" && dsn == "" {
				t.Skip(dialect.env + " is not configured")
			}
			engine := setupCodingPlanAdminAPIWithDialect(t, dialect.kind, dsn)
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

			// 窗口 ZSET score = 分钟桶中心时间（活跃区间 score > now - window）；
			// 并发 ZSET score = 租约到期时间（活跃区间 score > now）。
			nowMs := time.Now().UnixMilli()
			id := strconv.Itoa(sub.Id)
			ctx := context.Background()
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

			require.NoError(t, model.SetCodingPlanEnabled(true))
			catalog := decodeCodingPlanEnvelope(t, codingPlanUserRequest(engine, http.MethodGet, "/coding-plans", sub.UserId, nil))
			require.True(t, catalog.Success, catalog.Message)
			var plans struct{ Plans []CodingPlanPublicView }
			require.NoError(t, common.Unmarshal(catalog.Data, &plans))
			require.Len(t, plans.Plans, 1)
			assert.Equal(t, 1, plans.Plans[0].PurchasedCount)
			current := queryCurrent(t)
			assert.True(t, current.GateAvailable)
			assert.Equal(t, plan.Title, current.PlanTitle)
			assert.EqualValues(t, 300000, current.Window5hUsed)
			assert.EqualValues(t, 400000, current.WindowWeekUsed)
			assert.Equal(t, 1, current.ConcurrencyActive)
			assert.EqualValues(t, 30, current.AmountUsed)

			require.NoError(t, common.RDB.Del(ctx, "coding:v4:gate:ready").Err())
			current = queryCurrent(t)
			assert.False(t, current.GateAvailable)
			assert.EqualValues(t, 30, current.AmountUsed)
			require.NoError(t, model.DB.Model(sub).UpdateColumn("coding_gate_recovery", true).Error)
			require.NoError(t, common.RDB.Set(ctx, "coding:v4:gate:ready", "1", 0).Err())
			assert.False(t, queryCurrent(t).GateAvailable)
			require.NoError(t, model.DB.Model(sub).UpdateColumn("coding_gate_recovery", false).Error)

			// Redis 不可用时降级为 0，快照字段仍正常返回。
			common.RedisEnabled = false
			current = queryCurrent(t)
			assert.False(t, current.GateAvailable)
			assert.EqualValues(t, 0, current.Window5hUsed)
			assert.EqualValues(t, 0, current.WindowWeekUsed)
			assert.Equal(t, 0, current.ConcurrencyActive)
			assert.EqualValues(t, 30, current.AmountUsed)
			common.RedisEnabled = true

			// 窗口时长按订阅快照返回（未配置时 5h / 7d）；重置次数消耗后清空窗口占用但月额度不变。
			assert.EqualValues(t, 5*60*60, current.CodingWindowShortSeconds)
			assert.EqualValues(t, 7*24*60*60, current.CodingWindowLongSeconds)
			require.NoError(t, model.DB.Model(&model.UserSubscription{}).Where("id = ?", sub.Id).Update("coding_reset_total", 1).Error)
			resetRequest := httptest.NewRequest(http.MethodPost, "/coding-plan/subscriptions/"+id+"/reset", nil)
			resetRequest.Header.Set("X-Test-User-Id", "42")
			resetRecorder := httptest.NewRecorder()
			engine.ServeHTTP(resetRecorder, resetRequest)
			resetEnvelope := decodeCodingPlanEnvelope(t, resetRecorder)
			require.True(t, resetEnvelope.Success, resetEnvelope.Message)
			var afterReset CodingPlanCurrentView
			require.NoError(t, json.Unmarshal(resetEnvelope.Data, &afterReset))
			assert.True(t, afterReset.GateAvailable)
			assert.Zero(t, afterReset.Window5hUsed)
			assert.Zero(t, afterReset.WindowWeekUsed)
			assert.EqualValues(t, 30, afterReset.AmountUsed)
			assert.Equal(t, 1, afterReset.ResetUsed)
			assert.Zero(t, afterReset.ResetRemaining)
			assert.Positive(t, afterReset.LastResetAt)
			shortCount, err := common.RDB.ZCard(ctx, "coding:v4:window:short:subscription:"+id).Result()
			require.NoError(t, err)
			assert.Zero(t, shortCount)
		})
	}
}

// Coding 配置页的「新建草稿 → 补齐配置 → 上架」流程在三库上的端到端验证：
// 草稿的 enabled=false 必须真正落盘（该列带 default:true），销售/支付字段必须可读回。
func TestCodingPlanAdminLifecycleDatabaseMatrix(t *testing.T) {
	for _, dialect := range []struct{ kind, env string }{
		{"sqlite", ""},
		{"mysql", "TEST_MYSQL_DSN"},
		{"postgres", "TEST_POSTGRES_DSN"},
	} {
		t.Run(dialect.kind, func(t *testing.T) {
			dsn := strings.TrimSpace(os.Getenv(dialect.env))
			if dialect.env != "" && dsn == "" {
				t.Skip(dialect.env + " is not configured")
			}
			engine := setupCodingPlanAdminAPIWithDialect(t, dialect.kind, dsn)
			require.NoError(t, model.SetCodingPlanEnabled(true))

			envelope := decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPost, "/plans", map[string]any{"title": "  Team  "}))
			require.True(t, envelope.Success, envelope.Message)
			var created CodingPlanAdminView
			require.NoError(t, json.Unmarshal(envelope.Data, &created))
			assert.Equal(t, "Team", created.Title)
			assert.False(t, created.Enabled)

			var stored model.SubscriptionPlan
			require.NoError(t, model.DB.First(&stored, created.Id).Error)
			assert.False(t, stored.Enabled, "草稿创建后 enabled 必须为 false")
			assert.Equal(t, model.SubscriptionDurationMonth, stored.DurationUnit)
			assert.True(t, strings.HasPrefix(stored.CodingVersion, "v"))

			body := validCodingPlanBody()
			body["title"] = "Team"
			body["subtitle"] = "Shared seats"
			body["enabled"] = true
			body["sort_order"] = 3
			body["allow_balance_pay"] = false
			body["stripe_price_id"] = " price_team "
			body["creem_product_id"] = " prod_team "
			body["waffo_pancake_product_id"] = " PRODUCT_TEAM "
			body["max_purchase_per_user"] = 3
			body["duration_unit"] = "day"
			body["duration_value"] = 7
			body["coding_window_short_seconds"] = 3600
			body["coding_window_long_seconds"] = 86400
			body["coding_reset_limit"] = 2
			envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodPut, "/plans/"+codingPlanID(created.Id), body))
			require.True(t, envelope.Success, envelope.Message)

			require.NoError(t, model.DB.First(&stored, created.Id).Error)
			assert.True(t, stored.Enabled)
			assert.True(t, stored.CodingEnabled)
			assert.Equal(t, "Shared seats", stored.Subtitle)
			assert.Equal(t, 3, stored.SortOrder)
			assert.Equal(t, 3, stored.MaxPurchasePerUser)
			require.NotNil(t, stored.AllowBalancePay)
			assert.False(t, *stored.AllowBalancePay)
			assert.Equal(t, "price_team", stored.StripePriceId)
			assert.Equal(t, "prod_team", stored.CreemProductId)
			assert.Equal(t, "PRODUCT_TEAM", stored.WaffoPancakeProductId)
			assert.Equal(t, model.SubscriptionDurationDay, stored.DurationUnit)
			assert.Equal(t, 7, stored.DurationValue)
			assert.EqualValues(t, 3600, stored.CodingWindowShortSeconds)
			assert.EqualValues(t, 86400, stored.CodingWindowLongSeconds)
			assert.Equal(t, 2, stored.CodingResetLimit)
			require.NotNil(t, stored.AllowWalletOverflow)
			assert.False(t, *stored.AllowWalletOverflow)

			// 在售列表能看到上架后的计划，且支付方式声明与配置一致。
			envelope = decodeCodingPlanEnvelope(t, codingPlanRequest(engine, http.MethodGet, "/coding-plans", nil))
			require.True(t, envelope.Success, envelope.Message)
			var catalog struct {
				Plans []CodingPlanPublicView `json:"plans"`
			}
			require.NoError(t, json.Unmarshal(envelope.Data, &catalog))
			require.Len(t, catalog.Plans, 1)
			assert.Equal(t, "Team", catalog.Plans[0].Title)
			assert.False(t, catalog.Plans[0].AllowBalancePay)
			assert.True(t, catalog.Plans[0].SupportsStripe)
			assert.True(t, catalog.Plans[0].SupportsCreem)
			assert.True(t, catalog.Plans[0].SupportsWaffoPancake)
			assert.Equal(t, 3, catalog.Plans[0].MaxPurchasePerUser)
			assert.Equal(t, "day", catalog.Plans[0].DurationUnit)
			assert.Equal(t, 7, catalog.Plans[0].DurationValue)
			assert.EqualValues(t, 3600, catalog.Plans[0].CodingWindowShortSeconds)
			assert.EqualValues(t, 86400, catalog.Plans[0].CodingWindowLongSeconds)
			assert.Equal(t, 2, catalog.Plans[0].CodingResetLimit)
		})
	}
}

func TestExecuteTaskSubmissionCodingPlanSeatBudget(t *testing.T) {
	for _, delivered := range []bool{false, true} {
		t.Run("delivered="+strconv.FormatBool(delivered), func(t *testing.T) {
			db := setupTaskBillingDatabase(t)
			useCodingPlanIntegrationRedis(t)
			require.NoError(t, db.Create(&model.User{Id: 1, Username: "task-budget", Quota: 1000, Status: common.UserStatusEnabled}).Error)
			require.NoError(t, db.Create(&model.Channel{Id: 1, Name: "test-provider"}).Error)
			tables := []any{&model.SubscriptionPlan{}, &model.UserSubscription{}, &model.CodingPlanToken{}, &model.CodingPlanSeat{}, &model.CodingPlanSeatUsage{}, &model.CodingPlanUsageEvent{}, &model.CodingPlanLedgerBaseline{}, &model.CodingPlanReservation{}, &model.SubscriptionPreConsumeRecord{}, &model.CodingPlanGateCompensation{}, &model.CodingPlanGateEpoch{}, &model.CodingPlanGateRebuildOp{}}
			require.NoError(t, db.AutoMigrate(tables...))
			_, err := model.EnsureCodingPlanGateRecoveryState()
			require.NoError(t, err)
			t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(tables...)) })
			sub := model.UserSubscription{UserId: 1, AmountTotal: 100, Status: "active", EndTime: common.GetTimestamp() + 3600, CodingEnabled: true, CodingTeamSeats: 1, CodingWindow5hQuota: 100, CodingWindowWeekQuota: 100, CodingConcurrencyLimit: 2}
			require.NoError(t, db.Create(&sub).Error)
			seat := model.CodingPlanSeat{UserSubscriptionId: sub.Id, Kind: "project", Status: model.CodingSeatActive, BudgetMode: model.CodingSeatBudgetEnforced, BudgetQuota: 30}
			require.NoError(t, db.Create(&seat).Error)
			token := model.CodingPlanToken{UserId: 1, UserSubscriptionId: sub.Id, SeatId: seat.Id, Status: "active"}
			require.NoError(t, db.Create(&token).Error)
			c := taskSubmissionTestContext()
			c.Set(model.CodingPlanSubscriptionContextKey, &sub)
			c.Set(model.CodingPlanTokenContextKey, token.Id)
			info := taskSubmissionRelayInfo(nil)
			info.RequestId, info.TokenUnlimited, info.ForcePreConsume = "task-budget", true, true
			info.UsingGroup = model.CodingPlanLogGroup
			require.Nil(t, service.PreConsumeBilling(c, 10, info))
			outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
				if delivered {
					c.Writer.WriteHeaderNow()
				}
				return &relay.TaskSubmitResult{Platform: "plugin", UpstreamTaskID: "vendor", Quota: 40}, nil
			})
			if delivered {
				require.Nil(t, taskErr)
				require.NotNil(t, outcome)
				var task model.Task
				require.NoError(t, db.First(&task).Error)
				assert.Equal(t, 40, task.Quota)
				require.NoError(t, db.First(&sub, sub.Id).Error)
				assert.EqualValues(t, 40, sub.AmountUsed)
			} else {
				require.Nil(t, outcome)
				require.NotNil(t, taskErr)
				assert.Equal(t, http.StatusForbidden, taskErr.StatusCode)
				assert.Equal(t, "coding_seat_budget_exhausted", taskErr.Code)
				assert.True(t, taskErr.LocalError)
				var count int64
				require.NoError(t, db.Model(&model.Task{}).Count(&count).Error)
				assert.Zero(t, count)
				require.Eventually(t, func() bool {
					usage, err := model.GetCodingPlanGateUsage(sub.Id, 0, 0)
					return err == nil && usage.ConcurrencyActive == 0 && usage.Window5hUsed == 0
				}, 3*time.Second, 10*time.Millisecond)
				require.NoError(t, db.First(&sub, sub.Id).Error)
				assert.Zero(t, sub.AmountUsed)
			}
			require.NoError(t, model.ReconcileCodingPlanLedger(sub.Id))
			var user model.User
			require.NoError(t, db.First(&user, 1).Error)
			assert.Equal(t, 1000, user.Quota)
		})
	}
}
