package contact_setting

import (
	"encoding/json"
	"net/url"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// ResolveSiteKeyForHost 把请求 Host 解析成 site_key。
// 规则（稳定、向后兼容）：
//  1. 若配置加载了 APIDUO_BRAND_SITES_JSON 且 Host 命中某 BrandSite：
//     - 其 PublicOrigin 的 Host 等于 system_setting.ServerAddress 的 Host，或仅它一个站，仍归 main；
//     - 其余非主站使用其 PublicOrigin 的主机名作为 site_key（如 tokenduo.cn），确定性且可反查 Host。
//  2. 未命中 BrandSite 或未配置 BrandSites 列表时：仅 ServerAddress 主机名（或未设置 ServerAddress 时的非本地域名兜底）及回环地址归 main；
//     其它子域/其它主机一律返回自身规范化主机名作为 site_key（不在 RolloutSiteKeys 中，第一期自动不开放，绝不串主站内容）。
func ResolveSiteKeyForHost(hostHeader string) string {
	h := common.NormalizeRequestHostname(hostHeader)
	mainHost := mainServerHostname()
	if h == "" {
		return MainSiteKey
	}
	// 回环与本机直连始终视为本地主站联调
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return MainSiteKey
	}
	// ServerAddress 是主站门面域名的权威来源
	if mainHost != "" && h == mainHost {
		return MainSiteKey
	}

	sites, err := common.LoadBrandSites()
	if err == nil {
		for i := range sites {
			bs := &sites[i]
			for _, candidate := range bs.Hosts {
				if candidate == h {
					if isMainBrandSite(bs, mainHost) {
						return MainSiteKey
					}
					return BrandSiteKeyOf(bs)
				}
			}
		}
	}
	// 未显式设置 ServerAddress 时，为避免误伤同实例上的其它子站，仍要求域名与 BrandSites 首个 full 站一致才认 main；
	// 其余未匹配 Host 返回自身规范化主机名，由 IsRolledOutSite 闸门决定是否开放。
	return h
}

func BrandSiteKeyOf(bs *common.BrandSite) string {
	if bs == nil {
		return MainSiteKey
	}
	origin := strings.TrimPrefix(strings.TrimPrefix(bs.PublicOrigin, "https://"), "http://")
	if idx := strings.IndexByte(origin, '/'); idx >= 0 {
		origin = origin[:idx]
	}
	origin = strings.ToLower(strings.TrimSpace(origin))
	if origin == "" {
		return MainSiteKey
	}
	return origin
}

func isMainBrandSite(bs *common.BrandSite, mainHost string) bool {
	originHost := strings.ToLower(strings.TrimSpace(BrandSiteKeyOf(bs)))
	if originHost != "" && originHost == mainHost {
		return true
	}
	// 未显式配置 ServerAddress 时，列表里第一个 surface=full 的品牌站视为主站门面。
	if mainHost == "" && bs.Surface == common.SurfaceFull && true {
		sites, _ := common.LoadBrandSites()
		for _, candidate := range sites {
			if candidate.Surface != common.SurfaceCoding {
				return BrandSiteKeyOf(&candidate) == originHost
			}
		}
	}
	return false
}

func mainServerHostname() string {
	raw := strings.TrimSpace(system_setting.ServerAddress)
	if raw == "" {
		return ""
	}
	if !strings.Contains(raw, "://") {
		raw = "https://" + raw
	}
	u, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return strings.ToLower(u.Hostname())
}

// IsMainSiteRequest 判断请求 Host 是否属于第一期开放的主站范围。
func IsMainSiteRequest(hostHeader string) bool {
	return ResolveSiteKeyForHost(hostHeader) == MainSiteKey
}

// Resolve 计算指定 site_key 与业务模板的三层合并结果。
// 对非主站（未开放）调用方会包装成 PublicConfig{Enabled:false, RolledOut:false}；这里仍返回完整求值供管理面预览。
func (t Tree) Resolve(siteKey, profileOverride string) ResolvedConfig {
	siteKey = NormalizeSiteKey(siteKey)
	profKey := strings.TrimSpace(profileOverride)
	if profKey == "" || !KnownProfile(profKey) {
		profKey = t.ProfileForSite(siteKey)
	}
	prof, hasProf := t.Profiles[profKey]
	if !hasProf {
		prof = DefaultProfiles()[profKey]
	}
	g := t.Global
	ov := t.Sites[siteKey]

	res := ResolvedConfig{
		SiteKey: siteKey, ProfileKey: profKey, ProfileLabel: profileLabelOf(profKey),
		Placements: DefaultPlacements(), FieldOrigins: map[string]string{},
		Sections: []Section{},
	}

	// 顶层字段继承链：Global -> Profile -> SiteOverride
	chain := []struct {
		origin string
		fields map[string]any
	}{{"global", g.Fields}, {"profile", prof.Fields}, {"site", ov.Fields}}

	for _, layer := range chain {
		for _, key := range []string{"title", "subtitle", "fallback_email", "reply_hours", "biz_sla"} {
			if v, ok := layer.fields[key]; ok {
				s := strField(map[string]any{"v": v}, "v")
				// 空字符串覆盖：仅显式配置了键才覆盖（管理员主动清空是合法的）
				applyString(&res, key, s)
				res.FieldOrigins[key] = layer.origin
			}
		}
		if v, ok := layer.fields["enabled"]; ok {
			if b, ok := v.(bool); ok {
				res.Enabled = b
				res.FieldOrigins["enabled"] = layer.origin
			}
		}
		if pRaw, ok := layer.fields["placements"].(map[string]any); ok && pRaw != nil {
			res.Placements = normalizePlacements(pRaw, res.Placements)
			res.FieldOrigins["placements"] = layer.origin
		}
		if iRaw, ok := layer.fields["inquiries"].(map[string]any); ok && iRaw != nil {
			inq := res.Inquiries
			if inq.IPRateLimitPerHr == 0 {
				inq = DefaultInquiries()
			}
			if b, ok := iRaw["form_enabled"].(bool); ok {
				inq.FormEnabled = b
			}
			if s := strField(iRaw, "wecom_webhook"); s != "" || layer.origin == "site" {
				// site 层若显式带空 webhook 表示清除继承的 webhook，保持整组替换语义
				if rawVal, exists := iRaw["wecom_webhook"]; exists {
					_ = rawVal
					inq.WecomWebhook = s
				}
			}
			if n := numField(iRaw, "ip_rate_limit_per_hr", inq.IPRateLimitPerHr); n >= 1 {
				inq.IPRateLimitPerHr = n
			}
			res.Inquiries = inq
			res.FieldOrigins["inquiries"] = layer.origin
		}
	}
	// 若任何一层都没设置过（例如旧版本配置的 global 没有 inquiries），回退默认
	if res.FieldOrigins["inquiries"] == "" {
		res.Inquiries = DefaultInquiries()
	}
	res.HasForm = res.Inquiries.FormEnabled && res.Enabled
	res.RateLimit = res.Inquiries.IPRateLimitPerHr

	// Section 合并：最小原子单位是 Section（整组替换，绝不跨组合并 item）
	res.Sections = mergeSections(g, prof, ov)
	return res
}

func applyString(res *ResolvedConfig, key, val string) {
	switch key {
	case "title":
		res.Title = val
	case "subtitle":
		res.Subtitle = val
	case "fallback_email":
		res.FallbackEmail = val
	case "reply_hours":
		res.ReplyHours = val
	case "biz_sla":
		res.BizSLA = val
	}
}

func profileLabelOf(key string) string {
	for _, p := range Profiles() {
		if p.Key == key {
			return p.Label
		}
	}
	return key
}

func inferProfileForSite(siteKey string) string {
	if siteKey == MainSiteKey {
		return "dev-api"
	}
	// 未来非主站如需显式绑定模板，可在 siteOverrides[siteKey].Fields["profile"] 指定（预留字段）。
	return "dev-api"
}

func mergeSections(g, p, o Layer) []Section {
	gMap, pMap, oMap := g.Sections, p.Sections, o.Sections
	seen := map[string]bool{}
	out := make([]Section, 0, len(pMap)+len(gMap)+len(oMap))

	appendResolved := func(id string, src *Section, origin string, overridden, newInSite bool) {
		if src == nil {
			return // 显式 null 表示隐藏/禁用该继承分组
		}
		cp := *src
		cp.Items = append([]Item(nil), src.Items...)
		cp.Origin = origin
		cp.Overridden = overridden
		cp.IsNewInSite = newInSite
		seen[id] = true
		out = append(out, cp)
	}

	// 1. Profile 分组（按 Profile 显式 Order + 未列 id 字典序）——若站点层有同 id 覆盖（对象则替换，null 则隐藏），应用站点规则
	for _, id := range orderedKeys(p.Order, pMap) {
		if ov, exists := oMap[id]; exists {
			appendResolved(id, ov, "site", true, false)
		} else {
			appendResolved(id, pMap[id], "profile", false, false)
		}
	}

	// 2. Global 中未被 Profile 接管的分组（如全局防诈骗声明）——按 Global 顺序追加；站点层仍可覆盖或隐藏
	for _, id := range orderedKeys(g.Order, gMap) {
		if seen[id] {
			continue
		}
		// 若某 profile 显式声明了同名 id（含 null 隐藏）则交给 profile 决策
		if oMap[id] == nil && hasKey(oMap, id) {
			continue
		}
		if ov, exists := oMap[id]; exists {
			appendResolved(id, ov, "site", true, false)
		} else {
			appendResolved(id, gMap[id], "global", false, false)
		}
	}

	// 3. 站点层新增的分组（Profile/Global 都没有的 id）——优先按站点层 Order，其余按 id 字典序
	for _, id := range orderedKeys(o.Order, oMap) {
		if !seen[id] {
			appendResolved(id, oMap[id], "site", false, true)
		}
	}

	return out
}

func hasKey(m map[string]*Section, k string) bool {
	_, ok := m[k]
	return ok
}

func orderedKeys(explicitOrder []string, m map[string]*Section) []string {
	seen := map[string]bool{}
	keys := make([]string, 0, len(m))
	for _, k := range explicitOrder {
		if _, ok := m[k]; ok && !seen[k] {
			seen[k] = true
			keys = append(keys, k)
		}
	}
	var rest []string
	for k := range m {
		if !seen[k] {
			rest = append(rest, k)
		}
	}
	sortStrings(rest)
	return append(keys, rest...)
}

func sortStrings(in []string) {
	for i := 1; i < len(in); i++ {
		for j := i; j > 0 && in[j] < in[j-1]; j-- {
			in[j], in[j-1] = in[j-1], in[j]
		}
	}
}

// ResolveProfileOfSite 返回站点当前配置的 profile（允许站点通过 fields.profile 覆盖）。
func (t Tree) ProfileForSite(siteKey string) string {
	siteKey = NormalizeSiteKey(siteKey)
	prof := inferProfileForSite(siteKey)
	if ov, ok := t.Sites[siteKey]; ok {
		if p := strField(ov.Fields, "profile"); p != "" && KnownProfile(p) {
			prof = p
		}
	}
	return prof
}

// BuildPublic 生成下发给前台的安全配置。严格执行：
//   - 第一期主站闸门（非 main 一律 RolledOut=false, Enabled=false, Sections 为空）
//   - enabled 总开关
//   - Section/Item enabled 过滤
//   - Banner starts_at / ends_at 时间窗过滤
//   - 绝不携带 wecom_webhook 或内部字段
func (t Tree) BuildPublic(siteKey, profileOverride string, now time.Time) PublicConfig {
	siteKey = NormalizeSiteKey(siteKey)
	rolledOut := IsRolledOutSite(siteKey)
	empty := PublicConfig{
		Enabled: false, SiteKey: siteKey, RolledOut: rolledOut,
		Placements: Placements{}, Sections: []Section{},
	}
	if !rolledOut {
		return empty
	}
	profKey := profileOverride
	if profKey == "" {
		profKey = t.ProfileForSite(siteKey)
	}
	r := t.Resolve(siteKey, profKey)
	pub := PublicConfig{
		Enabled: r.Enabled, SiteKey: r.SiteKey, RolledOut: true, ProfileKey: r.ProfileKey,
		Title: r.Title, Subtitle: r.Subtitle, FallbackEmail: r.FallbackEmail,
		ReplyHours: r.ReplyHours, BizSLA: r.BizSLA, Placements: r.Placements,
		HasForm: r.HasForm, FormIPLimit: r.Inquiries.IPRateLimitPerHr, Sections: []Section{},
	}
	if !pub.Enabled {
		pub.Placements = Placements{}
		return pub
	}

	nowLocal := now.In(time.Local).Format("2006-01-02T15:04:05")
	for _, sec := range r.Sections {
		if !sec.Enabled {
			continue
		}
		outSec := Section{
			ID: sec.ID, Title: sec.Title, Desc: sec.Desc, Icon: sec.Icon,
			Layout: sec.Layout, Cols: sec.Cols, Accent: sec.Accent, Enabled: true,
			Scope: sec.Scope, Items: []Item{},
		}
		for _, it := range sec.Items {
			if !it.Enabled {
				continue
			}
			if it.Type == "status_banner" {
				st := strField(it.Fields, "starts_at")
				en := strField(it.Fields, "ends_at")
				if st != "" && st > nowLocal {
					continue
				}
				if en != "" && en <= nowLocal {
					continue
				}
			}
			// 公开接口确认 item.Fields 已不含敏感字段（Schema 已严格白名单化）
			outSec.Items = append(outSec.Items, it)
		}
		if len(outSec.Items) > 0 {
			pub.Sections = append(pub.Sections, outSec)
		}
	}
	return pub
}

// SanitizePublicJSON 校验把已存储的 Published 快照转成 PublicConfig（容错解析，绝不让脏缓存打挂网关）。
func SanitizePublicJSON(raw string, siteKey string, now time.Time) PublicConfig {
	siteKey = NormalizeSiteKey(siteKey)
	empty := PublicConfig{Enabled: false, SiteKey: siteKey, RolledOut: IsRolledOutSite(siteKey), Placements: Placements{}, Sections: []Section{}}
	if !empty.RolledOut || strings.TrimSpace(raw) == "" {
		return empty
	}
	var snap struct {
		Tree Tree `json:"tree"`
	}
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return empty
	}
	return snap.Tree.BuildPublic(siteKey, "", now)
}
