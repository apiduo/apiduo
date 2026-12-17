package system_setting

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestApiduoAppearanceNormalizeClampsEveryField(t *testing.T) {
	setting := ApiduoAppearanceSetting{
		Enabled: true,
		Style:   "sparkles",
		SpeedMS: 1,
		RingPX:  99,
		TailDeg: 0,
	}
	setting.Normalize()

	if setting.Style != ApiduoAppearanceStyleFlow {
		t.Fatalf("unknown style must fall back to flow, got %q", setting.Style)
	}
	if setting.SpeedMS != defaultApiduoAppearanceSetting.SpeedMS {
		t.Fatalf("speed must fall back to the default, got %d", setting.SpeedMS)
	}
	if setting.RingPX != defaultApiduoAppearanceSetting.RingPX {
		t.Fatalf("ring must fall back to the default, got %v", setting.RingPX)
	}
	if setting.TailDeg != defaultApiduoAppearanceSetting.TailDeg {
		t.Fatalf("tail must fall back to the default, got %d", setting.TailDeg)
	}
}

func TestApiduoAppearanceNormalizeKeepsEmptyColor(t *testing.T) {
	// Empty means "follow the theme". Filling it in here would freeze the
	// effect to whichever palette was current on the day it was saved.
	setting := ApiduoAppearanceSetting{Style: ApiduoAppearanceStylePulse, Color: "   "}
	setting.Normalize()
	if setting.Color != "" {
		t.Fatalf("blank colour must stay empty, got %q", setting.Color)
	}
}

func TestApiduoAppearanceSnapshotDropsStyleWhenDisabled(t *testing.T) {
	setting := ApiduoAppearanceSetting{
		Enabled: false,
		Style:   ApiduoAppearanceStyleRainbow,
		Color:   "#f00",
		SpeedMS: 2000,
		RingPX:  2,
		TailDeg: 90,
	}
	snapshot := setting.Snapshot()

	if snapshot.Enabled {
		t.Fatal("disabled setting must report disabled")
	}
	if snapshot.Style != ApiduoAppearanceStyleNone {
		t.Fatalf("disabled snapshot must not name a style, got %q", snapshot.Style)
	}
	if snapshot.Color != "" || snapshot.SpeedMS != 0 || snapshot.RingPX != 0 || snapshot.TailDeg != 0 {
		t.Fatalf("disabled snapshot must be blank, got %+v", snapshot)
	}
}

func TestApiduoAppearanceSnapshotNormalizesEnabled(t *testing.T) {
	setting := ApiduoAppearanceSetting{
		Enabled: true,
		Style:   "nope",
		SpeedMS: 3200,
		RingPX:  1.5,
		TailDeg: 120,
	}
	snapshot := setting.Snapshot()

	if !snapshot.Enabled || snapshot.Style != ApiduoAppearanceStyleFlow {
		t.Fatalf("expected a flow snapshot, got %+v", snapshot)
	}
	// Snapshot must not mutate the caller's copy.
	if setting.Style != "nope" {
		t.Fatalf("Snapshot must not write back to the setting, got %q", setting.Style)
	}
}

func TestApiduoAppearanceDefaultsAreSteady(t *testing.T) {
	if !defaultApiduoAppearanceSetting.Enabled {
		t.Fatal("the effect ships on: apiduo surfaces are identified by it")
	}
	if defaultApiduoAppearanceSetting.Style != ApiduoAppearanceStyleFlow {
		t.Fatalf("default style must be flow, got %q", defaultApiduoAppearanceSetting.Style)
	}
	if defaultApiduoAppearanceSetting.Color != "" {
		t.Fatal("default colour must follow the theme")
	}
	if defaultApiduoAppearanceSetting.Template != ApiduoTemplateClassic {
		t.Fatalf("default template must be classic, got %q", defaultApiduoAppearanceSetting.Template)
	}
}

func TestApiduoAppearanceTemplateNormalizesAndSurvivesDisabled(t *testing.T) {
	unknown := ApiduoAppearanceSetting{Template: "neon-unknown"}
	unknown.Normalize()
	if unknown.Template != ApiduoTemplateClassic {
		t.Fatalf("unknown template must fall back to classic, got %q", unknown.Template)
	}

	tech := ApiduoAppearanceSetting{Template: ApiduoTemplateTechAurora, Style: ApiduoAppearanceStyleFlow}
	tech.Normalize()
	if tech.Template != ApiduoTemplateTechAurora {
		t.Fatalf("known template must be kept, got %q", tech.Template)
	}

	// Turning the decoration off must not silently revert the site template.
	tech.Enabled = false
	snapshot := tech.Snapshot()
	if snapshot.Template != ApiduoTemplateTechAurora {
		t.Fatalf("disabled snapshot must keep the template, got %q", snapshot.Template)
	}
	if snapshot.Enabled || snapshot.Style != ApiduoAppearanceStyleNone {
		t.Fatalf("disabled snapshot must still disable the effect, got %+v", snapshot)
	}
}

func TestApiduoTemplatesKeepEveryShippedId(t *testing.T) {
	// Every family the console offers must survive Normalize unchanged; a typo
	// here means saving the template silently snaps back to classic.
	for _, id := range ApiduoTemplates {
		setting := ApiduoAppearanceSetting{Template: id, Style: ApiduoAppearanceStyleFlow, Enabled: true}
		setting.Normalize()
		if setting.Template != id {
			t.Errorf("template %q was normalized to %q", id, setting.Template)
		}
	}
	if len(ApiduoTemplates) != 13 {
		t.Fatalf("expected 13 templates (classic + 12 styles), got %d", len(ApiduoTemplates))
	}
}

func TestApiduoAppearanceLoginCopyNormalizes(t *testing.T) {
	setting := ApiduoAppearanceSetting{
		LoginSlogan:       "  万模归一，\n  API 直达  ",
		LoginSubtitle:     "多供应商\t多渠道",
		LoginDomainSlogan: strings.Repeat("长", ApiduoLoginDomainSloganMaxRunes+5),
		LoginDomain:       "  Aapi.cn ",
		LoginDomainURL:    "javascript:alert(1)",
	}
	setting.Normalize()

	if setting.LoginSlogan != "万模归一， API 直达" {
		t.Fatalf("whitespace must collapse into single spaces, got %q", setting.LoginSlogan)
	}
	if setting.LoginSubtitle != "多供应商 多渠道" {
		t.Fatalf("tabs must collapse into a space, got %q", setting.LoginSubtitle)
	}
	if got := len([]rune(setting.LoginDomainSlogan)); got != ApiduoLoginDomainSloganMaxRunes {
		t.Fatalf("overlong copy must be capped at %d runes, got %d", ApiduoLoginDomainSloganMaxRunes, got)
	}
	if setting.LoginDomain != "Aapi.cn" {
		t.Fatalf("domain label must be trimmed, got %q", setting.LoginDomain)
	}
	if setting.LoginDomainURL != "" {
		t.Fatalf("non-http link must be cleared, got %q", setting.LoginDomainURL)
	}

	valid := ApiduoAppearanceSetting{LoginDomainURL: " https://aapi.cn "}
	valid.Normalize()
	if valid.LoginDomainURL != "https://aapi.cn" {
		t.Fatalf("http(s) link must survive Normalize, got %q", valid.LoginDomainURL)
	}
}

func TestApiduoAppearanceLoginCopySurvivesDisabled(t *testing.T) {
	setting := ApiduoAppearanceSetting{
		Enabled:            false,
		Style:              ApiduoAppearanceStyleRainbow,
		LoginSlogan:        "万模归一，API 直达",
		LoginSubtitle:      "多供应商 · 多渠道 · 多模型聚合",
		LoginDomainSlogan:  "一个 API，就是 AAPI",
		LoginDomain:        "aapi.cn",
		LoginDomainURL:     "https://aapi.cn",
		LoginDomainEnabled: true,
	}
	snapshot := setting.Snapshot()
	if snapshot.Enabled || snapshot.Style != ApiduoAppearanceStyleNone {
		t.Fatalf("disabled snapshot must still drop the decoration, got %+v", snapshot)
	}
	if snapshot.LoginSlogan != "万模归一，API 直达" ||
		snapshot.LoginSubtitle != "多供应商 · 多渠道 · 多模型聚合" ||
		snapshot.LoginDomainSlogan != "一个 API，就是 AAPI" ||
		snapshot.LoginDomain != "aapi.cn" ||
		snapshot.LoginDomainURL != "https://aapi.cn" ||
		!snapshot.LoginDomainEnabled {
		t.Fatalf("sign-in copy is content and must survive Enabled=false, got %+v", snapshot)
	}
}

func TestApiduoAppearanceLoginDomainEnabledDefaultsOn(t *testing.T) {
	if !defaultApiduoAppearanceSetting.LoginDomainEnabled {
		t.Fatal("the domain badge ships on: a fresh install shows the default slogan")
	}
	if defaultApiduoAppearanceSetting.LoginSlogan != "" {
		t.Fatal("default sign-in copy must stay empty so the localized built-in default applies")
	}
}

func TestApiduoLoginDomainRulesNormalize(t *testing.T) {
	enabled := false
	setting := ApiduoAppearanceSetting{
		LoginDomainRules: `[
			{"host":"  HTTPS://AAPI.CN:8443/sign-in ","slogan":"  万模归一，API 直达 ","domain_enabled":false},
			{"host":"*.Example.COM.","subtitle":"子域副标题"},
			{"host":"bad host!","slogan":"x"},
			{"host":"aapi.cn","slogan":"重复项"}
		]`,
	}
	setting.Normalize()

	rules := ParseApiduoLoginDomainRules(setting.LoginDomainRules)
	if len(rules) != 2 {
		t.Fatalf("expected 2 valid unique rules, got %d: %+v", len(rules), rules)
	}
	if rules[0].Host != "aapi.cn" {
		t.Fatalf("scheme/port/path/case must fold into the bare host, got %q", rules[0].Host)
	}
	if rules[0].Slogan != "万模归一，API 直达" {
		t.Fatalf("copy must be trimmed, got %q", rules[0].Slogan)
	}
	if rules[0].DomainEnabled == nil || *rules[0].DomainEnabled != enabled {
		t.Fatalf("explicit domain_enabled must survive, got %v", rules[0].DomainEnabled)
	}
	if rules[1].Host != "*.example.com" {
		t.Fatalf("wildcard host must stay a lowercase wildcard, got %q", rules[1].Host)
	}
	if rules[1].DomainEnabled != nil {
		t.Fatal("omitted domain_enabled must stay nil so it inherits the site switch")
	}
	// Stored form is canonical compact JSON and stable across Normalize calls.
	first := setting.LoginDomainRules
	setting.Normalize()
	if setting.LoginDomainRules != first {
		t.Fatalf("Normalize must be idempotent, got %q then %q", first, setting.LoginDomainRules)
	}
	var decoded []map[string]any
	if err := json.Unmarshal([]byte(first), &decoded); err != nil {
		t.Fatalf("stored rules must be valid JSON: %v", err)
	}
}

func TestApiduoLoginDomainRulesCapsAndDegrades(t *testing.T) {
	many := make([]string, 0, ApiduoLoginRulesMax+5)
	for i := range ApiduoLoginRulesMax + 5 {
		many = append(many, `{"host":"h`+strings.Repeat("a", i+1)+`.example.com"}`)
	}
	capped := ApiduoAppearanceSetting{LoginDomainRules: "[" + strings.Join(many, ",") + "]"}
	capped.Normalize()
	if got := len(ParseApiduoLoginDomainRules(capped.LoginDomainRules)); got != ApiduoLoginRulesMax {
		t.Fatalf("rules must be capped at %d, got %d", ApiduoLoginRulesMax, got)
	}

	for _, bad := range []string{"not json", `{"host":"aapi.cn"}`, `[{"host":"aapi.cn"`} {
		setting := ApiduoAppearanceSetting{LoginDomainRules: bad}
		setting.Normalize()
		if setting.LoginDomainRules != "" {
			t.Errorf("malformed rules %q must clear, got %q", bad, setting.LoginDomainRules)
		}
	}
	if got := ParseApiduoLoginDomainRules("not json"); got == nil || len(got) != 0 {
		t.Fatalf("Parse must degrade to an empty array, got %#v", got)
	}
}

func TestApiduoLoginDomainRulesSurviveDisabledAndSnapshot(t *testing.T) {
	enabled := true
	setting := ApiduoAppearanceSetting{
		Enabled: false,
		Style:   ApiduoAppearanceStyleRainbow,
		LoginDomainRules: `[{"host":"aapi.cn","slogan":"万模归一，API 直达",` +
			`"domain_slogan":"一个 API，就是 AAPI","domain_label":"aapi.cn",` +
			`"domain_url":"https://aapi.cn","domain_enabled":true}]`,
	}
	snapshot := setting.Snapshot()
	if snapshot.Enabled {
		t.Fatal("decoration must still be off")
	}
	if len(snapshot.LoginDomainRules) != 1 {
		t.Fatalf("per-domain copy is content and must survive Enabled=false, got %+v", snapshot.LoginDomainRules)
	}
	rule := snapshot.LoginDomainRules[0]
	if rule.Host != "aapi.cn" || rule.Slogan != "万模归一，API 直达" || rule.DomainSlogan != "一个 API，就是 AAPI" ||
		rule.DomainLabel != "aapi.cn" || rule.DomainURL != "https://aapi.cn" ||
		rule.DomainEnabled == nil || *rule.DomainEnabled != enabled {
		t.Fatalf("snapshot rule mismatch: %+v", rule)
	}
}

func TestApiduoLoginRuleHostNormalization(t *testing.T) {
	cases := map[string]string{
		"aapi.cn":                       "aapi.cn",
		"  AAPI.CN ":                    "aapi.cn",
		"https://aapi.cn/sign-in":       "aapi.cn",
		"aapi.cn:8443":                  "aapi.cn",
		"aapi.cn.":                      "aapi.cn",
		"*.AAPI.cn":                     "*.aapi.cn",
		"*.aapi.cn:443":                 "*.aapi.cn",
		"localhost":                     "localhost",
		"":                              "",
		"*.":                            "",
		"aapi..cn":                      "",
		"-bad.example.com":              "",
		"bad_host.example.com":          "",
		"aapi.cn/path":                  "aapi.cn",
		strings.Repeat("a", 64) + ".cn": "",
	}
	for input, want := range cases {
		if got := NormalizeApiduoLoginRuleHost(input); got != want {
			t.Errorf("NormalizeApiduoLoginRuleHost(%q) = %q, want %q", input, got, want)
		}
	}
}
