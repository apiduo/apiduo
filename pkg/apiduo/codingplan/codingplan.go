// Package codingplan 是 Coding Plan 订阅套餐的纯规则层。
//
// 它只回答三件事：接受哪些协议形状、某个模型名是否命中前缀白名单、一份
// 计划配置是否自洽。配置页保存时的校验、预扣准入时的判断、单元测试里核对
// 的语义都走这一份实现，不各自再写一遍。
//
// 白名单语义（与 docs/apiduo/coding-plan-codex-claude-design.md §2.4 / §5.1 一致）：
//   - 前缀以 `*` 结尾表示通配，`claude-sonnet-*` 匹配以 `claude-sonnet-` 开头的模型；
//   - 不带 `*` 的前缀按精确模型名匹配；
//   - 匹配前双方都做规范化（去首尾空白 + 小写），大小写不能成为绕过手段；
//   - 空模型名、裸 `*` 一律不放行。
package codingplan

import (
	"errors"
	"fmt"
	"strings"
)

// Coding Plan 早期记录的三类文本编码协议路径。
//
// 协议现在跟着模型走：网关支持哪些端点（文本、生图、embedding…）由网关路由与模型白名单决定，
// 这组常量只保留为历史快照 / 令牌协议字段的登记值，不再参与运行时准入。
const (
	ProtocolMessages        = "/v1/messages"
	ProtocolResponses       = "/v1/responses"
	ProtocolChatCompletions = "/v1/chat/completions"
)

// AllProtocols 是历史协议字段的缺省登记全集（套餐快照与令牌默认值）。
var AllProtocols = []string{ProtocolMessages, ProtocolResponses, ProtocolChatCompletions}

var knownProtocols = map[string]struct{}{
	ProtocolMessages:        {},
	ProtocolResponses:       {},
	ProtocolChatCompletions: {},
}

// 稳定业务错误码（设计稿 §8.21）。客户端按错误码判断「不要重试」还是「退避重试」，
// 不依赖人读文案；预扣闸门与接口响应共用同一份常量，避免两处各写字符串。
const (
	CodeTeamNotEnabled            = "coding_team_not_enabled"
	CodeTeamSeatRequired          = "coding_team_seat_required"
	CodeTeamSeatInvalid           = "coding_team_seat_invalid"
	CodeTeamSeatNotActive         = "coding_team_seat_not_active"
	CodeTeamSeatLimitReached      = "coding_team_seat_limit_reached"
	CodeTeamSeatTokenLimitReached = "coding_team_seat_token_limit_reached"
	CodeTeamSeatNameTaken         = "coding_team_seat_name_taken"
	CodeTeamSeatBudgetInvalid     = "coding_team_seat_budget_invalid"
	CodeTeamSeatKindInvalid       = "coding_team_seat_kind_invalid"
	CodeTeamVersionConflict       = "coding_team_version_conflict"
	CodeTeamSeatArchived          = "coding_team_seat_archived"
	CodeTeamSeatInvalidRequest    = "coding_team_seat_invalid_request"
	CodeScopeNotAllowed           = "coding_scope_not_allowed"
	CodeSeatBudgetExhausted       = "coding_seat_budget_exhausted"
	CodeSeatDisabled              = "coding_seat_disabled"

	CodeTokenInvalid             = "coding_token_invalid"
	CodeTokenRequired            = "coding_token_required"
	CodeTokenRevoked             = "coding_token_revoked"
	CodeTokenExpired             = "coding_token_expired"
	CodePlanDisabled             = "coding_plan_disabled"
	CodeSubscriptionMissing      = "coding_subscription_missing"
	CodeSubscriptionExpired      = "coding_subscription_expired"
	CodeProtocolNotAllowed       = "coding_protocol_not_allowed"
	CodeModelNotAllowed          = "coding_model_not_allowed"
	CodeMonthlyQuotaExhausted    = "coding_monthly_quota_exhausted"
	Code5hWindowExhausted        = "coding_5h_window_exhausted"
	CodeWeekWindowExhausted      = "coding_week_window_exhausted"
	CodeSeatConcurrencyExhausted = "coding_seat_concurrency_exhausted"
	CodeConcurrencyExhausted     = "coding_concurrency_exhausted"
	CodeRateLimited              = "coding_rate_limited"
	CodeGateBusy                 = "coding_gate_busy"
	CodeInvalidQuota             = "coding_invalid_quota"
	CodeGateUnavailable          = "coding_gate_unavailable"
	CodeResetUnavailable         = "coding_reset_unavailable"
)

// ErrorSemantics 是一个错误码对应的 HTTP 状态与重试语义。
type ErrorSemantics struct {
	Status    int
	Retryable bool
	// RetryAfterSeconds 是 429 响应建议的 Retry-After 秒数（0 表示不下发）。
	RetryAfterSeconds int
}

// errorSemantics 是错误码 → HTTP 语义的唯一定义。
//
// 零额度、白名单和订阅过期不能落到 5xx：SDK 对 5xx 会自动重试，把「没额度」
// 变成重试风暴。只有闸门自身不可用（Redis 故障）才是 503，且不能被伪装成 429。
var errorSemantics = map[string]ErrorSemantics{
	CodeTeamNotEnabled:            {Status: 403},
	CodeTeamSeatRequired:          {Status: 400},
	CodeTeamSeatInvalid:           {Status: 403},
	CodeTeamSeatNotActive:         {Status: 403},
	CodeTeamSeatLimitReached:      {Status: 409},
	CodeTeamSeatTokenLimitReached: {Status: 409},
	CodeTeamSeatNameTaken:         {Status: 409},
	CodeTeamSeatBudgetInvalid:     {Status: 400},
	CodeTeamSeatKindInvalid:       {Status: 400},
	CodeTeamVersionConflict:       {Status: 409},
	CodeTeamSeatArchived:          {Status: 403},
	CodeTeamSeatInvalidRequest:    {Status: 400},
	CodeScopeNotAllowed:           {Status: 403},
	CodeSeatBudgetExhausted:       {Status: 403},
	CodeSeatDisabled:              {Status: 403},

	CodeTokenInvalid:             {Status: 401, Retryable: false},
	CodeTokenRequired:            {Status: 401, Retryable: false},
	CodeTokenRevoked:             {Status: 403, Retryable: false},
	CodeTokenExpired:             {Status: 403, Retryable: false},
	CodePlanDisabled:             {Status: 403, Retryable: false},
	CodeSubscriptionMissing:      {Status: 403, Retryable: false},
	CodeSubscriptionExpired:      {Status: 403, Retryable: false},
	CodeProtocolNotAllowed:       {Status: 403, Retryable: false},
	CodeModelNotAllowed:          {Status: 403, Retryable: false},
	CodeMonthlyQuotaExhausted:    {Status: 403, Retryable: false},
	Code5hWindowExhausted:        {Status: 429, Retryable: true, RetryAfterSeconds: 60},
	CodeWeekWindowExhausted:      {Status: 429, Retryable: true, RetryAfterSeconds: 300},
	CodeSeatConcurrencyExhausted: {Status: 429, Retryable: true, RetryAfterSeconds: 5},
	CodeConcurrencyExhausted:     {Status: 429, Retryable: true, RetryAfterSeconds: 5},
	// 频控按 60 秒滑动窗口计数，实际 Retry-After 由准入闸门按最早成员到期时间覆盖。
	CodeRateLimited:      {Status: 429, Retryable: true, RetryAfterSeconds: 10},
	CodeGateBusy:         {Status: 429, Retryable: true, RetryAfterSeconds: 1},
	CodeInvalidQuota:     {Status: 400, Retryable: false},
	CodeGateUnavailable:  {Status: 503, Retryable: false},
	CodeResetUnavailable: {Status: 403, Retryable: false},
}

// ErrorSemanticsOf 返回错误码的 HTTP 语义；未知错误码返回 false。
func ErrorSemanticsOf(code string) (ErrorSemantics, bool) {
	semantics, ok := errorSemantics[code]
	return semantics, ok
}

// 滚动窗口默认时长与合法边界：5h / 7d 是默认档，其他窗口长度由计划自行配置。
const (
	DefaultWindowShortSeconds int64 = 5 * 60 * 60
	DefaultWindowLongSeconds  int64 = 7 * 24 * 60 * 60
	MinWindowSeconds          int64 = 60
	MaxWindowSeconds          int64 = 366 * 24 * 60 * 60
	MaxResetLimit                   = 100
	// MaxRPMLimit 是每分钟请求上限（0 表示不限制）的合法上限。
	MaxRPMLimit = 100000
	// 模型白名单的条数上限与单条长度上限，避免配置行无限膨胀。
	MaxModelPrefixes     = 200
	MaxModelPrefixLength = 128
)

// Config 是一份 Coding Plan 配置的业务字段，不含持久化细节。
type Config struct {
	Enabled         bool
	Protocols       []string
	ModelPrefixes   []string
	Window5hQuota   int64
	WindowWeekQuota int64
	// 窗口时长（秒）。0 表示使用默认 5h / 7d；非零必须在合法边界内且短窗口严格短于长窗口。
	WindowShortSeconds   int64
	WindowLongSeconds    int64
	Concurrency          int
	TokenLimit           int
	TeamSeats            int
	SeatTokenLimit       int
	SeatConcurrencyLimit int
	// RPMLimit 是订阅级每分钟请求上限（滑动 60 秒窗口），0 表示不限制。
	RPMLimit int
	// ResetLimit 是每次购买随订阅附带的窗口用量重置次数（0 表示不带）。
	ResetLimit int
}

// NormalizeModelName 统一模型名的比较口径：去首尾空白并转小写。
func NormalizeModelName(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

// NormalizeProtocols 去空、去重并保持顺序；不校验合法性（见 Validate）。
func NormalizeProtocols(protocols []string) []string {
	return normalizeList(protocols)
}

// NormalizePrefixes 去空、去重、转小写并保持顺序；不校验合法性（见 Validate）。
func NormalizePrefixes(prefixes []string) []string {
	return normalizeList(prefixes)
}

func normalizeList(values []string) []string {
	result := make([]string, 0, len(values))
	seen := make(map[string]struct{}, len(values))
	for _, value := range values {
		normalized := NormalizeModelName(value)
		if normalized == "" {
			continue
		}
		if _, ok := seen[normalized]; ok {
			continue
		}
		seen[normalized] = struct{}{}
		result = append(result, normalized)
	}
	return result
}

// Normalize 规范化可自由排版的列表字段（协议、模型前缀）与窗口时长默认值。
//
// 窗口时长只有「未配置（0）」才回落默认值；负数、越界或倒挂的值原样保留，由 Validate 拒绝，
// 避免把一份脏配置静默改成另一种窗口长度。
func Normalize(cfg Config) Config {
	cfg.Protocols = NormalizeProtocols(cfg.Protocols)
	cfg.ModelPrefixes = NormalizePrefixes(cfg.ModelPrefixes)
	if cfg.WindowShortSeconds == 0 {
		cfg.WindowShortSeconds = DefaultWindowShortSeconds
	}
	if cfg.WindowLongSeconds == 0 {
		cfg.WindowLongSeconds = DefaultWindowLongSeconds
	}
	return cfg
}

// MatchPrefix 判断模型名是否命中单条白名单前缀。
func MatchPrefix(prefix, modelName string) bool {
	normalizedPrefix := NormalizeModelName(prefix)
	model := NormalizeModelName(modelName)
	if normalizedPrefix == "" || model == "" {
		return false
	}
	if base, wildcard := strings.CutSuffix(normalizedPrefix, "*"); wildcard {
		// 裸 "*" 等于放行所有模型，不是白名单项；Validate 会拒绝它，这里再防一次。
		return base != "" && strings.HasPrefix(model, base)
	}
	return model == normalizedPrefix
}

// MatchModel 判断模型名是否命中任意一条白名单前缀。
func MatchModel(prefixes []string, modelName string) bool {
	for _, prefix := range prefixes {
		if MatchPrefix(prefix, modelName) {
			return true
		}
	}
	return false
}

// ValidateProtocols 校验协议白名单非空且每一项都是合法协议路径。
func ValidateProtocols(protocols []string) error {
	if len(protocols) == 0 {
		return errors.New("at least one coding protocol is required")
	}
	for _, protocol := range protocols {
		if _, ok := knownProtocols[protocol]; !ok {
			return fmt.Errorf("unsupported coding protocol %q", protocol)
		}
	}
	return nil
}

// ValidateModelPrefixes 校验模型白名单非空且不存在裸 "*" 这样的全放行项。
func ValidateModelPrefixes(prefixes []string) error {
	if len(prefixes) == 0 {
		return errors.New("at least one model prefix is required")
	}
	if len(prefixes) > MaxModelPrefixes {
		return fmt.Errorf("at most %d model prefixes are allowed", MaxModelPrefixes)
	}
	for _, prefix := range prefixes {
		normalized := NormalizeModelName(prefix)
		if normalized == "*" {
			return errors.New(`model prefix "*" would allow every model`)
		}
		if base, wildcard := strings.CutSuffix(normalized, "*"); wildcard && strings.TrimSpace(base) == "" {
			return errors.New(`model prefix "*" would allow every model`)
		}
		if len([]rune(normalized)) > MaxModelPrefixLength {
			return fmt.Errorf("model prefix must be %d characters or fewer", MaxModelPrefixLength)
		}
	}
	return nil
}

func ValidateSeatConcurrencyLimit(limit, concurrency int) error {
	switch {
	case limit < 0 || limit > 1000:
		return errors.New("Coding Plan seat concurrency limit must be between 0 and 1000")
	case concurrency > 0 && limit > concurrency:
		return errors.New("Coding Plan seat concurrency limit cannot exceed the subscription concurrency limit")
	}
	return nil
}

func ValidateTeamLimits(enabled bool, seats, seatLimit, tokenLimit, seatConcurrencyLimit, concurrency int) error {
	switch {
	case !enabled && (seats != 0 || seatLimit != 0 || seatConcurrencyLimit != 0):
		return errors.New("Team limits require a Coding Plan")
	case seats == 0 && seatConcurrencyLimit > 0 && seatConcurrencyLimit <= 1000:
		return errors.New("Coding Plan seat concurrency limit requires team seats")
	case seats != 0 && (seats < 2 || seats > 100):
		return errors.New("Coding Plan team seats must be 0 or between 2 and 100")
	case seatLimit < 0 || seatLimit > 1000:
		return errors.New("Coding Plan seat token limit must be between 0 and 1000")
	case tokenLimit > 0 && tokenLimit < max(seats, seatLimit):
		return errors.New("Coding Plan token limit cannot be lower than team seats or the seat token limit")
	}
	return ValidateSeatConcurrencyLimit(seatConcurrencyLimit, concurrency)
}

// Validate 校验一份配置（内部先规范化，调用方不必先调 Normalize）。
// 关闭态仅校验 Team 字段必须清零。
//
// 窗口与并发约束来自设计稿 §5.2 / §5.3：5h 窗口是短时闸门，周窗口是持续闸门，
// 两者都必须为正且 5h 不超过周窗口，否则「短窗比长窗还宽」会让周窗口形同虚设。
func Validate(cfg Config) error {
	if err := ValidateTeamLimits(cfg.Enabled, cfg.TeamSeats, cfg.SeatTokenLimit, cfg.TokenLimit, cfg.SeatConcurrencyLimit, cfg.Concurrency); err != nil {
		return err
	}
	if !cfg.Enabled {
		return nil
	}
	cfg = Normalize(cfg)
	if err := ValidateProtocols(cfg.Protocols); err != nil {
		return err
	}
	if err := ValidateModelPrefixes(cfg.ModelPrefixes); err != nil {
		return err
	}
	switch {
	case cfg.Window5hQuota <= 0:
		return errors.New("short window quota must be greater than 0")
	case cfg.WindowWeekQuota <= 0:
		return errors.New("long window quota must be greater than 0")
	case cfg.Window5hQuota > cfg.WindowWeekQuota:
		return errors.New("short window quota cannot exceed long window quota")
	case cfg.WindowShortSeconds < MinWindowSeconds:
		return fmt.Errorf("short window duration must be at least %d seconds", MinWindowSeconds)
	case cfg.WindowLongSeconds > MaxWindowSeconds:
		return fmt.Errorf("long window duration cannot exceed %d days", MaxWindowSeconds/86400)
	case cfg.WindowShortSeconds >= cfg.WindowLongSeconds:
		return errors.New("short window duration must be shorter than long window duration")
	case cfg.Concurrency <= 0:
		return errors.New("concurrency limit must be at least 1")
	case cfg.TokenLimit <= 0:
		return errors.New("token limit must be at least 1")
	case cfg.RPMLimit < 0 || cfg.RPMLimit > MaxRPMLimit:
		return fmt.Errorf("requests per minute limit must be between 0 and %d", MaxRPMLimit)
	case cfg.ResetLimit < 0:
		return errors.New("reset limit cannot be negative")
	case cfg.ResetLimit > MaxResetLimit:
		return fmt.Errorf("reset limit cannot exceed %d", MaxResetLimit)
	}
	return nil
}
