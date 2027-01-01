package controller

import (
	"context"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	"github.com/QuantumNous/new-api/setting/operation_setting"

	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// CodingPlanAdminView 是 Coding Plan 配置页看到的计划视图。
//
// 列表类字段（协议、模型前缀）解码为数组，配置页不必再解析 JSON 文本。
type CodingPlanAdminView struct {
	Id                  int      `json:"id"`
	Title               string   `json:"title"`
	Subtitle            string   `json:"subtitle"`
	PriceAmount         float64  `json:"price_amount"`
	Currency            string   `json:"currency"`
	TotalAmount         int64    `json:"total_amount"`
	Enabled             bool     `json:"enabled"`
	SortOrder           int      `json:"sort_order"`
	CodingEnabled       bool     `json:"coding_enabled"`
	CodingProtocols     []string `json:"coding_protocols"`
	CodingModelPrefixes []string `json:"coding_model_prefixes"`
	// 白名单命中站点在售模型后的具体模型名（只读展示，准入仍按前缀白名单）。
	CodingModels []string `json:"coding_models"`
	// 超出通用模型的额外模型名（高阶套餐额外包含）。
	CodingExtraModels          []string `json:"coding_extra_models"`
	CodingWindow5hQuota        int64    `json:"coding_window_5h_quota"`
	CodingWindowWeekQuota      int64    `json:"coding_window_week_quota"`
	CodingConcurrencyLimit     int      `json:"coding_concurrency_limit"`
	CodingTokenLimit           int      `json:"coding_token_limit"`
	CodingTeamSeats            int      `json:"coding_team_seats"`
	CodingSeatTokenLimit       int      `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit int      `json:"coding_seat_concurrency_limit"`
	// 每分钟请求上限（0 表示不限制）。
	CodingRPMLimit int `json:"coding_rpm_limit"`
	// 两个滚动窗口的时长（秒）；0 值在视图里按默认 5h / 7d 展示。
	CodingWindowShortSeconds int64 `json:"coding_window_short_seconds"`
	CodingWindowLongSeconds  int64 `json:"coding_window_long_seconds"`
	// 每次购买随订阅附带的重置次数。
	CodingResetLimit int    `json:"coding_reset_limit"`
	CodingVersion    string `json:"coding_version"`
	// 销售与支付配置：编辑页一并维护，运营不必回到旧订阅管理页。
	AllowBalancePay       bool   `json:"allow_balance_pay"`
	StripePriceId         string `json:"stripe_price_id"`
	CreemProductId        string `json:"creem_product_id"`
	WaffoPancakeProductId string `json:"waffo_pancake_product_id"`
	MaxPurchasePerUser    int    `json:"max_purchase_per_user"`
	// FirstPurchaseOnly 仅限账号首次购买（历史无任何订阅/成功订单，终身 1 次）。
	FirstPurchaseOnly bool `json:"first_purchase_only"`
	// 订阅时长（有效期）：month/day/year/hour/custom，配置页与旧订阅页均可维护。
	DurationUnit  string `json:"duration_unit"`
	DurationValue int    `json:"duration_value"`
	CustomSeconds int64  `json:"custom_seconds"`
	UpdatedAt     int64  `json:"updated_at"`
}

func codingPlanAdminView(plan model.SubscriptionPlan) CodingPlanAdminView {
	shortSeconds, longSeconds := model.EffectiveCodingWindowSeconds(plan.CodingWindowShortSeconds, plan.CodingWindowLongSeconds)
	return CodingPlanAdminView{
		Id:                         plan.Id,
		Title:                      plan.Title,
		Subtitle:                   plan.Subtitle,
		PriceAmount:                plan.PriceAmount,
		Currency:                   plan.Currency,
		TotalAmount:                plan.TotalAmount,
		Enabled:                    plan.Enabled,
		SortOrder:                  plan.SortOrder,
		CodingEnabled:              plan.CodingEnabled,
		CodingProtocols:            model.DecodeCodingStringList(plan.CodingProtocols),
		CodingModelPrefixes:        model.DecodeCodingStringList(plan.CodingModelPrefixes),
		CodingModels:               []string{},
		CodingExtraModels:          []string{},
		CodingWindow5hQuota:        plan.CodingWindow5hQuota,
		CodingWindowWeekQuota:      plan.CodingWindowWeekQuota,
		CodingConcurrencyLimit:     plan.CodingConcurrencyLimit,
		CodingTokenLimit:           plan.CodingTokenLimit,
		CodingTeamSeats:            plan.CodingTeamSeats,
		CodingSeatTokenLimit:       plan.CodingSeatTokenLimit,
		CodingSeatConcurrencyLimit: plan.CodingSeatConcurrencyLimit,
		CodingRPMLimit:             plan.CodingRPMLimit,
		CodingWindowShortSeconds:   shortSeconds,
		CodingWindowLongSeconds:    longSeconds,
		CodingResetLimit:           plan.CodingResetLimit,
		CodingVersion:              plan.CodingVersion,
		AllowBalancePay:            plan.AllowBalancePay == nil || *plan.AllowBalancePay,
		StripePriceId:              plan.StripePriceId,
		CreemProductId:             plan.CreemProductId,
		WaffoPancakeProductId:      plan.WaffoPancakeProductId,
		MaxPurchasePerUser:         plan.MaxPurchasePerUser,
		FirstPurchaseOnly:          plan.FirstPurchaseOnly,
		DurationUnit:               plan.DurationUnit,
		DurationValue:              plan.DurationValue,
		CustomSeconds:              plan.CustomSeconds,
		UpdatedAt:                  plan.UpdatedAt,
	}
}

// codingPlanModelsForPrefixes 把前缀白名单解析为 coding 分组可路由模型的具体名字（只读展示）。
//
// 匹配口径与预扣准入共用 codingplan.MatchModel：先规范化大小写，再按精确名或
// `prefix*` 通配比较。真正的准入仍只认快照里的前缀白名单，本结果仅用于页面展示与 /v1/models 同口径。
func codingPlanModelsForPrefixes(prefixes, catalog []string) []string {
	matched := make([]string, 0)
	for _, name := range catalog {
		if codingplan.MatchModel(prefixes, name) {
			matched = append(matched, name)
		}
	}
	return matched
}

// codingPlanAdminViewWithModels 在管理视图上补上命中的具体模型名。
func codingPlanAdminViewWithModels(plan model.SubscriptionPlan, catalog []string) CodingPlanAdminView {
	view := codingPlanAdminView(plan)
	commonPrefixes := model.GetCodingPlanCommonModelPrefixes()
	effective := model.EffectiveCodingModelPrefixes(view.CodingModelPrefixes)
	view.CodingModels = codingPlanModelsForPrefixes(effective, catalog)
	commonModels := codingPlanCommonModelList(commonPrefixes, [][]string{effective}, catalog)
	view.CodingExtraModels = codingPlanExtraModels(view.CodingModels, commonModels)
	return view
}

// validateCodingPlanConfig 校验计划行上的 Coding 配置（底层为 codingplan.Validate）。
func validateCodingPlanConfig(plan *model.SubscriptionPlan) error {
	return model.ValidateCodingPlanConfig(plan)
}

// validateCodingPlanForSale 校验计划是否满足「可作为在售 Coding 计划」的全部规则。
//
// 创建、编辑、启用与购买入口共用同一份口径：必须是 Coding 计划、价格与月额度大于 0、
// 周窗口不超过月额度，且协议/模型前缀/5h 与周窗口/并发/令牌上限配置完整。
func validateCodingPlanForSale(plan *model.SubscriptionPlan) error {
	if plan == nil || !plan.CodingEnabled {
		return common.NewMessage("Only Coding Plan plans can be enabled")
	}
	if plan.PriceAmount <= 0 {
		return common.NewMessage("Coding Plan price must be greater than 0")
	}
	if plan.TotalAmount <= 0 {
		return common.NewMessage("Coding Plan requires a monthly quota greater than 0")
	}
	if plan.CodingWindowWeekQuota > plan.TotalAmount {
		return common.NewMessage("Coding Plan long window cannot exceed the monthly quota")
	}
	if err := validateCodingPlanConfig(plan); err != nil {
		return common.NewMessage(err.Error())
	}
	return nil
}

// normalizeCodingPlanDuration 校验并规范化订阅时长。
//
// 与上游 calcPlanEndTime 的取值域一致：year/month/day/hour/custom；custom 使用 custom_seconds。
func normalizeCodingPlanDuration(unit string, value int, customSeconds int64) (string, int, int64, error) {
	unit = strings.TrimSpace(unit)
	if unit == "" {
		unit = model.SubscriptionDurationMonth
	}
	switch unit {
	case model.SubscriptionDurationYear, model.SubscriptionDurationMonth, model.SubscriptionDurationDay, model.SubscriptionDurationHour:
		if value <= 0 {
			return "", 0, 0, common.NewMessage("Subscription duration must be greater than 0")
		}
		return unit, value, 0, nil
	case model.SubscriptionDurationCustom:
		if customSeconds <= 0 {
			return "", 0, 0, common.NewMessage("Custom subscription duration must be greater than 0 seconds")
		}
		return unit, 0, customSeconds, nil
	default:
		return "", 0, 0, common.NewMessage("Invalid subscription duration unit")
	}
}

// validateSubscriptionBindablePlan 校验管理端手工绑定订阅时计划是否可发放。
//
// 普通订阅退场后管理端只能发放配置完整的 Coding 计划；历史普通计划只保留存量排空，
// 不能再通过管理端绑定/赠送接口新增。
func validateSubscriptionBindablePlan(planId int) error {
	plan, err := model.GetSubscriptionPlanById(planId)
	if err != nil {
		return err
	}
	if plan == nil || !plan.CodingEnabled {
		return common.NewMessage("Legacy subscription plans cannot be bound to users")
	}
	if err := validateCodingPlanConfig(plan); err != nil {
		return common.NewMessage(err.Error())
	}
	return nil
}

// newCodingPlanVersion 生成唯一的计划版本戳。
//
// 纳秒时间戳避免「同一秒连续保存」生成相同版本；保持 v 前缀兼容既有展示与测试。
func newCodingPlanVersion() string {
	return "v" + strconv.FormatInt(time.Now().UnixNano(), 10)
}

// subscriptionReturnPathForPlan 按订阅计划的类型选择支付回跳地址。
//
// Coding 计划订单回到控制台并携带结果标记（success/fail/pending）；历史普通
// 计划订单继续回钱包页，避免旧订单的浏览器回跳落到已无人使用的页面结构。
func subscriptionReturnPathForPlan(c *gin.Context, plan *model.SubscriptionPlan, status string) string {
	if plan != nil && plan.CodingEnabled {
		return paymentReturnPath(c, "/coding-plan/console?pay="+status)
	}
	return paymentReturnPath(c, "/wallet?pay="+status)
}
func subscriptionOrderReturnPath(c *gin.Context, tradeNo string, status string) string {
	if model.DB != nil && tradeNo != "" {
		if order := model.GetSubscriptionOrderByTradeNo(tradeNo); order != nil {
			if plan, err := model.GetSubscriptionPlanById(order.PlanId); err == nil {
				return subscriptionReturnPathForPlan(c, plan, status)
			}
		}
	}
	return paymentReturnPath(c, "/wallet?pay="+status)
}

// CodingPlanPublicView 是用户侧计划列表里的单档权益视图。
//
// 只包含购买前需要看到的权益字段：不含渠道池、成本、支付产品号等运营内部字段，
// 白名单给出展示值，用户购买前能看到具体能用哪些协议与模型。
type CodingPlanPublicView struct {
	Id                  int      `json:"id"`
	Title               string   `json:"title"`
	Subtitle            string   `json:"subtitle"`
	PriceAmount         float64  `json:"price_amount"`
	Currency            string   `json:"currency"`
	TotalAmount         int64    `json:"total_amount"`
	SortOrder           int      `json:"sort_order"`
	CodingProtocols     []string `json:"coding_protocols"`
	CodingModelPrefixes []string `json:"coding_model_prefixes"`
	CodingModels        []string `json:"coding_models"`
	// 超出通用模型的额外模型（高阶套餐配置的额外前缀解析结果）。
	CodingExtraModels          []string `json:"coding_extra_models"`
	CodingWindow5hQuota        int64    `json:"coding_window_5h_quota"`
	CodingWindowWeekQuota      int64    `json:"coding_window_week_quota"`
	CodingConcurrencyLimit     int      `json:"coding_concurrency_limit"`
	CodingTokenLimit           int      `json:"coding_token_limit"`
	CodingTeamSeats            int      `json:"coding_team_seats"`
	CodingSeatTokenLimit       int      `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit int      `json:"coding_seat_concurrency_limit"`
	CodingRPMLimit             int      `json:"coding_rpm_limit"`
	CodingWindowShortSeconds   int64    `json:"coding_window_short_seconds"`
	CodingWindowLongSeconds    int64    `json:"coding_window_long_seconds"`
	CodingResetLimit           int      `json:"coding_reset_limit"`
	// 购买接线：只暴露「能不能用某种方式付」的布尔值与限购计数，
	// 不暴露 provider 产品号、分组等内部字段。
	AllowBalancePay      bool `json:"allow_balance_pay"`
	SupportsStripe       bool `json:"supports_stripe"`
	SupportsCreem        bool `json:"supports_creem"`
	SupportsWaffoPancake bool `json:"supports_waffo_pancake"`
	MaxPurchasePerUser   int  `json:"max_purchase_per_user"`
	PurchasedCount       int  `json:"purchased_count"`
	// FirstPurchaseOnly 为 true 时仅限账号首次购买本计划，purchased_count 取账号是否已购过本计划（0/1）。
	FirstPurchaseOnly bool `json:"first_purchase_only"`
	// 订阅时长，购买弹窗按计划显示有效期而不是写死一个固定周期。
	DurationUnit       string `json:"duration_unit"`
	DurationValue      int    `json:"duration_value"`
	CustomSeconds      int64  `json:"custom_seconds"`
	SiteKey            string `json:"site_key,omitempty"`
	SalePriceFen       int64  `json:"sale_price_fen,omitempty"`
	EntitlementVersion int    `json:"entitlement_version,omitempty"`
	PoolKind           string `json:"pool_kind,omitempty"`
}

// CodingPlanCurrentView 是用户当前生效的 Coding Plan 订阅快照视图。
//
// 数据来自 UserSubscription（购买时快照），不是计划行的实时值：运营改计划
// 不会改变已购用户的窗口与白名单，控制台展示也必须读快照。
type CodingPlanCurrentView struct {
	UserSubscriptionId         int      `json:"user_subscription_id"`
	PlanId                     int      `json:"plan_id"`
	PlanTitle                  string   `json:"plan_title"`
	Status                     string   `json:"status"`
	AmountTotal                int64    `json:"amount_total"`
	AmountUsed                 int64    `json:"amount_used"`
	StartTime                  int64    `json:"start_time"`
	EndTime                    int64    `json:"end_time"`
	CodingProtocols            []string `json:"coding_protocols"`
	CodingModelPrefixes        []string `json:"coding_model_prefixes"`
	CodingModels               []string `json:"coding_models"`
	CodingWindow5hQuota        int64    `json:"coding_window_5h_quota"`
	CodingWindowWeekQuota      int64    `json:"coding_window_week_quota"`
	CodingConcurrencyLimit     int      `json:"coding_concurrency_limit"`
	CodingTokenLimit           int      `json:"coding_token_limit"`
	CodingTeamSeats            int      `json:"coding_team_seats"`
	CodingSeatTokenLimit       int      `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit int      `json:"coding_seat_concurrency_limit"`
	CodingRPMLimit             int      `json:"coding_rpm_limit"`
	CodingVersion              string   `json:"coding_version"`
	GateAvailable              bool     `json:"gate_available"`
	// 窗口已用字段沿用历史命名：window_5h_used = 短窗已用，window_week_used = 长窗已用。
	Window5hUsed   int64 `json:"window_5h_used"`
	WindowWeekUsed int64 `json:"window_week_used"`
	// 滚动窗口释放/清空时间（秒级时间戳；无活跃占用或 Redis 不可用时为 0）：
	// release_at = 最早一笔用量滚出窗口（已用开始下降），reset_at = 当前占用全部滚出（已用归零）。
	Window5hReleaseAt   int64 `json:"window_5h_release_at"`
	Window5hResetAt     int64 `json:"window_5h_reset_at"`
	WindowWeekReleaseAt int64 `json:"window_week_release_at"`
	WindowWeekResetAt   int64 `json:"window_week_reset_at"`
	// 实际生效的窗口时长（秒）。
	CodingWindowShortSeconds int64 `json:"coding_window_short_seconds"`
	CodingWindowLongSeconds  int64 `json:"coding_window_long_seconds"`
	ConcurrencyActive        int   `json:"concurrency_active"`
	// 本分钟已发生的请求数（滑动 60 秒窗口）。
	RPMUsed int `json:"rpm_used"`
	// 窗口用量重置次数（活动赠送或购买附带）。
	ResetTotal         int    `json:"reset_total"`
	ResetUsed          int    `json:"reset_used"`
	ResetRemaining     int    `json:"reset_remaining"`
	LastResetAt        int64  `json:"last_reset_at"`
	SiteKey            string `json:"site_key,omitempty"`
	QuotaPerCredit     int64  `json:"quota_per_credit,omitempty"`
	EntitlementVersion int    `json:"entitlement_version,omitempty"`
	PoolKind           string `json:"pool_kind,omitempty"`
}

// UserListCodingPlans 返回在售的 Coding Plan 档位。
//
// 全局开关关闭、或支付合规条款未确认时返回空列表（enabled 仍是真实开关值）：
// 关闭态下入口与在售列表都收口，与普通订阅 /api/subscription/plans 的口径一致。
func UserListCodingPlans(c *gin.Context) {
	enabled := model.IsCodingPlanEnabled()
	plans := make([]CodingPlanPublicView, 0)
	var rows []model.SubscriptionPlan
	if enabled && operation_setting.IsPaymentComplianceConfirmed() {
		if err := model.DB.Where("enabled = ? AND coding_enabled = ?", true, true).
			Order("sort_order desc, id desc").
			Find(&rows).Error; err != nil {
			codingPlanTokenError(c, err)
			return
		}
	}
	rows = model.FilterPublicPlansForHost(c.Request.Host, rows)
	if len(rows) > 0 {
		planIDs := make([]int, len(rows))
		for i := range rows {
			planIDs[i] = rows[i].Id
		}
		purchases, err := model.CountCodingPlanPurchases(c.GetInt("id"), planIDs)
		if err != nil {
			common.SysLog(common.LogText("Failed to count Coding Plan purchases: %s", err.Error()))
		}
		// 首开计划按「账号 × 本计划」历史判定（终身 1 次）：买过本计划任意订阅/成功订单即算已用。
		firstPurchaseUsed := make(map[int]bool, len(rows))
		for i := range rows {
			if !rows[i].FirstPurchaseOnly {
				continue
			}
			used, err := model.HasPriorPlanPurchase(c.GetInt("id"), rows[i].Id)
			if err != nil {
				common.SysLog(common.LogText("Failed to check first-purchase history: %s", err.Error()))
				continue
			}
			firstPurchaseUsed[rows[i].Id] = used
		}
		catalog := codingPlanModelOptions()
		commonPrefixes := model.GetCodingPlanCommonModelPrefixes()
		effectivePrefixes := make([][]string, len(rows))
		planModels := make([][]string, len(rows))
		for i, plan := range rows {
			effectivePrefixes[i] = model.MergeCodingModelPrefixes(commonPrefixes, model.DecodeCodingStringList(plan.CodingModelPrefixes))
			planModels[i] = codingPlanModelsForPrefixes(effectivePrefixes[i], catalog)
		}
		commonModels := codingPlanCommonModelList(commonPrefixes, effectivePrefixes, catalog)
		poolKinds := model.PoolKindsForPlans(rows)
		for i, plan := range rows {
			shortSeconds, longSeconds := model.EffectiveCodingWindowSeconds(plan.CodingWindowShortSeconds, plan.CodingWindowLongSeconds)
			prefixes := model.DecodeCodingStringList(plan.CodingModelPrefixes)
			purchasedCount := purchases[plan.Id]
			if plan.FirstPurchaseOnly {
				if firstPurchaseUsed[plan.Id] {
					purchasedCount = 1
				} else {
					purchasedCount = 0
				}
			}
			plans = append(plans, CodingPlanPublicView{
				Id:                         plan.Id,
				Title:                      plan.Title,
				Subtitle:                   plan.Subtitle,
				PriceAmount:                plan.PriceAmount,
				Currency:                   plan.Currency,
				TotalAmount:                plan.TotalAmount,
				SortOrder:                  plan.SortOrder,
				CodingProtocols:            model.DecodeCodingStringList(plan.CodingProtocols),
				CodingModelPrefixes:        prefixes,
				CodingModels:               planModels[i],
				CodingExtraModels:          codingPlanExtraModels(planModels[i], commonModels),
				CodingWindow5hQuota:        plan.CodingWindow5hQuota,
				CodingWindowWeekQuota:      plan.CodingWindowWeekQuota,
				CodingConcurrencyLimit:     plan.CodingConcurrencyLimit,
				CodingTokenLimit:           plan.CodingTokenLimit,
				CodingTeamSeats:            plan.CodingTeamSeats,
				CodingSeatTokenLimit:       plan.CodingSeatTokenLimit,
				CodingSeatConcurrencyLimit: plan.CodingSeatConcurrencyLimit,
				CodingRPMLimit:             plan.CodingRPMLimit,
				CodingWindowShortSeconds:   shortSeconds,
				CodingWindowLongSeconds:    longSeconds,
				CodingResetLimit:           plan.CodingResetLimit,
				AllowBalancePay:            plan.AllowBalancePay == nil || *plan.AllowBalancePay,
				SupportsStripe:             strings.TrimSpace(plan.StripePriceId) != "",
				SupportsCreem:              strings.TrimSpace(plan.CreemProductId) != "",
				SupportsWaffoPancake:       strings.TrimSpace(plan.WaffoPancakeProductId) != "",
				MaxPurchasePerUser:         plan.MaxPurchasePerUser,
				PurchasedCount:             purchasedCount,
				FirstPurchaseOnly:          plan.FirstPurchaseOnly,
				DurationUnit:               plan.DurationUnit,
				DurationValue:              plan.DurationValue,
				CustomSeconds:              plan.CustomSeconds,
				SiteKey:                    plan.SiteKey,
				SalePriceFen:               plan.SalePriceFen,
				EntitlementVersion:         plan.EntitlementVersion,
				PoolKind:                   poolKinds[plan.Id],
			})
		}
	}
	common.ApiSuccess(c, gin.H{
		"enabled":      enabled,
		"display_name": model.GetCodingPlanDisplayName(),
		"plans":        plans,
	})
}

func buildCodingPlanCurrentViews(ctx context.Context, subs []model.UserSubscription) []CodingPlanCurrentView {
	views := make([]CodingPlanCurrentView, len(subs))
	if len(subs) == 0 {
		return views
	}
	ids := make([]int, len(subs))
	for i := range subs {
		ids[i] = subs[i].PlanId
	}
	var plans []model.SubscriptionPlan
	if err := model.DB.WithContext(ctx).Select("id", "title").Where("id IN ?", ids).Find(&plans).Error; err != nil {
		common.SysLog(common.LogText("Failed to read Coding Plan titles: %s", err.Error()))
	}
	titles := make(map[int]string, len(plans))
	for _, plan := range plans {
		titles[plan.Id] = plan.Title
	}
	catalog := codingPlanModelOptions()
	gates := model.GetCodingPlanGateUsages(ctx, subs)
	for i := range subs {
		views[i] = buildCodingPlanCurrentView(&subs[i], catalog, titles[subs[i].PlanId], gates[i])
	}
	return views
}

func buildCodingPlanCurrentView(sub *model.UserSubscription, catalog []string, title string, gate model.CodingPlanGateResult) CodingPlanCurrentView {
	poolKinds := model.PoolKindsForUserSubscriptions([]model.UserSubscription{*sub})
	shortSeconds, longSeconds := sub.CodingWindowSeconds()
	usage := gate.Usage
	if gate.Err != nil {
		common.SysLog(common.LogText("failed to read Coding Plan gate usage for subscription %d: %s", sub.Id, gate.Err.Error()))
	}
	prefixes := model.EffectiveSubscriptionModelPrefixesForSub(sub)
	return CodingPlanCurrentView{
		SiteKey:                    sub.SiteKey,
		QuotaPerCredit:             sub.QuotaPerCredit,
		EntitlementVersion:         sub.EntitlementVersion,
		PoolKind:                   poolKinds[sub.Id],
		UserSubscriptionId:         sub.Id,
		PlanId:                     sub.PlanId,
		PlanTitle:                  title,
		Status:                     sub.Status,
		AmountTotal:                sub.AmountTotal,
		AmountUsed:                 sub.AmountUsed,
		StartTime:                  sub.StartTime,
		EndTime:                    sub.EndTime,
		CodingProtocols:            model.DecodeCodingStringList(sub.CodingProtocols),
		CodingModelPrefixes:        prefixes,
		CodingModels:               codingPlanVisibleModelsForSub(sub, prefixes, catalog),
		CodingWindow5hQuota:        sub.CodingWindow5hQuota,
		CodingWindowWeekQuota:      sub.CodingWindowWeekQuota,
		CodingConcurrencyLimit:     sub.CodingConcurrencyLimit,
		CodingTokenLimit:           sub.CodingTokenLimit,
		CodingTeamSeats:            sub.CodingTeamSeats,
		CodingSeatTokenLimit:       sub.CodingSeatTokenLimit,
		CodingSeatConcurrencyLimit: sub.CodingSeatConcurrencyLimit,
		CodingRPMLimit:             sub.CodingRPMLimit,
		CodingWindowShortSeconds:   shortSeconds,
		CodingWindowLongSeconds:    longSeconds,
		CodingVersion:              sub.CodingVersion,
		GateAvailable:              gate.Err == nil,
		Window5hUsed:               usage.Window5hUsed,
		WindowWeekUsed:             usage.WindowWeekUsed,
		Window5hReleaseAt:          usage.ShortWindowReleaseAt,
		Window5hResetAt:            usage.ShortWindowResetAt,
		WindowWeekReleaseAt:        usage.LongWindowReleaseAt,
		WindowWeekResetAt:          usage.LongWindowResetAt,
		ConcurrencyActive:          usage.ConcurrencyActive,
		RPMUsed:                    usage.RPMUsed,
		ResetTotal:                 sub.CodingResetTotal,
		ResetUsed:                  sub.CodingResetUsed,
		ResetRemaining:             sub.CodingResetRemaining(),
		LastResetAt:                sub.CodingLastResetAt,
	}
}

// UserGetCodingPlanStatus 返回全局开关与当前用户生效中的 Coding Plan 订阅。
//
// subscriptions 为全部生效中的 Coding 订阅（按 end_time asc 排序，每条带各自实时窗口/并发占用）；
// current 保留为第一条（无订阅时为 null）以兼容旧调用方。普通订阅不算。
// 全局开关关闭时仍返回已有订阅，让已购用户能看到自己的订阅状态，但不再在售新档位。
func UserGetCodingPlanStatus(c *gin.Context) {
	userId := c.GetInt("id")
	subs, err := model.GetActiveCodingUserSubscriptions(userId)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	subs = model.FilterUserSubscriptionsForUser(c.Request.Host, subs)
	views := buildCodingPlanCurrentViews(c.Request.Context(), subs)
	var current any
	if len(views) > 0 {
		current = views[0]
	}
	poolBalances := gin.H{}
	if doc := model.FindPublishedSiteByHost(c.Request.Host); doc != nil && doc.SiteKey != "" {
		if rep, err := model.GetSitePoolBalanceReport(c.Request.Context(), userId, doc.SiteKey); err == nil {
			poolBalances = gin.H{
				"site_key":             rep.SiteKey,
				"quota_per_credit":     rep.QuotaPerCredit,
				"total_remaining":      rep.TotalRemaining,
				"subscription_remaining": rep.SubscriptionRemaining,
				"yearly_remaining":     rep.YearlyRemaining,
				"topup_remaining":      rep.TopupRemaining,
				"expiring_soon_quota":  rep.ExpiringSoonQuota,
				"expiring_soon_days":   rep.ExpiringSoonDays,
				"next_expiry_at":       rep.NextExpiryAt,
				"recent_daily_avg":     rep.RecentDailyAvg,
			}
		}
	}
	common.ApiSuccess(c, gin.H{
		"enabled":       model.IsCodingPlanEnabled(),
		"display_name":  model.GetCodingPlanDisplayName(),
		"current":       current,
		"subscriptions": views,
		"pool_balances": poolBalances,
	})
}

// CodingPlanTokenView 是用户侧专用令牌视图。
//
// 令牌明文只在创建成功响应里出现一次（plaintext 字段）；列表、更新、吊销响应不含明文。
// status 叠加过期判定（active + 已过期 → expired），不改写库里的状态。
type CodingPlanTokenView struct {
	SeatId             int      `json:"seat_id"`
	SeatName           string   `json:"seat_name"`
	Id                 int      `json:"id"`
	UserSubscriptionId int      `json:"user_subscription_id"`
	Name               string   `json:"name"`
	TokenPrefix        string   `json:"token_prefix"`
	Protocols          []string `json:"protocols"`
	Status             string   `json:"status"`
	ExpiresAt          int64    `json:"expires_at"`
	RevokedAt          int64    `json:"revoked_at"`
	LastUsedAt         int64    `json:"last_used_at"`
	CreatedAt          int64    `json:"created_at"`
	UpdatedAt          int64    `json:"updated_at"`
	Plaintext          string   `json:"plaintext,omitempty"`
}

func codingPlanTokenView(token *model.CodingPlanToken) CodingPlanTokenView {
	now := common.GetTimestamp()
	return CodingPlanTokenView{
		SeatId:             token.SeatId,
		SeatName:           token.SeatName,
		Id:                 token.Id,
		UserSubscriptionId: token.UserSubscriptionId,
		Name:               token.Name,
		TokenPrefix:        token.TokenPrefix,
		Protocols:          model.DecodeCodingStringList(token.Protocols),
		Status:             model.EffectiveCodingPlanTokenStatus(token, now),
		ExpiresAt:          token.ExpiresAt,
		RevokedAt:          token.RevokedAt,
		LastUsedAt:         token.LastUsedAt,
		CreatedAt:          token.CreatedAt,
		UpdatedAt:          token.UpdatedAt,
	}
}

func codingPlanTokenError(c *gin.Context, err error) {
	var gate *model.CodingPlanGateError
	if errors.As(err, &gate) {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(gate.Message), gin.H{"code": gate.Code})
		return
	}
	if errors.Is(err, model.ErrCodingPlanSubscriptionMissing) {
		common.ApiErrorT(c, "Coding Plan subscription not found")
		return
	}
	var message *common.Message
	if errors.As(err, &message) {
		common.ApiError(c, message)
		return
	}
	common.SysLog(common.LogText("Coding Plan operation failed: %s", err.Error()))
	common.ApiErrorT(c, "Coding Plan operation failed")
}

// UserListCodingPlanTokens 列出当前用户名下的全部 Coding Plan 专用令牌（只给掩码前缀）。
func UserListCodingPlanTokens(c *gin.Context) {
	tokens, err := model.ListCodingPlanTokensByUser(c.GetInt("id"))
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	views := make([]CodingPlanTokenView, 0, len(tokens))
	for i := range tokens {
		views = append(views, codingPlanTokenView(&tokens[i]))
	}
	common.ApiSuccess(c, gin.H{"tokens": views})
}

type createCodingPlanTokenRequest struct {
	SeatId         int      `json:"seat_id"`
	SubscriptionId int      `json:"subscription_id"`
	Name           string   `json:"name"`
	ExpiresAt      int64    `json:"expires_at"`
	Protocols      []string `json:"protocols"`
}

// UserCreateCodingPlanToken 为生效中的 Coding Plan 订阅创建专用令牌。
//
// 明文（sk-coding-*）只在本次响应里返回，之后任何接口都只给掩码前缀。
func UserCreateCodingPlanToken(c *gin.Context) {
	var req createCodingPlanTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	token, plaintext, err := model.CreateCodingPlanToken(
		c.GetInt("id"), req.SubscriptionId, req.SeatId, req.Name, req.ExpiresAt, req.Protocols,
	)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	view := codingPlanTokenView(token)
	view.Plaintext = plaintext
	common.ApiSuccess(c, view)
}

type updateCodingPlanTokenRequest struct {
	SeatId    common.RawMessage `json:"seat_id"`
	Name      *string           `json:"name"`
	ExpiresAt *int64            `json:"expires_at"`
	Protocols *[]string         `json:"protocols"`
	Status    *string           `json:"status"`
}

// UserUpdateCodingPlanToken 修改令牌名称、过期时间、协议范围（不得超出订阅协议白名单）或暂停/恢复。
func UserUpdateCodingPlanToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid ID")
		return
	}
	var req updateCodingPlanTokenRequest
	if err := c.ShouldBindJSON(&req); err != nil || len(req.SeatId) > 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	updated, err := model.UpdateCodingPlanToken(c.GetInt("id"), id, model.CodingPlanTokenPatch{
		Name:      req.Name,
		ExpiresAt: req.ExpiresAt,
		Protocols: req.Protocols,
		Status:    req.Status,
	})
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, codingPlanTokenView(updated))
}

// UserRevokeCodingPlanToken 吊销令牌；重复吊销幂等。
func UserRevokeCodingPlanToken(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid ID")
		return
	}
	updated, err := model.RevokeCodingPlanToken(c.GetInt("id"), id)
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, codingPlanTokenView(updated))
}

// UserResetCodingPlanSubscription 消耗一次重置次数，清空指定 Coding 订阅的短窗/长窗已用占用。
//
// 只作用于当前用户名下生效中的订阅；不重置月额度，月额度仍按实际消耗记账。
func UserResetCodingPlanSubscription(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid ID")
		return
	}
	updated, err := model.ApplyCodingPlanReset(c.GetInt("id"), id)
	if err != nil {
		var gateErr *model.CodingPlanGateError
		if errors.As(err, &gateErr) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(gateErr.Message), gin.H{"code": gateErr.Code})
			return
		}
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, buildCodingPlanCurrentViews(c.Request.Context(), []model.UserSubscription{*updated})[0])
}

// AdminListCodingPlans 返回全部订阅计划及其 Coding Plan 配置与全局开关。
//
// 配置页按订阅计划逐条编辑 Coding 字段：普通订阅计划也在列表里（CodingEnabled=false），
// 运营可以直接把已有的月度计划启用为 Coding Plan。
func AdminListCodingPlans(c *gin.Context) {
	var plans []model.SubscriptionPlan
	if err := model.DB.Order("sort_order desc, id desc").Find(&plans).Error; err != nil {
		codingPlanTokenError(c, err)
		return
	}
	catalog := codingPlanModelOptions()
	commonPrefixes := model.GetCodingPlanCommonModelPrefixes()
	views := make([]CodingPlanAdminView, 0, len(plans))
	for _, plan := range plans {
		views = append(views, codingPlanAdminViewWithModels(plan, catalog))
	}
	common.ApiSuccess(c, gin.H{
		"enabled":               model.IsCodingPlanEnabled(),
		"ledger_audit_enabled":  model.CodingPlanLedgerAuditEnabled(),
		"display_name":          model.GetCodingPlanDisplayName(),
		"display_currency":      model.GetCodingPlanCurrencySetting(),
		"site_branding":         model.GetCodingPlanSiteBranding(),
		"workbuddy_link":        model.GetCodingPlanWorkBuddyLink(),
		"model_options":         catalog,
		"common_model_prefixes": commonPrefixes,
		"common_models":         codingPlanModelsForPrefixes(commonPrefixes, catalog),
		"model_order":           model.GetCodingPlanModelOrder(),
		"plans":                 views,
	})
}

// codingPlanModelOptions 返回 coding 分组当前可路由的模型名（按后台自定义顺序，
// 默认按发布时间与上架时间从新到旧；fail-soft：为空时配置页只显示手填前缀框）。
//
// 套餐流量只会落在 coding 分组，列表必须与真实可调用的模型一致：站点其他分组里
// 即便命中前缀也调不通的模型不能出现在套餐卡上。每次请求实时读
// abilities × channels，分组内增删模型或渠道停用后立即反映，不走站点目录缓存。
func codingPlanModelOptions() []string {
	connections, err := model.GetModelConnections()
	if err != nil {
		common.SysLog(common.LogText("failed to load model options for Coding Plan: %s", err.Error()))
		return []string{}
	}
	seen := make(map[string]struct{}, len(connections))
	names := make([]string, 0, len(connections))
	for _, connection := range connections {
		if connection.Group != "coding" || endpoint.IsSynthetic(connection.Model) {
			continue
		}
		if _, ok := seen[connection.Model]; ok {
			continue
		}
		seen[connection.Model] = struct{}{}
		names = append(names, connection.Model)
	}
	if len(names) > 0 {
		sortCodingPlanModels(names, model.GetCodingPlanModelOrder(), model.GetCodingPlanModelListingInfo(names))
	}
	return names
}

type updateCodingPlanSettingsRequest struct {
	LedgerAuditEnabled  *bool                            `json:"ledger_audit_enabled"`
	Enabled             *bool                            `json:"enabled"`
	DisplayName         *string                          `json:"display_name"`
	DisplayCurrency     *model.CodingPlanCurrencySetting `json:"display_currency"`
	SiteBranding        *model.CodingPlanSiteBranding    `json:"site_branding"`
	WorkBuddyLink       *model.CodingPlanWorkBuddyLink   `json:"workbuddy_link"`
	CommonModelPrefixes *[]string                        `json:"common_model_prefixes"`
	ModelOrder          *[]string                        `json:"model_order"`
}

// AdminUpdateCodingPlanSettings 开关 Coding Plan、设置对外显示名与独立页面展示币种。
//
// 各字段都可单独提交；全部省略视为无效请求。关闭开关时预扣与普通订阅完全等价。
func AdminUpdateCodingPlanSettings(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	var req updateCodingPlanSettingsRequest
	if err := c.ShouldBindJSON(&req); err != nil || req == (updateCodingPlanSettingsRequest{}) {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// 全部字段先校验后在同一事务写入：任何一项非法都不落库，不留下半套设置。
	if err := model.ApplyCodingPlanSettings(model.CodingPlanSettingsUpdate{
		Enabled:             req.Enabled,
		DisplayName:         req.DisplayName,
		DisplayCurrency:     req.DisplayCurrency,
		SiteBranding:        req.SiteBranding,
		WorkBuddyLink:       req.WorkBuddyLink,
		CommonModelPrefixes: req.CommonModelPrefixes,
		ModelOrder:          req.ModelOrder,
		LedgerAuditEnabled:  req.LedgerAuditEnabled,
	}); err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, gin.H{
		"enabled":               model.IsCodingPlanEnabled(),
		"ledger_audit_enabled":  model.CodingPlanLedgerAuditEnabled(),
		"display_name":          model.GetCodingPlanDisplayName(),
		"display_currency":      model.GetCodingPlanCurrencySetting(),
		"site_branding":         model.GetCodingPlanSiteBranding(),
		"workbuddy_link":        model.GetCodingPlanWorkBuddyLink(),
		"common_model_prefixes": model.GetCodingPlanCommonModelPrefixes(),
		"model_order":           model.GetCodingPlanModelOrder(),
	})
}

type updateCodingPlanRequest struct {
	CodingVersion              *string   `json:"coding_version"`
	Title                      *string   `json:"title"`
	Subtitle                   *string   `json:"subtitle"`
	PriceAmount                *float64  `json:"price_amount"`
	TotalAmount                *int64    `json:"total_amount"`
	CodingEnabled              *bool     `json:"coding_enabled"`
	CodingModelPrefixes        *[]string `json:"coding_model_prefixes"`
	CodingWindow5hQuota        *int64    `json:"coding_window_5h_quota"`
	CodingWindowWeekQuota      *int64    `json:"coding_window_week_quota"`
	CodingConcurrencyLimit     *int      `json:"coding_concurrency_limit"`
	CodingTokenLimit           *int      `json:"coding_token_limit"`
	CodingTeamSeats            *int      `json:"coding_team_seats"`
	CodingSeatTokenLimit       *int      `json:"coding_seat_token_limit"`
	CodingSeatConcurrencyLimit *int      `json:"coding_seat_concurrency_limit"`
	CodingRPMLimit             *int      `json:"coding_rpm_limit"`
	// 以下为销售配置；Enabled 省略时保持库中当前上架状态。
	Enabled               *bool   `json:"enabled"`
	SortOrder             *int    `json:"sort_order"`
	AllowBalancePay       *bool   `json:"allow_balance_pay"`
	StripePriceId         *string `json:"stripe_price_id"`
	CreemProductId        *string `json:"creem_product_id"`
	WaffoPancakeProductId *string `json:"waffo_pancake_product_id"`
	MaxPurchasePerUser    *int    `json:"max_purchase_per_user"`
	FirstPurchaseOnly     *bool   `json:"first_purchase_only"`
	// 订阅时长：省略时保持库中原值（兼容旧调用方）。
	DurationUnit  *string `json:"duration_unit"`
	DurationValue *int    `json:"duration_value"`
	CustomSeconds *int64  `json:"custom_seconds"`
	// 窗口时长与重置次数：省略时保持库中原值；0 值明确拒绝，不静默回落默认。
	CodingWindowShortSeconds *int64 `json:"coding_window_short_seconds"`
	CodingWindowLongSeconds  *int64 `json:"coding_window_long_seconds"`
	CodingResetLimit         *int   `json:"coding_reset_limit"`
}

// AdminCreateCodingPlan 在 Coding 配置页新建一个草稿计划。
//
// 草稿默认未上架、未启用 Coding（coding_enabled=false），运营在配置页补齐价格、额度
// 与模型白名单后开启 Coding 与上架开关；不再需要先到旧订阅管理页建草稿。
// 协议由网关路径决定（/v1/messages、/v1/responses、/v1/chat/completions），不再按套餐配置。
func AdminCreateCodingPlan(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	var req updateCodingPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// 新建始终下架，完整的 Team 配置和后续 PUT 使用相同的校验与快照字段。
	req.Enabled = nil
	req.CodingVersion = nil
	if req.CodingEnabled == nil || !*req.CodingEnabled {
		req = updateCodingPlanRequest{
			Title: req.Title, DurationUnit: req.DurationUnit, DurationValue: req.DurationValue, CustomSeconds: req.CustomSeconds,
			CodingTeamSeats: req.CodingTeamSeats, CodingSeatTokenLimit: req.CodingSeatTokenLimit, CodingSeatConcurrencyLimit: req.CodingSeatConcurrencyLimit,
		}
	}
	if req.DurationUnit == nil || strings.TrimSpace(*req.DurationUnit) == "" {
		if req.DurationValue == nil || *req.DurationValue == 0 {
			req.DurationValue = common.GetPointer(1)
		}
	} else if req.DurationValue == nil {
		req.DurationValue = common.GetPointer(0)
	}
	saveCodingPlan(c, model.SubscriptionPlan{
		Currency: "USD", DurationUnit: model.SubscriptionDurationMonth, DurationValue: 1,
		AllowBalancePay: common.GetPointer(true), AllowWalletOverflow: common.GetPointer(true),
		QuotaResetPeriod: model.SubscriptionResetNever,
	}, req)
}

// AdminUpdateCodingPlan 部分更新计划，省略或 null 保留原值，显式零值参与校验。
//
// 保存只影响之后的购买：已购订阅在 UserSubscription 上持有购买时快照，不随计划变化。
// Coding Plan 启用时强制 allow_wallet_overflow=false（额度用尽即停，不回退钱包）。
// 历史非 Coding 草稿不能被上架；关闭 Coding 开关时同时下架，避免出现「已启用但不是 Coding」的计划。
func AdminUpdateCodingPlan(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid ID")
		return
	}
	var plan model.SubscriptionPlan
	if err := model.DB.Where("id = ?", id).First(&plan).Error; err != nil {
		common.ApiErrorT(c, "Subscription plan not found")
		return
	}

	var req updateCodingPlanRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	// 乐观锁版本必须随每次保存提交：省略 / null 不能变成无条件覆盖，
	// 否则两个管理员并发编辑（或旧页面保存）会静默覆盖对方的价格/上架状态。
	if req.CodingVersion == nil {
		common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Coding Plan was modified by another request. Reload and review before saving."), gin.H{"code": "coding_plan_version_conflict"})
		return
	}

	saveCodingPlan(c, plan, req)
}

func saveCodingPlan(c *gin.Context, plan model.SubscriptionPlan, req updateCodingPlanRequest) {
	id := plan.Id
	merged := plan
	// 协议由网关路径决定，套餐不再配置协议白名单；保存时统一写回网关支持的全集。
	protocols := codingplan.AllProtocols
	prefixes := model.DecodeCodingStringList(plan.CodingModelPrefixes)
	if req.Title != nil {
		merged.Title = *req.Title
	}
	if req.Subtitle != nil {
		merged.Subtitle = strings.TrimSpace(*req.Subtitle)
	}
	if req.PriceAmount != nil {
		merged.PriceAmount = *req.PriceAmount
	}
	if req.TotalAmount != nil {
		merged.TotalAmount = *req.TotalAmount
	}
	if req.CodingEnabled != nil {
		merged.CodingEnabled = *req.CodingEnabled
	}
	if req.CodingModelPrefixes != nil {
		prefixes = *req.CodingModelPrefixes
	}
	if req.CodingWindow5hQuota != nil {
		merged.CodingWindow5hQuota = *req.CodingWindow5hQuota
	}
	if req.CodingWindowWeekQuota != nil {
		merged.CodingWindowWeekQuota = *req.CodingWindowWeekQuota
	}
	if req.CodingConcurrencyLimit != nil {
		merged.CodingConcurrencyLimit = *req.CodingConcurrencyLimit
	}
	if req.CodingTokenLimit != nil {
		merged.CodingTokenLimit = *req.CodingTokenLimit
	}
	if req.CodingTeamSeats != nil {
		merged.CodingTeamSeats = *req.CodingTeamSeats
	}
	if req.CodingSeatConcurrencyLimit != nil {
		merged.CodingSeatConcurrencyLimit = *req.CodingSeatConcurrencyLimit
	}
	if req.CodingSeatTokenLimit != nil {
		merged.CodingSeatTokenLimit = *req.CodingSeatTokenLimit
	}
	if req.CodingRPMLimit != nil {
		merged.CodingRPMLimit = *req.CodingRPMLimit
	}
	if req.SortOrder != nil {
		merged.SortOrder = *req.SortOrder
	}
	if req.StripePriceId != nil {
		merged.StripePriceId = strings.TrimSpace(*req.StripePriceId)
	}
	if req.CreemProductId != nil {
		merged.CreemProductId = strings.TrimSpace(*req.CreemProductId)
	}
	if req.WaffoPancakeProductId != nil {
		merged.WaffoPancakeProductId = strings.TrimSpace(*req.WaffoPancakeProductId)
	}
	if req.MaxPurchasePerUser != nil {
		merged.MaxPurchasePerUser = *req.MaxPurchasePerUser
	}
	if req.FirstPurchaseOnly != nil {
		merged.FirstPurchaseOnly = *req.FirstPurchaseOnly
	}
	merged.PriceAmount = math.Round(merged.PriceAmount*1e6) / 1e6
	title := strings.TrimSpace(merged.Title)
	if title == "" {
		common.ApiErrorT(c, "Subscription plan title cannot be empty")
		return
	}
	if len([]rune(title)) > 128 {
		common.ApiErrorT(c, "Subscription plan title must be 128 characters or fewer")
		return
	}
	if merged.PriceAmount < 0 {
		common.ApiErrorT(c, "Price cannot be negative")
		return
	}
	if merged.PriceAmount > 9999 {
		common.ApiErrorT(c, "Price cannot exceed 9999")
		return
	}
	if merged.TotalAmount < 0 {
		common.ApiErrorT(c, "Total quota cannot be negative")
		return
	}
	if merged.MaxPurchasePerUser < 0 {
		common.ApiErrorT(c, "Purchase limit cannot be negative")
		return
	}
	subtitle := merged.Subtitle
	if len([]rune(subtitle)) > 256 {
		common.ApiErrorT(c, "Subscription plan subtitle must be 256 characters or fewer")
		return
	}
	stripePriceId := merged.StripePriceId
	creemProductId := merged.CreemProductId
	waffoPancakeProductId := merged.WaffoPancakeProductId

	if req.CodingWindowShortSeconds != nil && *req.CodingWindowShortSeconds <= 0 {
		common.ApiErrorT(c, "Window duration must be greater than 0")
		return
	}
	if req.CodingWindowLongSeconds != nil && *req.CodingWindowLongSeconds <= 0 {
		common.ApiErrorT(c, "Window duration must be greater than 0")
		return
	}

	// 计划自身的 coding_model_prefixes 只存「额外模型」；校验用 通用模型 ∪ 额外模型。
	planPrefixes := codingplan.NormalizePrefixes(prefixes)
	effectivePrefixes := model.MergeCodingModelPrefixes(model.GetCodingPlanCommonModelPrefixes(), planPrefixes)

	// 保留草稿的原始窗口，合并后再归一化和校验。
	shortSeconds, longSeconds := plan.CodingWindowShortSeconds, plan.CodingWindowLongSeconds
	if req.CodingWindowShortSeconds != nil {
		shortSeconds = *req.CodingWindowShortSeconds
	}
	if req.CodingWindowLongSeconds != nil {
		longSeconds = *req.CodingWindowLongSeconds
	}
	resetLimit := plan.CodingResetLimit
	if req.CodingResetLimit != nil {
		resetLimit = *req.CodingResetLimit
	}

	cfg := codingplan.Normalize(codingplan.Config{
		Enabled:              merged.CodingEnabled,
		Protocols:            protocols,
		ModelPrefixes:        effectivePrefixes,
		Window5hQuota:        merged.CodingWindow5hQuota,
		WindowWeekQuota:      merged.CodingWindowWeekQuota,
		WindowShortSeconds:   shortSeconds,
		WindowLongSeconds:    longSeconds,
		Concurrency:          merged.CodingConcurrencyLimit,
		TokenLimit:           merged.CodingTokenLimit,
		TeamSeats:            merged.CodingTeamSeats,
		SeatTokenLimit:       merged.CodingSeatTokenLimit,
		SeatConcurrencyLimit: merged.CodingSeatConcurrencyLimit,
		RPMLimit:             merged.CodingRPMLimit,
		ResetLimit:           resetLimit,
	})
	if err := codingplan.Validate(cfg); err != nil {
		common.ApiErrorT(c, err.Error())
		return
	}
	if err := model.ValidateCodingPlanReset(&merged); err != nil {
		common.ApiErrorT(c, err.Error())
		return
	}
	if cfg.Enabled && merged.PriceAmount <= 0 {
		common.ApiErrorT(c, "Coding Plan price must be greater than 0")
		return
	}
	if cfg.Enabled && merged.TotalAmount <= 0 {
		common.ApiErrorT(c, "Coding Plan requires a monthly quota greater than 0")
		return
	}
	if cfg.Enabled && cfg.WindowWeekQuota > merged.TotalAmount {
		common.ApiErrorT(c, "Coding Plan long window cannot exceed the monthly quota")
		return
	}

	enabled := plan.Enabled
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	if !cfg.Enabled {
		if req.Enabled != nil && *req.Enabled {
			common.ApiErrorT(c, "Only Coding Plan plans can be enabled")
			return
		}
		// 关闭 Coding 开关的计划不能保持上架状态。
		if req.CodingEnabled != nil {
			enabled = false
		}
	}

	// 有效期：请求未传时保持库中原值；传入时按上游同一取值域校验。
	durationUnit := plan.DurationUnit
	durationValue := plan.DurationValue
	customSeconds := plan.CustomSeconds
	if strings.TrimSpace(durationUnit) == "" {
		durationUnit = model.SubscriptionDurationMonth
		if durationValue <= 0 {
			durationValue = 1
		}
	}
	if req.DurationUnit != nil {
		durationUnit = *req.DurationUnit
	}
	if req.DurationValue != nil {
		durationValue = *req.DurationValue
	}
	if req.CustomSeconds != nil {
		customSeconds = *req.CustomSeconds
	}
	if req.DurationUnit != nil || req.DurationValue != nil || req.CustomSeconds != nil {
		var err error
		durationUnit, durationValue, customSeconds, err = normalizeCodingPlanDuration(durationUnit, durationValue, customSeconds)
		if err != nil {
			codingPlanTokenError(c, err)
			return
		}
	}

	now := common.GetTimestamp()
	updateMap := map[string]any{
		"title":                         title,
		"duration_unit":                 durationUnit,
		"duration_value":                durationValue,
		"custom_seconds":                customSeconds,
		"subtitle":                      subtitle,
		"price_amount":                  merged.PriceAmount,
		"total_amount":                  merged.TotalAmount,
		"enabled":                       enabled,
		"sort_order":                    merged.SortOrder,
		"max_purchase_per_user":         merged.MaxPurchasePerUser,
		"first_purchase_only":           merged.FirstPurchaseOnly,
		"stripe_price_id":               stripePriceId,
		"creem_product_id":              creemProductId,
		"waffo_pancake_product_id":      waffoPancakeProductId,
		"coding_enabled":                cfg.Enabled,
		"coding_protocols":              model.EncodeCodingStringList(cfg.Protocols),
		"coding_model_prefixes":         model.EncodeCodingStringList(planPrefixes),
		"coding_window_5h_quota":        cfg.Window5hQuota,
		"coding_window_week_quota":      cfg.WindowWeekQuota,
		"coding_window_short_seconds":   cfg.WindowShortSeconds,
		"coding_window_long_seconds":    cfg.WindowLongSeconds,
		"coding_reset_limit":            cfg.ResetLimit,
		"coding_concurrency_limit":      cfg.Concurrency,
		"coding_token_limit":            cfg.TokenLimit,
		"coding_team_seats":             cfg.TeamSeats,
		"coding_seat_token_limit":       cfg.SeatTokenLimit,
		"coding_seat_concurrency_limit": cfg.SeatConcurrencyLimit,
		"coding_rpm_limit":              cfg.RPMLimit,
		"coding_version":                newCodingPlanVersion(),
		"updated_at":                    now,
	}
	if req.AllowBalancePay != nil {
		updateMap["allow_balance_pay"] = *req.AllowBalancePay
	}
	if cfg.Enabled {
		// 产品规则：Coding Plan 固定不回退钱包，也不使用 UpgradeGroup 修改用户全局分组。
		updateMap["allow_wallet_overflow"] = false
		updateMap["upgrade_group"] = ""
		updateMap["downgrade_group"] = ""
	} else if req.CodingEnabled != nil {
		// 关闭 Coding 时恢复普通订阅默认行为，避免残留 allow_wallet_overflow=false。
		updateMap["allow_wallet_overflow"] = true
	}
	if id == 0 {
		// enabled 默认值为 true，创建和写回下架状态必须原子完成。
		err := model.DB.Transaction(func(tx *gorm.DB) error {
			plan.Title = title
			if err := tx.Create(&plan).Error; err != nil {
				return err
			}
			return tx.Model(&model.SubscriptionPlan{}).Where("id = ?", plan.Id).Updates(updateMap).Error
		})
		if err != nil {
			codingPlanTokenError(c, err)
			return
		}
		id = plan.Id
	} else {
		result := model.DB.Model(&model.SubscriptionPlan{}).Where("id = ? AND coding_version = ?", id, strings.TrimSpace(*req.CodingVersion)).Updates(updateMap)
		if result.Error != nil {
			codingPlanTokenError(c, result.Error)
			return
		}
		if result.RowsAffected == 0 {
			var current model.SubscriptionPlan
			err := model.DB.Where("id = ?", id).First(&current).Error
			if errors.Is(err, gorm.ErrRecordNotFound) {
				common.ApiErrorT(c, "Subscription plan not found")
				return
			}
			if err != nil {
				codingPlanTokenError(c, err)
				return
			}
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage("Coding Plan was modified by another request. Reload and review before saving."), gin.H{"code": "coding_plan_version_conflict"})
			return
		}
	}
	model.InvalidateSubscriptionPlanCache(id)

	if err := model.DB.Where("id = ?", id).First(&plan).Error; err != nil {
		codingPlanTokenError(c, err)
		return
	}
	common.ApiSuccess(c, codingPlanAdminViewWithModels(plan, codingPlanModelOptions()))
}

type adminGrantCodingPlanResetsRequest struct {
	Count int `json:"count"`
}

// AdminGrantCodingPlanResets 给指定 Coding 订阅追加窗口重置次数（活动赠送/客服补偿）。
func AdminGrantCodingPlanResets(c *gin.Context) {
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid ID")
		return
	}
	var req adminGrantCodingPlanResetsRequest
	if err := c.ShouldBindJSON(&req); err != nil || req.Count <= 0 {
		common.ApiErrorT(c, "Invalid parameters")
		return
	}
	updated, err := model.GrantCodingPlanResets(id, req.Count)
	if err != nil {
		var gateErr *model.CodingPlanGateError
		if errors.As(err, &gateErr) {
			common.ApiErrorStatus(c, http.StatusOK, common.NewMessage(gateErr.Message), gin.H{"code": gateErr.Code})
			return
		}
		codingPlanTokenError(c, err)
		return
	}
	recordManageAudit(c, "coding_plan.reset_grant", map[string]any{
		"target_user_id":       updated.UserId,
		"user_subscription_id": updated.Id,
		"count":                req.Count,
		"reset_total":          updated.CodingResetTotal,
		"reset_used":           updated.CodingResetUsed,
	})
	common.ApiSuccess(c, gin.H{
		"user_subscription_id": updated.Id,
		"reset_total":          updated.CodingResetTotal,
		"reset_used":           updated.CodingResetUsed,
		"reset_remaining":      updated.CodingResetRemaining(),
	})
}

// AdminDeleteCodingPlan 仅删除没有订阅和订单历史的计划。
func AdminDeleteCodingPlan(c *gin.Context) {
	if !requirePaymentCompliance(c) {
		return
	}
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil || id <= 0 {
		common.ApiErrorT(c, "Invalid ID")
		return
	}
	// 删除与下单共用计划行锁（model.DeleteSubscriptionPlanIfUnreferenced）：
	// 删除先行则下单失败；下单先行则引用检查能看到订单并拒绝删除，避免在途订单失去计划。
	plan, err := model.DeleteSubscriptionPlanIfUnreferenced(id)
	if errors.Is(err, model.ErrSubscriptionPlanNotFound) {
		common.ApiErrorT(c, "Subscription plan not found")
		return
	}
	if errors.Is(err, model.ErrSubscriptionPlanReferenced) {
		common.ApiErrorT(c, "Subscription plan has subscriptions or orders and cannot be deleted")
		return
	}
	if err != nil {
		codingPlanTokenError(c, err)
		return
	}
	model.InvalidateSubscriptionPlanCache(id)
	recordManageAudit(c, "coding_plan.delete", gin.H{"plan_id": id, "title": plan.Title, "snapshot": gin.H{"enabled": plan.Enabled, "coding_enabled": plan.CodingEnabled, "coding_version": plan.CodingVersion}})
	common.ApiSuccess(c, gin.H{"id": id})
}

// AdminGetCodingPlanReadiness 在支付合规尚未确认时也允许读取。
func AdminGetCodingPlanReadiness(c *gin.Context) {
	var plans int64
	if err := model.DB.Model(&model.SubscriptionPlan{}).Where("enabled = ? AND coding_enabled = ?", true, true).Count(&plans).Error; err != nil {
		codingPlanTokenError(c, err)
		return
	}
	var groups []model.Channel
	if err := model.DB.Model(&model.Channel{}).Where("status = ?", common.ChannelStatusEnabled).Select("Group").Find(&groups).Error; err != nil {
		codingPlanTokenError(c, err)
		return
	}
	channels := 0
	for i := range groups {
		for group := range strings.SplitSeq(groups[i].Group, ",") {
			if group == "coding" {
				channels++
				break
			}
		}
	}
	payment := operation_setting.IsPaymentComplianceConfirmed()
	enabled := model.IsCodingPlanEnabled()
	redisReady := common.RedisEnabled && common.RDB != nil
	ratio := ratio_setting.ContainsGroupRatio("coding")
	issues := []string{}
	if !payment {
		issues = append(issues, "payment_compliance_unconfirmed")
	}
	if !enabled {
		issues = append(issues, "coding_plan_disabled")
	}
	if !redisReady {
		issues = append(issues, "redis_disabled")
	}
	if !ratio {
		issues = append(issues, "group_ratio_missing")
	}
	if plans == 0 {
		issues = append(issues, "no_on_sale_plans")
	}
	if channels == 0 {
		issues = append(issues, "no_coding_channels")
	}
	common.ApiSuccess(c, gin.H{"ready": len(issues) == 0, "issues": issues, "checks": gin.H{
		"payment_compliance_confirmed": payment, "coding_plan_enabled": enabled, "redis_ready": redisReady, "group_ratio_coding": ratio, "on_sale_plans": plans, "coding_channels": channels,
	}})
}

// codingPlanVisibleModelsForSub returns client-visible model names for a subscription.
func codingPlanVisibleModelsForSub(sub *model.UserSubscription, prefixes, catalog []string) []string {
	if sub == nil || sub.EntitlementVersion < 1 || strings.TrimSpace(sub.SiteKey) == "" {
		return codingPlanModelsForPrefixes(prefixes, catalog)
	}
	doc := model.FindPublishedSiteByKey(sub.SiteKey)
	if doc == nil {
		return codingPlanModelsForPrefixes(prefixes, catalog)
	}
	out := make([]string, 0)
	seen := map[string]bool{}
	for _, m := range doc.Models {
		if m.Enabled && codingplan.MatchModel(prefixes, m.TargetID) && !seen[m.PublicID] {
			seen[m.PublicID] = true
			out = append(out, m.PublicID)
		}
	}
	return out
}
