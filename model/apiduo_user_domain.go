package model

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/QuantumNous/new-api/common"
)

// 业务域（Domain）是用户管理里的可插拔业务板块：
// 钱包按量、Token Plan 是内置业务域；未来聚合工作台（未来点）、图片站、视频站、
// 无限画布等按 apiduo-studio「三面 + N 独立站」各自作为独立业务域接入。
//
// 设计原则（与 docs/multi-scene-studio-architecture.md §5/§7 对齐）：
// 1. 身份共享、资产隔离：所有业务域挂在同一个用户上，但每个域内的账本按 (site_id, unit_code, pool_tier) 隔离。
// 2. 单位守恒：不同 unit_code 绝不相加；同一量纲只在对应 unit_code + pool_tier 内汇总。
// 3. 插件化：业务域通过 RegisterUserDomainProvider 注册，未启用/未配置的域不会出现在响应和筛选器中。

const (
	UserDomainKindWallet = "wallet"
	UserDomainKindPlan   = "plan"   // 订阅 + 滚动窗口 + 席位（Token Plan 等）
	UserDomainKindLedger = "ledger" // Studio 式多量纲批次账本站点（hub / image / video ...）

	// 通用筛选谓词 kind（跨业务域统一）
	UserDomainFilterHasActive  = "has_active"   // 该业务域有生效中的订阅/权益
	UserDomainFilterExhausted  = "exhausted"    // 该业务域额度耗尽
	UserDomainFilterWindowHigh = "window_high"  // 该业务域高水位（≥80% 或有压力标记）
	UserDomainFilterExpired    = "expired_only" // 曾持有但已全部过期
	UserDomainFilterNone       = "none"         // 无生效资产（含从未持有）
	UserDomainFilterNever      = "never"        // 从未持有该业务域资产
)

// UserDomainFilterOption 描述业务域声明式筛选选项。
type UserDomainFilterOption struct {
	Value string `json:"value"` // 稳定枚举值，后端支持自定义 key
	Label string `json:"label"` // 英文 key，前端 i18n；业务域自定义中文名也可直接放
}

// UserDomainMetric 是业务域摘要中的一个通用指标（单位各自独立）。
type UserDomainMetric struct {
	Label string `json:"label"` // 英文 key 或业务域单位名
	Unit  string `json:"unit"`  // 量纲：quota / point / image_count / video_ms ...
	Value int64  `json:"value"` // 已用/当前值
	Limit int64  `json:"limit"` // 上限；0 = 无上限/不适用
	// DisplayText 若提供（如 "3 张 / 100 张"）则优先展示，避免前端猜单位换算。
	DisplayText string `json:"display_text,omitempty"`
}

// UserDomainSummary 是列表页每个业务域的统一摘要。
type UserDomainSummary struct {
	Domain      string             `json:"domain"`                 // wallet / token_plan / ledger:<site_id>
	Kind        string             `json:"kind"`                   // wallet / plan / ledger
	Active      bool               `json:"active"`                 // 是否有生效订阅/可用额度
	Status      string             `json:"status"`                 // ok / warning / exhausted / expired / idle / disabled
	Badge       string             `json:"badge,omitempty"`        // 右上角徽标文案 key
	Headline    string             `json:"headline"`               // 第一行主标题（如 "Pro + Max" / "基础池 82 张"）
	PrimaryText string             `json:"primary_text,omitempty"` // 主数值文本（已格式化好单位）
	Percent     *int               `json:"percent"`                // 主进度条百分比 0-100，nil 表示不显示进度条
	SubText     string             `json:"sub_text,omitempty"`     // 辅助说明
	Metrics     []UserDomainMetric `json:"metrics,omitempty"`      // 2-4 个小指标
	EndTime     int64              `json:"end_time,omitempty"`
	// Raw 保留各业务域专属原始载荷（Token Plan 为 *UserCodingSummary），供专属面板使用。
	Raw any `json:"raw,omitempty"`
}

// UserDomainPoolSection 是详情抽屉中「配额批次池」区块（原生支持 Studio quota_grants 语义）。
type UserDomainPoolSection struct {
	SiteID    string `json:"site_id,omitempty"`
	PoolTier  string `json:"pool_tier,omitempty"`
	UnitCode  string `json:"unit_code"`
	Title     string `json:"title"` // 展示标题，如 "基础池次卡 · 张"
	Used      int64  `json:"used"`
	Held      int64  `json:"held"` // 预扣冻结中
	Total     int64  `json:"total"`
	Percent   int    `json:"percent"`
	ExpiresAt int64  `json:"expires_at,omitempty"`
	GrantType string `json:"grant_type,omitempty"`
	PoolKind  string `json:"pool_kind"` // subscription / grant_batch / quota_pool
	Status    string `json:"status"`    // active / expired / exhausted
}

// UserDomainItemRow 是详情抽屉中的通用条目（订阅、订单、令牌、席位等），由通用面板直接渲染。
type UserDomainItemRow struct {
	Title    string            `json:"title"`
	Subtitle string            `json:"subtitle,omitempty"`
	Status   string            `json:"status"`           // active / suspended / expired / cancelled / revoked ...
	Fields   map[string]string `json:"fields,omitempty"` // 固定 key 的 key-value 展示（左对齐 label）
	Percent  *int              `json:"percent,omitempty"`
}

// UserDomainDetailSection 是通用详情区块。
type UserDomainDetailSection struct {
	Kind  string                  `json:"kind"` // pools / items
	Title string                  `json:"title"`
	Note  string                  `json:"note,omitempty"`
	Pools []UserDomainPoolSection `json:"pools,omitempty"`
	Items []UserDomainItemRow     `json:"items,omitempty"`
}

// UserDomainActionField 声明式操作表单字段。
type UserDomainActionField struct {
	Name        string   `json:"name"`
	Label       string   `json:"label"` // i18n key 或中文
	Type        string   `json:"type"`  // number / integer / text / select / textarea
	Required    bool     `json:"required"`
	Min         *int64   `json:"min,omitempty"`
	Max         *int64   `json:"max,omitempty"`
	Placeholder string   `json:"placeholder,omitempty"`
	Options     []string `json:"options,omitempty"`
}

// UserDomainActionDescriptor 描述业务域暴露给管理员的运营操作。
type UserDomainActionDescriptor struct {
	ActionKey    string                  `json:"action_key"` // 如 adjust_quota / grant_compensation
	Label        string                  `json:"label"`
	Description  string                  `json:"description,omitempty"`
	Style        string                  `json:"style"`                   // default / destructive
	RequireScope string                  `json:"require_scope,omitempty"` // 声明所需 PAT scope（浏览器管理员会话始终可用）
	Fields       []UserDomainActionField `json:"fields,omitempty"`
	// Endpoint 非空时前端直接调用既有 HTTP 接口（method+path，path 中 {sub_id} 替换为行 ID）。
	Method   string `json:"method,omitempty"`
	Endpoint string `json:"endpoint,omitempty"`
}

// UserDomainActionContext 传给 Provider 的执行上下文。
type UserDomainActionContext struct {
	UserID     int
	SiteID     string
	ActionKey  string
	Reason     string
	Params     map[string]any
	ActorID    int
	ActorRole  int
	IP         string
	GinContext any // *gin.Context 由 controller 传入，避免 model 依赖 gin
}

// UserDomainProvider 业务域插件接口。
type UserDomainProvider interface {
	// Descriptor 返回业务域元数据；Enabled=false 时该域不出现在用户管理中。
	Descriptor() UserDomainDescriptor
	// Summaries 批量返回给定用户的业务域摘要（固定查询次数，不得按用户 N+1 查询）。
	Summaries(ctx context.Context, userIDs []int) map[int]*UserDomainSummary
	// FilterUserIDs 按业务域筛选条件返回命中的用户 ID 集合（nil, nil 表示无匹配）。
	FilterUserIDs(ctx context.Context, filterValue string) ([]int, error)
	// Detail 返回单个用户的业务域详情分区与可用操作。
	Detail(ctx context.Context, userID int) (*UserDomainDetailPayload, error)
	// ExecuteAction 执行运营动作（可选，未实现返回 ErrDomainActionNotSupported）。
	ExecuteAction(ctx context.Context, actx *UserDomainActionContext) (string, error)
}

// UserDomainDescriptor 业务域元数据（下发给前端渲染列头、筛选器、Tab）。
type UserDomainDescriptor struct {
	ID             string                       `json:"id"`               // wallet / token_plan / ledger:img_main
	Kind           string                       `json:"kind"`             // wallet / plan / ledger
	Name           string                       `json:"name"`             // 展示名称（Token Plan / 钱包按量 / 未来工作台 / 图片站）
	Icon           string                       `json:"icon"`             // wallet / zap / layers / sparkles / image / video / box / globe
	Order          int                          `json:"order"`            // 排序权重（越小越靠前）
	ColumnDefault  bool                         `json:"column_default"`   // 是否默认在列表中显示为列（否则进列显隐菜单）
	HasCustomPanel bool                         `json:"has_custom_panel"` // 是否有专属 React 面板（目前仅 token_plan）
	Enabled        bool                         `json:"enabled"`
	Filters        []UserDomainFilterOption     `json:"filters,omitempty"`
	Actions        []UserDomainActionDescriptor `json:"actions,omitempty"`
}

type UserDomainDetailPayload struct {
	DomainID  string                    `json:"domain_id"`
	Summary   *UserDomainSummary        `json:"summary,omitempty"`
	Stats     []UserDomainMetric        `json:"stats,omitempty"`
	Sections  []UserDomainDetailSection `json:"sections,omitempty"`
	Notes     []string                  `json:"notes,omitempty"`
	Available bool                      `json:"available"`
}

var (
	ErrDomainActionNotSupported = errors.New("action is not supported by this business domain")
	ErrDomainActionInvalidParam = errors.New("invalid business domain action parameter")
	ErrDomainNotFound           = errors.New("business domain not found or disabled")
)

// IsSafePublicDomainMessage 判断 Provider 返回的 *common.Message 是否可作为安全文案透传给管理端前端
// （仅允许 domainParamError 产生的参数校验类消息，避免底层 SQL/网络错误被包装后直接暴露给浏览器）。
func IsSafePublicDomainMessage(msg *common.Message) bool {
	return msg != nil && isDomainParamMessage(msg)
}

func isDomainParamMessage(msg *common.Message) bool {
	switch msg.Key {
	case "Missing required field: {{field}}",
		"Unknown field: {{field}}",
		"Field {{field}} must be a valid number",
		"Field {{field}} is out of safe numeric range",
		"Field {{field}} is below minimum {{min}}",
		"Field {{field}} is above maximum {{max}}",
		"Invalid option for field {{field}}",
		"Field {{field}} is too long (maximum 512 characters)",
		"Studio compensation is disabled on the server",
		"Missing idempotency request_id (please refresh the form and retry)",
		"request_id must not exceed 128 characters",
		"request_id may only contain letters, digits, hyphens and underscores",
		"Reason must be between 4 and 500 characters",
		"Invalid unit_code",
		"Unsupported unit_code: {{unit}}",
		"Compensation amount must be an integer between 1 and 100,000,000",
		"pool_tier must not exceed 24 characters",
		"expires_days must be an integer between 0 and 3650",
		"This site only uses native unit(s) {{units}}; cross-unit compensation is not allowed",
		"This user maps to multiple accounts on the target site (mapping conflict); compensation was refused",
		"This user is not bound to an account on the target site; cannot grant compensation":
		return true
	}
	return false
}

// domainParamError 标记属于用户输入校验失败的业务错误；携带 common.Message 供 controller 通过 message_key 走 7 语 i18n。
// 非此类错误按内部/外部依赖错误隐藏细节，不向客户端泄露 SQL 或外部连接信息。
func domainParamError(key string, params ...map[string]any) error {
	var p map[string]any
	if len(params) > 0 {
		p = params[0]
	}
	return fmt.Errorf("%w: %w", ErrDomainActionInvalidParam, common.NewMessage(key, p))
}

var userDomainRegistry = struct {
	sync.RWMutex
	providers map[string]UserDomainProvider
}{providers: make(map[string]UserDomainProvider)}

// RegisterUserDomainProvider 注册或覆盖一个业务域插件（内置域在 init 中注册，扩展域按配置动态挂载）。
func RegisterUserDomainProvider(p UserDomainProvider) {
	if p == nil {
		return
	}
	d := p.Descriptor()
	userDomainRegistry.Lock()
	userDomainRegistry.providers[d.ID] = p
	userDomainRegistry.Unlock()
}

func GetUserDomainProvider(domainID string) (UserDomainProvider, bool) {
	userDomainRegistry.RLock()
	p, ok := userDomainRegistry.providers[domainID]
	userDomainRegistry.RUnlock()
	return p, ok && domainEnabledForRuntime(p.Descriptor())
}

func domainEnabledForRuntime(d UserDomainDescriptor) bool {
	if d.ID == "token_plan" {
		return tokenPlanAdminDomainVisible()
	}
	return d.Enabled
}

// EnabledUserDomainDescriptors 按 Order 排序返回所有启用的业务域。
func EnabledUserDomainDescriptors() []UserDomainDescriptor {
	userDomainRegistry.RLock()
	defer userDomainRegistry.RUnlock()
	out := make([]UserDomainDescriptor, 0, len(userDomainRegistry.providers))
	for _, p := range userDomainRegistry.providers {
		d := p.Descriptor()
		// 运行期动态启用判断（Token Plan 售卖暂停时存量客户仍需可见；DB 未就绪时安全跳过）
		d.Enabled = domainEnabledForRuntime(d)
		if d.Enabled {
			if d.Filters == nil {
				d.Filters = standardDomainFilters(d.Kind)
			}
			out = append(out, d)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Order != out[j].Order {
			return out[i].Order < out[j].Order
		}
		return out[i].ID < out[j].ID
	})
	return out
}

func standardDomainFilters(kind string) []UserDomainFilterOption {
	opts := []UserDomainFilterOption{
		{Value: UserDomainFilterHasActive, Label: "Has active subscription"},
		{Value: UserDomainFilterExhausted, Label: "Plan quota exhausted"},
	}
	if kind == UserDomainKindPlan || kind == UserDomainKindLedger {
		opts = append(opts, UserDomainFilterOption{Value: UserDomainFilterWindowHigh, Label: "Window usage ≥ 80%"})
	}
	opts = append(opts,
		UserDomainFilterOption{Value: UserDomainFilterExpired, Label: "Expired plans only (churn risk)"},
		UserDomainFilterOption{Value: UserDomainFilterNone, Label: "No active plan (all)"},
		UserDomainFilterOption{Value: UserDomainFilterNever, Label: "Never subscribed (pay-as-you-go only)"},
	)
	return opts
}

// ValidateDomainAction 按 ActionDescriptor 声明校验必填/范围/枚举，并提取字符串形式的 reason。
func ValidateDomainAction(desc UserDomainActionDescriptor, params map[string]any, reason string) error {
	allowed := make(map[string]UserDomainActionField, len(desc.Fields))
	for _, f := range desc.Fields {
		allowed[f.Name] = f
		if !f.Required {
			continue
		}
		v, ok := params[f.Name]
		if !ok || v == nil || ((f.Type == "text" || f.Type == "textarea" || f.Type == "select") && strings.TrimSpace(fmt.Sprint(v)) == "") {
			return domainParamError("Missing required field: {{field}}", map[string]any{"field": f.Label})
		}
	}
	for k := range params {
		if k == "reason" || k == "request_id" {
			continue
		}
		f, ok := allowed[k]
		if !ok {
			return domainParamError("Unknown field: {{field}}", map[string]any{"field": k})
		}
		switch f.Type {
		case "number", "integer":
			num, ok := toFloat64Safe(params[k])
			if !ok || (f.Type == "integer" && math.Trunc(num) != num) {
				return domainParamError("Field {{field}} must be a valid number", map[string]any{"field": f.Label})
			}
			// float64 只能精确表示 |n| <= 2^53 的整数，超过该范围先拒绝，避免精度误差绕过 min/max 校验。
			if math.Abs(num) > 1<<53 {
				return domainParamError("Field {{field}} is out of safe numeric range", map[string]any{"field": f.Label})
			}
			if f.Min != nil && num < float64(*f.Min) {
				return domainParamError("Field {{field}} is below minimum {{min}}", map[string]any{"field": f.Label, "min": *f.Min})
			}
			if f.Max != nil && num > float64(*f.Max) {
				return domainParamError("Field {{field}} is above maximum {{max}}", map[string]any{"field": f.Label, "max": *f.Max})
			}
		case "select":
			s := fmt.Sprint(params[k])
			found := false
			for _, opt := range f.Options {
				if opt == s {
					found = true
					break
				}
			}
			if !found {
				return domainParamError("Invalid option for field {{field}}", map[string]any{"field": f.Label})
			}
		case "text", "textarea":
			s := fmt.Sprint(params[k])
			if len([]rune(s)) > 512 {
				return domainParamError("Field {{field}} is too long (maximum 512 characters)", map[string]any{"field": f.Label})
			}
		}
	}
	return nil
}

func toFloat64Safe(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, !math.IsNaN(n) && !math.IsInf(n, 0)
	case float32:
		f := float64(n)
		return f, !math.IsNaN(f) && !math.IsInf(f, 0)
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case int32:
		return float64(n), true
	case json.Number:
		f, err := strconv.ParseFloat(string(n), 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case string:
		s := strings.TrimSpace(n)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	}
	return 0, false
}

// UnregisterUserDomainProviderForTest 仅供测试清理动态注册的测试业务域。
func UnregisterUserDomainProviderForTest(id string) {
	userDomainRegistry.Lock()
	delete(userDomainRegistry.providers, id)
	userDomainRegistry.Unlock()
}
