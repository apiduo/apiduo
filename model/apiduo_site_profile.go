package model

import (
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net"
	"net/url"
	"regexp"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/codingplan"
	"gorm.io/gorm"
)

// SiteProfile 是独立运营站的稳定身份行（草稿与线上版本指针）。
// 配置内容存放在 SiteProfileRevision 的不可变 Doc 快照中。
type SiteProfile struct {
	Id             int    `json:"id" gorm:"primaryKey"`
	SiteKey        string `json:"site_key" gorm:"type:varchar(64);not null;uniqueIndex"`
	Enabled        bool   `json:"enabled" gorm:"default:true"`
	DraftDoc       string `json:"draft_doc" gorm:"type:text"`
	LockRevision   int64  `json:"lock_revision" gorm:"not null;default:0"` // 乐观锁：站点级递增锁版本
	LiveRevisionId int    `json:"live_revision_id" gorm:"not null;default:0"`
	LiveVersion    int    `json:"live_version" gorm:"not null;default:0"` // 最新已发布 revision 序号
	CreatedBy      string `json:"created_by" gorm:"type:varchar(64);default:''"`
	UpdatedAt      int64  `json:"updated_at" gorm:"not null"`
	CreatedAt      int64  `json:"created_at" gorm:"not null"`
}

func (SiteProfile) TableName() string { return "apiduo_site_profiles" }

// SiteProfileRevision 是不可变的发布版本（每次发布追加一行，永不 UPDATE Doc）。
type SiteProfileRevision struct {
	Id          int    `json:"id" gorm:"primaryKey"`
	SiteId      int    `json:"site_id" gorm:"not null;index;index:idx_site_rev,priority:1"`
	Version     int    `json:"version" gorm:"not null;index:idx_site_rev,priority:2"`
	Doc         string `json:"doc" gorm:"type:text;not null"` // resolved SiteProfileDoc JSON
	ContentHash string `json:"content_hash" gorm:"type:varchar(64);not null;index"`
	PublishNote string `json:"publish_note" gorm:"type:varchar(255);default:''"`
	PublishedBy string `json:"published_by" gorm:"type:varchar(64);default:''"`
	CreatedAt   int64  `json:"created_at" gorm:"not null"`
}

func (SiteProfileRevision) TableName() string { return "apiduo_site_profile_revisions" }

// ---------- SiteProfileDoc Schema (resolved after 3-level inheritance) ----------

const (
	EcosystemWorkBuddy     = "workbuddy"
	EcosystemDoubaoWork    = "doubao_work"
	EcosystemQwenWork      = "qwenwork"
	EcosystemGenericOpenAI = "generic_openai"

	SiteTemplateCreditsV1     = "credits-v1"
	SiteTemplateCodingClassic = "coding-classic"

	SitePlanCurrency = "cny"
)

type SiteBrandConfig struct {
	SiteName     string `json:"site_name"`
	Logo         string `json:"logo"`
	PrimaryColor string `json:"primary_color"`
	ICPNumber    string `json:"icp_number"`
	BrandShort   string `json:"brand_short"`
}

type SiteAuthConfig struct {
	// AuthMethods: subset of {mobile, wechat, password}
	AuthMethods           []string `json:"auth_methods"`
	MobileRegisterEnabled bool     `json:"mobile_register_enabled"`
	PasswordLoginEnabled  bool     `json:"password_login_enabled"`
	WechatLoginEnabled    bool     `json:"wechat_login_enabled"`
}

// SiteUnitConfig 是「额度展示单位」配置，与人民币售价完全解耦。
// QuotaPerCredit (Q): 1 个展示单位对应的内部 quota 数（如 500,000）。
// 默认 1 Q 对应 1 积分（Q=500000）时，1 积分 = 目录价 1 个系数单位。
type SiteUnitConfig struct {
	Kind         string `json:"kind"` // "credits" | "currency"
	UnitLabel    string `json:"unit_label"`
	QuotaPerUnit int64  `json:"quota_per_unit"` // Q: quota per 1 unit label
}

type SiteSettlementConfig struct {
	// Methods: subset of {alipay, wechat, epay, stripe} for non-credits sites
	Methods         []string `json:"methods"`
	AllowBalancePay bool     `json:"allow_balance_pay"` // 积分站默认 false
}

// SiteModelRate 是本站某模型的公开名称、网关目标模型与积分单价（每百万 token 各扣多少积分）。
// PublicID 即客户端看到的模型名；TargetID 是网关计费目录模型名。
// 计费表达式注入保证：实扣积分 = pin*P/1M + pout*C/1M + pcr*CR/1M + cc*CC/1M（+ cc1h*CC1h/1M）。
type SiteModelRate struct {
	PublicID     string  `json:"public_id"`
	TargetID     string  `json:"target_id"`
	Enabled      bool    `json:"enabled"`
	PinCredits   float64 `json:"pin_credits"`   // 未命中缓存输入积分 / 百万 token
	POutCredits  float64 `json:"pout_credits"`  // 输出积分 / 百万 token
	PCrCredits   float64 `json:"pcr_credits"`   // 缓存命中积分 / 百万 token
	PCcCredits   float64 `json:"pcc_credits"`   // 缓存写入积分 / 百万 token（0 时按 pin）
	PCc1hCredits float64 `json:"pcc1h_credits"` // 1h 缓存写入积分 / 百万 token（0 时按 pcc*1.6）
	Multiple     float64 `json:"multiple"`      // 派生展示倍率（后台计算冗余存储供客户端 credits 标签使用）
}

// SiteClientOnboarding 是生态适配器生成的接入卡片定义（前端按 kind 渲染）。
type SiteClientOnboarding struct {
	Kind    string `json:"kind"`   // deeplink | copy_fields | copy_json | guide | cli
	Target  string `json:"target"` // workbuddy / doubao_work / qwenwork / claude_code / codex / openai
	Title   string `json:"title"`
	Summary string `json:"summary"`
	// Endpoint 默认取 PublicOrigin + "/v1"，可覆写为同一 origin 或 https 子域
	Endpoint string `json:"endpoint"`
	// PromptTemplate 变量：{base_url}、{key}、{config_url}（白名单单遍替换）
	PromptTemplate string `json:"prompt_template,omitempty"`
	// Notices 由生态适配器强制合并，站点只能追加不能删除安全提示
	ExtraNotices []string `json:"extra_notices,omitempty"`
}

type SiteHeroConfig struct {
	Badge   string `json:"badge"`
	TitleA  string `json:"title_a"`
	TitleHl string `json:"title_hl"`
	TitleB  string `json:"title_b"`
	Lead    string `json:"lead"`
}

type SiteProfileDoc struct {
	SchemaVersion int                  `json:"schema_version"`
	SiteKey       string               `json:"site_key"`
	Ecosystem     string               `json:"ecosystem"`
	TemplateKey   string               `json:"template_key"`
	Surface       string               `json:"surface"` // 固定 "coding"（full 主站不在独立站门面体系内）
	Hosts         []string             `json:"hosts"`   // 全部小写精确 host（不含端口）
	PublicOrigin  string               `json:"public_origin"`
	Brand         SiteBrandConfig      `json:"brand"`
	Auth          SiteAuthConfig       `json:"auth"`
	Unit          SiteUnitConfig       `json:"unit"`
	Settlement    SiteSettlementConfig `json:"settlement"`
	Hero          SiteHeroConfig       `json:"hero"`
	// PlanIDs 允许在售的 SubscriptionPlan.id（须 plan.site_key == 本 site_key）
	PlanIDs    []int                  `json:"plan_ids"`
	Models     []SiteModelRate        `json:"models"`
	Onboarding []SiteClientOnboarding `json:"onboarding"`
	UpdatedAt  int64                  `json:"updated_at"`
}

// ---------- Ecosystem Adapters (code-owned) ----------

type EcosystemDefaults struct {
	Ecosystem    string
	BrandShort   string
	UnitKind     string
	UnitLabel    string
	AuthMethods  []string
	Hero         SiteHeroConfig
	Onboarding   []SiteClientOnboarding
	ExtraNotices []string
}

var ecosystemRegistry = map[string]EcosystemDefaults{
	EcosystemWorkBuddy: {
		Ecosystem: EcosystemWorkBuddy, BrandShort: "WB", UnitKind: "credits", UnitLabel: "积分",
		AuthMethods: []string{"password"},
		Hero: SiteHeroConfig{
			Badge: "专为 WorkBuddy 用户打造", TitleA: "用熟悉的", TitleHl: "积分倍率", TitleB: "低成本畅用全模型",
			Lead: "像用官方积分一样选模型：人民币直接买积分，一键导入 WorkBuddy 自定义模型，下拉框直接显示倍率标签。",
		},
		Onboarding: []SiteClientOnboarding{{
			Kind: "deeplink", Target: "workbuddy",
			Title:          "一键把模型与倍率标签装进 WorkBuddy",
			Summary:        "唤起本机 WorkBuddy → 调用 wb-models 技能拉取带 credits 倍率标签的模型清单 → 写入 ~/.workbuddy/models.json",
			PromptTemplate: "用 wb-models 技能把本站模型导入本机 WorkBuddy。\n1. 带请求头 Authorization: Bearer {key} 请求 GET {config_url}\n2. 将返回的 data 数组（每项已含正确的 id、url、apiKey、credits 字段）原样传给 wb-models 的 install.py --stdin 导入，不要自行修改 credits 倍率。\n3. 先 --check 预演，再正式写入 ~/.workbuddy/models.json，最后用 verify.py 回读核对。\n接口地址：{base_url}，API Key：{key}",
		}},
		ExtraNotices: []string{
			"自定义模型不消耗 WorkBuddy 官方积分：模型推理费用从本站积分套餐扣除；使用 WorkBuddy 官方内置工具（联网搜索、生图等）时，官方仍可能按其规则扣除您账号自身的官方积分。",
		},
	},
	EcosystemDoubaoWork: {
		Ecosystem: EcosystemDoubaoWork, BrandShort: "DB", UnitKind: "credits", UnitLabel: "点数",
		AuthMethods: []string{"password"},
		Hero: SiteHeroConfig{
			Badge: "豆包工作自定义模型", TitleA: "给豆包工作接上", TitleHl: "全模型引擎", TitleB: "按点数精细结算",
			Lead: "支持 Function Calling 的精选模型开箱即用，按本站点数独立结算模型推理费用。",
		},
		Onboarding: []SiteClientOnboarding{{
			Kind: "copy_fields", Target: "doubao_work",
			Title:   "在豆包工作中添加自定义模型（约 40 秒）",
			Summary: "进入「个人助手设置 → 模型管理 → + 自定义模型」，逐项复制参数填入并点击「测试连接」。",
		}},
		ExtraNotices: []string{
			"接入自定义模型后，模型推理费用从本站「点数」扣减；但豆包搜索等工具调用费与 PPT 等产物费用仍由豆包官方按其规则收取。",
			"豆包工作自定义模型要求接口兼容 OpenAI Chat Completions 并支持 Function Calling。",
		},
	},
	EcosystemQwenWork: {
		Ecosystem: EcosystemQwenWork, BrandShort: "QW", UnitKind: "credits", UnitLabel: "积分",
		AuthMethods: []string{"password"},
		Hero: SiteHeroConfig{
			Badge: "千问办公 BYOK", TitleA: "千问办公专属", TitleHl: "长时积分池", TitleB: "打破固定档位限制",
			Lead: "为已开通企业 BYOK 的用户提供更灵活的模型选择与积分额度，支持 OpenAI 兼容接口与企业 HTTPS 地址配置。",
		},
		Onboarding: []SiteClientOnboarding{{
			Kind: "guide", Target: "qwenwork",
			Title:   "千问办公企业后台配置自定义主模型",
			Summary: "管理员进入「AI 管理 → 模型管理 → 模型目录 → 新增自定义模型」，填写参数后分配给模型策略组。",
		}},
		ExtraNotices: []string{
			"前提条件：千问办公企业管理员需已为组织开通「BYOK 自定义模型」权益（部分桌面客户端直连能力需向千问办公官方申请白名单）。",
			"BYOK 自定义模型调用不扣千问办公官方积分；但图片理解、语音输入、网页搜索等官方专项服务仍可能消耗官方积分。",
		},
	},
	EcosystemGenericOpenAI: {
		Ecosystem: EcosystemGenericOpenAI, BrandShort: "AI", UnitKind: "credits", UnitLabel: "积分",
		AuthMethods: []string{"password"},
		Hero: SiteHeroConfig{
			Badge: "OpenAI 兼容接口", TitleA: "稳定透明的", TitleHl: "积分模型服务", TitleB: "为开发者而生",
			Lead: "人民币购买积分额度，兼容 OpenAI Chat Completions / Responses 协议，按公开价目透明扣减。",
		},
		Onboarding: []SiteClientOnboarding{{
			Kind: "cli", Target: "openai",
			Title: "OpenAI 兼容客户端接入", Summary: "使用 Base URL + API Key + Model ID 三要素接入任意 OpenAI 兼容客户端。",
		}},
	},
}

func SupportedEcosystems() []string {
	return []string{EcosystemWorkBuddy, EcosystemDoubaoWork, EcosystemQwenWork, EcosystemGenericOpenAI}
}

func IsSupportedEcosystem(eco string) bool {
	_, ok := ecosystemRegistry[eco]
	return ok
}

// NormalizeSiteKey validates site_key format: lowercase letters/digits/hyphen, 2..64 chars, cannot start/end with hyphen.
func siteDefaultOrigin(h string) string {
	if h == "localhost" || strings.HasSuffix(h, ".localhost") {
		return "http://" + h
	}
	return "https://" + h
}

var siteKeyRegexp = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,62}[a-z0-9])?$`)
var colorHexRegexp = regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
var icpRegexp = regexp.MustCompile(`^[\x{4e00}-\x{9fa5}]{1,6}ICP备\d{4,20}号(-\d{1,4})?$`)
var literalSkRegexp = regexp.MustCompile(`sk-[A-Za-z0-9]{16,}`)

func ValidateSiteKey(key string) error {
	if !siteKeyRegexp.MatchString(key) {
		return errors.New("site_key must be 2-64 chars of lowercase letters, digits and hyphens, not starting or ending with hyphen")
	}
	return nil
}

func normalizeHostStrict(h string) string {
	h = strings.ToLower(strings.TrimSpace(h))
	if h == "" || strings.ContainsAny(h, "/@?# ") {
		return ""
	}
	if host, _, err := net.SplitHostPort(h); err == nil {
		h = host
	}
	return strings.TrimSuffix(h, ".")
}

func isValidSiteHost(h string) bool {
	if h == "" || len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	for _, part := range strings.Split(h, ".") {
		if part == "" || len(part) > 63 || part[0] == '-' || part[len(part)-1] == '-' {
			return false
		}
		for _, r := range part {
			if !(r >= 'a' && r <= 'z' || r >= '0' && r <= '9' || r == '-') {
				return false
			}
		}
	}
	return true
}

func normalizeLogoURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 1024 {
		return "", errors.New("logo url too long")
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return raw, nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", errors.New("logo must be an https/http URL or a relative path starting with /")
	}
	return raw, nil
}

func plainTextLimit(s string, maxRunes int, field string) (string, error) {
	s = strings.TrimSpace(s)
	if len([]rune(s)) > maxRunes {
		return "", fmt.Errorf("%s must be %d characters or fewer", field, maxRunes)
	}
	if strings.ContainsAny(s, "<>") {
		return "", fmt.Errorf("%s must be plain text without angle brackets", field)
	}
	return s, nil
}

// BuildDefaultSiteDoc builds the initial doc from an EcosystemAdapter default + site_key + host.
func BuildDefaultSiteDoc(siteKey, ecosystem, host string) (SiteProfileDoc, error) {
	if err := ValidateSiteKey(siteKey); err != nil {
		return SiteProfileDoc{}, err
	}
	base, ok := ecosystemRegistry[ecosystem]
	if !ok {
		return SiteProfileDoc{}, fmt.Errorf("unsupported ecosystem %q", ecosystem)
	}
	h := normalizeHostStrict(host)
	if !isValidSiteHost(h) {
		return SiteProfileDoc{}, errors.New("invalid site host")
	}
	brandName := "TokenDuo " + base.UnitLabel + "站"
	if ecosystem == EcosystemDoubaoWork {
		brandName = "豆包工作 · 点数加油站"
	} else if ecosystem == EcosystemQwenWork {
		brandName = "千问办公 · 积分站"
	}
	doc := SiteProfileDoc{
		SchemaVersion: 1,
		SiteKey:       siteKey,
		Ecosystem:     ecosystem,
		TemplateKey:   SiteTemplateCreditsV1,
		Surface:       common.SurfaceCoding,
		Hosts:         []string{h},
		PublicOrigin:  siteDefaultOrigin(h),
		Brand: SiteBrandConfig{
			SiteName: brandName, Logo: "", PrimaryColor: "#00B578", BrandShort: base.BrandShort,
		},
		Auth: SiteAuthConfig{
			AuthMethods:           append([]string(nil), base.AuthMethods...),
			MobileRegisterEnabled: false,
			PasswordLoginEnabled:  true,
			WechatLoginEnabled:    false,
		},
		Unit: SiteUnitConfig{Kind: base.UnitKind, UnitLabel: base.UnitLabel, QuotaPerUnit: 500000},
		Settlement: SiteSettlementConfig{
			Methods: []string{"alipay", "wechat"}, AllowBalancePay: false,
		},
		Hero:       base.Hero,
		PlanIDs:    []int{},
		Models:     []SiteModelRate{},
		Onboarding: cloneOnboarding(base.Onboarding),
	}
	return NormalizeAndValidateSiteDoc(doc, false)
}

func cloneOnboarding(in []SiteClientOnboarding) []SiteClientOnboarding {
	out := make([]SiteClientOnboarding, len(in))
	copy(out, in)
	return out
}

// NormalizeAndValidateSiteDoc normalizes a site doc and enforces all structural invariants.
// forPublish=true additionally enforces non-empty models, non-empty plans and payment readiness.
func NormalizeAndValidateSiteDoc(in SiteProfileDoc, forPublish bool) (SiteProfileDoc, error) {
	if err := ValidateSiteKey(in.SiteKey); err != nil {
		return in, err
	}
	if !IsSupportedEcosystem(in.Ecosystem) {
		return in, fmt.Errorf("unsupported ecosystem %q", in.Ecosystem)
	}
	switch in.TemplateKey {
	case "", SiteTemplateCreditsV1, SiteTemplateCodingClassic:
	default:
		return in, fmt.Errorf("unsupported template_key %q", in.TemplateKey)
	}
	if in.TemplateKey == "" {
		in.TemplateKey = SiteTemplateCreditsV1
	}
	in.Surface = common.SurfaceCoding

	// Hosts & PublicOrigin
	seenHosts := map[string]bool{}
	hosts := make([]string, 0, len(in.Hosts))
	for _, raw := range in.Hosts {
		h := normalizeHostStrict(raw)
		if !isValidSiteHost(h) {
			return in, fmt.Errorf("invalid host %q", raw)
		}
		if !seenHosts[h] {
			seenHosts[h] = true
			hosts = append(hosts, h)
		}
	}
	if len(hosts) == 0 {
		return in, errors.New("at least one host is required")
	}
	sort.Strings(hosts)
	in.Hosts = hosts

	origin, err := url.Parse(strings.TrimSpace(in.PublicOrigin))
	isLocalHTTP := origin != nil && origin.Scheme == "http" && (origin.Hostname() == "localhost" || strings.HasSuffix(origin.Hostname(), ".localhost") || origin.Hostname() == "127.0.0.1")
	if err != nil || origin == nil || (origin.Scheme != "https" && !isLocalHTTP) {
		return in, errors.New("public_origin must be https (or http on localhost)")
	}
	if origin.Path != "" && origin.Path != "/" || origin.RawQuery != "" || origin.Fragment != "" || origin.User != nil {
		return in, errors.New("public_origin must be an origin without path/query/fragment")
	}
	originHost := strings.ToLower(origin.Hostname())
	if !seenHosts[originHost] {
		return in, errors.New("public_origin host must be in hosts")
	}
	in.PublicOrigin = origin.Scheme + "://" + strings.ToLower(origin.Host)

	// Brand
	in.Brand.SiteName, err = plainTextLimit(in.Brand.SiteName, 40, "site_name")
	if err != nil || in.Brand.SiteName == "" {
		return in, errors.New("site_name is required and must be <= 40 chars without angle brackets")
	}
	in.Brand.Logo, err = normalizeLogoURL(in.Brand.Logo)
	if err != nil {
		return in, err
	}
	in.Brand.PrimaryColor = strings.ToUpper(strings.TrimSpace(in.Brand.PrimaryColor))
	if !colorHexRegexp.MatchString(in.Brand.PrimaryColor) {
		in.Brand.PrimaryColor = "#00B578"
	}
	in.Brand.BrandShort, err = plainTextLimit(in.Brand.BrandShort, 3, "brand_short")
	if err != nil || in.Brand.BrandShort == "" {
		in.Brand.BrandShort = ecosystemRegistry[in.Ecosystem].BrandShort
	}
	in.Brand.ICPNumber = strings.TrimSpace(in.Brand.ICPNumber)
	if in.Brand.ICPNumber != "" && !icpRegexp.MatchString(in.Brand.ICPNumber) {
		return in, errors.New("icp_number format is invalid (expected e.g. 苏ICP备2026109671号)")
	}

	// Auth
	allowedAuth := map[string]bool{"mobile": true, "wechat": true, "password": true}
	cleanAuth := []string{}
	seenAuth := map[string]bool{}
	for _, m := range in.Auth.AuthMethods {
		if !allowedAuth[m] {
			return in, fmt.Errorf("unsupported auth method %q", m)
		}
		if !seenAuth[m] {
			seenAuth[m] = true
			cleanAuth = append(cleanAuth, m)
		}
	}
	if len(cleanAuth) == 0 {
		return in, errors.New("at least one auth method is required")
	}
	in.Auth.AuthMethods = cleanAuth
	in.Auth.MobileRegisterEnabled = seenAuth["mobile"]
	in.Auth.PasswordLoginEnabled = seenAuth["password"]
	in.Auth.WechatLoginEnabled = seenAuth["wechat"]

	// Unit
	in.Unit.Kind = strings.TrimSpace(in.Unit.Kind)
	if in.Unit.Kind == "" {
		in.Unit.Kind = "credits"
	}
	if in.Unit.Kind != "credits" && in.Unit.Kind != "currency" {
		return in, errors.New("unit.kind must be credits or currency")
	}
	in.Unit.UnitLabel, err = plainTextLimit(in.Unit.UnitLabel, 8, "unit_label")
	if err != nil || in.Unit.UnitLabel == "" {
		return in, errors.New("unit_label is required and <= 8 chars")
	}
	if in.Unit.QuotaPerUnit <= 0 || in.Unit.QuotaPerUnit > 1_000_000_000 {
		return in, errors.New("unit.quota_per_unit (Q) must be between 1 and 1,000,000,000")
	}

	// Settlement
	allowedMethods := map[string]bool{"alipay": true, "wechat": true, "epay": true, "stripe": true}
	cleanM := []string{}
	seenM := map[string]bool{}
	for _, m := range in.Settlement.Methods {
		if !allowedMethods[m] {
			return in, fmt.Errorf("unsupported payment method %q", m)
		}
		if !seenM[m] {
			seenM[m] = true
			cleanM = append(cleanM, m)
		}
	}
	in.Settlement.Methods = cleanM
	if in.Unit.Kind == "credits" {
		// Credits sites forbid wallet balance payment to prevent cross-site currency confusion
		in.Settlement.AllowBalancePay = false
	}

	// Hero
	in.Hero.Badge, err = plainTextLimit(in.Hero.Badge, 60, "hero.badge")
	if err != nil {
		return in, err
	}
	in.Hero.TitleA, err = plainTextLimit(in.Hero.TitleA, 40, "hero.title_a")
	if err != nil {
		return in, err
	}
	in.Hero.TitleHl, err = plainTextLimit(in.Hero.TitleHl, 30, "hero.title_hl")
	if err != nil {
		return in, err
	}
	in.Hero.TitleB, err = plainTextLimit(in.Hero.TitleB, 40, "hero.title_b")
	if err != nil {
		return in, err
	}
	in.Hero.Lead, err = plainTextLimit(in.Hero.Lead, 300, "hero.lead")
	if err != nil {
		return in, err
	}

	// PlanIDs
	if len(in.PlanIDs) > 50 {
		return in, errors.New("at most 50 plan_ids per site")
	}
	seenPlan := map[int]bool{}
	plans := make([]int, 0, len(in.PlanIDs))
	for _, pid := range in.PlanIDs {
		if pid <= 0 {
			return in, errors.New("plan_ids must be positive integers")
		}
		if !seenPlan[pid] {
			seenPlan[pid] = true
			plans = append(plans, pid)
		}
	}
	in.PlanIDs = plans

	// Models
	if len(in.Models) > 200 {
		return in, errors.New("at most 200 model entries per site")
	}
	seenPub := map[string]bool{}
	anchorPin := in.ModelsPinAnchor()
	cleanModels := make([]SiteModelRate, 0, len(in.Models))
	for _, m := range in.Models {
		m.PublicID = strings.TrimSpace(m.PublicID)
		m.TargetID = strings.TrimSpace(m.TargetID)
		if !m.Enabled {
			continue // drop disabled entries in resolved doc
		}
		if m.PublicID == "" || len(m.PublicID) > 128 || strings.ContainsAny(m.PublicID, "* \t\n\r") || strings.HasPrefix(m.PublicID, "@") {
			return in, fmt.Errorf("invalid model public_id %q", m.PublicID)
		}
		if m.TargetID == "" || len(m.TargetID) > 128 || strings.ContainsAny(m.TargetID, " \t\n\r") || strings.HasPrefix(m.TargetID, "@") {
			return in, fmt.Errorf("invalid model target_id %q", m.TargetID)
		}
		lower := strings.ToLower(m.PublicID)
		if seenPub[lower] {
			return in, fmt.Errorf("duplicate model public_id %q (case-insensitive)", m.PublicID)
		}
		seenPub[lower] = true
		for _, v := range []float64{m.PinCredits, m.POutCredits, m.PCrCredits, m.PCcCredits, m.PCc1hCredits} {
			if math.IsNaN(v) || math.IsInf(v, 0) || v < 0 || v > 100000 {
				return in, fmt.Errorf("model %s credit prices must be finite in [0, 100000]", m.PublicID)
			}
		}
		if m.PinCredits <= 0 && m.POutCredits <= 0 {
			return in, fmt.Errorf("model %s must have pin_credits > 0 or pout_credits > 0 (avoid 0.00x free label)", m.PublicID)
		}
		if m.PCcCredits <= 0 {
			m.PCcCredits = m.PinCredits
		}
		if m.PCc1hCredits <= 0 {
			m.PCc1hCredits = math.Round(m.PCcCredits*1.6*10000) / 10000
		}
		if anchorPin > 0 {
			m.Multiple = math.Max(0.01, math.Round(m.PinCredits/anchorPin*100)/100)
		} else {
			m.Multiple = 0
		}
		cleanModels = append(cleanModels, m)
	}
	in.Models = cleanModels

	// Onboarding (validated against ecosystem allowed kinds; endpoint & prompt checked)
	allowedKinds := map[string]map[string]bool{
		EcosystemWorkBuddy:     {"deeplink": true, "copy_json": true, "guide": true, "copy_fields": true, "cli": true},
		EcosystemDoubaoWork:    {"copy_fields": true, "guide": true, "cli": true},
		EcosystemQwenWork:      {"guide": true, "copy_fields": true, "cli": true},
		EcosystemGenericOpenAI: {"cli": true, "copy_fields": true, "guide": true, "copy_json": true},
	}
	// Merge ecosystem base onboarding if empty; always append ecosystem safety notices
	baseEco := ecosystemRegistry[in.Ecosystem]
	if len(in.Onboarding) == 0 {
		in.Onboarding = cloneOnboarding(baseEco.Onboarding)
	}
	for i := range in.Onboarding {
		ob := &in.Onboarding[i]
		if !allowedKinds[in.Ecosystem][ob.Kind] {
			return in, fmt.Errorf("onboarding kind %q is not supported by ecosystem %s", ob.Kind, in.Ecosystem)
		}
		ob.Title, err = plainTextLimit(ob.Title, 80, "onboarding.title")
		if err != nil {
			return in, err
		}
		ob.Summary, err = plainTextLimit(ob.Summary, 300, "onboarding.summary")
		if err != nil {
			return in, err
		}
		if ob.Endpoint != "" {
			ob.Endpoint = strings.TrimRight(strings.TrimSpace(ob.Endpoint), "/")
			u, e := url.Parse(ob.Endpoint)
			if e != nil || u.Scheme != "https" && !(u.Scheme == "http" && strings.HasPrefix(u.Host, "127.0.0.1")) || u.Host == "" || u.User != nil {
				return in, errors.New("onboarding endpoint must be an https URL without credentials")
			}
		}
		ob.PromptTemplate = strings.TrimSpace(ob.PromptTemplate)
		if len([]rune(ob.PromptTemplate)) > 8000 {
			return in, errors.New("prompt_template must be <= 8000 characters")
		}
		if literalSkRegexp.MatchString(ob.PromptTemplate) {
			return in, errors.New("prompt_template must not hardcode API keys; use {key} placeholder instead")
		}
		for _, n := range ob.ExtraNotices {
			cleaned, e := plainTextLimit(n, 300, "extra_notice")
			if e != nil {
				return in, e
			}
			_ = cleaned
		}
	}

	if forPublish {
		if len(in.Models) == 0 {
			return in, errors.New("cannot publish a site without at least one enabled model")
		}
		if len(in.PlanIDs) == 0 {
			return in, errors.New("cannot publish a site without at least one bound plan")
		}
		if len(in.Settlement.Methods) == 0 {
			return in, errors.New("cannot publish a site without at least one payment method")
		}
	}

	in.UpdatedAt = time.Now().Unix()
	return in, nil
}

// ModelsPinAnchor returns the input credit price per 1M tokens that corresponds to the 1.0x multiplier label.
// Normalized by unit.quota_per_unit so that Q=50,000 uses anchorPin=200 while Q=500,000 uses anchorPin=20;
// both anchor at the exact same real token quota burn (10,000,000 quota per 1M input tokens).
func (d SiteProfileDoc) ModelsPinAnchor() float64 {
	q := d.Unit.QuotaPerUnit
	if q <= 0 {
		q = 500000
	}
	return 20.0 * (500000.0 / float64(q))
}

// ---------- In-memory Atomic Snapshot Store ----------

type SiteProfileSnapshot struct {
	LoadedAt     int64
	BySiteKey    map[string]SiteProfileDoc // only enabled & published sites
	ByHost       map[string]SiteProfileDoc // host -> doc (published only)
	LiveRevision map[string]int            // site_key -> live version
}

var (
	siteSnapshotPtr atomic.Pointer[SiteProfileSnapshot]
	siteDraftMu     sync.Mutex
)

func emptySiteSnapshot() *SiteProfileSnapshot {
	return &SiteProfileSnapshot{
		LoadedAt:     time.Now().Unix(),
		BySiteKey:    map[string]SiteProfileDoc{},
		ByHost:       map[string]SiteProfileDoc{},
		LiveRevision: map[string]int{},
	}
}

// CurrentSiteSnapshot returns the currently published in-memory snapshot (never nil).
func CurrentSiteSnapshot() *SiteProfileSnapshot {
	if s := siteSnapshotPtr.Load(); s != nil {
		return s
	}
	return emptySiteSnapshot()
}

// FindPublishedSiteByHost resolves an enabled published site profile for a request Host header (port ignored).
func FindPublishedSiteByHost(hostHeader string) *SiteProfileDoc {
	h := normalizeHostStrict(hostHeader)
	if h == "" {
		return nil
	}
	snap := CurrentSiteSnapshot()
	doc, ok := snap.ByHost[h]
	if !ok {
		return nil
	}
	cp := doc
	return &cp
}

func FindPublishedSiteByKey(siteKey string) *SiteProfileDoc {
	if siteKey == "" {
		return nil
	}
	snap := CurrentSiteSnapshot()
	doc, ok := snap.BySiteKey[siteKey]
	if !ok {
		return nil
	}
	cp := doc
	return &cp
}

// ReloadSiteProfiles loads published site profiles + their revision docs from DB into atomic snapshot.
// Called at startup (after migration) and whenever a node receives sync topic "site_profiles" or writes locally.
func ReloadSiteProfiles(ctx context.Context) error {
	if DB == nil {
		return nil
	}
	m := DB.Migrator()
	if !m.HasTable(&SiteProfile{}) || !m.HasTable(&SiteProfileRevision{}) {
		siteSnapshotPtr.Store(emptySiteSnapshot())
		return nil
	}
	var profiles []SiteProfile
	if err := DB.WithContext(ctx).Where("enabled = ? AND live_revision_id > 0", true).Find(&profiles).Error; err != nil {
		return err
	}
	next := emptySiteSnapshot()
	// Build cross-site host uniqueness check
	for _, p := range profiles {
		var rev SiteProfileRevision
		if err := DB.WithContext(ctx).Where("id = ? AND site_id = ?", p.LiveRevisionId, p.Id).First(&rev).Error; err != nil {
			common.SysLog(common.LogText("site profile %s live revision %d missing: %v", p.SiteKey, p.LiveRevisionId, err))
			continue
		}
		var doc SiteProfileDoc
		if err := json.Unmarshal([]byte(rev.Doc), &doc); err != nil {
			common.SysLog(common.LogText("site profile %s revision %d invalid JSON: %v", p.SiteKey, rev.Id, err))
			continue
		}
		if doc.SiteKey != p.SiteKey {
			continue
		}
		next.BySiteKey[p.SiteKey] = doc
		next.LiveRevision[p.SiteKey] = rev.Version
		for _, h := range doc.Hosts {
			if _, exists := next.ByHost[h]; exists {
				common.SysError(common.LogText("site profile host collision detected on %s; skipping duplicate host mapping", h))
				continue
			}
			next.ByHost[h] = doc
		}
	}
	siteSnapshotPtr.Store(next)
	return nil
}

// EnsureSiteProfileSchema creates the two OWN tables, adds site_key/entitlement columns
// to subscription_plans and user_subscriptions across all 3 databases, and loads the snapshot.
// Hooked into EnsureCodingPlanSchema (OWN file) so every node loads on startup with 0 upstream edits.
func EnsureSiteProfileSchema() error {
	if DB == nil {
		return nil
	}
	if err := DB.AutoMigrate(&SiteProfile{}, &SiteProfileRevision{}); err != nil {
		return err
	}
	if err := ensureSitePoolTables(); err != nil {
		return err
	}
	for _, tbl := range []struct {
		model   any
		columns []struct{ col, field string }
	}{
		{&SubscriptionPlan{}, []struct{ col, field string }{
			{"site_key", "SiteKey"},
			{"entitlement_version", "EntitlementVersion"},
			{"sale_price_fen", "SalePriceFen"},
		}},
		{&UserSubscription{}, []struct{ col, field string }{
			{"site_key", "SiteKey"},
			{"entitlement_version", "EntitlementVersion"},
			{"quota_per_credit", "QuotaPerCredit"},
			{"coding_model_rates", "CodingModelRates"},
		}},
	} {
		if !DB.Migrator().HasTable(tbl.model) {
			continue
		}
		for _, c := range tbl.columns {
			if !DB.Migrator().HasColumn(tbl.model, c.col) {
				if err := DB.Migrator().AddColumn(tbl.model, c.field); err != nil && !DB.Migrator().HasColumn(tbl.model, c.col) {
					return fmt.Errorf("add column %s: %w", c.col, err)
				}
			}
		}
	}
	m := DB.Migrator()
	for _, pair := range []struct {
		model any
		name  string
		table string
	}{
		{&SubscriptionPlan{}, "idx_sub_plan_site_key", DB.NamingStrategy.TableName("SubscriptionPlan")},
		{&UserSubscription{}, "idx_user_sub_site_key", DB.NamingStrategy.TableName("UserSubscription")},
	} {
		if m.HasTable(pair.model) && m.HasColumn(pair.model, "site_key") && !m.HasIndex(pair.model, pair.name) {
			if err := DB.Exec(fmt.Sprintf("CREATE INDEX %s ON %s (site_key)", pair.name, pair.table)).Error; err != nil && !m.HasIndex(pair.model, pair.name) {
				return err
			}
		}
	}
	return ReloadSiteProfiles(context.Background())
}

// ---------- Admin CRUD & Versioned Publish / Rollback ----------

func ListSiteProfilesAdmin(ctx context.Context) ([]map[string]any, error) {
	var rows []SiteProfile
	if err := DB.WithContext(ctx).Order("id asc").Find(&rows).Error; err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, r := range rows {
		draft := SiteProfileDoc{}
		if strings.TrimSpace(r.DraftDoc) != "" {
			_ = json.Unmarshal([]byte(r.DraftDoc), &draft)
		}
		item := map[string]any{
			"id":               r.Id,
			"site_key":         r.SiteKey,
			"enabled":          r.Enabled,
			"lock_revision":    r.LockRevision,
			"live_version":     r.LiveVersion,
			"live_revision_id": r.LiveRevisionId,
			"draft":            draft,
			"published_doc":    nil,
			"updated_at":       r.UpdatedAt,
			"created_at":       r.CreatedAt,
		}
		if r.LiveRevisionId > 0 {
			var rev SiteProfileRevision
			if err := DB.WithContext(ctx).Where("id = ?", r.LiveRevisionId).First(&rev).Error; err == nil {
				pub := SiteProfileDoc{}
				if json.Unmarshal([]byte(rev.Doc), &pub) == nil {
					item["published_doc"] = pub
				}
			}
		}
		out = append(out, item)
	}
	return out, nil
}

func validateHostUniquenessTx(tx *gorm.DB, excludeSiteId int, doc SiteProfileDoc) error {
	var others []SiteProfile
	if err := tx.Find(&others).Error; err != nil {
		return err
	}
	taken := map[string]string{}
	// Check all published live revisions AND all saved drafts so two sites cannot claim same host
	for _, o := range others {
		if o.Id == excludeSiteId {
			continue
		}
		var d SiteProfileDoc
		if strings.TrimSpace(o.DraftDoc) != "" {
			_ = json.Unmarshal([]byte(o.DraftDoc), &d)
		}
		for _, h := range d.Hosts {
			h = normalizeHostStrict(h)
			if h != "" {
				taken[h] = o.SiteKey
			}
		}
	}
	staticCoding, _ := common.ApiduoCodingHosts()
	for _, h := range doc.Hosts {
		h = normalizeHostStrict(h)
		if owner, ok := taken[h]; ok {
			return fmt.Errorf("host %q is already bound to site %q", h, owner)
		}
		if _, ok := staticCoding[h]; ok {
			return fmt.Errorf("host %q is already assigned to a static APIDUO_CODING_HOSTS site and cannot be claimed by a site profile", h)
		}
	}
	return nil
}

// CreateSiteProfileDraft creates a new site draft from defaults (or from an existing site's config clone).
func CreateSiteProfileDraft(ctx context.Context, siteKey, ecosystem, host, cloneFrom, actor string) (*SiteProfile, SiteProfileDoc, error) {
	if IsTokenPlanNotifyScope(siteKey) {
		return nil, SiteProfileDoc{}, ErrTokenPlanNotifyOnly
	}
	siteDraftMu.Lock()
	defer siteDraftMu.Unlock()

	var out SiteProfile
	var doc SiteProfileDoc
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&SiteProfile{}).Error; err == nil {
			return errors.New("site_key already exists")
		}
		var err error
		if cloneFrom != "" {
			var src SiteProfile
			if err := tx.Where("site_key = ?", cloneFrom).First(&src).Error; err != nil {
				return errors.New("clone source site not found")
			}
			if err := json.Unmarshal([]byte(src.DraftDoc), &doc); err != nil {
				return errors.New("clone source draft is invalid")
			}
			// Clone inherits template/unit/models/plans/ecosystem defaults from source ecosystem if specified
			if ecosystem != "" && ecosystem != doc.Ecosystem {
				ecoDef := ecosystemRegistry[ecosystem]
				if ecoDef.Ecosystem == "" {
					return errors.New("unsupported target ecosystem")
				}
				doc.Ecosystem = ecosystem
				doc.Brand.BrandShort = ecoDef.BrandShort
				doc.Unit.UnitLabel = ecoDef.UnitLabel
				doc.Hero = ecoDef.Hero
				doc.Onboarding = cloneOnboarding(ecoDef.Onboarding)
			}
			doc.SiteKey = siteKey
			if host == "" {
				host = strings.ReplaceAll(doc.Hosts[0], ".tokenduo.cn", "-"+siteKey+".tokenduo.cn")
			}
			h := normalizeHostStrict(host)
			doc.Hosts = []string{h}
			doc.PublicOrigin = "https://" + h
			// Plan bindings are never blindly copied to a new site: new site binds its own plans
			doc.PlanIDs = []int{}
			doc.Models = cloneModels(doc.Models)
		} else {
			doc, err = BuildDefaultSiteDoc(siteKey, ecosystem, host)
			if err != nil {
				return err
			}
		}
		doc, err = NormalizeAndValidateSiteDoc(doc, false)
		if err != nil {
			return err
		}
		if err := validateHostUniquenessTx(tx, 0, doc); err != nil {
			return err
		}
		now := time.Now().Unix()
		raw, err := json.Marshal(doc)
		if err != nil {
			return err
		}
		out = SiteProfile{
			SiteKey: siteKey, Enabled: true, DraftDoc: string(raw), LockRevision: 1,
			CreatedBy: actor, CreatedAt: now, UpdatedAt: now,
		}
		return tx.Create(&out).Error
	})
	if err != nil {
		return nil, SiteProfileDoc{}, err
	}
	return &out, doc, nil
}

func cloneModels(in []SiteModelRate) []SiteModelRate {
	out := make([]SiteModelRate, len(in))
	copy(out, in)
	return out
}

func GetSiteProfileByKey(ctx context.Context, siteKey string) (*SiteProfile, error) {
	var p SiteProfile
	if err := DB.WithContext(ctx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, ErrSiteProfileNotFound
		}
		return nil, err
	}
	return &p, nil
}

// PreflightSiteDoc runs preflight checks (pure + DB cross-reference checks) and returns structured items.
type SitePreflightItem struct {
	Level string `json:"level"` // pass | warn | fail
	Code  string `json:"code"`
	Text  string `json:"text"`
}

func PreflightSiteDoc(ctx context.Context, doc SiteProfileDoc, forPublish bool) ([]SitePreflightItem, SiteProfileDoc, error) {
	items := []SitePreflightItem{}
	norm, err := NormalizeAndValidateSiteDoc(doc, forPublish)
	if err != nil {
		items = append(items, SitePreflightItem{Level: "fail", Code: "schema_invalid", Text: err.Error()})
		return items, norm, nil
	}

	// Host uniqueness against other sites
	var others []SiteProfile
	if err := DB.WithContext(ctx).Where("site_key <> ?", norm.SiteKey).Find(&others).Error; err != nil {
		return nil, norm, err
	}
	conflict := ""
	for _, o := range others {
		if strings.TrimSpace(o.DraftDoc) != "" {
			var od SiteProfileDoc
			if json.Unmarshal([]byte(o.DraftDoc), &od) == nil {
				for _, h := range od.Hosts {
					for _, nh := range norm.Hosts {
						if normalizeHostStrict(h) == nh {
							conflict = o.SiteKey
						}
					}
				}
			}
		}
	}
	if conflict != "" {
		items = append(items, SitePreflightItem{Level: "fail", Code: "host_conflict", Text: fmt.Sprintf("域名与站点 %s 已绑定的 Host 冲突", conflict)})
	} else {
		items = append(items, SitePreflightItem{Level: "pass", Code: "host_unique", Text: "Host 格式合法且与其他站点无冲突"})
	}

	// Verify bound plans belong to this site_key and price monotonicity
	if len(norm.PlanIDs) > 0 {
		var plans []SubscriptionPlan
		if err := DB.WithContext(ctx).Where("id IN ?", norm.PlanIDs).Find(&plans).Error; err != nil {
			return nil, norm, err
		}
		byId := map[int]SubscriptionPlan{}
		for _, p := range plans {
			byId[p.Id] = p
		}
		missing := false
		wrongSite := false
		poolKindMismatch := ""
		type pv struct {
			price, credits float64
			name, kind     string
		}
		var pvs []pv
		for _, pid := range norm.PlanIDs {
			p, ok := byId[pid]
			if !ok || !p.CodingEnabled {
				missing = true
				continue
			}
			if strings.TrimSpace(p.SiteKey) != norm.SiteKey {
				wrongSite = true
			}
			kind := PoolKindOfPlan(p.Id)
			if err := ValidateSitePlanPoolKindInput(kind, p.DurationUnit, p.DurationValue); err != nil && poolKindMismatch == "" {
				poolKindMismatch = p.Title + ": " + err.Error()
			}
			pvs = append(pvs, pv{price: p.PriceAmount, credits: float64(p.TotalAmount) / float64(norm.Unit.QuotaPerUnit), name: p.Title, kind: kind})
		}
		if poolKindMismatch != "" {
			items = append(items, SitePreflightItem{Level: "fail", Code: "pool_kind_duration_mismatch", Text: "套餐 pool_kind 与有效期类型不一致：" + poolKindMismatch})
		}
		if missing {
			items = append(items, SitePreflightItem{Level: "fail", Code: "plan_missing", Text: "部分绑定的 plan_ids 不存在或未开启 Coding Plan"})
		}
		if wrongSite {
			items = append(items, SitePreflightItem{Level: "fail", Code: "plan_site_mismatch", Text: "绑定的套餐 site_key 与本站不一致（必须先在套餐上设置对应 site_key）"})
		}
		// Check monotonic unit price by credits ascending within each pool_kind separately
		// (subscription plans and topup credit packs are two independent price ladders).
		sort.Slice(pvs, func(i, j int) bool {
			if pvs[i].kind != pvs[j].kind {
				return pvs[i].kind < pvs[j].kind
			}
			return pvs[i].credits < pvs[j].credits
		})
		inverted := false
		for i := 1; i < len(pvs); i++ {
			if pvs[i].kind != pvs[i-1].kind || pvs[i].credits <= 0 || pvs[i-1].credits <= 0 {
				continue
			}
			perPrev := pvs[i-1].price / pvs[i-1].credits
			perCur := pvs[i].price / pvs[i].credits
			if perCur > perPrev*1.05 {
				inverted = true
			}
		}
		if inverted {
			items = append(items, SitePreflightItem{Level: "fail", Code: "plan_price_inverted", Text: "套餐单价倒挂：高档套餐「每积分单价」高于低档套餐，请调整额度或人民币售价"})
		} else if !missing && !wrongSite && poolKindMismatch == "" {
			items = append(items, SitePreflightItem{Level: "pass", Code: "plan_valid", Text: "套餐归属、池类型一致性与价格梯度校验通过"})
		}
	} else if forPublish {
		items = append(items, SitePreflightItem{Level: "fail", Code: "no_plan", Text: "未绑定任何套餐 plan_ids"})
	}

	// Q lock check: if published subscriptions exist on this site, Q must not change from published doc
	var existingSubs int64
	if err := DB.WithContext(ctx).Model(&UserSubscription{}).Where("site_key = ?", norm.SiteKey).Count(&existingSubs).Error; err == nil && existingSubs > 0 {
		var p SiteProfile
		if err := DB.WithContext(ctx).Where("site_key = ?", norm.SiteKey).First(&p).Error; err == nil && p.LiveRevisionId > 0 {
			var rev SiteProfileRevision
			if err := DB.WithContext(ctx).First(&rev, p.LiveRevisionId).Error; err == nil {
				var live SiteProfileDoc
				if json.Unmarshal([]byte(rev.Doc), &live) == nil && live.Unit.QuotaPerUnit != norm.Unit.QuotaPerUnit {
					items = append(items, SitePreflightItem{Level: "fail", Code: "quota_per_credit_locked", Text: "本站已有生效/历史订阅，积分换算常数 Q 禁止修改（保护用户对账单口径的一致性）"})
				}
			}
		}
	}

	// Target model existence & coding group routeability check
	if len(norm.Models) > 0 {
		groupModels := GetGroupEnabledModels("coding")
		enabledSet := map[string]bool{}
		for _, gm := range groupModels {
			enabledSet[gm] = true
		}
		unrouted := []string{}
		for _, m := range norm.Models {
			if len(groupModels) > 0 && !enabledSet[m.TargetID] {
				unrouted = append(unrouted, m.TargetID)
			}
		}
		if len(unrouted) > 0 {
			lvl := "warn"
			if forPublish {
				lvl = "fail"
			}
			items = append(items, SitePreflightItem{
				Level: lvl, Code: "target_not_in_coding_group",
				Text: fmt.Sprintf("部分 target_id 当前不在 coding 分组的启用模型列表中（若立即发布用户调用将 403/无渠道）：%s", strings.Join(unrouted, ", ")),
			})
		} else {
			items = append(items, SitePreflightItem{Level: "pass", Code: "models_ok", Text: fmt.Sprintf("%d 个上架模型 ID 唯一、积分单价为正，别名映射严格模式已就绪", len(norm.Models))})
		}
	} else {
		items = append(items, SitePreflightItem{Level: "fail", Code: "no_models", Text: "模型目录为空：请至少上架 1 个模型"})
	}

	// Payment methods warning for CNY
	hasCNY := false
	for _, m := range norm.Settlement.Methods {
		if m == "alipay" || m == "wechat" || m == "epay" {
			hasCNY = true
		}
	}
	if len(norm.Settlement.Methods) > 0 && !hasCNY {
		items = append(items, SitePreflightItem{Level: "warn", Code: "no_cny_method", Text: "本站仅启用了 Stripe 等外币渠道；外币渠道会按 price_amount 原值收款，请确认套餐标价与外币金额一致"})
	}

	// Static coding host collision check
	staticCoding, _ := common.ApiduoCodingHosts()
	for _, h := range norm.Hosts {
		if _, ok := staticCoding[h]; ok {
			items = append(items, SitePreflightItem{Level: "fail", Code: "host_static_coding", Text: fmt.Sprintf("域名 %s 已是 APIDUO_CODING_HOSTS 静态门面域名，不能被独立站资料覆盖", h)})
		}
	}

	// Infra reminder
	infraHosts := norm.Hosts
	needOriginEnv := []string{}
	for _, h := range infraHosts {
		if common.ApiduoSurfaceForHost(h) != common.SurfaceCoding {
			// Site profile provides coding surface via brand host lookup, but remind infra anyway
		}
		if common.SessionCookieSecure {
			trusted := false
			for _, u := range common.SessionCookieTrustedURLs {
				if strings.TrimRight(strings.ToLower(u), "/") == "https://"+h {
					trusted = true
					break
				}
			}
			if !trusted {
				items = append(items, SitePreflightItem{
					Level: "fail", Code: "origin_not_trusted",
					Text: fmt.Sprintf("生产已开启 SESSION_COOKIE_SECURE=true，但 https://%s 不在 SESSION_COOKIE_TRUSTED_URL 中：发布后将无法 refresh 登录会话，请先让运维补 env 并重启", h),
				})
			}
		} else {
			needOriginEnv = append(needOriginEnv, h)
		}
	}
	if len(needOriginEnv) > 0 {
		items = append(items, SitePreflightItem{
			Level: "warn", Code: "infra_checklist",
			Text: "请确认以上域名已完成 DNS A 解析、core-4 独立 nginx server_name vhost 与 TLS 证书 SAN 配置（未匹配 Host 会落默认 server 返回 401）",
		})
	}

	return items, norm, nil
}

// PublishSiteProfile validates draft (or supplied doc), syncs SubscriptionPlan rows & appends immutable revision.
func PublishSiteProfile(ctx context.Context, siteKey string, expectedLockRev int64, docOverride *SiteProfileDoc, note, actor string) (*SiteProfileRevision, SiteProfileDoc, error) {
	siteDraftMu.Lock()
	defer siteDraftMu.Unlock()

	var revOut *SiteProfileRevision
	var pubDoc SiteProfileDoc
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p SiteProfile
		if err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return ErrSiteProfileNotFound
			}
			return err
		}
		if expectedLockRev > 0 && p.LockRevision != expectedLockRev {
			return ErrSiteProfileVersionConflict
		}
		var doc SiteProfileDoc
		if docOverride != nil {
			doc = *docOverride
			doc.SiteKey = siteKey
		} else {
			if err := json.Unmarshal([]byte(p.DraftDoc), &doc); err != nil {
				return errors.New("site draft is empty or invalid")
			}
		}
		// Validate + uniqueness check inside transaction
		norm, err := NormalizeAndValidateSiteDoc(doc, true)
		if err != nil {
			return err
		}
		if err := validateHostUniquenessTx(tx, p.Id, norm); err != nil {
			return err
		}
		// Preflight items that must block publish (inversion, Q lock, plan mismatch)
		// Run via non-tx wrapper after commit? Better: check critical items here directly.
		// Sync bound SubscriptionPlan rows into this site's scope.
		if len(norm.PlanIDs) > 0 {
			if err := syncSitePlansTx(tx, p.SiteKey, norm); err != nil {
				return err
			}
		}

		var maxVer int
		if err := tx.Model(&SiteProfileRevision{}).Where("site_id = ?", p.Id).Select("COALESCE(MAX(version), 0)").Scan(&maxVer).Error; err != nil {
			return err
		}
		raw, err := json.Marshal(norm)
		if err != nil {
			return err
		}
		now := time.Now().Unix()
		rev := &SiteProfileRevision{
			SiteId: p.Id, Version: maxVer + 1, Doc: string(raw),
			ContentHash: hex.EncodeToString(common.Sha256Raw(raw))[:16],
			PublishNote: truncateRunes(note, 200), PublishedBy: truncateRunes(actor, 60), CreatedAt: now,
		}
		if err := tx.Create(rev).Error; err != nil {
			return err
		}
		p.LiveRevisionId = rev.Id
		p.LiveVersion = rev.Version
		p.DraftDoc = string(raw)
		p.LockRevision++
		p.UpdatedAt = now
		if err := tx.Save(&p).Error; err != nil {
			return err
		}
		if err := bumpSiteProfileSyncTx(tx); err != nil {
			return err
		}
		revOut = rev
		pubDoc = norm
		return nil
	})
	if err != nil {
		return nil, SiteProfileDoc{}, err
	}
	// Refresh local snapshot immediately after commit (best-effort)
	_ = ReloadSiteProfiles(context.Background())
	return revOut, pubDoc, nil
}

var ErrSiteProfileVersionConflict = errors.New("site profile version conflict, please refresh and retry")
var ErrSiteProfileNotFound = errors.New("site profile not found")

// syncSitePlansTx sets site_key and entitlement_version=1 on the site's bound plans.
// Plans not in norm.PlanIDs but belonging to this site_key are detached (site_key=”)? Keep them hidden via plan_ids list.
func syncSitePlansTx(tx *gorm.DB, siteKey string, norm SiteProfileDoc) error {
	var plans []SubscriptionPlan
	if err := lockForUpdate(tx).Where("id IN ?", norm.PlanIDs).Find(&plans).Error; err != nil {
		return err
	}
	if len(plans) != len(norm.PlanIDs) {
		return errors.New("some plan_ids do not exist")
	}
	for _, plan := range plans {
		if !plan.CodingEnabled {
			return fmt.Errorf("plan %d (%s) is not a Coding Plan", plan.Id, plan.Title)
		}
		if plan.SiteKey != "" && plan.SiteKey != siteKey {
			return fmt.Errorf("plan %d is already bound to another site %q", plan.Id, plan.SiteKey)
		}
		if plan.TotalAmount <= 0 {
			return fmt.Errorf("plan %d (%s) must have total_amount > 0 (credits pool quota)", plan.Id, plan.Title)
		}
		if err := tx.Model(&SubscriptionPlan{}).Where("id = ?", plan.Id).Updates(map[string]any{
			"site_key":            siteKey,
			"entitlement_version": 1,
		}).Error; err != nil {
			return err
		}
	}
	return nil
}

func SaveSiteProfileDraft(ctx context.Context, siteKey string, expectedLockRev int64, doc SiteProfileDoc) (int64, SiteProfileDoc, error) {
	siteDraftMu.Lock()
	defer siteDraftMu.Unlock()

	var newLock int64
	var norm SiteProfileDoc
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p SiteProfile
		if err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
			return ErrSiteProfileNotFound
		}
		if expectedLockRev > 0 && p.LockRevision != expectedLockRev {
			return ErrSiteProfileVersionConflict
		}
		doc.SiteKey = siteKey
		n, err := NormalizeAndValidateSiteDoc(doc, false)
		if err != nil {
			return err
		}
		if err := validateHostUniquenessTx(tx, p.Id, n); err != nil {
			return err
		}
		// If plan_ids supplied in draft, verify they exist and aren't bound to other sites (save binding early is convenient)
		if len(n.PlanIDs) > 0 {
			var boundPlans []SubscriptionPlan
			if err := lockForUpdate(tx).Where("id IN ?", n.PlanIDs).Find(&boundPlans).Error; err != nil {
				return err
			}
			if len(boundPlans) != len(n.PlanIDs) {
				return errors.New("some plan_ids do not exist")
			}
			for _, bp := range boundPlans {
				if !bp.CodingEnabled {
					return fmt.Errorf("plan %d is not a Coding Plan", bp.Id)
				}
				if bp.SiteKey != siteKey {
					return fmt.Errorf("plan %d belongs to site_key=%q (main/default plans cannot be claimed by a site); create a dedicated plan via /plans instead", bp.Id, bp.SiteKey)
				}
			}
		}
		raw, err := json.Marshal(n)
		if err != nil {
			return err
		}
		p.DraftDoc = string(raw)
		p.LockRevision++
		p.UpdatedAt = time.Now().Unix()
		newLock = p.LockRevision
		norm = n
		return tx.Save(&p).Error
	})
	return newLock, norm, err
}

func RollbackSiteProfile(ctx context.Context, siteKey string, targetVersion int, expectedLockRev int64, actor string) (*SiteProfileRevision, error) {
	siteDraftMu.Lock()
	defer siteDraftMu.Unlock()

	var revOut *SiteProfileRevision
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p SiteProfile
		if err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
			return ErrSiteProfileNotFound
		}
		if expectedLockRev > 0 && p.LockRevision != expectedLockRev {
			return ErrSiteProfileVersionConflict
		}
		var srcRev SiteProfileRevision
		if err := tx.Where("site_id = ? AND version = ?", p.Id, targetVersion).First(&srcRev).Error; err != nil {
			return errors.New("target revision not found")
		}
		var doc SiteProfileDoc
		if err := json.Unmarshal([]byte(srcRev.Doc), &doc); err != nil {
			return err
		}
		// Re-validate uniqueness (host may have been taken by another site meanwhile)
		if err := validateHostUniquenessTx(tx, p.Id, doc); err != nil {
			return err
		}
		var maxVer int
		if err := tx.Model(&SiteProfileRevision{}).Where("site_id = ?", p.Id).Select("COALESCE(MAX(version), 0)").Scan(&maxVer).Error; err != nil {
			return err
		}
		now := time.Now().Unix()
		rev := &SiteProfileRevision{
			SiteId: p.Id, Version: maxVer + 1, Doc: srcRev.Doc, ContentHash: srcRev.ContentHash,
			PublishNote: fmt.Sprintf("rollback to v%d", targetVersion), PublishedBy: truncateRunes(actor, 60), CreatedAt: now,
		}
		if err := tx.Create(rev).Error; err != nil {
			return err
		}
		p.LiveRevisionId = rev.Id
		p.LiveVersion = rev.Version
		p.DraftDoc = srcRev.Doc
		p.LockRevision++
		p.UpdatedAt = now
		if err := tx.Save(&p).Error; err != nil {
			return err
		}
		revOut = rev
		return bumpSiteProfileSyncTx(tx)
	})
	if err != nil {
		return nil, err
	}
	_ = ReloadSiteProfiles(context.Background())
	return revOut, nil
}

func SetSiteProfileEnabled(ctx context.Context, siteKey string, enabled bool, expectedLockRev int64) (int64, error) {
	siteDraftMu.Lock()
	defer siteDraftMu.Unlock()
	var newLock int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p SiteProfile
		if err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
			return ErrSiteProfileNotFound
		}
		if expectedLockRev > 0 && p.LockRevision != expectedLockRev {
			return ErrSiteProfileVersionConflict
		}
		p.Enabled = enabled
		p.LockRevision++
		p.UpdatedAt = time.Now().Unix()
		newLock = p.LockRevision
		if err := tx.Save(&p).Error; err != nil {
			return err
		}
		return bumpSiteProfileSyncTx(tx)
	})
	if err == nil {
		_ = ReloadSiteProfiles(context.Background())
	}
	return newLock, err
}

func ListSiteProfileRevisions(ctx context.Context, siteKey string) ([]SiteProfileRevision, error) {
	var p SiteProfile
	if err := DB.WithContext(ctx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
		return nil, err
	}
	var revs []SiteProfileRevision
	err := DB.WithContext(ctx).Where("site_id = ?", p.Id).Order("version desc").Limit(50).Find(&revs).Error
	return revs, err
}

// bumpSiteProfileSyncTx inserts a sync task in the same transaction as the site write.
// Every node registered syncTopicSiteProfiles in service init() reloads on its next tick (<=3s).
func bumpSiteProfileSyncTx(tx *gorm.DB) error {
	return bumpSyncTopic(tx, "site_profiles")
}

func truncateRunes(s string, max int) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > max {
		return string(r[:max])
	}
	return string(r)
}

// SitePlanUpsertInput is the structured input to create/update a Coding Plan bound to a site.
type SitePlanUpsertInput struct {
	PlanID              int
	Title               string
	Subtitle            string
	SalePriceCNY        float64
	SalePriceFen        int64
	TotalQuota          int64
	WindowShortQuota    int64
	WindowLongQuota     int64
	Concurrency         int
	TokenLimit          int
	RPMLimit            int
	DurationUnit        string
	DurationValue       int
	PoolKind            string
	Enabled             bool
	SortOrder           int
	AllowBalancePay     bool
	AllowWalletOverflow bool
	TargetPrefixes      []string
}

// UpsertSiteCodingPlanTx creates or updates a site-bound SubscriptionPlan and appends plan_id
// into the site's draft doc plan_ids atomically.
func UpsertSiteCodingPlanTx(ctx context.Context, siteKey string, in SitePlanUpsertInput) (*SubscriptionPlan, error) {
	plan, _, err := UpsertSiteCodingPlanWithLock(ctx, siteKey, in, 0)
	return plan, err
}

// UpsertSiteCodingPlanWithLock is UpsertSiteCodingPlanTx with optional expected_lock_revision optimistic locking.
// expectedLockRevision <= 0 skips the lock check (legacy callers). On conflict returns ErrSiteProfileVersionConflict
// along with currentLockRevision so callers can return HTTP 409 + current value.
func UpsertSiteCodingPlanWithLock(ctx context.Context, siteKey string, in SitePlanUpsertInput, expectedLockRevision int64) (*SubscriptionPlan, int64, error) {
	if err := ValidateSitePlanPoolKindInput(in.PoolKind, in.DurationUnit, in.DurationValue); err != nil {
		return nil, 0, err
	}
	siteDraftMu.Lock()
	defer siteDraftMu.Unlock()

	var out SubscriptionPlan
	var currentLock int64
	err := DB.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var p SiteProfile
		if err := lockForUpdate(tx).Where("site_key = ?", siteKey).First(&p).Error; err != nil {
			return ErrSiteProfileNotFound
		}
		currentLock = p.LockRevision
		if expectedLockRevision > 0 && expectedLockRevision != p.LockRevision {
			return ErrSiteProfileVersionConflict
		}
		draft := SiteProfileDoc{}
		if strings.TrimSpace(p.DraftDoc) != "" {
			if err := json.Unmarshal([]byte(p.DraftDoc), &draft); err != nil {
				return err
			}
		}
		q := draft.Unit.QuotaPerUnit
		if q <= 0 {
			q = 500000
		}
		// Price-per-credit monotonicity check against sibling plans in this site's draft
		var siblingIDs []int
		for _, pid := range draft.PlanIDs {
			if pid != in.PlanID {
				siblingIDs = append(siblingIDs, pid)
			}
		}
		if len(siblingIDs) > 0 && draft.Unit.Kind == "credits" {
			var siblings []SubscriptionPlan
			if err := tx.Where("id IN ?", siblingIDs).Find(&siblings).Error; err == nil {
				sibIDs := make([]int, 0, len(siblings))
				for _, sb := range siblings {
					sibIDs = append(sibIDs, sb.Id)
				}
				sibKinds := poolKindsOfPlansTx(tx, sibIDs)
				newPer := in.SalePriceCNY / (float64(in.TotalQuota) / float64(q))
				newKind := ResolveSitePlanPoolKind(in.PoolKind, in.DurationUnit)
				for _, sib := range siblings {
					if sibKinds[sib.Id] != newKind {
						continue
					}
					sibCred := float64(sib.TotalAmount) / float64(q)
					if sibCred <= 0 {
						continue
					}
					sibPer := sib.PriceAmount / sibCred
					newCred := float64(in.TotalQuota) / float64(q)
					smallerTierPrice, largerTierPrice := in.SalePriceCNY, sib.PriceAmount
					smallerTierPer, largerTierPer := newPer, sibPer
					if newCred > sibCred {
						smallerTierPrice, largerTierPrice = sib.PriceAmount, in.SalePriceCNY
						smallerTierPer, largerTierPer = sibPer, newPer
					}
					// Invariant 1: buying more credits must never cost less total CNY than fewer credits.
					if largerTierPrice < smallerTierPrice-0.005 {
						return fmt.Errorf("plan total price inversion with %s (more credits %.0f costs less ¥%.2f than ¥%.2f)", sib.Title, newCred, in.SalePriceCNY, sib.PriceAmount)
					}
					// Invariant 2: higher-credits tier must not have higher unit price per credit
					if largerTierPer > smallerTierPer*1.05 {
						return fmt.Errorf("plan unit price inversion with %s (%.4f CNY/unit vs %.4f CNY/unit)", sib.Title, newPer, sibPer)
					}
				}
			}
		}

		prefixes := in.TargetPrefixes
		if len(prefixes) == 0 {
			// Fallback prefixes from site models so codingplan.Validate passes
			for _, m := range draft.Models {
				if m.Enabled {
					prefixes = append(prefixes, m.TargetID)
				}
			}
		}
		if len(prefixes) == 0 {
			prefixes = []string{"deepseek-*"}
		}

		if in.PlanID > 0 {
			if err := lockForUpdate(tx).Where("id = ?", in.PlanID).First(&out).Error; err != nil {
				return errors.New("plan not found")
			}
			// Never claim or overwrite main/default (site_key="") or another site's plans.
			if out.SiteKey != siteKey {
				return fmt.Errorf("plan %d belongs to site_key=%q and cannot be modified by site %q", out.Id, out.SiteKey, siteKey)
			}
		}
		enabled := in.Enabled
		allowBal := in.AllowBalancePay
		allowOverflow := in.AllowWalletOverflow
		out.SiteKey = siteKey
		out.EntitlementVersion = 1
		out.CodingEnabled = true
		out.Title = in.Title
		out.Subtitle = in.Subtitle
		out.PriceAmount = in.SalePriceCNY
		out.Currency = "CNY"
		out.SalePriceFen = in.SalePriceFen
		out.TotalAmount = in.TotalQuota
		out.QuotaResetPeriod = SubscriptionResetNever
		out.CustomSeconds = 0
		out.Enabled = enabled
		out.SortOrder = in.SortOrder
		out.AllowBalancePay = &allowBal
		out.AllowWalletOverflow = &allowOverflow
		out.CodingProtocols = EncodeCodingStringList(codingplan.AllProtocols)
		out.CodingModelPrefixes = EncodeCodingStringList(prefixes)
		// Both subscription pools and 1-year credit pack pools do not throttle by 5h/weekly windows:
		// apply sentinel window limits and never-reset so each pool's own credit balance governs usage.
		poolKind := ResolveSitePlanPoolKind(in.PoolKind, in.DurationUnit)
		out.PoolKind = poolKind
		out.WindowMode = WindowModeExempt
		ApplyPureCreditPackWindowDefaults(&out)
		// Pin duration to the pool_kind so pool rows created from this plan always get the pool's own lifecycle:
		//   subscription -> month/1, yearly -> year/1, topup -> day/ValidityDays(default 365).
		switch poolKind {
		case CreditPoolKindSubscription:
			out.DurationUnit = SubscriptionDurationMonth
			out.DurationValue = 1
		case CreditPoolKindYearly:
			out.DurationUnit = SubscriptionDurationYear
			out.DurationValue = 1
		default:
			out.DurationUnit = SubscriptionDurationDay
			out.DurationValue = CreditPackDefaultValidityDays
			if in.DurationValue > 0 {
				out.DurationValue = in.DurationValue
			}
		}
		out.CodingConcurrencyLimit = in.Concurrency
		out.CodingTokenLimit = in.TokenLimit
		out.CodingRPMLimit = in.RPMLimit
		out.StripePriceId = ""
		out.CreemProductId = ""
		out.WaffoPancakeProductId = ""
		out.UpgradeGroup = ""
		out.DowngradeGroup = ""

		if err := ValidateCodingPlanConfig(&out); err != nil {
			return err
		}

		if out.Id == 0 {
			if err := tx.Create(&out).Error; err != nil {
				return err
			}
		} else {
			if err := tx.Save(&out).Error; err != nil {
				return err
			}
		}
		if err := SetSitePlanPoolKindTx(tx, out.Id, siteKey, poolKind); err != nil {
			return err
		}

		// Ensure plan_id is in draft.PlanIDs
		found := false
		for _, pid := range draft.PlanIDs {
			if pid == out.Id {
				found = true
				break
			}
		}
		if !found {
			draft.PlanIDs = append(draft.PlanIDs, out.Id)
		}
		draft.SiteKey = siteKey
		rawDraft, err := json.Marshal(draft)
		if err != nil {
			return err
		}
		p.DraftDoc = string(rawDraft)
		p.LockRevision++
		p.UpdatedAt = time.Now().Unix()
		if err := tx.Save(&p).Error; err != nil {
			return err
		}
		currentLock = p.LockRevision
		return nil
	})
	if err != nil {
		return nil, currentLock, err
	}
	return &out, currentLock, nil
}
