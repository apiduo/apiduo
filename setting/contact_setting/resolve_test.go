package contact_setting

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

func TestThreeLayerInheritanceAndSectionOverride(t *testing.T) {
	tree := DefaultTree()
	tree.Global.Fields["enabled"] = true
	tree.Global.Fields["reply_hours"] = "09:00-18:00"

	// 主站继承 dev-api，无覆盖
	r := tree.Resolve(MainSiteKey, "")
	if r.ProfileKey != "dev-api" || !r.Enabled || r.ReplyHours != "09:00-18:00" {
		t.Fatalf("unexpected base resolve: %+v", r)
	}
	origins := map[string]string{}
	for _, s := range r.Sections {
		origins[s.ID] = s.Origin
	}
	if origins["sec_support_main"] != "profile" || origins["sec_anti_fraud"] != "global" {
		t.Fatalf("unexpected origins: %+v", origins)
	}

	// 给主站覆盖 sec_biz（整组替换）并覆盖 reply_hours，再改 dev-api 模板 sec_biz 不应影响主站
	tree.Sites[MainSiteKey] = Layer{
		Fields: map[string]any{"reply_hours": "10:00-22:00"},
		Sections: map[string]*Section{
			"sec_biz": {
				ID: "sec_biz", Title: "主站定制商务", Enabled: true, Layout: "cards", Cols: 1,
				Items: []Item{{ID: "custom_one", Type: "contact_card", Enabled: true, Fields: map[string]any{
					"title": "Only one", "email": "only@main.example.com",
				}}},
			},
		},
		Order: []string{"sec_biz"},
	}
	prof := tree.Profiles["dev-api"]
	prof.Sections["sec_biz"].Items = append(prof.Sections["sec_biz"].Items, Item{ID: "from_template_later", Type: "info_card", Enabled: true, Fields: map[string]any{"title": "template", "desc": "later"}})
	tree.Profiles["dev-api"] = prof

	r2 := tree.Resolve(MainSiteKey, "")
	if r2.ReplyHours != "10:00-22:00" || r2.FieldOrigins["reply_hours"] != "site" {
		t.Fatalf("site field override failed: %+v", r2)
	}
	for _, s := range r2.Sections {
		if s.ID == "sec_biz" {
			if s.Origin != "site" || len(s.Items) != 1 || s.Items[0].ID != "custom_one" {
				t.Fatalf("section override must replace whole section without residue: %+v", s)
			}
		}
	}

	// 显式 Order 生效：主站新建分组放最前
	tree.Sites[MainSiteKey].Sections["sec_promo"] = &Section{ID: "sec_promo", Title: "Promo", Enabled: true, Layout: "stack", Cols: 1, Items: []Item{
		{ID: "b1", Type: "status_banner", Enabled: true, Fields: map[string]any{"title": "Sale", "level": "brand"}},
	}}
	ovMain := tree.Sites[MainSiteKey]
	ovMain.Order = []string{"sec_promo"}
	tree.Sites[MainSiteKey] = ovMain
	r3 := tree.Resolve(MainSiteKey, "")
	// profile 顺序在前（sec_support_main 未覆盖仍在 profile 序位），site 新增分组在末尾但 Order 内相对顺序正确
	if r3.Sections[len(r3.Sections)-1].ID != "sec_promo" {
		t.Fatalf("new site section should be appended: %+v", sectionIDs(r3.Sections))
	}

	// 非主站从未开放：RolledOut=false、Enabled=false、Sections 为空，即便 Sites 里写了配置也不下发
	tree.Sites["tokenduo.cn"] = Layer{
		Fields: map[string]any{"enabled": true},
		Sections: map[string]*Section{
			"sec_support_main": {ID: "sec_support_main", Title: "Other site group", Enabled: true, Items: []Item{{ID: "x", Type: "wecom_group", Enabled: true, Fields: map[string]any{"name": "Secret other group", "qr_url": "https://cdn.example.com/secret.png"}}}},
		},
	}
	pubOther := tree.BuildPublic("tokenduo.cn", "", time.Now())
	if pubOther.Enabled || pubOther.RolledOut || len(pubOther.Sections) != 0 {
		t.Fatalf("non-main site must NOT be served during phase 1 rollout: %+v", pubOther)
	}
}

func TestValidationBlocksUnsafeURLsAndUnknownFields(t *testing.T) {
	// http 图片
	_, err := NormalizeItem(Item{ID: "a", Type: "wecom_group", Enabled: true, Fields: map[string]any{"name": "g", "qr_url": "http://cdn.example.com/q.png"}})
	if err == nil {
		t.Fatal("http QR image URL must be rejected")
	}
	// data / base64
	_, err = NormalizeItem(Item{ID: "a", Type: "wecom_group", Enabled: true, Fields: map[string]any{"name": "g", "qr_url": "data:image/png;base64,abc"}})
	if err == nil {
		t.Fatal("base64 QR image must be rejected")
	}
	// javascript 链接
	_, err = NormalizeItem(Item{ID: "a", Type: "link_card", Enabled: true, Fields: map[string]any{"title": "x", "url": "javascript:alert(1)"}})
	if err == nil {
		t.Fatal("javascript: link must be rejected")
	}
	// //evil.com protocol-relative
	_, err = NormalizeItem(Item{ID: "a", Type: "link_card", Enabled: true, Fields: map[string]any{"title": "x", "url": "//evil.com"}})
	if err == nil {
		t.Fatal("protocol-relative URL must be rejected")
	}

	// 未声明的敏感字段（比如注入 wecom_webhook 到 item.fields）必须被剥离
	n, err := NormalizeItem(Item{ID: "ok_card", Type: "contact_card", Enabled: true, Fields: map[string]any{
		"title": "Biz", "email": "biz@example.com", "wecom_webhook": "https://evil.example.com/hook", "extra": 123,
	}})
	if err != nil {
		t.Fatalf("valid item rejected: %v", err)
	}
	if _, ok := n.Fields["wecom_webhook"]; ok {
		t.Fatal("unknown field wecom_webhook must be stripped from item")
	}
}

func TestPublicOutputNeverLeaksWebhookAndRespectsBannerWindow(t *testing.T) {
	tree := DefaultTree()
	tree.Global.Fields["enabled"] = true
	tree.Global.Fields["inquiries"] = map[string]any{
		"form_enabled": true, "wecom_webhook": "https://qyapi.weixin.qq.com/cgi-bin/webhook/send?key=secretkey123", "ip_rate_limit_per_hr": 5,
	}
	now := time.Date(2027, 1, 2, 10, 0, 0, 0, time.Local)
	// 在活动分组里放 3 个 Banner：未开始、进行中、已结束
	prof := tree.Profiles["dev-api"]
	sec := prof.Sections["sec_official_media"]
	sec.Items = append(sec.Items,
		Item{ID: "future_b", Type: "status_banner", Enabled: true, Fields: map[string]any{"title": "Future", "starts_at": "2027-01-03T00:00"}},
		Item{ID: "now_b", Type: "status_banner", Enabled: true, Fields: map[string]any{"title": "Active", "starts_at": "2027-01-01T00:00", "ends_at": "2027-01-03T00:00"}},
		Item{ID: "past_b", Type: "status_banner", Enabled: true, Fields: map[string]any{"title": "Past", "ends_at": "2027-01-01T12:00"}},
	)
	tree.Profiles["dev-api"] = prof

	pub := tree.BuildPublic(MainSiteKey, "", now)
	raw, _ := json.Marshal(pub)
	if strings.Contains(string(raw), "secretkey123") || strings.Contains(string(raw), "wecom_webhook") {
		t.Fatal("public config MUST NOT leak internal WeCom webhook")
	}
	foundActive, foundFuture, foundPast := false, false, false
	for _, s := range pub.Sections {
		for _, it := range s.Items {
			switch it.ID {
			case "now_b":
				foundActive = true
			case "future_b":
				foundFuture = true
			case "past_b":
				foundPast = true
			}
		}
	}
	if !foundActive || foundFuture || foundPast {
		t.Fatalf("banner time window filter failed: active=%v future=%v past=%v", foundActive, foundFuture, foundPast)
	}
}

func TestHostSiteKeyResolution(t *testing.T) {
	prevAddr := common.OptionMap
	_ = prevAddr
	common.ResetBrandSitesForTest()
	defer common.ResetBrandSitesForTest()
	// 配了两个 BrandSite：main-domain.com 与非主站 brand-b.example.com
	t.Setenv("APIDUO_BRAND_SITES_JSON", `[
	  {"hosts":["main.example.com"],"public_origin":"https://main.example.com","site_name":"API DUO","surface":"full"},
	  {"hosts":["tokenduo.cn","www.tokenduo.cn"],"public_origin":"https://tokenduo.cn","site_name":"TokenDuo","surface":"coding"}
	]`)
	// 不设置 ServerAddress 匹配 main.example.com 时，只有 ServerAddress 精确等于才认 main。
	// 这里显式检查非主站 Host 解析成 tokenduo.cn，未知 Host 解析成 main
	if got := ResolveSiteKeyForHost("tokenduo.cn:443"); got != "tokenduo.cn" {
		t.Fatalf("expected tokenduo.cn site_key, got %s", got)
	}
	if got := ResolveSiteKeyForHost("www.tokenduo.cn"); got != "tokenduo.cn" {
		t.Fatalf("expected www.tokenduo.cn to map to primary origin key tokenduo.cn, got %s", got)
	}
	if got := ResolveSiteKeyForHost("unknown-host.test"); got != "unknown-host.test" {
		t.Fatalf("unknown host must keep its own site_key (not leak main), got %s", got)
	}
}

func sectionIDs(list []Section) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.ID)
	}
	return out
}

func TestHostWithoutBrandSitesOnlyMainServerAddressIsMain(t *testing.T) {
	common.ResetBrandSitesForTest()
	defer common.ResetBrandSitesForTest()
	t.Setenv("APIDUO_BRAND_SITES_JSON", "")
	prev := system_setting.ServerAddress
	system_setting.ServerAddress = "https://apiduo.cn"
	defer func() { system_setting.ServerAddress = prev }()

	cases := map[string]string{
		"apiduo.cn":           MainSiteKey,
		"apiduo.cn:443":       MainSiteKey,
		"localhost:3000":      MainSiteKey,
		"127.0.0.1:39047":     MainSiteKey,
		"workbuddy.apiduo.cn": "workbuddy.apiduo.cn",
		"image.apiduo.cn":     "image.apiduo.cn",
		"future.apiduo.cn":    "future.apiduo.cn",
		"tokenplan.apiduo.cn": "tokenplan.apiduo.cn",
	}
	for host, want := range cases {
		if got := ResolveSiteKeyForHost(host); got != want {
			t.Fatalf("ResolveSiteKeyForHost(%q) = %q, want %q", host, got, want)
		}
	}
}

func TestSanitizeTimeWindowIdempotentRoundTrip(t *testing.T) {
	tree := DefaultTree()
	gf := tree.Global.Fields
	gf["enabled"] = true
	p := tree.Profiles["dev-api"]
	sec := p.Sections["sec_biz"]
	sec.Items = append(sec.Items, Item{
		ID: "banner_idem", Type: "status_banner", Enabled: true,
		Fields: map[string]any{"title": "限时活动", "ends_at": "2099-12-31T23:59", "starts_at": "2027-01-01 09:00"},
	})
	b1, err := json.Marshal(tree)
	if err != nil {
		t.Fatal(err)
	}
	n1, err := ParseTree(string(b1))
	if err != nil {
		t.Fatalf("first ParseTree failed: %v", err)
	}

	// Simulate write -> store -> read back -> ParseTree again (must NOT fail or drop main fields)
	b2, _ := json.Marshal(n1)
	n2, err := ParseTree(string(b2))
	if err != nil {
		t.Fatalf("second ParseTree on normalized JSON failed (self-poisoning bug): %v", err)
	}

	// Third round trip byte-identical
	b3, _ := json.Marshal(n2)
	if string(b2) != string(b3) {
		t.Fatalf("normalization is not idempotent: round 2 != round 3")
	}
	if n2.Global.Fields["enabled"] != true {
		t.Fatal("global fields lost on round trip")
	}
}
