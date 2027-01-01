package common

import (
	"encoding/json"
	"fmt"
	"net"
	"os"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

// BrandSite describes one brand domain served by this process.
// Configured statically via APIDUO_BRAND_SITES_JSON; loaded once at startup.
type BrandSite struct {
	Hosts                 []string `json:"hosts"`
	PublicOrigin          string   `json:"public_origin"`
	SiteName              string   `json:"site_name"`
	Logo                  string   `json:"logo"`
	Surface               string   `json:"surface"`
	ICPNumber             string   `json:"icp_number"`
	AuthMethods           []string `json:"auth_methods"`
	MobileRegisterEnabled bool     `json:"mobile_register_enabled"`
	PasswordLoginEnabled  bool     `json:"password_login_enabled"`
	PlanIDs               []int    `json:"plan_ids"`
}

var (
	brandSitesOnce sync.Once
	brandSitesList []BrandSite
	brandSitesErr  error

	brandICPRegexp = regexp.MustCompile(`^[\p{Han}]{1,6}ICP备\d{4,20}号(-\d{1,4})?$`)
)

// LoadBrandSites parses APIDUO_BRAND_SITES_JSON once per process.
func LoadBrandSites() ([]BrandSite, error) {
	brandSitesOnce.Do(func() {
		raw := strings.TrimSpace(os.Getenv("APIDUO_BRAND_SITES_JSON"))
		if raw == "" {
			brandSitesList = nil
			return
		}
		var list []BrandSite
		if err := Unmarshal([]byte(raw), &list); err != nil {
			brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON invalid JSON: %w", err)
			return
		}
		seenHosts := make(map[string]bool)
		for i := range list {
			s := &list[i]
			s.PublicOrigin = strings.TrimRight(strings.TrimSpace(s.PublicOrigin), "/")
			s.ICPNumber = strings.TrimSpace(s.ICPNumber)
			if len(s.Hosts) == 0 {
				brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON[%d] hosts must not be empty", i)
				return
			}
			cleanHosts := make([]string, 0, len(s.Hosts))
			for _, h := range s.Hosts {
				h = strings.ToLower(strings.TrimSpace(h))
				if h == "" {
					continue
				}
				if seenHosts[h] {
					brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON duplicate host %q", h)
					return
				}
				seenHosts[h] = true
				cleanHosts = append(cleanHosts, h)
			}
			s.Hosts = cleanHosts
			if !strings.HasPrefix(s.PublicOrigin, "https://") && !strings.HasPrefix(s.PublicOrigin, "http://localhost") && !strings.HasPrefix(s.PublicOrigin, "http://127.0.0.1") {
				brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON[%d] public_origin must be https (except localhost): %s", i, s.PublicOrigin)
				return
			}
			originHost := extractOriginHost(s.PublicOrigin)
			hostMatch := false
			for _, h := range s.Hosts {
				if h == originHost {
					hostMatch = true
					break
				}
			}
			if !hostMatch {
				brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON[%d] public_origin host %q not in hosts", i, originHost)
				return
			}
			if s.ICPNumber != "" && !brandICPRegexp.MatchString(s.ICPNumber) {
				brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON[%d] invalid icp_number format", i)
				return
			}
			if s.Surface == "" {
				s.Surface = "coding"
			}
			if len(s.AuthMethods) == 0 {
				s.AuthMethods = []string{"mobile"}
			}
			allowedMethods := map[string]bool{"mobile": true, "wechat": true, "password": true}
			for _, m := range s.AuthMethods {
				if !allowedMethods[m] {
					brandSitesErr = fmt.Errorf("APIDUO_BRAND_SITES_JSON[%d] unsupported auth_method %q", i, m)
					return
				}
			}
		}
		brandSitesList = list
	})
	return brandSitesList, brandSitesErr
}

// ResetBrandSitesForTest resets the cached BrandSites for unit tests.
func ResetBrandSitesForTest() {
	brandSitesOnce = sync.Once{}
	brandSitesList = nil
	brandSitesErr = nil
}

func extractOriginHost(origin string) string {
	s := strings.TrimPrefix(origin, "https://")
	s = strings.TrimPrefix(s, "http://")
	if idx := strings.IndexByte(s, '/'); idx >= 0 {
		s = s[:idx]
	}
	if h, _, err := net.SplitHostPort(s); err == nil {
		return strings.ToLower(h)
	}
	return strings.ToLower(s)
}

// NormalizeRequestHostname strips port and lowercases a request Host header.
func NormalizeRequestHostname(hostHeader string) string {
	host := strings.ToLower(strings.TrimSpace(hostHeader))
	if host == "" {
		return ""
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		return h
	}
	return strings.TrimSuffix(host, ".")
}

// FindBrandSiteByHost returns the BrandSite matching the request Host header, if any.
var brandSiteResolver func(string) *BrandSite

func RegisterBrandSiteResolver(fn func(string) *BrandSite) {
	brandSiteResolver = fn
}

func FindBrandSiteByHost(hostHeader string) *BrandSite {
	if brandSiteResolver != nil {
		if bs := brandSiteResolver(hostHeader); bs != nil {
			return bs
		}
	}
	sites, err := LoadBrandSites()
	if err != nil || len(sites) == 0 {
		return nil
	}
	h := NormalizeRequestHostname(hostHeader)
	if h == "" {
		return nil
	}
	for i := range sites {
		for _, candidate := range sites[i].Hosts {
			if candidate == h {
				return &sites[i]
			}
		}
	}
	return nil
}

// TrustedBrandOriginSet returns all BrandSite public_origins plus server callback origin.
func TrustedBrandOriginSet() map[string]bool {
	out := make(map[string]bool)
	sites, err := LoadBrandSites()
	if err == nil {
		for _, s := range sites {
			out[strings.TrimRight(s.PublicOrigin, "/")] = true
		}
	}
	for _, extra := range strings.Split(os.Getenv("SESSION_COOKIE_TRUSTED_URL"), ",") {
		extra = strings.TrimRight(strings.TrimSpace(extra), "/")
		if extra != "" {
			out[extra] = true
		}
	}
	return out
}

// PhoneAuthSettings holds runtime-tunable anti-abuse parameters persisted under an apiduo option key.
//
// Switch layering (cost-control model: "WeChat first, phone as anchor"):
//   - SMSEnabled ("sms_enabled"): SMS infrastructure master switch (requires PNVS credentials).
//     Controls non-anonymous SMS too (WeChat phone binding, session bind/rebind, step-up, device SMS).
//     Turn this off only to cut ALL SMS cost (e.g. abuse emergency).
//   - WechatEnabled ("wechat_enabled"): WeChat QR login switch (requires WeChat credentials).
//   - WechatBindPhoneEnabled ("wechat_bind_phone_enabled"): post-WeChat phone binding / verification.
//     Users must have passed real WeChat OAuth (pending ticket from handoff) to send bind SMS.
//   - AnonymousPhoneLoginEnabled ("anonymous_phone_login_enabled"): anonymous /sms/send + /sms/verify
//     direct phone login/registration. Defaults to FALSE so bots cannot burn SMS without a WeChat identity.
//   - BlockVirtualPrefixes ("block_virtual_prefixes"): block MVNO / high-abuse prefix segments
//     (3-digit national segment like "170" or 7-digit prefix like "1701234"). Empty by default.
type PhoneAuthSettings struct {
	SMSEnabled                     bool     `json:"sms_enabled"`
	WechatEnabled                  bool     `json:"wechat_enabled"`
	WechatBindPhoneEnabled         bool     `json:"wechat_bind_phone_enabled"`
	AnonymousPhoneLoginEnabled     bool     `json:"anonymous_phone_login_enabled"`
	LegacyPasswordMigrationEnabled bool     `json:"legacy_password_migration_enabled"`  // 开启后登录后引导未绑手机老账号绑手机/微信
	PasswordLoginLegacyUnboundOnly bool     `json:"password_login_legacy_unbound_only"` // 开启后已绑手机号或微信的账号禁止用密码登录
	BlockVirtualPrefixes           []string `json:"block_virtual_prefixes,omitempty"`
	MobileRegisterEnabled          bool     `json:"mobile_register_enabled"`
	ResendCooldownSeconds          int      `json:"resend_cooldown_seconds"`
	DailyPerPhoneLimit             int      `json:"daily_per_phone_limit"`
	DailyGlobalBudgetCount         int      `json:"daily_global_budget_count"`
	DormantDaysThreshold           int      `json:"dormant_days_threshold"`
	NewDeviceSMSRequired           bool     `json:"new_device_sms_required"`
}

func DefaultPhoneAuthSettings() PhoneAuthSettings {
	return PhoneAuthSettings{
		SMSEnabled:                     true,
		WechatEnabled:                  true,
		WechatBindPhoneEnabled:         true,
		AnonymousPhoneLoginEnabled:     false,
		LegacyPasswordMigrationEnabled: false,
		PasswordLoginLegacyUnboundOnly: false,
		BlockVirtualPrefixes:           nil,
		MobileRegisterEnabled:          true,
		ResendCooldownSeconds:          60,
		DailyPerPhoneLimit:             10,
		DailyGlobalBudgetCount:         2000,
		DormantDaysThreshold:           90,
		NewDeviceSMSRequired:           true,
	}
}

// SMSAntiAbuseSettings is loaded dynamically from common.OptionMap (owned by service/model refresh).
const PhoneAuthOptionKey = "ApiduoPhoneAuthSettings"

var (
	phoneAuthSettingsMu  sync.RWMutex
	phoneAuthSettings    = DefaultPhoneAuthSettings()
	phoneAuthSettingsRaw = ""
)

func SetPhoneAuthSettings(s PhoneAuthSettings) {
	phoneAuthSettingsMu.Lock()
	phoneAuthSettings = s
	phoneAuthSettingsRaw = OptionMapRawPhoneAuthSetting()
	phoneAuthSettingsMu.Unlock()
}

func OptionMapRawPhoneAuthSetting() string {
	OptionMapRWMutex.RLock()
	raw := OptionMap[PhoneAuthOptionKey]
	OptionMapRWMutex.RUnlock()
	return raw
}

// SyncPhoneAuthSettingsFromOptions refreshes cached phone auth settings from OptionMap when changed.
// It reads OptionMap under OptionMapRWMutex and never starts a background goroutine, so callers (and
// tests that swap globals) never race with a detached poller.
func SyncPhoneAuthSettingsFromOptions() {
	raw := OptionMapRawPhoneAuthSetting()
	phoneAuthSettingsMu.Lock()
	defer phoneAuthSettingsMu.Unlock()
	if raw == phoneAuthSettingsRaw {
		return
	}
	applyPhoneAuthSettingsJSONLocked(raw)
}

func applyPhoneAuthSettingsJSONLocked(raw string) {
	cfg := DefaultPhoneAuthSettings()
	if strings.TrimSpace(raw) != "" {
		_ = Unmarshal([]byte(raw), &cfg)
	}
	if cfg.ResendCooldownSeconds <= 0 {
		cfg.ResendCooldownSeconds = 60
	}
	if cfg.DailyPerPhoneLimit <= 0 {
		cfg.DailyPerPhoneLimit = 10
	}
	if cfg.DailyGlobalBudgetCount <= 0 {
		cfg.DailyGlobalBudgetCount = 2000
	}
	if cfg.DormantDaysThreshold <= 0 {
		cfg.DormantDaysThreshold = 90
	}
	if norm, err := NormalizeBlockedPhonePrefixes(cfg.BlockVirtualPrefixes); err == nil {
		cfg.BlockVirtualPrefixes = norm
	} else {
		cfg.BlockVirtualPrefixes = nil
	}
	phoneAuthSettingsRaw = raw
	phoneAuthSettings = cfg
}

// ReloadPhoneAuthSettingsFromOptions unconditionally reloads cached settings from OptionMap.
func ReloadPhoneAuthSettingsFromOptions() {
	raw := OptionMapRawPhoneAuthSetting()
	phoneAuthSettingsMu.Lock()
	applyPhoneAuthSettingsJSONLocked(raw)
	phoneAuthSettingsMu.Unlock()
}

// phoneCredentialReadinessHook lets the service layer provide unified DB+env credential
// readiness (avoiding a common -> service import cycle). Returns (pnvsReady, wechatReady).
var phoneCredentialReadinessHook func() (bool, bool)

func SetPhoneCredentialReadinessHook(fn func() (bool, bool)) {
	phoneCredentialReadinessHook = fn
}

func GetPhoneAuthSettings() PhoneAuthSettings {
	SyncPhoneAuthSettingsFromOptions()
	phoneAuthSettingsMu.RLock()
	s := phoneAuthSettings
	phoneAuthSettingsMu.RUnlock()
	// Gate runtime availability on actual effective credentials (DB admin settings
	// take priority, .env acts as fallback) so unconfigured deployments never expose
	// broken login methods or send failing SMS calls.
	pnvsReady := os.Getenv("PNVS_ACCESS_KEY_ID") != "" && os.Getenv("PNVS_SIGN_NAME") != "" && os.Getenv("PNVS_TEMPLATE_CODE") != ""
	wechatReady := os.Getenv("WECHAT_OPEN_APP_ID") != "" && os.Getenv("WECHAT_OPEN_APP_SECRET") != ""
	if phoneCredentialReadinessHook != nil {
		pnvsReady, wechatReady = phoneCredentialReadinessHook()
	}
	if os.Getenv("APIDUO_PHONE_SMS_FORCE_ENABLE") == "1" {
		pnvsReady = true
	}
	s.SMSEnabled = s.SMSEnabled && pnvsReady
	s.WechatEnabled = s.WechatEnabled && wechatReady
	return s
}

// GetPhoneAuthAdminSettings returns the raw admin-configured toggles (without
// credential-readiness masking). Sandbox-enabled requests use this so sandbox mode
// only opens modules on sandbox-allowed hosts, never globally on production domains.
func GetPhoneAuthAdminSettings() PhoneAuthSettings {
	SyncPhoneAuthSettingsFromOptions()
	phoneAuthSettingsMu.RLock()
	defer phoneAuthSettingsMu.RUnlock()
	return phoneAuthSettings
}

// AuthSandboxEnabled reports whether the local/external-review sandbox channel is
// explicitly enabled via APIDUO_AUTH_SANDBOX=1. Callers MUST still verify request
// host allowlisting with IsSandboxHostAllowed before using sandbox behaviors.
func AuthSandboxEnabled() bool {
	return strings.TrimSpace(os.Getenv("APIDUO_AUTH_SANDBOX")) == "1"
}

// IsSandboxHostAllowed restricts sandbox mode to loopback hosts plus explicitly
// listed APIDUO_AUTH_SANDBOX_HOSTS entries (so a production domain can never
// accidentally accept sandbox codes or simulated WeChat identities).
func IsSandboxHostAllowed(hostHeader string) bool {
	if !AuthSandboxEnabled() {
		return false
	}
	h := NormalizeRequestHostname(hostHeader)
	if h == "localhost" || h == "127.0.0.1" || h == "::1" {
		return true
	}
	for _, item := range strings.Split(os.Getenv("APIDUO_AUTH_SANDBOX_HOSTS"), ",") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item != "" && item == h {
			return true
		}
	}
	return false
}

func PhoneDormantCutoffUnix(days int) int64 {
	if days <= 0 {
		days = 90
	}
	return time.Now().Add(-time.Duration(days) * 24 * time.Hour).Unix()
}

// NormalizeBlockedPhonePrefixes validates, splits (comma/space separated), deduplicates and sorts
// national mobile prefixes (3-7 digits starting with 1, matching +86 national numbers).
func NormalizeBlockedPhonePrefixes(raw []string) ([]string, error) {
	seen := map[string]bool{}
	out := make([]string, 0, len(raw))
	for _, item := range raw {
		for _, tok := range strings.FieldsFunc(item, func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r' || r == ';' || r == '、'
		}) {
			p := strings.TrimSpace(tok)
			if len(p) < 3 || len(p) > 7 || p[0] != '1' {
				return nil, fmt.Errorf("invalid phone prefix %q: must be 3-7 digits starting with 1 (e.g. 170 or 1701234)", p)
			}
			for i := 0; i < len(p); i++ {
				if p[i] < '0' || p[i] > '9' {
					return nil, fmt.Errorf("invalid phone prefix %q: digits only", p)
				}
			}
			if !seen[p] {
				seen[p] = true
				out = append(out, p)
			}
		}
	}
	if len(out) > 128 {
		return nil, fmt.Errorf("too many blocked phone prefixes (max 128)")
	}
	sort.Strings(out)
	return out, nil
}

// GetPhoneAuthMigrationFlags reads the legacy-password migration switches from in-memory OptionMap.
// Reading memory under RLock + tiny JSON unmarshal is microseconds and has zero stale-cache window,
// so admin saves and tests take effect on the very next request.
func GetPhoneAuthMigrationFlags() (legacyMigrationEnabled bool, passwordUnboundOnly bool) {
	OptionMapRWMutex.RLock()
	raw := OptionMap["ApiduoPhoneAuthSettings"]
	OptionMapRWMutex.RUnlock()
	if strings.TrimSpace(raw) == "" {
		return false, false
	}
	var m struct {
		LegacyPasswordMigrationEnabled bool `json:"legacy_password_migration_enabled"`
		PasswordLoginLegacyUnboundOnly bool `json:"password_login_legacy_unbound_only"`
	}
	if err := json.Unmarshal([]byte(raw), &m); err != nil {
		return false, false
	}
	return m.LegacyPasswordMigrationEnabled, m.PasswordLoginLegacyUnboundOnly
}
