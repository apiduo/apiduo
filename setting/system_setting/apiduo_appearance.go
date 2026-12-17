package system_setting

import (
	"encoding/json"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/config"
)

// Apiduo appearance styles.
//
// These are the shapes the stylesheet in web/src/styles/apiduo-appearance.css
// knows how to draw. The list is closed on purpose: a value the stylesheet does
// not implement would leave apiduo surfaces with no effect at all, which is
// worse than falling back to the default.
const (
	ApiduoAppearanceStyleFlow      = "flow"
	ApiduoAppearanceStyleSpotlight = "spotlight"
	ApiduoAppearanceStyleSheen     = "sheen"
	ApiduoAppearanceStylePulse     = "pulse"
	ApiduoAppearanceStyleRainbow   = "rainbow"
	ApiduoAppearanceStyleNone      = "none"
)

// ApiduoAppearanceStyles is the closed set above, in the order the console
// lists it.
var ApiduoAppearanceStyles = []string{
	ApiduoAppearanceStyleFlow,
	ApiduoAppearanceStyleSpotlight,
	ApiduoAppearanceStyleSheen,
	ApiduoAppearanceStylePulse,
	ApiduoAppearanceStyleRainbow,
	ApiduoAppearanceStyleNone,
}

// Apiduo holiday skins.
//
// A holiday skin is a site-wide palette: it replaces the accent colour the
// whole console is drawn with, not just the decoration on apiduo surfaces.
// The ids deliberately match the effect presets on the console so an operator
// picks "Spring Festival" once instead of coordinating two lists.
var ApiduoHolidays = []string{
	ApiduoHolidaySpringFestival,
	ApiduoHolidayMidAutumn,
	ApiduoHolidayNationalDay,
	ApiduoHolidayHalloween,
	ApiduoHolidayChristmas,
}

const (
	ApiduoHolidaySpringFestival = "spring-festival"
	ApiduoHolidayMidAutumn      = "mid-autumn"
	ApiduoHolidayNationalDay    = "national-day"
	ApiduoHolidayHalloween      = "halloween"
	ApiduoHolidayChristmas      = "christmas"
)

const (
	apiduoAppearanceMinSpeedMS = 600
	apiduoAppearanceMaxSpeedMS = 20000
	apiduoAppearanceMinRingPX  = 0.5
	apiduoAppearanceMaxRingPX  = 6
	apiduoAppearanceMinTailDeg = 10
	apiduoAppearanceMaxTailDeg = 350
)

// Apiduo site templates.
//
// A template is a complete site-wide look, not just an accent colour: the
// stylesheet in web/src/styles/apiduo-tech.css draws every id in this list.
// Classic is the upstream look and is what ships until an operator picks
// another one, so upgrading never changes a site's appearance by surprise.
const (
	ApiduoTemplateClassic    = "classic"
	ApiduoTemplateNeon       = "neon"
	ApiduoTemplateGlass      = "glass"
	ApiduoTemplateSwiss      = "swiss"
	ApiduoTemplateTechAurora = "tech-aurora"
	ApiduoTemplateHud        = "hud"
	ApiduoTemplateTerminal   = "terminal"
	ApiduoTemplateBento      = "bento"
	ApiduoTemplateBrutal     = "brutal"
	ApiduoTemplateY2K        = "y2k"
	ApiduoTemplateEnterprise = "enterprise"
	ApiduoTemplateChristmas  = "christmas"
	ApiduoTemplateNewYear    = "new-year"
)

// ApiduoTemplates is the closed set above, in the order the console lists it.
// The list follows the visual style families the console offers: dark neon,
// glassmorphism, Swiss minimal, aurora flow, hologram HUD, terminal, bento,
// tech brutalism, Y2K retro-futurism, enterprise trust, Christmas Festive and New Year Fireworks.
var ApiduoTemplates = []string{
	ApiduoTemplateClassic,
	ApiduoTemplateNeon,
	ApiduoTemplateGlass,
	ApiduoTemplateSwiss,
	ApiduoTemplateTechAurora,
	ApiduoTemplateHud,
	ApiduoTemplateTerminal,
	ApiduoTemplateBento,
	ApiduoTemplateBrutal,
	ApiduoTemplateY2K,
	ApiduoTemplateEnterprise,
	ApiduoTemplateChristmas,
	ApiduoTemplateNewYear,
}

// Bounds for the configurable sign-in copy. The console form, Normalize and
// the option validator all share these numbers so a value the form accepts is
// never silently truncated on the way to the browser.
const (
	ApiduoLoginSloganMaxRunes       = 60
	ApiduoLoginSubtitleMaxRunes     = 120
	ApiduoLoginDomainSloganMaxRunes = 60
	ApiduoLoginDomainMaxRunes       = 64
	// ApiduoLoginRulesMax caps the per-domain overrides. The list travels in
	// the public snapshot; a few dozen hosts is plenty for white-label
	// instances and keeps the payload bounded.
	ApiduoLoginRulesMax = 50
	// ApiduoLoginRuleHostMaxRunes is the DNS hostname ceiling (RFC 1035).
	ApiduoLoginRuleHostMaxRunes = 253
)

// ApiduoLoginDomainRule overrides the sign-in copy for one hostname.
//
// Match semantics live in the browser (resolveLoginSlogan): an exact host wins
// over a wildcard, and among wildcards the longest suffix wins. Empty text
// fields inherit the site-wide login_* value (which itself falls back to the
// localized built-in default); nil DomainEnabled inherits the site-wide
// switch while an explicit value overrides it for this host only.
type ApiduoLoginDomainRule struct {
	Host          string `json:"host"`
	Slogan        string `json:"slogan,omitempty"`
	Subtitle      string `json:"subtitle,omitempty"`
	DomainSlogan  string `json:"domain_slogan,omitempty"`
	DomainLabel   string `json:"domain_label,omitempty"`
	DomainURL     string `json:"domain_url,omitempty"`
	DomainEnabled *bool  `json:"domain_enabled,omitempty"`
}

// ApiduoAppearanceSetting is the decoration apiduo paints on its own surfaces.
//
// Every field is a plain scalar. The console writes one option row per field,
// so a half-filled form keeps the untouched fields instead of replacing the
// whole configuration with a template default. Numeric bounds are enforced in
// Normalize rather than only in the form: an operator can write these rows
// directly, and a value of 0ms would make the animation spin at an unbounded
// rate.
type ApiduoAppearanceSetting struct {
	// Template names the site-wide look. Independent of Enabled: that switch
	// only controls the decorative highlight, never the template palette.
	Template string `json:"template"`
	// Enabled is the master switch. Off renders exactly what upstream renders.
	Enabled bool `json:"enabled"`
	// Style picks the shape. Empty means "not configured yet" and resolves to
	// flow, which is what the channel picker already ships.
	Style string `json:"style"`
	// Color is a CSS color. Empty means "follow the theme" — the effect then
	// tracks --primary, so a theme change carries over without a second edit.
	Color string `json:"color"`
	// SpeedMS is one full revolution, in milliseconds.
	SpeedMS int `json:"speed_ms"`
	// RingPX is the visible stroke width.
	RingPX float64 `json:"ring_px"`
	// TailDeg is the angular length of the travelling highlight.
	TailDeg int `json:"tail_deg"`
	// Glow adds a drop-shadow around the highlight.
	Glow bool `json:"glow"`
	// Holiday names a site-wide palette. Empty means "no holiday".
	Holiday string `json:"holiday"`
	// HolidayFrom and HolidayTo bound the window as MM-DD, so one set of rows
	// can be prepared in advance and left in place across years. Both empty
	// means the holiday is on whenever Holiday names one; the browser does the
	// date comparison because only it knows the visitor's local date.
	HolidayFrom string `json:"holiday_from"`
	HolidayTo   string `json:"holiday_to"`

	// Login page copy. These are site content, not decoration: they reach the
	// browser even when Enabled is false (same reasoning as Template). Empty
	// means "use the built-in localized default" so a fresh install keeps the
	// shipped slogan without configuring anything, while white-label
	// deployments can set their own per domain or instance.
	LoginSlogan       string `json:"login_slogan"`
	LoginSubtitle     string `json:"login_subtitle"`
	LoginDomainSlogan string `json:"login_domain_slogan"`
	LoginDomain       string `json:"login_domain"`
	LoginDomainURL    string `json:"login_domain_url"`
	// LoginDomainEnabled hides the whole domain badge (slogan + domain) when
	// an instance has no domain to show.
	LoginDomainEnabled bool `json:"login_domain_enabled"`
	// LoginDomainRules is a JSON array of ApiduoLoginDomainRule. Stored as a
	// string like the other JSON typed options so the flat option-row model
	// (one scalar per field) stays intact.
	LoginDomainRules string `json:"login_domain_rules"`
}

const apiduoAppearanceSettingKey = "apiduo_appearance_setting"

var defaultApiduoAppearanceSetting = ApiduoAppearanceSetting{
	Template:           ApiduoTemplateClassic,
	Enabled:            true,
	Style:              ApiduoAppearanceStyleFlow,
	SpeedMS:            3200,
	RingPX:             1.5,
	TailDeg:            120,
	Glow:               true,
	LoginDomainEnabled: true,
}

func init() {
	config.GlobalConfig.Register(apiduoAppearanceSettingKey, &defaultApiduoAppearanceSetting)
}

var apiduoAppearanceOnce sync.Once

// GetApiduoAppearanceSetting returns the live configuration.
//
// Persisted option rows are replayed on first use because registration alone
// only covers live edits: an admin update reaches the struct by reflection, but
// nothing restores the rows at boot.
func GetApiduoAppearanceSetting() *ApiduoAppearanceSetting {
	apiduoAppearanceOnce.Do(func() {
		common.OptionMapRWMutex.RLock()
		options := make(map[string]string, 8)
		const prefix = apiduoAppearanceSettingKey + "."
		for key, value := range common.OptionMap {
			if field, ok := strings.CutPrefix(key, prefix); ok {
				options[field] = value
			}
		}
		common.OptionMapRWMutex.RUnlock()

		if len(options) == 0 {
			return
		}
		if err := config.UpdateConfigFromMap(&defaultApiduoAppearanceSetting, options); err != nil {
			common.SysError(common.LogText("failed to load apiduo appearance setting: %s", err.Error()))
			return
		}
		defaultApiduoAppearanceSetting.Normalize()
	})
	return &defaultApiduoAppearanceSetting
}

// Normalize pulls every field into a range the stylesheet can render.
//
// It is idempotent and runs both after a load and before the public copy is
// built, so a value written straight into the option table cannot reach the
// browser as-is.
func (s *ApiduoAppearanceSetting) Normalize() {
	if !isApiduoTemplate(s.Template) {
		s.Template = ApiduoTemplateClassic
	}
	if !isApiduoAppearanceStyle(s.Style) {
		s.Style = ApiduoAppearanceStyleFlow
	}
	if s.SpeedMS < apiduoAppearanceMinSpeedMS || s.SpeedMS > apiduoAppearanceMaxSpeedMS {
		s.SpeedMS = defaultApiduoAppearanceSetting.SpeedMS
	}
	if s.RingPX < apiduoAppearanceMinRingPX || s.RingPX > apiduoAppearanceMaxRingPX {
		s.RingPX = defaultApiduoAppearanceSetting.RingPX
	}
	if s.TailDeg < apiduoAppearanceMinTailDeg || s.TailDeg > apiduoAppearanceMaxTailDeg {
		s.TailDeg = defaultApiduoAppearanceSetting.TailDeg
	}
	// An unset colour must stay unset: nil and empty both mean "follow the
	// theme", and rewriting it here would freeze the effect to today's palette.
	s.Color = strings.TrimSpace(s.Color)

	if !isApiduoHoliday(s.Holiday) {
		s.Holiday = ""
	}
	s.HolidayFrom = normalizeHolidayDate(s.HolidayFrom)
	s.HolidayTo = normalizeHolidayDate(s.HolidayTo)
	// A half-open window is a typo, not an intent. Clearing both makes the
	// holiday behave as "always on", which is what an operator who only filled
	// in one end almost certainly wanted.
	if s.HolidayFrom == "" || s.HolidayTo == "" {
		s.HolidayFrom = ""
		s.HolidayTo = ""
	}

	s.LoginSlogan = normalizeApiduoLoginText(s.LoginSlogan, ApiduoLoginSloganMaxRunes)
	s.LoginSubtitle = normalizeApiduoLoginText(s.LoginSubtitle, ApiduoLoginSubtitleMaxRunes)
	s.LoginDomainSlogan = normalizeApiduoLoginText(s.LoginDomainSlogan, ApiduoLoginDomainSloganMaxRunes)
	s.LoginDomain = normalizeApiduoLoginText(s.LoginDomain, ApiduoLoginDomainMaxRunes)
	s.LoginDomainURL = normalizeApiduoLoginURL(s.LoginDomainURL)
	s.LoginDomainRules = normalizeApiduoLoginRulesRaw(s.LoginDomainRules)
}

// ParseApiduoLoginDomainRules decodes the stored JSON into normalized rules.
// Malformed input degrades to an empty list rather than failing the snapshot:
// Normalize already cleans the stored string, this is the delivery guard.
func ParseApiduoLoginDomainRules(raw string) []ApiduoLoginDomainRule {
	rules := []ApiduoLoginDomainRule{}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return rules
	}
	var parsed []ApiduoLoginDomainRule
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return rules
	}
	return normalizeApiduoLoginDomainRules(parsed)
}

// normalizeApiduoLoginRulesRaw canonicalizes the stored JSON string: invalid
// JSON clears the field, valid rules are normalized, deduplicated and capped.
func normalizeApiduoLoginRulesRaw(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || raw == "null" || raw == "[]" {
		return ""
	}
	var parsed []ApiduoLoginDomainRule
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return ""
	}
	normalized := normalizeApiduoLoginDomainRules(parsed)
	if len(normalized) == 0 {
		return ""
	}
	encoded, err := json.Marshal(normalized)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// normalizeApiduoLoginDomainRules keeps the first rule per host, drops rules
// with an unusable host, and clamps every copy field.
func normalizeApiduoLoginDomainRules(rules []ApiduoLoginDomainRule) []ApiduoLoginDomainRule {
	out := make([]ApiduoLoginDomainRule, 0, len(rules))
	seen := make(map[string]struct{}, len(rules))
	for _, rule := range rules {
		if len(out) >= ApiduoLoginRulesMax {
			break
		}
		host := normalizeApiduoLoginRuleHost(rule.Host)
		if host == "" {
			continue
		}
		if _, dup := seen[host]; dup {
			continue
		}
		seen[host] = struct{}{}
		out = append(out, ApiduoLoginDomainRule{
			Host:          host,
			Slogan:        normalizeApiduoLoginText(rule.Slogan, ApiduoLoginSloganMaxRunes),
			Subtitle:      normalizeApiduoLoginText(rule.Subtitle, ApiduoLoginSubtitleMaxRunes),
			DomainSlogan:  normalizeApiduoLoginText(rule.DomainSlogan, ApiduoLoginDomainSloganMaxRunes),
			DomainLabel:   normalizeApiduoLoginText(rule.DomainLabel, ApiduoLoginDomainMaxRunes),
			DomainURL:     normalizeApiduoLoginURL(rule.DomainURL),
			DomainEnabled: normalizeApiduoLoginRuleBool(rule.DomainEnabled),
		})
	}
	return out
}

// normalizeApiduoLoginRuleBool copies an explicit boolean so the normalized
// rules never alias the caller's value.
func normalizeApiduoLoginRuleBool(value *bool) *bool {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

// NormalizeApiduoLoginRuleHost exposes the host canonicalization to the
// option validator so save-time checks and delivery agree on what is valid.
func NormalizeApiduoLoginRuleHost(value string) string {
	return normalizeApiduoLoginRuleHost(value)
}

// normalizeApiduoLoginRuleHost reduces user input to a matchable hostname:
// lowercase, no scheme, no port, no path, no trailing dot. A leading "*." is
// kept to mean "any subdomain of". Returns "" when nothing valid is left.
func normalizeApiduoLoginRuleHost(value string) string {
	host := strings.ToLower(strings.TrimSpace(value))
	if host == "" {
		return ""
	}
	wildcard := false
	if rest, ok := strings.CutPrefix(host, "*."); ok {
		wildcard = true
		host = rest
	}
	if strings.Contains(host, "://") {
		parsed, err := url.Parse(host)
		if err != nil {
			return ""
		}
		host = strings.ToLower(parsed.Hostname())
	} else {
		if slash := strings.IndexByte(host, '/'); slash >= 0 {
			host = host[:slash]
		}
		if colon := strings.IndexByte(host, ':'); colon >= 0 {
			host = host[:colon]
		}
	}
	host = strings.TrimSuffix(host, ".")
	if host == "" || len(host) > ApiduoLoginRuleHostMaxRunes {
		return ""
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 {
			return ""
		}
		if label[0] == '-' || label[len(label)-1] == '-' {
			return ""
		}
		for _, r := range label {
			if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' {
				continue
			}
			return ""
		}
	}
	if wildcard {
		// "*.": nothing to match under a bare root.
		if host == "" {
			return ""
		}
		return "*." + host
	}
	return host
}

// normalizeApiduoLoginText collapses whitespace into single spaces and caps the
// rune length. The sign-in copy is one line by design; a newline pasted from a
// document would otherwise break the headline layout.
func normalizeApiduoLoginText(value string, maxRunes int) string {
	fields := strings.Fields(value)
	if len(fields) == 0 {
		return ""
	}
	joined := strings.Join(fields, " ")
	runes := []rune(joined)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes]))
	}
	return joined
}

// normalizeApiduoLoginURL keeps only http(s) links; anything else clears the
// link (the badge then falls back to deriving one from the domain label).
func normalizeApiduoLoginURL(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	parsed, err := url.Parse(value)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return ""
	}
	return value
}

// normalizeHolidayDate accepts MM-DD and returns "" for anything else.
//
// Month and day only, so a single row survives into next year without an
// operator remembering to bump it.
func normalizeHolidayDate(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	if _, err := time.Parse("01-02", value); err != nil {
		return ""
	}
	return value
}

func isApiduoHoliday(holiday string) bool {
	for _, candidate := range ApiduoHolidays {
		if candidate == holiday {
			return true
		}
	}
	return false
}

func isApiduoAppearanceStyle(style string) bool {
	for _, candidate := range ApiduoAppearanceStyles {
		if candidate == style {
			return true
		}
	}
	return false
}

func isApiduoTemplate(template string) bool {
	for _, candidate := range ApiduoTemplates {
		if candidate == template {
			return true
		}
	}
	return false
}

// ApiduoAppearanceSnapshot is what the browser receives.
//
// It is a separate type rather than the setting struct so that a future admin
// only field cannot leak into an endpoint that answers without authentication.
type ApiduoAppearanceSnapshot struct {
	// Template stays in the reply even when Enabled is false: an operator can
	// switch the site look without the decorative highlight.
	Template string  `json:"template"`
	Enabled  bool    `json:"enabled"`
	Style    string  `json:"style"`
	Color    string  `json:"color"`
	SpeedMS  int     `json:"speed_ms"`
	RingPX   float64 `json:"ring_px"`
	TailDeg  int     `json:"tail_deg"`
	Glow     bool    `json:"glow"`
	Holiday  string  `json:"holiday"`
	// The window stays in the reply even though the browser decides whether it
	// is open: the console shows it, and a client that ignores it still gets a
	// holiday name rather than silence.
	HolidayFrom string `json:"holiday_from"`
	HolidayTo   string `json:"holiday_to"`
	// Sign-in page copy travels regardless of Enabled: it is content, not
	// decoration. Empty values mean "use the localized built-in default".
	LoginSlogan        string `json:"login_slogan"`
	LoginSubtitle      string `json:"login_subtitle"`
	LoginDomainSlogan  string `json:"login_domain_slogan"`
	LoginDomain        string `json:"login_domain"`
	LoginDomainURL     string `json:"login_domain_url"`
	LoginDomainEnabled bool   `json:"login_domain_enabled"`
	// Per-domain sign-in copy overrides, matched by the browser against the
	// hostname the visitor actually used.
	LoginDomainRules []ApiduoLoginDomainRule `json:"login_domain_rules"`
}

// Snapshot returns the normalized public view.
func (s ApiduoAppearanceSetting) Snapshot() ApiduoAppearanceSnapshot {
	normalized := s
	normalized.Normalize()
	if !normalized.Enabled {
		// The disabled shape carries no style so a stale cached stylesheet
		// cannot decorate anything even if a client ignores the flag. The
		// template and the sign-in copy are not decoration, so they still travel.
		return ApiduoAppearanceSnapshot{
			Template:           normalized.Template,
			Enabled:            false,
			Style:              ApiduoAppearanceStyleNone,
			LoginSlogan:        normalized.LoginSlogan,
			LoginSubtitle:      normalized.LoginSubtitle,
			LoginDomainSlogan:  normalized.LoginDomainSlogan,
			LoginDomain:        normalized.LoginDomain,
			LoginDomainURL:     normalized.LoginDomainURL,
			LoginDomainEnabled: normalized.LoginDomainEnabled,
			LoginDomainRules:   ParseApiduoLoginDomainRules(normalized.LoginDomainRules),
		}
	}
	return ApiduoAppearanceSnapshot{
		Template:           normalized.Template,
		Enabled:            true,
		Style:              normalized.Style,
		Color:              normalized.Color,
		SpeedMS:            normalized.SpeedMS,
		RingPX:             normalized.RingPX,
		TailDeg:            normalized.TailDeg,
		Glow:               normalized.Glow,
		Holiday:            normalized.Holiday,
		HolidayFrom:        normalized.HolidayFrom,
		HolidayTo:          normalized.HolidayTo,
		LoginSlogan:        normalized.LoginSlogan,
		LoginSubtitle:      normalized.LoginSubtitle,
		LoginDomainSlogan:  normalized.LoginDomainSlogan,
		LoginDomain:        normalized.LoginDomain,
		LoginDomainURL:     normalized.LoginDomainURL,
		LoginDomainEnabled: normalized.LoginDomainEnabled,
		LoginDomainRules:   ParseApiduoLoginDomainRules(normalized.LoginDomainRules),
	}
}
