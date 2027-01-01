package model

import (
	"encoding/json"
	"errors"
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"github.com/QuantumNous/new-api/setting/operation_setting"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Coding Plan 总开关在 options 表里的键。
//
// 用 options 表而不是 console_setting：这是结算/准入域的功能开关，
// 只被 admin 的配置接口读写，和外观类配置不是同一种东西。
const CodingPlanSwitchOptionKey = "coding_plan_setting.enabled"

// Coding Plan 对外显示名在 options 表里的键与默认值。
//
// 产品本质是订阅套餐：站点可以把对外名称配置成 Token Plan / Coding Plan / Agent Plan 等，
// 套餐名本身在每个计划的 title 里自由填写。从未配置或清空时回落默认 "Token Plan"。
const (
	CodingPlanDisplayNameOptionKey = "coding_plan_setting.display_name"
	DefaultCodingPlanDisplayName   = "Token Plan"
	CodingPlanDisplayNameMaxLength = 40
)

// 独立页面（Token Plan 落地页 / 控制台）展示币种覆盖配置。
//
// 金额与额度仍以 USD / quota 存储与结算；这里只影响独立页面如何展示价格和额度，
// 站点其他页面继续走「货币与展示」里的全局设置。空 / inherit 时跟随站点设置。
const (
	CodingPlanCurrencyOptionKey    = "coding_plan_setting.display_currency"
	CodingPlanCurrencyInherit      = "inherit"
	CodingPlanCurrencyUSD          = "USD"
	CodingPlanCurrencyCNY          = "CNY"
	CodingPlanCurrencyCustom       = "CUSTOM"
	CodingPlanCurrencyMaxRate      = 1000000.0
	CodingPlanCurrencyMaxSymbolLen = 8
)

// CodingPlanCurrencySetting 是独立页面展示币种覆盖配置。
//
// Mode：inherit（跟随站点）/ USD / CNY / CUSTOM。
// Rate：1 USD 可兑换的目标币种数量；CNY 留 0 表示沿用站点 USD 汇率，CUSTOM 必填。
// Symbol：仅 CUSTOM 使用（如 HK$）。
type CodingPlanCurrencySetting struct {
	Mode   string  `json:"mode"`
	Symbol string  `json:"symbol,omitempty"`
	Rate   float64 `json:"rate,omitempty"`
}

// DefaultCodingPlanCurrencySetting 默认跟随站点币种设置。
func DefaultCodingPlanCurrencySetting() CodingPlanCurrencySetting {
	return CodingPlanCurrencySetting{Mode: CodingPlanCurrencyInherit}
}

func validCodingPlanCurrencyRate(rate float64) bool {
	return !math.IsNaN(rate) && !math.IsInf(rate, 0) && rate <= CodingPlanCurrencyMaxRate
}

// NormalizeCodingPlanCurrencySetting 校验并规范化展示币种配置。
func NormalizeCodingPlanCurrencySetting(in CodingPlanCurrencySetting) (CodingPlanCurrencySetting, error) {
	raw := strings.TrimSpace(in.Mode)
	if raw == "" || strings.EqualFold(raw, CodingPlanCurrencyInherit) {
		return CodingPlanCurrencySetting{Mode: CodingPlanCurrencyInherit}, nil
	}
	mode := strings.ToUpper(raw)
	switch mode {
	case CodingPlanCurrencyUSD:
		return CodingPlanCurrencySetting{Mode: CodingPlanCurrencyUSD}, nil
	case CodingPlanCurrencyCNY:
		rate := in.Rate
		if !validCodingPlanCurrencyRate(rate) || rate < 0 {
			return CodingPlanCurrencySetting{}, errors.New("Display currency exchange rate must be between 0 and 1000000")
		}
		return CodingPlanCurrencySetting{Mode: CodingPlanCurrencyCNY, Rate: rate}, nil
	case CodingPlanCurrencyCustom:
		symbol := strings.TrimSpace(in.Symbol)
		if symbol == "" {
			return CodingPlanCurrencySetting{}, errors.New("Custom currency symbol cannot be empty")
		}
		if len([]rune(symbol)) > CodingPlanCurrencyMaxSymbolLen {
			return CodingPlanCurrencySetting{}, errors.New("Custom currency symbol must be 8 characters or fewer")
		}
		rate := in.Rate
		if !validCodingPlanCurrencyRate(rate) || rate <= 0 {
			return CodingPlanCurrencySetting{}, errors.New("Custom currency exchange rate must be greater than 0")
		}
		return CodingPlanCurrencySetting{Mode: CodingPlanCurrencyCustom, Symbol: symbol, Rate: rate}, nil
	default:
		return CodingPlanCurrencySetting{}, errors.New("Unsupported display currency")
	}
}

// GetCodingPlanCurrencySetting 读取独立页面展示币种；未配置或脏数据回落跟随站点。
func GetCodingPlanCurrencySetting() CodingPlanCurrencySetting {
	return getCodingPlanCurrencySettingTx(DB)
}

func getCodingPlanCurrencySettingTx(tx *gorm.DB) CodingPlanCurrencySetting {
	if tx == nil {
		return DefaultCodingPlanCurrencySetting()
	}
	value, found, err := getOptionRawTx(tx, CodingPlanCurrencyOptionKey)
	if err != nil || !found || strings.TrimSpace(value) == "" {
		return DefaultCodingPlanCurrencySetting()
	}
	var parsed CodingPlanCurrencySetting
	if err := common.Unmarshal([]byte(value), &parsed); err != nil {
		return DefaultCodingPlanCurrencySetting()
	}
	normalized, err := NormalizeCodingPlanCurrencySetting(parsed)
	if err != nil {
		return DefaultCodingPlanCurrencySetting()
	}
	return normalized
}

// SetCodingPlanCurrencySetting 保存独立页面展示币种配置并返回规范化结果。
func SetCodingPlanCurrencySetting(setting CodingPlanCurrencySetting) (CodingPlanCurrencySetting, error) {
	normalized, err := NormalizeCodingPlanCurrencySetting(setting)
	if err != nil {
		return CodingPlanCurrencySetting{}, err
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return CodingPlanCurrencySetting{}, err
	}
	if err := SetOptionRaw(CodingPlanCurrencyOptionKey, string(encoded)); err != nil {
		return CodingPlanCurrencySetting{}, err
	}
	return normalized, nil
}

// CodingPlanCNYCharge 返回以人民币结算的支付渠道（官方支付宝/微信直连、易支付）对套餐应收的人民币金额。
//
// 套餐价（price_amount）以 USD 记账，页面按 Coding Plan 展示币种渲染：CNY 模式下看到的
// 是 ¥(price_amount × 展示汇率)，rate 为 0 表示沿用站点 USD 汇率；其它展示币种（USD、
// CUSTOM，或 inherit 解析为非 CNY）下页面报价不是人民币，人民币渠道再按 price_amount
// 直接当人民币收款会与页面报价不一致，这里直接拒绝。
func CodingPlanCNYCharge(plan *SubscriptionPlan) (decimal.Decimal, error) {
	return codingPlanCNYChargeTx(DB, plan)
}

func codingPlanCNYChargeTx(tx *gorm.DB, plan *SubscriptionPlan) (decimal.Decimal, error) {
	if plan == nil {
		return decimal.Zero, common.NewMessage("Subscription plan not found")
	}
	// Independent site plans price directly in CNY (sale_price_fen in fen, or price_amount in yuan),
	// decoupled from instance-wide display_currency so CUSTOM credits labels never block CNY payment.
	if strings.TrimSpace(plan.SiteKey) != "" {
		if plan.SalePriceFen > 0 {
			return decimal.NewFromInt(plan.SalePriceFen).Div(decimal.NewFromInt(100)).Round(2), nil
		}
		return decimal.NewFromFloat(plan.PriceAmount).Round(2), nil
	}
	rate, ok := codingPlanCNYSettlementRate(getCodingPlanCurrencySettingTx(tx))
	if !ok {
		return decimal.Zero, common.NewMessage("CNY payment channels require the Coding Plan display currency to be CNY. Update the display currency in the Coding Plan settings and try again.")
	}
	return decimal.NewFromFloat(plan.PriceAmount).Mul(rate).Round(2), nil
}

func codingPlanCNYSettlementRate(setting CodingPlanCurrencySetting) (decimal.Decimal, bool) {
	var rate float64
	switch setting.Mode {
	case CodingPlanCurrencyCNY:
		rate = setting.Rate
		if rate <= 0 {
			rate = operation_setting.USDExchangeRate
		}
	case CodingPlanCurrencyInherit:
		if operation_setting.GetQuotaDisplayType() != operation_setting.QuotaDisplayTypeCNY {
			return decimal.Zero, false
		}
		rate = operation_setting.USDExchangeRate
	default:
		return decimal.Zero, false
	}
	if math.IsNaN(rate) || math.IsInf(rate, 0) || rate <= 0 || rate > CodingPlanCurrencyMaxRate {
		return decimal.Zero, false
	}
	return decimal.NewFromFloat(rate), true
}

// 专用令牌状态。
const (
	CodingPlanTokenStatusActive    = "active"
	CodingPlanTokenStatusRevoked   = "revoked"
	CodingPlanTokenStatusExpired   = "expired"
	CodingPlanTokenStatusSuspended = "suspended"
)

// 窗口 reservation 状态（与设计稿 §8.7 一致）。
const (
	CodingReservationStatusReserved = "reserved"
	CodingReservationStatusSettled  = "settled"
	CodingReservationStatusRefunded = "refunded"
)

// CodingPlanToken 是 Coding Plan 专用令牌。
//
// 令牌明文只在创建成功时返回一次，库里只存哈希与掩码前缀。
type CodingPlanToken struct {
	SeatId             int    `json:"seat_id" gorm:"column:seat_id;index;default:0"`
	SeatName           string `json:"seat_name" gorm:"-"`
	Id                 int    `json:"id" gorm:"primaryKey"`
	UserId             int    `json:"user_id" gorm:"index;index:idx_cpt_sub_status,priority:1"`
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"index;index:idx_cpt_sub_status,priority:2"`
	Name               string `json:"name" gorm:"type:varchar(64);not null"`
	TokenHash          string `json:"-" gorm:"type:varchar(128);uniqueIndex"`
	TokenPrefix        string `json:"token_prefix" gorm:"type:varchar(32);default:''"`
	Protocols          string `json:"protocols" gorm:"type:text"`
	Status             string `json:"status" gorm:"type:varchar(16);default:'active';index;index:idx_cpt_sub_status,priority:3"`
	ExpiresAt          int64  `json:"expires_at" gorm:"type:bigint;default:0"`
	RevokedAt          int64  `json:"revoked_at" gorm:"type:bigint;default:0"`
	LastUsedAt         int64  `json:"last_used_at" gorm:"type:bigint;default:0"`
	RiskState          string `json:"risk_state" gorm:"type:varchar(16);default:''"`
	Version            int    `json:"version" gorm:"type:int;default:1"`
	CreatedAt          int64  `json:"created_at" gorm:"bigint"`
	UpdatedAt          int64  `json:"updated_at" gorm:"bigint"`
}

// CodingPlanReservation 是一次请求在两个时间窗口里的预留记录。
//
// 与 SubscriptionPreConsumeRecord 通过 request_id 关联：数据库预扣负责月额度与
// 幂等，reservation 负责 5h / 周窗口的计数、结算与回冲。
type CodingPlanReservation struct {
	// Empty on legacy rows: only an explicit admission without execution is safe to reap.
	ExecutionState    string `json:"-" gorm:"type:varchar(16);not null;default:''"`
	SettlementPending bool   `json:"-" gorm:"column:settlement_pending;not null;default:false;index:idx_cpr_pending_id,priority:1"`
	SettlementDelta   int64  `json:"-" gorm:"column:settlement_delta;type:bigint;not null;default:0"`
	WindowGeneration  int    `json:"window_generation" gorm:"type:int;not null;default:0;index:idx_cpr_sub_gen_status_reserved,priority:2"`
	Revision          int    `json:"revision" gorm:"not null;default:0"`
	ModelName         string `json:"model_name" gorm:"type:varchar(128);default:''"`
	SeatId            int    `json:"seat_id" gorm:"column:seat_id;default:0"`
	Id                int    `json:"id" gorm:"primaryKey;index:idx_cpr_pending_id,priority:2;index:idx_cpr_sub_time,priority:3"`
	RequestId         string `json:"request_id" gorm:"type:varchar(128);uniqueIndex"`
	UserId            int    `json:"user_id" gorm:"index"`
	// idx_cpr_sub_gen_status_reserved 支撑 Gate 候选探测、快检窗口成员查找与深查/重建按代际定位有效行。
	// 归档只处理时间已知的行。部分索引避免 PostgreSQL 对 Gate 的全代际探测选用归档索引。
	UserSubscriptionId int    `json:"user_subscription_id" gorm:"index;index:idx_cpr_status_sub,priority:2;index:idx_cpr_sub_status,priority:1;index:idx_cpr_sub_gen_status_reserved,priority:1;index:idx_cpr_sub_time,priority:1"`
	TokenId            int    `json:"token_id" gorm:"default:0"`
	Window5hReserved   int64  `json:"window_5h_reserved" gorm:"type:bigint;default:0"`
	WindowWeekReserved int64  `json:"window_week_reserved" gorm:"type:bigint;default:0"`
	Window5hBucket     string `json:"window_5h_bucket" gorm:"type:varchar(32);default:''"`
	WindowWeekBucket   string `json:"window_week_bucket" gorm:"type:varchar(32);default:''"`
	ReservedQuota      int64  `json:"reserved_quota" gorm:"type:bigint;default:0"`
	SettledQuota       int64  `json:"settled_quota" gorm:"type:bigint;default:0"`
	Status             string `json:"status" gorm:"type:varchar(16);default:'reserved';index;index:idx_cpr_status_sub,priority:1;index:idx_cpr_sub_status,priority:2;index:idx_cpr_sub_gen_status_reserved,priority:3"`
	ReservedAt         int64  `json:"reserved_at" gorm:"type:bigint;default:0;index:idx_cpr_sub_gen_status_reserved,priority:4;index:idx_cpr_sub_time,priority:2,where:reserved_at > 0"`
	SettledAt          int64  `json:"settled_at" gorm:"type:bigint;default:0"`
	UpdatedAt          int64  `json:"updated_at" gorm:"type:bigint;default:0"`
	// IntentAtMs records epoch milliseconds when settlement_pending first transitioned
	// false -> true. Unlike UpdatedAt it is never refreshed by retry backoff touches,
	// so admission can distinguish a freshly published healthy intent from a stuck one.
	IntentAtMs int64 `json:"-" gorm:"column:intent_at_ms;type:bigint;not null;default:0"`
}

// IsCodingPlanEnabled 读取全局开关；从未写入过按关闭处理（关闭态与改造前等价）。
func IsCodingPlanEnabled() bool {
	return isCodingPlanEnabledTx(DB)
}

func isCodingPlanEnabledTx(tx *gorm.DB) bool {
	// 单元测试或极早期调用可能尚未初始化数据库：回落关闭，不 panic。
	if tx == nil {
		return false
	}
	value, found, err := getOptionRawTx(tx, CodingPlanSwitchOptionKey)
	if err != nil || !found {
		return false
	}
	return strings.EqualFold(strings.TrimSpace(value), "true")
}

// SetCodingPlanEnabled 写入全局开关。
func SetCodingPlanEnabled(enabled bool) error {
	return SetOptionRaw(CodingPlanSwitchOptionKey, strconv.FormatBool(enabled))
}

// GetCodingPlanDisplayName 读取对外显示名；未配置、空白或读取失败时回落默认 "Token Plan"。
func GetCodingPlanDisplayName() string {
	// 单元测试或极早期调用可能尚未初始化数据库：回落默认显示名，不 panic。
	if DB == nil {
		return DefaultCodingPlanDisplayName
	}
	value, found, err := GetOptionRaw(CodingPlanDisplayNameOptionKey)
	if err != nil || !found {
		return DefaultCodingPlanDisplayName
	}
	name := strings.TrimSpace(value)
	if name == "" {
		return DefaultCodingPlanDisplayName
	}
	return name
}

// NormalizeCodingPlanDisplayName 校验并规范化对外显示名（1..40 个字符，去首尾空白）。
func NormalizeCodingPlanDisplayName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", errors.New("Display name cannot be empty")
	}
	if len([]rune(name)) > CodingPlanDisplayNameMaxLength {
		return "", errors.New("Display name must be 40 characters or fewer")
	}
	return name, nil
}

// SetCodingPlanDisplayName 写入对外显示名（1..40 个字符，去首尾空白）。
func SetCodingPlanDisplayName(name string) error {
	name, err := NormalizeCodingPlanDisplayName(name)
	if err != nil {
		return err
	}
	return SetOptionRaw(CodingPlanDisplayNameOptionKey, name)
}

// EffectiveCodingWindowSeconds 返回规范化后的短窗/长窗时长（秒）。
//
// 零值表示未配置，回落默认 5h / 7d；非零但越界或短窗不短于长窗（只可能来自手工改库的脏数据）
// 也整体回落默认值，保证准入与统计不会拿到倒挂的滚动窗口。
func EffectiveCodingWindowSeconds(shortSeconds, longSeconds int64) (int64, int64) {
	if shortSeconds == 0 {
		shortSeconds = codingplan.DefaultWindowShortSeconds
	}
	if longSeconds == 0 {
		longSeconds = codingplan.DefaultWindowLongSeconds
	}
	if shortSeconds < codingplan.MinWindowSeconds ||
		longSeconds > codingplan.MaxWindowSeconds ||
		shortSeconds >= longSeconds {
		return codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds
	}
	return shortSeconds, longSeconds
}

// CodingWindowSeconds 返回该订阅快照实际生效的短窗/长窗时长（秒）。
func (s *UserSubscription) CodingWindowSeconds() (int64, int64) {
	if s == nil {
		return codingplan.DefaultWindowShortSeconds, codingplan.DefaultWindowLongSeconds
	}
	return EffectiveCodingWindowSeconds(s.CodingWindowShortSeconds, s.CodingWindowLongSeconds)
}

// CodingResetRemaining 返回该订阅还可使用的窗口重置次数。
func (s *UserSubscription) CodingResetRemaining() int {
	if s == nil {
		return 0
	}
	remaining := s.CodingResetTotal - s.CodingResetUsed
	if remaining < 0 {
		return 0
	}
	return remaining
}

// ValidateCodingPlanConfig 校验计划行上的 Coding 配置是否完整可用。
//
// 管理端保存校验与购买入口防脏数据共用这一份口径（底层仍是 codingplan.Validate）。
// 协议由网关路径决定，校验固定使用网关协议全集，不再读套餐上历史遗留的协议列。
func ValidateCodingPlanConfig(plan *SubscriptionPlan) error {
	return validateCodingPlanConfigTx(DB, plan)
}

func ValidateCodingPlanReset(plan *SubscriptionPlan) error {
	if plan.CodingEnabled && NormalizeResetPeriod(plan.QuotaResetPeriod) != SubscriptionResetNever {
		return errors.New("Coding Plan plans cannot use automatic quota reset")
	}
	return nil
}

func validateCodingPlanConfigTx(tx *gorm.DB, plan *SubscriptionPlan) error {
	if plan == nil {
		return errors.New("Coding Plan is not on sale right now.")
	}
	if err := ValidateCodingPlanReset(plan); err != nil {
		return err
	}
	prefixesForValidation := DecodeCodingStringList(plan.CodingModelPrefixes)
	if plan.EntitlementVersion < 1 || strings.TrimSpace(plan.SiteKey) == "" {
		prefixesForValidation = MergeCodingModelPrefixes(getCodingPlanCommonModelPrefixesTx(tx), prefixesForValidation)
	} else if len(prefixesForValidation) == 0 {
		// Site plans without explicit extra prefixes inherit the site's published model target_ids.
		for _, sm := range planSiteModelRates(plan) {
			prefixesForValidation = append(prefixesForValidation, sm.TargetID)
		}
	}
	// Site-credit plans forbid external USD/Stripe/Creem/Waffo product IDs and wallet balance payment.
	if strings.TrimSpace(plan.SiteKey) != "" {
		if plan.AllowBalancePay != nil && *plan.AllowBalancePay {
			return errors.New("Plans bound to an independent site cannot enable wallet balance payment")
		}
		if strings.TrimSpace(plan.StripePriceId) != "" || strings.TrimSpace(plan.CreemProductId) != "" || strings.TrimSpace(plan.WaffoPancakeProductId) != "" {
			return errors.New("Plans bound to an independent site do not support external Stripe/Creem/Waffo price IDs")
		}
	}
	return codingplan.Validate(codingplan.Normalize(codingplan.Config{
		Enabled:              plan.CodingEnabled,
		Protocols:            codingplan.AllProtocols,
		ModelPrefixes:        prefixesForValidation,
		Window5hQuota:        plan.CodingWindow5hQuota,
		WindowWeekQuota:      plan.CodingWindowWeekQuota,
		WindowShortSeconds:   plan.CodingWindowShortSeconds,
		WindowLongSeconds:    plan.CodingWindowLongSeconds,
		Concurrency:          plan.CodingConcurrencyLimit,
		TokenLimit:           plan.CodingTokenLimit,
		TeamSeats:            plan.CodingTeamSeats,
		SeatTokenLimit:       plan.CodingSeatTokenLimit,
		SeatConcurrencyLimit: plan.CodingSeatConcurrencyLimit,
		RPMLimit:             plan.CodingRPMLimit,
		ResetLimit:           plan.CodingResetLimit,
	}))
}

// EncodeCodingStringList 把列表列编码为 JSON 文本；空列表存 "[]"，与历史空串区分。
func EncodeCodingStringList(values []string) string {
	if len(values) == 0 {
		return "[]"
	}
	encoded, err := common.Marshal(values)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

// DecodeCodingStringList 还原列表列。空串与历史脏值一律按空列表处理：
// 配置页展示与准入路径都不该因为一行坏数据直接报错。
func DecodeCodingStringList(raw string) []string {
	values, err := decodeCodingStringList(strings.TrimSpace(raw))
	if err != nil || values == nil {
		return []string{}
	}
	return values
}

func decodeCodingStringList(raw string) ([]string, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	var values []string
	err := common.UnmarshalJsonStr(raw, &values)
	return values, err
}

func CountCodingPlanPurchases(userId int, planIDs []int) (map[int]int, error) {
	if userId <= 0 || len(planIDs) == 0 {
		return nil, nil
	}
	var rows []struct {
		PlanId    int
		Purchased int
	}
	err := DB.Model(&UserSubscription{}).Select("plan_id, COUNT(*) AS purchased").
		Where("user_id = ? AND status = ? AND end_time > ? AND plan_id IN ?", userId, "active", GetDBTimestamp(), planIDs).
		Group("plan_id").Find(&rows).Error
	if err != nil {
		return nil, err
	}
	counts := make(map[int]int, len(rows))
	for _, row := range rows {
		counts[row.PlanId] = row.Purchased
	}
	return counts, nil
}

// GetActiveCodingUserSubscriptions 返回用户全部生效中的 Coding Plan 订阅（没有则返回空切片）。
//
// 只认 status=active 且未到期的订阅，按 end_time asc, id asc 排序：多条同时生效时
// 最早到期的一条是默认/兼容口径的「当前订阅」。
func GetActiveCodingUserSubscriptions(userId int) ([]UserSubscription, error) {
	if userId <= 0 {
		return nil, nil
	}
	var subs []UserSubscription
	err := DB.Where("user_id = ? AND status = ? AND end_time > ? AND coding_enabled = ?",
		userId, "active", common.GetTimestamp(), true).
		Order("end_time asc, id asc").
		Find(&subs).Error
	if err != nil {
		return nil, err
	}
	return subs, nil
}

// GetActiveCodingUserSubscription 返回用户当前生效的 Coding Plan 订阅（没有则返回 nil）。
//
// 多条同时生效时取最早到期的一条，与 PreConsumeUserSubscription 的扣减顺序
// （end_time asc, id asc）一致；状态接口另返回全部生效订阅，见 GetActiveCodingUserSubscriptions。
func GetActiveCodingUserSubscription(userId int) (*UserSubscription, error) {
	subs, err := GetActiveCodingUserSubscriptions(userId)
	if err != nil {
		return nil, err
	}
	if len(subs) == 0 {
		return nil, nil
	}
	return &subs[0], nil
}

// CodingConfigFromPlan 把计划行上的列还原成业务配置。
func CodingConfigFromPlan(plan *SubscriptionPlan) codingplan.Config {
	if plan == nil {
		return codingplan.Config{}
	}
	return codingplan.Config{
		Enabled:              plan.CodingEnabled,
		Protocols:            DecodeCodingStringList(plan.CodingProtocols),
		ModelPrefixes:        EffectiveCodingModelPrefixes(DecodeCodingStringList(plan.CodingModelPrefixes)),
		Window5hQuota:        plan.CodingWindow5hQuota,
		WindowWeekQuota:      plan.CodingWindowWeekQuota,
		WindowShortSeconds:   plan.CodingWindowShortSeconds,
		WindowLongSeconds:    plan.CodingWindowLongSeconds,
		Concurrency:          plan.CodingConcurrencyLimit,
		TokenLimit:           plan.CodingTokenLimit,
		TeamSeats:            plan.CodingTeamSeats,
		SeatTokenLimit:       plan.CodingSeatTokenLimit,
		SeatConcurrencyLimit: plan.CodingSeatConcurrencyLimit,
		RPMLimit:             plan.CodingRPMLimit,
		ResetLimit:           plan.CodingResetLimit,
	}
}

type codingPlanSQLiteColumn struct {
	name string
	ddl  string
}

var codingPlanSQLiteTableColumns = []struct {
	table   string
	columns []codingPlanSQLiteColumn
}{
	{
		table: "logs",
		columns: []codingPlanSQLiteColumn{
			{"task_event_key", "`task_event_key` varchar(64)"},
		},
	},
	{
		table: "tasks",
		columns: []codingPlanSQLiteColumn{
			{"billing_pending_subscription_id", "`billing_pending_subscription_id` integer NOT NULL DEFAULT 0"},
			{"coding_request_id", "`coding_request_id` varchar(128)"},
		},
	},
	{
		table: "coding_plan_gate_checks",
		columns: []codingPlanSQLiteColumn{
			{"final_state", "`final_state` text"},
		},
	},
	{
		table: "coding_plan_reservations",
		columns: []codingPlanSQLiteColumn{
			{"intent_at_ms", "`intent_at_ms` bigint NOT NULL DEFAULT 0"},
			{"window_generation", "`window_generation` integer NOT NULL DEFAULT 0"},
			{"revision", "`revision` integer NOT NULL DEFAULT 0"},
			{"model_name", "`model_name` varchar(128) DEFAULT ''"},
		},
	},
	{
		table: "subscription_plans",
		columns: []codingPlanSQLiteColumn{
			{"coding_enabled", "`coding_enabled` numeric DEFAULT 0"},
			{"coding_protocols", "`coding_protocols` text"},
			{"coding_model_prefixes", "`coding_model_prefixes` text"},
			{"coding_window_5h_quota", "`coding_window_5h_quota` bigint NOT NULL DEFAULT 0"},
			{"coding_window_week_quota", "`coding_window_week_quota` bigint NOT NULL DEFAULT 0"},
			{"coding_window_short_seconds", "`coding_window_short_seconds` bigint NOT NULL DEFAULT 0"},
			{"coding_window_long_seconds", "`coding_window_long_seconds` bigint NOT NULL DEFAULT 0"},
			{"coding_reset_limit", "`coding_reset_limit` integer NOT NULL DEFAULT 0"},
			{"coding_concurrency_limit", "`coding_concurrency_limit` integer NOT NULL DEFAULT 0"},
			{"coding_token_limit", "`coding_token_limit` integer NOT NULL DEFAULT 0"},
			{"coding_team_seats", "`coding_team_seats` integer NOT NULL DEFAULT 0"},
			{"coding_seat_token_limit", "`coding_seat_token_limit` integer NOT NULL DEFAULT 0"},
			{"coding_seat_concurrency_limit", "`coding_seat_concurrency_limit` integer NOT NULL DEFAULT 0"},
			{"coding_rpm_limit", "`coding_rpm_limit` integer NOT NULL DEFAULT 0"},
			{"coding_allow_closing_buffer", "`coding_allow_closing_buffer` numeric DEFAULT 0"},
			{"coding_closing_buffer_quota", "`coding_closing_buffer_quota` bigint NOT NULL DEFAULT 0"},
			{"coding_version", "`coding_version` varchar(32) DEFAULT ''"},
			{"first_purchase_only", "`first_purchase_only` numeric DEFAULT 0"},
		},
	},
	{
		table: "user_subscriptions",
		columns: []codingPlanSQLiteColumn{
			{"coding_enabled", "`coding_enabled` numeric DEFAULT 0"},
			{"coding_protocols", "`coding_protocols` text"},
			{"coding_model_prefixes", "`coding_model_prefixes` text"},
			{"coding_window_5h_quota", "`coding_window_5h_quota` bigint NOT NULL DEFAULT 0"},
			{"coding_window_week_quota", "`coding_window_week_quota` bigint NOT NULL DEFAULT 0"},
			{"coding_window_short_seconds", "`coding_window_short_seconds` bigint NOT NULL DEFAULT 0"},
			{"coding_window_long_seconds", "`coding_window_long_seconds` bigint NOT NULL DEFAULT 0"},
			{"coding_reset_total", "`coding_reset_total` integer NOT NULL DEFAULT 0"},
			{"coding_window_rev", "`coding_window_rev` integer NOT NULL DEFAULT 0"},
			{"coding_window_generation", "`coding_window_generation` integer NOT NULL DEFAULT 0"},
			{"coding_reset_used", "`coding_reset_used` integer NOT NULL DEFAULT 0"},
			{"coding_reset_pending", "`coding_reset_pending` numeric NOT NULL DEFAULT 0"},
			{"coding_gate_recovery", "`coding_gate_recovery` numeric NOT NULL DEFAULT 0"},
			{"coding_last_reset_at", "`coding_last_reset_at` bigint NOT NULL DEFAULT 0"},
			{"coding_concurrency_limit", "`coding_concurrency_limit` integer NOT NULL DEFAULT 0"},
			{"coding_token_limit", "`coding_token_limit` integer NOT NULL DEFAULT 0"},
			{"coding_team_seats", "`coding_team_seats` integer NOT NULL DEFAULT 0"},
			{"coding_seat_token_limit", "`coding_seat_token_limit` integer NOT NULL DEFAULT 0"},
			{"coding_seat_concurrency_limit", "`coding_seat_concurrency_limit` integer NOT NULL DEFAULT 0"},
			{"coding_rpm_limit", "`coding_rpm_limit` integer NOT NULL DEFAULT 0"},
			{"coding_allow_closing_buffer", "`coding_allow_closing_buffer` numeric DEFAULT 0"},
			{"coding_closing_buffer_quota", "`coding_closing_buffer_quota` bigint NOT NULL DEFAULT 0"},
			{"coding_version", "`coding_version` varchar(32) DEFAULT ''"},
		},
	},
}

// EnsureCodingPlanSchema 给旧库补齐 Coding Plan 列（SQLite 幂等 ADD COLUMN）。
//
// SQLite 上 subscription_plans 走 ensureSubscriptionPlanTableSQLite 手工 DDL，
// 不经过 GORM AutoMigrate，新列只能在这里按 PRAGMA table_info 的差集补齐。
// 三库都在 Task 自动迁移后补齐重试扫描索引。
func EnsureCodingPlanSchema() error {
	if err := MigrateApiduoAuthTables(); err != nil {
		return err
	}
	if err := EnsureSiteProfileSchema(); err != nil {
		return err
	}
	const index = "idx_tasks_pending_id"
	m := DB.Migrator()
	if m.HasTable(&Task{}) && !m.HasIndex(&Task{}, index) {
		table := clause.Table{Name: DB.NamingStrategy.TableName("Task")}
		if err := DB.Exec("CREATE INDEX "+index+" ON ? (billing_settle_pending, id)", table).Error; err != nil && !m.HasIndex(&Task{}, index) {
			return err
		}
	}
	if common.UsingMainDatabase(common.DatabaseTypeSQLite) {
		if err := ensureCodingPlanSQLiteColumns(); err != nil {
			return err
		}
	}
	if m.HasTable(&Task{}) {
		// Drain old writers before upgrading. Read only the pending queue, including legacy NULL coding_request_id.
		var after int64
		for {
			var rows []Task
			if err := DB.Select("id", "quota", "billing_settle_pending", "billing_pending_target", "private_data", "billing_settle_revision").
				Where("billing_settle_pending = ? AND id > ? AND billing_pending_target > quota AND billing_pending_subscription_id = 0", true, after).
				Order("id").Limit(200).Find(&rows).Error; err != nil {
				return err
			}
			for i := range rows {
				task := &rows[i]
				after = task.ID
				if sid := task.pendingSubscription(task.BillingPendingTarget); sid > 0 {
					if err := DB.Model(task).Where("billing_settle_pending = ? AND billing_settle_revision = ?", true, task.BillingSettleRevision).
						UpdateColumn("billing_pending_subscription_id", sid).Error; err != nil {
						return err
					}
				}
			}
			if len(rows) < 200 {
				break
			}
		}
	}
	if !m.HasTable(&UserSubscription{}) {
		return nil
	}
	table := clause.Table{Name: DB.NamingStrategy.TableName("UserSubscription")}
	for _, column := range []string{"coding_enabled", "coding_gate_recovery"} {
		name := "idx_sub_" + column + "_id"
		if !m.HasIndex(&UserSubscription{}, name) {
			if err := DB.Exec("CREATE INDEX "+name+" ON ? ("+column+", id)", table).Error; err != nil && !m.HasIndex(&UserSubscription{}, name) {
				return err
			}
		}
	}
	return nil
}

func ensureCodingPlanSQLiteColumns() error {
	for _, table := range codingPlanSQLiteTableColumns {
		var cols []struct {
			Name string `gorm:"column:name"`
		}
		if err := DB.Raw("PRAGMA table_info(`" + table.table + "`)").Scan(&cols).Error; err != nil {
			return err
		}
		if len(cols) == 0 {
			// 表还没建：前面的 AutoMigrate 会负责建表，这里不抢先。
			continue
		}
		existing := make(map[string]struct{}, len(cols))
		for _, col := range cols {
			existing[col.Name] = struct{}{}
		}
		for _, column := range table.columns {
			if _, ok := existing[column.name]; ok {
				continue
			}
			if err := DB.Exec("ALTER TABLE `" + table.table + "` ADD COLUMN " + column.ddl).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// 独立门面品牌覆盖在 options 表里的键与上限。
//
// 仅按请求 Host 命中 coding 门面时由 /api/status 覆盖 system_name / logo；
// 主站（full 门面）不受影响。空字段表示继承全局品牌。
const (
	CodingPlanSiteBrandingOptionKey = "coding_plan_setting.site_branding"
	CodingPlanSiteNameMaxLength     = 40
	CodingPlanSiteLogoMaxLength     = 1024
)

// CodingPlanSiteBranding 是独立门面的站点名称与 Logo 覆盖配置。
type CodingPlanSiteBranding struct {
	SiteName string `json:"site_name"`
	Logo     string `json:"logo"`
}

// DefaultCodingPlanSiteBranding 返回继承全局品牌的空配置。
func DefaultCodingPlanSiteBranding() CodingPlanSiteBranding {
	return CodingPlanSiteBranding{}
}

// NormalizeCodingPlanSiteBranding 校验并规范化独立门面品牌配置。
func NormalizeCodingPlanSiteBranding(in CodingPlanSiteBranding) (CodingPlanSiteBranding, error) {
	in.SiteName = strings.TrimSpace(in.SiteName)
	in.Logo = strings.TrimSpace(in.Logo)
	if len([]rune(in.SiteName)) > CodingPlanSiteNameMaxLength {
		return CodingPlanSiteBranding{}, errors.New("Site name must be 40 characters or fewer")
	}
	if len(in.Logo) > CodingPlanSiteLogoMaxLength {
		return CodingPlanSiteBranding{}, errors.New("Logo URL must be an http(s) URL or start with /")
	}
	if in.Logo != "" &&
		!strings.HasPrefix(in.Logo, "http://") &&
		!strings.HasPrefix(in.Logo, "https://") &&
		!(strings.HasPrefix(in.Logo, "/") && !strings.HasPrefix(in.Logo, "//")) {
		return CodingPlanSiteBranding{}, errors.New("Logo URL must be an http(s) URL or start with /")
	}
	return in, nil
}

// GetCodingPlanSiteBranding 读取独立门面品牌配置；未配置、脏数据或校验失败回落继承全局。
func GetCodingPlanSiteBranding() CodingPlanSiteBranding {
	if DB == nil {
		return DefaultCodingPlanSiteBranding()
	}
	value, found, err := GetOptionRaw(CodingPlanSiteBrandingOptionKey)
	if err != nil || !found || strings.TrimSpace(value) == "" {
		return DefaultCodingPlanSiteBranding()
	}
	var parsed CodingPlanSiteBranding
	if err := common.Unmarshal([]byte(value), &parsed); err != nil {
		return DefaultCodingPlanSiteBranding()
	}
	normalized, err := NormalizeCodingPlanSiteBranding(parsed)
	if err != nil {
		return DefaultCodingPlanSiteBranding()
	}
	return normalized
}

// SetCodingPlanSiteBranding 保存独立门面品牌配置并返回规范化结果。
func SetCodingPlanSiteBranding(in CodingPlanSiteBranding) (CodingPlanSiteBranding, error) {
	normalized, err := NormalizeCodingPlanSiteBranding(in)
	if err != nil {
		return CodingPlanSiteBranding{}, err
	}
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return CodingPlanSiteBranding{}, err
	}
	if err := SetOptionRaw(CodingPlanSiteBrandingOptionKey, string(encoded)); err != nil {
		return CodingPlanSiteBranding{}, err
	}
	return normalized, nil
}

// WorkBuddy 接入深链模板在 options 表里的键与上限。
//
// 深链由前端拼装（workbuddy://task?...&prompt=<百分号编码后的提示词>），后端只保存
// 模板覆盖：url_template 用 {prompt} 占位；prompt_template 用 {base_url}（网关 /v1 地址）、
// {key}（sk-coding 明文令牌）、{label}（促销胶囊标签）与 {hover}（胶囊悬停文案）占位。
// 两段都为空表示使用前端内置默认口径，因此默认文案只在 web 端维护一份。
const (
	CodingPlanWorkBuddyLinkOptionKey     = "coding_plan_setting.workbuddy_link"
	CodingPlanWorkBuddyURLMaxLength      = 2048
	CodingPlanWorkBuddyPromptMaxLength   = 8000
	CodingPlanWorkBuddyURLPrefix         = "workbuddy://"
	CodingPlanWorkBuddyPromptPlaceholder = "{prompt}"
	// 展开后整条深链的硬上限：前端构造时同口径校验（令牌弹窗显示超限警示、不再提供链接），
	// 保存时用变量取值上界做静态预检，避免保存出必然超限或可被单次放大到极端长度的模板。
	CodingPlanWorkBuddyExpandedURLMaxLength = 16384
	// 变量取值上界（码点数）：base_url = "https://" + 253 主机名 + "/v1" = 264；key = "sk-coding-" + 40 = 47；
	// label = DNS 单标签上限 63；hover = "🔥Token多多就去 "（11）+ 253 主机名 = 264。
	CodingPlanWorkBuddyBaseURLMaxLength = 264
	CodingPlanWorkBuddyKeyMaxLength     = 47
	CodingPlanWorkBuddyLabelMaxLength   = 63
	CodingPlanWorkBuddyHoverMaxLength   = 264
	// 内置默认提示词由前端维护（约 700 码点），按 1024 码点估算上界：1024×12 = 12288，
	// 加 2048 码点的 URL 模板仍低于 16384。前端单测锁定内置提示词不超过该上限。
	CodingPlanWorkBuddyDefaultPromptMaxLength = 1024
	// 内置默认 URL 模板（前端 lib/workbuddy-deeplink.ts）约 99 码点，按 128 估算上界。
	CodingPlanWorkBuddyDefaultURLBudget = 128
)

// CodingPlanWorkBuddyLink 是 WorkBuddy 深链的 URL 与提示词模板覆盖配置。
type CodingPlanWorkBuddyLink struct {
	URLTemplate    string `json:"url_template"`
	PromptTemplate string `json:"prompt_template"`
}

// DefaultCodingPlanWorkBuddyLink 返回使用前端内置默认模板的空配置。
func DefaultCodingPlanWorkBuddyLink() CodingPlanWorkBuddyLink {
	return CodingPlanWorkBuddyLink{}
}

// 模板会匿名下发，按令牌生成格式拦截误粘贴的完整明文，保留前缀说明和 {key}。
var workBuddyLiteralToken = regexp.MustCompile(CodingPlanTokenKeyPrefix + "[a-zA-Z0-9]{" + strconv.Itoa(codingPlanTokenRandomLength) + "}")

var workBuddyTemplateVariable = regexp.MustCompile(`\{(base_url|key|label|hover|prompt)\}`)

func isWorkBuddySpace(r rune) bool {
	return unicode.IsSpace(r) || r == '\uFEFF'
}

// workBuddyEncodedRuneLength 返回单个字符经 encodeURIComponent 后的最坏长度（UTF-8 字节每字节 3 个 ASCII 字符；
// 未保留集合的 ASCII 也是 3）。
func workBuddyEncodedRuneLength(r rune) int {
	if r < utf8.RuneSelf {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || strings.ContainsRune("-_.!~*'()", r) {
			return 1
		}
		return 3
	}
	switch utf8.RuneLen(r) {
	case 2:
		return 6
	case 3:
		return 9
	default:
		return 12
	}
}

// workBuddyMaxEncodedPromptLength 返回提示词模板按变量上界展开并编码后的最大字符数。
// 提示词模板为空表示使用前端内置默认提示词，按《CodingPlanWorkBuddyDefaultPromptMaxLength》估算。
func workBuddyMaxEncodedPromptLength(promptTemplate string) int {
	if promptTemplate == "" {
		return CodingPlanWorkBuddyDefaultPromptMaxLength * 12
	}
	total := 0
	addLiteral := func(s string) {
		for _, r := range s {
			total += workBuddyEncodedRuneLength(r)
		}
	}
	last := 0
	for _, loc := range workBuddyTemplateVariable.FindAllStringSubmatchIndex(promptTemplate, -1) {
		addLiteral(promptTemplate[last:loc[0]])
		switch promptTemplate[loc[2]:loc[3]] {
		case "base_url":
			total += CodingPlanWorkBuddyBaseURLMaxLength * 3
		case "key":
			total += CodingPlanWorkBuddyKeyMaxLength
		case "label":
			total += CodingPlanWorkBuddyLabelMaxLength
		case "hover":
			// "🔥Token多多就去 "（🔥 12 + 5 + 多多就去 36 + 空格 3 = 56）+ 主机名 253，取 320 作上界。
			total += 320
		default:
			// {prompt} 不在提示词里替换，按原样字面量计入。
			addLiteral(promptTemplate[loc[0]:loc[1]])
		}
		last = loc[1]
	}
	addLiteral(promptTemplate[last:])
	return total
}

// workBuddyMaxExpandedURLLength 返回深链模板按变量上界展开后的最大字符数（码点数）。
// 模板为空时对应前端内置默认模板，按预留预算计入。
func workBuddyMaxExpandedURLLength(urlTemplate, promptTemplate string) int {
	promptLen := workBuddyMaxEncodedPromptLength(promptTemplate)
	if urlTemplate == "" {
		return CodingPlanWorkBuddyDefaultURLBudget + promptLen
	}
	total := 0
	last := 0
	for _, loc := range workBuddyTemplateVariable.FindAllStringSubmatchIndex(urlTemplate, -1) {
		total += utf8.RuneCountInString(urlTemplate[last:loc[0]])
		switch urlTemplate[loc[2]:loc[3]] {
		case "prompt":
			total += promptLen
		case "base_url":
			total += CodingPlanWorkBuddyBaseURLMaxLength
		case "key":
			total += CodingPlanWorkBuddyKeyMaxLength
		case "label":
			total += CodingPlanWorkBuddyLabelMaxLength
		case "hover":
			total += CodingPlanWorkBuddyHoverMaxLength
		}
		last = loc[1]
	}
	total += utf8.RuneCountInString(urlTemplate[last:])
	return total
}

// NormalizeCodingPlanWorkBuddyLink 校验并规范化深链模板覆盖配置（两段都允许为空）。
func NormalizeCodingPlanWorkBuddyLink(in CodingPlanWorkBuddyLink) (CodingPlanWorkBuddyLink, error) {
	in.URLTemplate = strings.TrimFunc(in.URLTemplate, isWorkBuddySpace)
	in.PromptTemplate = strings.TrimFunc(in.PromptTemplate, isWorkBuddySpace)
	if in.URLTemplate != "" {
		if len([]rune(in.URLTemplate)) > CodingPlanWorkBuddyURLMaxLength {
			return CodingPlanWorkBuddyLink{}, errors.New("Deep link URL template must be 2048 characters or fewer")
		}
		if strings.IndexFunc(in.URLTemplate, isWorkBuddySpace) >= 0 {
			return CodingPlanWorkBuddyLink{}, errors.New("Deep link URL template must not contain whitespace")
		}
		if !strings.HasPrefix(in.URLTemplate, CodingPlanWorkBuddyURLPrefix) {
			return CodingPlanWorkBuddyLink{}, errors.New("Deep link URL template must start with workbuddy://")
		}
		if !strings.Contains(in.URLTemplate, CodingPlanWorkBuddyPromptPlaceholder) {
			return CodingPlanWorkBuddyLink{}, errors.New("Deep link URL template must contain {prompt}")
		}
	}
	if len([]rune(in.PromptTemplate)) > CodingPlanWorkBuddyPromptMaxLength {
		return CodingPlanWorkBuddyLink{}, errors.New("Deep link prompt template must be 8000 characters or fewer")
	}
	if workBuddyLiteralToken.MatchString(in.URLTemplate) || workBuddyLiteralToken.MatchString(in.PromptTemplate) {
		return CodingPlanWorkBuddyLink{}, errors.New("Templates are public. Use {key} instead of pasting a token.")
	}
	if workBuddyMaxExpandedURLLength(in.URLTemplate, in.PromptTemplate) > CodingPlanWorkBuddyExpandedURLMaxLength {
		return CodingPlanWorkBuddyLink{}, errors.New("The deep link exceeds the 16384 character limit.")
	}
	return in, nil
}

// GetCodingPlanWorkBuddyLink 读取深链模板覆盖配置；未配置、脏数据或校验失败回落默认。
func GetCodingPlanWorkBuddyLink() CodingPlanWorkBuddyLink {
	if DB == nil {
		return DefaultCodingPlanWorkBuddyLink()
	}
	value, found, err := GetOptionRaw(CodingPlanWorkBuddyLinkOptionKey)
	if err != nil || !found || strings.TrimSpace(value) == "" {
		return DefaultCodingPlanWorkBuddyLink()
	}
	var parsed CodingPlanWorkBuddyLink
	if err := common.Unmarshal([]byte(value), &parsed); err != nil {
		return DefaultCodingPlanWorkBuddyLink()
	}
	normalized, err := NormalizeCodingPlanWorkBuddyLink(parsed)
	if err != nil {
		return DefaultCodingPlanWorkBuddyLink()
	}
	return normalized
}

// SetCodingPlanWorkBuddyLink 保存深链模板覆盖配置并返回规范化结果。
func SetCodingPlanWorkBuddyLink(in CodingPlanWorkBuddyLink) (CodingPlanWorkBuddyLink, error) {
	normalized, err := NormalizeCodingPlanWorkBuddyLink(in)
	if err != nil {
		return CodingPlanWorkBuddyLink{}, err
	}
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return CodingPlanWorkBuddyLink{}, err
	}
	if err := SetOptionRaw(CodingPlanWorkBuddyLinkOptionKey, string(encoded)); err != nil {
		return CodingPlanWorkBuddyLink{}, err
	}
	return normalized, nil
}

// Coding Plan 通用模型前缀在 options 表里的键。
//
// 通用模型对所有套餐生效：计划自身的 coding_model_prefixes 视为「额外模型」，
// 实际生效白名单 = 通用 ∪ 额外（购买时快照进订阅）。未配置时为空列表，行为与
// 只有计划自身白名单时一致。运营在后台「通用模型」里统一维护，高阶套餐只需
// 在计划上追加额外前缀。
const CodingPlanCommonModelPrefixesOptionKey = "coding_plan_setting.common_model_prefixes"

// NormalizeCodingPlanCommonModelPrefixes 校验并规范化通用模型前缀列表（允许清空）。
func NormalizeCodingPlanCommonModelPrefixes(values []string) ([]string, error) {
	normalized := codingplan.NormalizePrefixes(values)
	if len(normalized) == 0 {
		return []string{}, nil
	}
	if err := codingplan.ValidateModelPrefixes(normalized); err != nil {
		return nil, err
	}
	return normalized, nil
}

// GetCodingPlanCommonModelPrefixes 读取通用模型前缀；未配置或脏数据回落空列表。
func GetCodingPlanCommonModelPrefixes() []string {
	return getCodingPlanCommonModelPrefixesTx(DB)
}

func getCodingPlanCommonModelPrefixesTx(tx *gorm.DB) []string {
	if tx == nil {
		return []string{}
	}
	prefixes, err := loadCodingPlanCommonModelPrefixes(tx)
	if err != nil {
		return []string{}
	}
	return prefixes
}

func loadCodingPlanCommonModelPrefixes(tx *gorm.DB) ([]string, error) {
	value, _, err := getOptionRawTx(tx, CodingPlanCommonModelPrefixesOptionKey)
	if err != nil {
		return nil, err
	}
	parsed, err := decodeCodingStringList(value)
	if err != nil {
		return nil, err
	}
	return NormalizeCodingPlanCommonModelPrefixes(parsed)
}

// SetCodingPlanCommonModelPrefixes 保存通用模型前缀并返回规范化结果。
func SetCodingPlanCommonModelPrefixes(values []string) ([]string, error) {
	normalized, err := NormalizeCodingPlanCommonModelPrefixes(values)
	if err != nil {
		return []string{}, err
	}
	encoded, err := common.Marshal(normalized)
	if err != nil {
		return []string{}, err
	}
	if err := SetOptionRaw(CodingPlanCommonModelPrefixesOptionKey, string(encoded)); err != nil {
		return []string{}, err
	}
	return normalized, nil
}

// MergeCodingModelPrefixes 合并通用模型前缀与套餐额外前缀：规范化、去重、保序（通用在前）。
func MergeCodingModelPrefixes(common, extra []string) []string {
	merged := make([]string, 0, len(common)+len(extra))
	merged = append(merged, common...)
	merged = append(merged, extra...)
	return codingplan.NormalizePrefixes(merged)
}

// EffectiveCodingModelPrefixes 返回套餐实际生效的模型前缀：通用模型 ∪ 计划自身额外前缀。
func EffectiveCodingModelPrefixes(planPrefixes []string) []string {
	return MergeCodingModelPrefixes(GetCodingPlanCommonModelPrefixes(), planPrefixes)
}

// EffectiveSubscriptionModelPrefixes 返回订阅当前生效的模型前缀：后台通用模型前缀 ∪ 订阅快照。
//
// 通用模型前缀是对所有订阅生效的配置，后台新增后存量订阅无需重刷快照即可命中；
// 快照仍保留购买时冻结的计划额外前缀与历史前缀，因此后台移除通用前缀不会回收存量
// 订阅已有的可见模型（快照保底，要下架模型应停用 coding 分组能力行）。
func EffectiveSubscriptionModelPrefixes(snapshotPrefixes []string) []string {
	return MergeCodingModelPrefixes(GetCodingPlanCommonModelPrefixes(), snapshotPrefixes)
}
