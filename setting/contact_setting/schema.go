// APIDUO:contact-support: own package. Three-layer contact & support configuration.
package contact_setting

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
)

// 第一期只对主站开放（site_key = "main"）。数据结构按 site_key 三层继承建模，
// 后续开放其它站点只需调整 RolloutSiteKeys 并在 APIDUO_BRAND_SITES_JSON 中配置对应 Host。
const (
	MainSiteKey = "main"
)

// RolloutSiteKeys 当前允许公开渲染的站点白名单。首期仅主站 main。
var RolloutSiteKeys = []string{MainSiteKey}

func IsRolledOutSite(siteKey string) bool {
	return slices.Contains(RolloutSiteKeys, NormalizeSiteKey(siteKey))
}

// NormalizeSiteKey 规范化 site_key。空值一律归主站。
func NormalizeSiteKey(siteKey string) string {
	siteKey = strings.ToLower(strings.TrimSpace(siteKey))
	if siteKey == "" {
		return MainSiteKey
	}
	return siteKey
}

// Item 是一个渠道卡片实例。Fields 仅承载该类型 Schema 声明过的字段。
type Item struct {
	ID      string         `json:"id"`
	Type    string         `json:"type"`
	Enabled bool           `json:"enabled"`
	Fields  map[string]any `json:"fields"`
}

// Section 是展示与继承的最小原子单位：一个分组。
type Section struct {
	ID      string `json:"id"`
	Title   string `json:"title"`
	Desc    string `json:"desc,omitempty"`
	Icon    string `json:"icon,omitempty"`
	Layout  string `json:"layout"` // cards | hero-qr | social-grid | stack
	Cols    int    `json:"cols"`
	Accent  string `json:"accent"` // brand | wecom | ink
	Enabled bool   `json:"enabled"`
	Scope   string `json:"scope,omitempty"` // 如 biz：用于分类锚点聚合
	Items   []Item `json:"items"`

	// 运行时计算来源（仅响应中输出，持久化时不依赖）：
	Origin      string `json:"origin,omitempty"`         // global | profile | site
	IsNewInSite bool   `json:"is_new_in_site,omitempty"` // 仅在本站覆盖层存在的分组
	Overridden  bool   `json:"overridden,omitempty"`     // 覆盖了同 ID 模板分组
}

// Placements 展示位开关。
type Placements struct {
	Home        bool `json:"home"`
	ContactPage bool `json:"contact_page"`
	HeaderLink  bool `json:"header_link"`
	FooterIcons bool `json:"footer_icons"`
	ConsoleHelp bool `json:"console_help"`
}

// InquiriesConfig 需求单与内部通知（webhook 仅管理面可见，公开接口剥离）。
type InquiriesConfig struct {
	FormEnabled      bool   `json:"form_enabled"`
	WecomWebhook     string `json:"wecom_webhook,omitempty"` // 企业内部群机器人（绝不公开下发）
	IPRateLimitPerHr int    `json:"ip_rate_limit_per_hr"`
}

// Layer 一层配置（Global 或 Profile 或 SiteOverride）。
// 对 SiteOverride：Fields 中未出现的顶层字段继续向下继承；Sections 中出现的 id 整组替换。
type Layer struct {
	Fields   map[string]any      `json:"fields,omitempty"`
	Sections map[string]*Section `json:"sections,omitempty"`
	Order    []string            `json:"order,omitempty"` // 该层显式声明的分组展示顺序（有序）
}

type Tree struct {
	Global   Layer            `json:"global"`
	Profiles map[string]Layer `json:"profiles"`
	Sites    map[string]Layer `json:"sites"`
}

type ProfileMeta struct {
	Key    string `json:"key"`
	Label  string `json:"label"`
	Target string `json:"target"`
}

// ResolvedConfig 是按 site_key 求值后的完整三层合并结果（管理面/内部）。
type ResolvedConfig struct {
	SiteKey       string            `json:"site_key"`
	ProfileKey    string            `json:"profile_key"`
	ProfileLabel  string            `json:"profile_label"`
	Title         string            `json:"title"`
	Subtitle      string            `json:"subtitle"`
	Enabled       bool              `json:"enabled"`
	FallbackEmail string            `json:"fallback_email"`
	ReplyHours    string            `json:"reply_hours"`
	BizSLA        string            `json:"biz_sla"`
	Placements    Placements        `json:"placements"`
	Inquiries     InquiriesConfig   `json:"-"` // 不直接序列化到公开接口
	HasForm       bool              `json:"has_form"`
	RateLimit     int               `json:"-"`
	Sections      []Section         `json:"sections"`
	FieldOrigins  map[string]string `json:"field_origins"`
}

// PublicConfig 是给前台浏览器 / 未登录访客的净化快照。
type PublicConfig struct {
	Enabled       bool       `json:"enabled"`
	SiteKey       string     `json:"site_key"`
	RolledOut     bool       `json:"rolled_out"`
	ProfileKey    string     `json:"profile_key,omitempty"`
	Title         string     `json:"title"`
	Subtitle      string     `json:"subtitle"`
	FallbackEmail string     `json:"fallback_email"`
	ReplyHours    string     `json:"reply_hours"`
	BizSLA        string     `json:"biz_sla"`
	Placements    Placements `json:"placements"`
	HasForm       bool       `json:"has_form"`
	FormIPLimit   int        `json:"-"`
	Sections      []Section  `json:"sections"`
}

// ── ChannelType 注册表（Schema） ─────────────────────────────────────

type FieldSpec struct {
	Key         string      `json:"key"`
	Label       string      `json:"label"` // 英文源串（i18n key）
	Type        string      `json:"type"`  // text | url | email | number | select | textarea | switch
	Required    bool        `json:"required,omitempty"`
	Span        string      `json:"span,omitempty"` // full | half
	Options     [][2]string `json:"options,omitempty"`
	Placeholder string      `json:"placeholder,omitempty"`
	Hint        string      `json:"hint,omitempty"`
	Rows        int         `json:"rows,omitempty"`
	MaxLen      int         `json:"max_len,omitempty"`
}

type ChannelTypeSpec struct {
	Type     string      `json:"type"`
	Label    string      `json:"label"`
	Badge    string      `json:"badge"`
	Action   string      `json:"action"`              // qr | link | copyEmail | form | openAI | bannerLink | none
	BrandKey string      `json:"brand_key,omitempty"` // 默认图标品牌
	Fields   []FieldSpec `json:"fields"`
}

func (s FieldSpec) defaultString() string {
	if len(s.Options) > 0 {
		return s.Options[0][0]
	}
	return ""
}

var channelTypes = []ChannelTypeSpec{
	{
		Type: "wecom_group", Label: "WeCom group QR code", Badge: "Community", Action: "qr", BrandKey: "wecom",
		Fields: []FieldSpec{
			{Key: "name", Label: "Group name", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "qr_type", Label: "QR code type", Type: "select", Span: "half", Options: [][2]string{{"livecode", "WeCom live code (long-lived)"}, {"kf", "WeCom 1-on-1 contact card"}, {"temp7d", "Standard 7-day group QR code"}}},
			{Key: "qr_url", Label: "QR code image URL (https only)", Type: "url", Required: true, Span: "full", Hint: "Only https:// URLs are accepted. Prefer WeCom live codes to avoid 7-day expiry."},
			{Key: "members", Label: "Member scale label", Type: "text", Span: "half", MaxLen: 40, Placeholder: "428 / 500"},
			{Key: "updated", Label: "Last updated label", Type: "text", Span: "half", MaxLen: 32, Placeholder: "2027-01-01"},
			{Key: "expiry_days", Label: "Days remaining (for 7-day codes)", Type: "number", Span: "half"},
			{Key: "tags", Label: "Tags (comma separated)", Type: "text", Span: "full", MaxLen: 120},
			{Key: "desc", Label: "Group description", Type: "textarea", Span: "full", Rows: 2, MaxLen: 300},
			{Key: "button_text", Label: "Button label override", Type: "text", Span: "half", MaxLen: 40},
		},
	},
	{
		Type: "wecom_kf", Label: "WeCom 1-on-1 support", Badge: "Direct", Action: "qr", BrandKey: "kf",
		Fields: []FieldSpec{
			{Key: "name", Label: "Support name", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "qr_url", Label: "WeCom contact QR image URL (https only)", Type: "url", Required: true, Span: "full"},
			{Key: "tags", Label: "Tags (comma separated)", Type: "text", Span: "full", MaxLen: 120},
			{Key: "desc", Label: "Service scope description", Type: "textarea", Span: "full", Rows: 2, MaxLen: 300},
		},
	},
	{
		Type: "qr_card", Label: "Follow QR card (Official Account etc.)", Badge: "Scan", Action: "qr", BrandKey: "wechat",
		Fields: []FieldSpec{
			{Key: "name", Label: "Account name", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "handle", Label: "Account ID", Type: "text", Span: "half", MaxLen: 80},
			{Key: "qr_url", Label: "QR code image URL (https only)", Type: "url", Required: true, Span: "full"},
			{Key: "footer_text", Label: "Caption below QR", Type: "text", Span: "half", MaxLen: 40},
			{Key: "desc", Label: "Short description", Type: "text", Span: "full", MaxLen: 160},
		},
	},
	{
		Type: "social_link", Label: "Social media profile link", Badge: "Social", Action: "link",
		Fields: []FieldSpec{
			{Key: "name", Label: "Platform name", Type: "text", Required: true, Span: "half", MaxLen: 40},
			{Key: "brand", Label: "Brand icon", Type: "select", Span: "half", Options: [][2]string{{"douyin", "Douyin"}, {"xhs", "Xiaohongshu"}, {"bili", "Bilibili"}, {"zhihu", "Zhihu"}, {"video", "WeChat Channels"}, {"x", "X"}, {"github", "GitHub"}, {"globe", "Generic globe"}}},
			{Key: "handle", Label: "Handle / nickname", Type: "text", Span: "half", MaxLen: 80},
			{Key: "url", Label: "Profile URL (https only)", Type: "url", Required: true, Span: "full"},
			{Key: "desc", Label: "Description", Type: "text", Span: "full", MaxLen: 160},
		},
	},
	{
		Type: "community_card", Label: "Other community (QQ / Feishu / Discord / Telegram)", Badge: "Community", Action: "link",
		Fields: []FieldSpec{
			{Key: "name", Label: "Community name", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "platform", Label: "Platform", Type: "select", Span: "half", Options: [][2]string{{"qq", "QQ"}, {"feishu", "Feishu"}, {"discord", "Discord"}, {"tg", "Telegram"}, {"github", "GitHub"}}},
			{Key: "sub", Label: "Group number / invite note", Type: "text", Span: "full", MaxLen: 120},
			{Key: "url", Label: "Join / community URL (https only)", Type: "url", Required: true, Span: "full"},
			{Key: "desc", Label: "Notes", Type: "text", Span: "full", MaxLen: 200},
		},
	},
	{
		Type: "contact_card", Label: "Business / email contact card", Badge: "Business", Action: "copyEmail", BrandKey: "mail",
		Fields: []FieldSpec{
			{Key: "title", Label: "Title", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "email", Label: "Contact email", Type: "email", Required: true, Span: "half"},
			{Key: "sub", Label: "Subtitle", Type: "text", Span: "full", MaxLen: 120},
			{Key: "icon", Label: "Icon", Type: "select", Span: "half", Options: [][2]string{{"briefcase", "Briefcase"}, {"fileText", "File / invoice"}, {"globe", "Globe / media"}, {"shieldAlert", "Security shield"}, {"users", "Team / seats"}, {"mail", "Mail"}}},
			{Key: "sla", Label: "Response time label", Type: "text", Span: "half", MaxLen: 60},
			{Key: "scope", Label: "What to send here", Type: "textarea", Span: "full", Rows: 2, MaxLen: 300},
		},
	},
	{
		Type: "form_card", Label: "Business inquiry form card", Badge: "Form", Action: "form",
		Fields: []FieldSpec{
			{Key: "title", Label: "Title", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "button_text", Label: "Button text", Type: "text", Span: "half", MaxLen: 40},
			{Key: "sub", Label: "Subtitle", Type: "text", Span: "full", MaxLen: 120},
			{Key: "desc", Label: "Description", Type: "textarea", Span: "full", Rows: 2, MaxLen: 240},
		},
	},
	{
		Type: "ai_entry", Label: "AI assistant entry card", Badge: "AI", Action: "openAI", BrandKey: "bot",
		Fields: []FieldSpec{
			{Key: "title", Label: "Title", Type: "text", Span: "half", MaxLen: 60},
			{Key: "button_text", Label: "Button label", Type: "text", Span: "half", MaxLen: 40},
			{Key: "desc", Label: "Capability description", Type: "textarea", Span: "full", Rows: 2, MaxLen: 260},
			{Key: "prompts", Label: "Suggested prompts (separated by | )", Type: "textarea", Span: "full", Rows: 3, MaxLen: 600},
		},
	},
	{
		Type: "status_banner", Label: "Campaign / notice banner (time-windowed)", Badge: "Banner", Action: "bannerLink",
		Fields: []FieldSpec{
			{Key: "title", Label: "Headline", Type: "text", Required: true, Span: "full", MaxLen: 120},
			{Key: "desc", Label: "Subtext", Type: "text", Span: "full", MaxLen: 240},
			{Key: "level", Label: "Tone", Type: "select", Span: "half", Options: [][2]string{{"brand", "Brand blue"}, {"warn", "Amber warning"}, {"success", "Green success"}, {"info", "Info blue"}}},
			{Key: "button_text", Label: "Button label", Type: "text", Span: "half", MaxLen: 40},
			{Key: "url", Label: "Target URL (https:// or / path)", Type: "text", Span: "full", MaxLen: 400},
			{Key: "starts_at", Label: "Starts at (RFC3339 or YYYY-MM-DDTHH:mm, optional)", Type: "text", Span: "half", MaxLen: 40},
			{Key: "ends_at", Label: "Ends at (auto-hides after this time, optional)", Type: "text", Span: "half", MaxLen: 40},
		},
	},
	{
		Type: "link_card", Label: "Quick link card", Badge: "Link", Action: "link",
		Fields: []FieldSpec{
			{Key: "title", Label: "Title", Type: "text", Required: true, Span: "half", MaxLen: 80},
			{Key: "sub", Label: "Subtitle", Type: "text", Span: "half", MaxLen: 80},
			{Key: "url", Label: "Link (https:// or / path)", Type: "text", Required: true, Span: "full", MaxLen: 400},
			{Key: "desc", Label: "Description", Type: "text", Span: "full", MaxLen: 200},
		},
	},
	{
		Type: "info_card", Label: "Notice / anti-fraud statement", Badge: "Notice", Action: "none",
		Fields: []FieldSpec{
			{Key: "title", Label: "Title", Type: "text", Required: true, Span: "full", MaxLen: 80},
			{Key: "desc", Label: "Body text", Type: "textarea", Required: true, Span: "full", Rows: 3, MaxLen: 500},
			{Key: "tone", Label: "Tone", Type: "select", Span: "half", Options: [][2]string{{"warn", "Amber"}, {"brand", "Brand"}, {"neutral", "Neutral"}}},
		},
	},
}

var channelTypeByKey = func() map[string]ChannelTypeSpec {
	m := make(map[string]ChannelTypeSpec, len(channelTypes))
	for _, c := range channelTypes {
		m[c.Type] = c
	}
	return m
}()

func ChannelTypes() []ChannelTypeSpec {
	out := make([]ChannelTypeSpec, len(channelTypes))
	copy(out, channelTypes)
	return out
}

func LookupChannelType(t string) (ChannelTypeSpec, bool) {
	spec, ok := channelTypeByKey[t]
	return spec, ok
}

func Profiles() []ProfileMeta {
	return []ProfileMeta{
		{Key: "dev-api", Label: "Developer API template (dev-api)", Target: "Main API gateway and developer API sites"},
		{Key: "client-plan", Label: "Client subscription & credits template (client-plan)", Target: "Coding Plan / WorkBuddy credits sites (reserved for later rollout)"},
		{Key: "studio-workbench", Label: "Web workbench template (studio-workbench)", Target: "Browser-only creative workbench sites (reserved for later rollout)"},
	}
}

func KnownProfile(key string) bool {
	for _, p := range Profiles() {
		if p.Key == key {
			return true
		}
	}
	return false
}

// ── 校验与规范化（严格白名单字段 + 安全 URL + 长度上限） ─────────────

var (
	idRe         = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,64}$`)
	sectionIDRe  = regexp.MustCompile(`^sec_[a-z0-9_]{1,56}$`)
	emailRe      = regexp.MustCompile(`^[A-Za-z0-9._%+\-]+@[A-Za-z0-9.\-]+\.[A-Za-z]{2,}$`)
	maxBodyBytes = 512 * 1024
)

func strField(fields map[string]any, key string) string {
	v, ok := fields[key]
	if !ok || v == nil {
		return ""
	}
	switch x := v.(type) {
	case string:
		return x
	case float64:
		return strings.TrimRight(strings.TrimRight(fmt.Sprintf("%f", x), "0"), ".")
	case int:
		return fmt.Sprintf("%d", x)
	default:
		return ""
	}
}

func numField(fields map[string]any, key string, def int) int {
	v, ok := fields[key]
	if !ok || v == nil {
		return def
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case int:
		return x
	case string:
		var n int
		_, _ = fmt.Sscanf(x, "%d", &n)
		return n
	default:
		return def
	}
}

func isSafeImageURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1024 {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return false
	}
	if strings.Contains(raw, "@") || strings.Contains(u.Host, ":") && strings.HasSuffix(u.Host, ":443") == false {
		// 允许标准 https 端口显式指定，但禁用户信息（防钓鱼混淆）
	}
	return !strings.Contains(u.Host, "@") && u.User == nil
}

func isSafeLinkURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" || len(raw) > 1024 {
		return false
	}
	if strings.HasPrefix(raw, "/") {
		return !strings.HasPrefix(raw, "//") && !strings.Contains(raw, "\\")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.User != nil {
		return false
	}
	return true
}

func sanitizeTimeWindow(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	for _, layout := range []string{time.RFC3339, "2006-01-02T15:04:05", "2006-01-02T15:04", "2006-01-02 15:04:05", "2006-01-02 15:04"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			// RFC3339 with Z / ±HH:MM carries its own offset; convert to local wall time before formatting
			// so window comparison against time.Local wall strings stays correct and idempotent.
			return t.In(time.Local).Format("2006-01-02T15:04:05"), nil
		}
	}
	return "", fmt.Errorf("invalid datetime format: %s", raw)
}

// NormalizeItem 按类型 Schema 剥离未声明字段并规范化类型。
func NormalizeItem(raw Item) (Item, error) {
	spec, ok := LookupChannelType(raw.Type)
	if !ok {
		return Item{}, fmt.Errorf("unsupported channel type %q", raw.Type)
	}
	out := Item{ID: strings.TrimSpace(raw.ID), Type: raw.Type, Enabled: raw.Enabled, Fields: map[string]any{}}
	if !idRe.MatchString(out.ID) {
		return Item{}, fmt.Errorf("invalid item id %q (allowed [a-zA-Z0-9_-], max 64)", out.ID)
	}
	allowedKeys := make(map[string]FieldSpec, len(spec.Fields))
	for _, f := range spec.Fields {
		allowedKeys[f.Key] = f
		val, exists := raw.Fields[f.Key]
		if !exists || val == nil {
			continue
		}
		switch f.Type {
		case "switch":
			b, ok := val.(bool)
			if !ok {
				return Item{}, fmt.Errorf("field %s of item %s must be boolean", f.Key, out.ID)
			}
			out.Fields[f.Key] = b
		case "number":
			n := numField(raw.Fields, f.Key, 0)
			if n < 0 || n > 100000 {
				return Item{}, fmt.Errorf("field %s of item %s out of range (0..100000)", f.Key, out.ID)
			}
			out.Fields[f.Key] = n
		case "select":
			s := strField(raw.Fields, f.Key)
			if len(f.Options) > 0 {
				valid := slices.ContainsFunc(f.Options, func(o [2]string) bool { return o[0] == s })
				if s != "" && !valid {
					return Item{}, fmt.Errorf("field %s has unsupported option %q", f.Key, s)
				}
				if s == "" {
					s = f.Options[0][0]
				}
			}
			out.Fields[f.Key] = s
		default:
			s := strField(raw.Fields, f.Key)
			s = strings.TrimSpace(s)
			maxLen := f.MaxLen
			if maxLen <= 0 {
				maxLen = 500
			}
			if len([]rune(s)) > maxLen {
				return Item{}, fmt.Errorf("field %s of item %s exceeds max length %d", f.Key, out.ID, maxLen)
			}
			out.Fields[f.Key] = s
		}
	}
	for _, f := range spec.Fields {
		if _, exists := out.Fields[f.Key]; !exists {
			switch f.Type {
			case "select":
				out.Fields[f.Key] = f.defaultString()
			case "switch":
				out.Fields[f.Key] = false
			case "number":
				out.Fields[f.Key] = 0
			default:
				out.Fields[f.Key] = ""
			}
		}
	}

	// 条件必填：禁用（enabled=false）的渠道允许暂时缺图，启用态则严格要求。
	qrType := strField(out.Fields, "qr_type")
	if raw.Enabled {
		for _, f := range spec.Fields {
			if f.Required {
				if strField(out.Fields, f.Key) == "" {
					return Item{}, fmt.Errorf("%s is required for enabled item %s", f.Label, out.ID)
				}
			}
		}
		if f, ok := fieldByKey(spec, "qr_url"); ok && f.Type == "url" {
			if q, ok := out.Fields["qr_url"].(string); ok && q != "" {
				if !isSafeImageURL(q) {
					return Item{}, fmt.Errorf("QR image URL of item %s must be a valid https:// URL (http/data/base64 are not allowed)", out.ID)
				}
			}
		}
	}
	// 只要非空，URL/Email 字段一律严格校验（即使 disabled 也不能存恶意协议）
	for _, f := range spec.Fields {
		switch f.Type {
		case "url":
			if q := strField(out.Fields, f.Key); q != "" && !isSafeImageURL(q) {
				return Item{}, fmt.Errorf("field %s must be a valid https:// URL", f.Label)
			}
		case "email":
			if e := strField(out.Fields, f.Key); e != "" {
				if !emailRe.MatchString(e) || len(e) > 200 {
					return Item{}, fmt.Errorf("invalid email %q in item %s", e, out.ID)
				}
			}
		}
	}
	if raw.Type == "link_card" || raw.Type == "status_banner" {
		u := strField(out.Fields, "url")
		if u != "" && !isSafeLinkURL(u) {
			return Item{}, fmt.Errorf("target URL of item %s must start with https:// or a single / (javascript: and // are forbidden)", out.ID)
		}
	}
	if raw.Type == "status_banner" {
		for _, k := range []string{"starts_at", "ends_at"} {
			v, err := sanitizeTimeWindow(strField(out.Fields, k))
			if err != nil {
				return Item{}, fmt.Errorf("%s of item %s: %w", k, out.ID, err)
			}
			out.Fields[k] = v
		}
		start := strField(out.Fields, "starts_at")
		end := strField(out.Fields, "ends_at")
		if start != "" && end != "" && end <= start {
			return Item{}, fmt.Errorf("ends_at must be later than starts_at for item %s", out.ID)
		}
	}
	_ = qrType
	if tags := strField(out.Fields, "tags"); tags != "" {
		parts := strings.Split(tags, ",")
		if len(parts) > 6 {
			return Item{}, fmt.Errorf("item %s has too many tags (max 6)", out.ID)
		}
	}
	return out, nil
}

func fieldByKey(spec ChannelTypeSpec, key string) (FieldSpec, bool) {
	for _, f := range spec.Fields {
		if f.Key == key {
			return f, true
		}
	}
	return FieldSpec{}, false
}

func NormalizeSection(raw *Section) (Section, error) {
	if raw == nil {
		return Section{}, errors.New("section must not be null")
	}
	out := Section{
		ID: strings.TrimSpace(raw.ID), Title: strings.TrimSpace(raw.Title),
		Desc: strings.TrimSpace(raw.Desc), Icon: strings.TrimSpace(raw.Icon),
		Layout: raw.Layout, Cols: raw.Cols, Accent: raw.Accent, Enabled: raw.Enabled,
		Scope: strings.TrimSpace(raw.Scope), Items: make([]Item, 0, len(raw.Items)),
	}
	if !sectionIDRe.MatchString(out.ID) {
		return Section{}, fmt.Errorf("invalid section id %q (must match ^sec_[a-z0-9_]{1,56}$)", out.ID)
	}
	if out.Title == "" || len([]rune(out.Title)) > 80 {
		return Section{}, errors.New("section title is required and must be <= 80 characters")
	}
	if len([]rune(out.Desc)) > 300 || len([]rune(out.Icon)) > 32 || len([]rune(out.Scope)) > 40 {
		return Section{}, errors.New("section desc/icon/scope exceeds length limit")
	}
	switch out.Layout {
	case "", "cards":
		out.Layout = "cards"
	case "hero-qr", "social-grid", "stack":
	default:
		return Section{}, fmt.Errorf("unsupported section layout %q", out.Layout)
	}
	if out.Cols <= 0 {
		out.Cols = 2
	}
	if out.Cols < 1 || out.Cols > 4 {
		return Section{}, errors.New("section cols must be between 1 and 4")
	}
	switch out.Accent {
	case "":
		out.Accent = "brand"
	case "brand", "wecom", "ink":
	default:
		return Section{}, fmt.Errorf("unsupported section accent %q", out.Accent)
	}
	if len(raw.Items) > 30 {
		return Section{}, errors.New("a section may contain at most 30 items")
	}
	seen := map[string]bool{}
	for _, it := range raw.Items {
		nIt, err := NormalizeItem(it)
		if err != nil {
			return Section{}, err
		}
		if seen[nIt.ID] {
			return Section{}, fmt.Errorf("duplicate item id %q within section %s", nIt.ID, out.ID)
		}
		seen[nIt.ID] = true
		out.Items = append(out.Items, nIt)
	}
	return out, nil
}

func normalizePlacements(raw map[string]any, base Placements) Placements {
	p := base
	read := func(k string, dst bool) bool {
		v, ok := raw[k]
		if !ok || v == nil {
			return dst
		}
		b, ok := v.(bool)
		if !ok {
			return dst
		}
		return b
	}
	p.Home = read("home", p.Home)
	p.ContactPage = read("contact_page", p.ContactPage)
	p.HeaderLink = read("header_link", p.HeaderLink)
	p.FooterIcons = read("footer_icons", p.FooterIcons)
	p.ConsoleHelp = read("console_help", p.ConsoleHelp)
	return p
}

// SanitizeLayer 严格规范化一层（白名单字段，未知字段一律丢弃，防止写入 JSON 垃圾与巨型包）。
func SanitizeLayer(in Layer) (Layer, error) {
	out := Layer{Fields: map[string]any{}, Sections: map[string]*Section{}}
	if v, ok := in.Fields["profile"]; ok && v != nil {
		p := strField(map[string]any{"v": v}, "v")
		if !KnownProfile(p) {
			return Layer{}, fmt.Errorf("unknown profile %q", p)
		}
		out.Fields["profile"] = p
	}
	for _, k := range []string{"title", "subtitle", "fallback_email", "reply_hours", "biz_sla"} {
		if v, ok := in.Fields[k]; ok && v != nil {
			s := strings.TrimSpace(strField(map[string]any{"v": v}, "v"))
			limit := 200
			if k == "title" {
				limit = 80
			}
			if len([]rune(s)) > limit {
				return Layer{}, fmt.Errorf("field %s exceeds max length %d", k, limit)
			}
			if k == "fallback_email" && s != "" && !emailRe.MatchString(s) {
				return Layer{}, fmt.Errorf("invalid fallback_email %q", s)
			}
			out.Fields[k] = s
		}
	}
	if v, ok := in.Fields["enabled"]; ok && v != nil {
		b, ok := v.(bool)
		if !ok {
			return Layer{}, errors.New("enabled must be boolean")
		}
		out.Fields["enabled"] = b
	}
	if v, ok := in.Fields["placements"]; ok && v != nil {
		rawMap, ok := v.(map[string]any)
		if !ok {
			return Layer{}, errors.New("placements must be an object")
		}
		p := normalizePlacements(rawMap, DefaultPlacements())
		out.Fields["placements"] = map[string]any{
			"home": p.Home, "contact_page": p.ContactPage, "header_link": p.HeaderLink,
			"footer_icons": p.FooterIcons, "console_help": p.ConsoleHelp,
		}
	}
	if v, ok := in.Fields["inquiries"]; ok && v != nil {
		rawMap, ok := v.(map[string]any)
		if !ok {
			return Layer{}, errors.New("inquiries must be an object")
		}
		formOn := true
		if b, ok := rawMap["form_enabled"].(bool); ok {
			formOn = b
		}
		hook := strings.TrimSpace(strField(rawMap, "wecom_webhook"))
		if hook != "" {
			if !strings.HasPrefix(hook, "https://qyapi.weixin.qq.com/cgi-bin/webhook/send") || strings.Contains(hook, "@") {
				return Layer{}, errors.New("inquiries.wecom_webhook must be a valid https://qyapi.weixin.qq.com/cgi-bin/webhook/send URL")
			}
		}
		rl := numField(rawMap, "ip_rate_limit_per_hr", 3)
		if rl < 1 || rl > 100 {
			return Layer{}, errors.New("inquiries.ip_rate_limit_per_hr must be between 1 and 100")
		}
		out.Fields["inquiries"] = map[string]any{"form_enabled": formOn, "wecom_webhook": hook, "ip_rate_limit_per_hr": rl}
	}

	if len(in.Order) > 0 {
		seenOrd := map[string]bool{}
		for _, id := range in.Order {
			if !sectionIDRe.MatchString(id) {
				return Layer{}, fmt.Errorf("invalid section id in order: %q", id)
			}
			if !seenOrd[id] {
				seenOrd[id] = true
				out.Order = append(out.Order, id)
			}
		}
	}
	if in.Sections != nil {
		out.Sections = map[string]*Section{}
		for key, sec := range in.Sections {
			if sec == nil {
				// nil 保留「显式禁用/隐藏该继承分组」语义（仅非 global 层允许；求值时跳过该 ID）
				out.Sections[key] = nil
				continue
			}
			nsec, err := NormalizeSection(sec)
			if err != nil {
				return Layer{}, err
			}
			if nsec.ID != key {
				return Layer{}, fmt.Errorf("section map key %s does not match section.id %s", key, nsec.ID)
			}
			nsecCopy := nsec
			out.Sections[key] = &nsecCopy
		}
	}
	return out, nil
}

func DefaultPlacements() Placements {
	return Placements{Home: true, ContactPage: true, HeaderLink: true, FooterIcons: true, ConsoleHelp: true}
}

func DefaultInquiries() InquiriesConfig {
	return InquiriesConfig{FormEnabled: true, WecomWebhook: "", IPRateLimitPerHr: 3}
}

// ParseTree 解析并严格校验三层配置 JSON。
func ParseTree(raw string) (Tree, error) {
	if strings.TrimSpace(raw) == "" {
		return DefaultTree(), nil
	}
	if len(raw) > maxBodyBytes {
		return Tree{}, errors.New("configuration JSON exceeds maximum allowed size")
	}
	var in struct {
		Global   Layer            `json:"global"`
		Profiles map[string]Layer `json:"profiles"`
		Sites    map[string]Layer `json:"sites"`
	}
	if err := json.Unmarshal([]byte(raw), &in); err != nil {
		return Tree{}, fmt.Errorf("invalid configuration JSON: %w", err)
	}
	if len(in.Profiles) > 20 || len(in.Sites) > 200 {
		return Tree{}, errors.New("too many profiles or site overrides")
	}
	out := Tree{Profiles: map[string]Layer{}, Sites: map[string]Layer{}}
	g, err := SanitizeLayer(in.Global)
	if err != nil {
		return Tree{}, fmt.Errorf("global layer invalid: %w", err)
	}
	if g.Sections == nil {
		g.Sections = map[string]*Section{}
	}
	out.Global = g
	if _, ok := out.Global.Fields["placements"]; !ok {
		out.Global.Fields["placements"] = map[string]any{}
	}
	if out.Global.Fields == nil {
		out.Global.Fields = map[string]any{}
	}
	if v, ok := in.Global.Fields["profile"]; ok && v != nil {
		p := strField(in.Global.Fields, "profile")
		if !KnownProfile(p) {
			return Tree{}, fmt.Errorf("unknown global profile %q", p)
		}
		out.Global.Fields["profile"] = p
	}
	for k, l := range in.Profiles {
		if !KnownProfile(k) {
			return Tree{}, fmt.Errorf("unknown profile key %q", k)
		}
		nl, err := SanitizeLayer(l)
		if err != nil {
			return Tree{}, fmt.Errorf("profile %s invalid: %w", k, err)
		}
		if nl.Sections == nil {
			nl.Sections = map[string]*Section{}
		}
		out.Profiles[k] = nl
	}
	for sk, l := range in.Sites {
		norm := NormalizeSiteKey(sk)
		if len(norm) > 80 || !regexp.MustCompile(`^[a-z0-9._:-]+$`).MatchString(norm) {
			return Tree{}, fmt.Errorf("invalid site_key %q", sk)
		}
		nl, err := SanitizeLayer(l)
		if err != nil {
			return Tree{}, fmt.Errorf("site %s invalid: %w", norm, err)
		}
		if nl.Sections == nil {
			nl.Sections = map[string]*Section{}
		}
		if _, ok := nl.Fields["profile"]; ok {
			p := strField(nl.Fields, "profile")
			if p != "" && !KnownProfile(p) {
				return Tree{}, fmt.Errorf("unknown profile %q for site %s", p, norm)
			}
		}
		out.Sites[norm] = nl
	}
	// 补齐缺失的 profile 层，避免 nil map
	for _, p := range Profiles() {
		if _, ok := out.Profiles[p.Key]; !ok {
			out.Profiles[p.Key] = DefaultProfiles()[p.Key]
		}
	}
	return out, nil
}
