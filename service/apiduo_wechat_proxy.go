package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
)

// ─────────────────────────────────────────────────────────────────────────────
// WeChat Central OAuth Proxy (situation B: independent hubs & satellite sites)
//
// One WeChat Open Platform "Website App" (single AppID + AppSecret + single
// callback domain) serves any number of independently deployed apiduo sites
// (different hosts / DBs / accounts). The hub holds the AppSecret and exchanges
// the WeChat `code` for `openid`/`unionid`. Satellites never see AppSecret:
// they receive a one-time 60s ticket over the browser redirect, then redeem it
// server-to-server at the hub and run their normal local handoff login flow.
//
// Env vars:
//   WECHAT_PROXY_UPSTREAM         (satellite) Hub public origin, e.g. https://apiduo.cn
//   WECHAT_PROXY_HUB_ORIGIN       (hub) Callback public origin if different from request
//                                 origin (defaults to this request's own https origin).
//   WECHAT_PROXY_ALLOWED_ORIGINS  (hub) Comma-separated allowed return origins.
//                                 Supports exact origins ("https://a.com") and
//                                 subdomain wildcards ("https://*.apiduo.cn").
//                                 FAIL-CLOSED: empty whitelist rejects every origin
//                                 except this hub's own registered BrandSites.
// ─────────────────────────────────────────────────────────────────────────────

const (
	AuthFlowPurposeWechatProxyHubState   = "wx_proxy_hub_st"
	AuthFlowPurposeWechatProxyHubTicket  = "wx_proxy_tkt"
	AuthFlowPurposeWechatProxyLocalState = "wx_proxy_local"
)

func WechatProxyUpstreamOrigin() string {
	raw := strings.TrimSpace(strings.TrimRight(os.Getenv("WECHAT_PROXY_UPSTREAM"), "/"))
	if raw == "" {
		return ""
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" {
		return ""
	}
	if u.Scheme != "https" && !isLoopbackHost(u.Hostname()) {
		return ""
	}
	if u.Path != "" && u.Path != "/" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

// WechatProxyModeEnabled reports whether THIS instance runs as a satellite
// delegating WeChat OAuth to a remote central hub (and does not hold AppSecret).
func WechatProxyModeEnabled() bool {
	return WechatProxyUpstreamOrigin() != "" || WechatProxyHubCallbackOrigin("") != ""
}

// WechatProxyEnabledForHost reports whether WeChat login on the given request Host
// should be delegated to the central proxy flow.
//
// Isolation rule (critical when multiple domains share ONE container, e.g. core-4
// serving jieapi.cn, tokenduo.cn, chatfire.cn on the same backend):
//   - If WECHAT_PROXY_HOSTS is non-empty (comma-separated exact hostnames), ONLY
//     listed hosts may use the proxy flow. Every other host on the same instance
//     falls back to its original non-proxy behavior.
//   - If WECHAT_PROXY_HOSTS is empty, default allows non-coding hosts (so Hub's own
//     full-surface domains and single-domain satellites work out of the box), but
//     NEVER enables coding-surface hosts (APIDUO_CODING_HOSTS) implicitly.
func WechatProxyEnabledForHost(host string) bool {
	if !WechatProxyModeEnabled() {
		return false
	}
	h := strings.ToLower(strings.TrimSpace(host))
	if h == "" {
		return false
	}
	if hostOnly, _, err := net.SplitHostPort(h); err == nil {
		h = hostOnly
	}
	h = strings.TrimSuffix(h, ".")
	explicitAllow := make(map[string]bool)
	hasExplicit := false
	for _, item := range strings.Split(WechatProxyHostsRaw(), ",") {
		item = strings.ToLower(strings.TrimSpace(item))
		if item == "" {
			continue
		}
		if hostOnly, _, err := net.SplitHostPort(item); err == nil {
			item = hostOnly
		}
		explicitAllow[strings.TrimSuffix(item, ".")] = true
		hasExplicit = true
	}
	if hasExplicit {
		return explicitAllow[h]
	}
	// Implicit default: skip coding-surface hosts.
	if codingHosts, err := common.ApiduoCodingHosts(); err == nil {
		if _, ok := codingHosts[h]; ok {
			return false
		}
	}
	return true
}

// WechatProxyTargetHubForLocal returns the hub base URL that a local /start should
// delegate to: remote upstream on a satellite, or its own hub origin on the hub itself.
func WechatProxyTargetHubForLocal() string {
	if up := WechatProxyUpstreamOrigin(); up != "" {
		return up
	}
	return WechatProxyHubCallbackOrigin("")
}

// WechatProxyHubCallbackOrigin resolves the public origin this hub uses for the
// WeChat redirect_uri (must match the single domain configured in WeChat console).
func WechatProxyHubCallbackOrigin(requestOrigin string) string {
	candidate := ""
	common.OptionMapRWMutex.RLock()
	optVal := strings.TrimSpace(common.OptionMap["WechatProxyHubOrigin"])
	common.OptionMapRWMutex.RUnlock()
	if optVal != "" {
		candidate = optVal
	} else if envVal := strings.TrimSpace(os.Getenv("WECHAT_PROXY_HUB_ORIGIN")); envVal != "" {
		candidate = envVal
	}
	if candidate != "" {
		if norm, err := NormalizeWechatProxyOrigin(candidate, false); err == nil {
			return norm
		}
		return ""
	}
	return strings.TrimRight(requestOrigin, "/")
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

// WechatProxyAllowedOriginsRaw merges env allowlist with hot-reloadable DB option
// "WechatProxyAllowedOrigins" (comma-separated) so adding satellite domains never
// requires restarting the hub container.
func WechatProxyAllowedOriginsRaw() string {
	parts := []string{os.Getenv("WECHAT_PROXY_ALLOWED_ORIGINS")}
	common.OptionMapRWMutex.RLock()
	if v := common.OptionMap["WechatProxyAllowedOrigins"]; strings.TrimSpace(v) != "" {
		parts = append(parts, v)
	}
	common.OptionMapRWMutex.RUnlock()
	return strings.Join(parts, ",")
}

func WechatProxyHostsRaw() string {
	parts := []string{os.Getenv("WECHAT_PROXY_HOSTS")}
	common.OptionMapRWMutex.RLock()
	if v := common.OptionMap["WechatProxyHosts"]; strings.TrimSpace(v) != "" {
		parts = append(parts, v)
	}
	common.OptionMapRWMutex.RUnlock()
	return strings.Join(parts, ",")
}

var wxProxyHubReadyCache struct {
	sync.Mutex
	hub   string
	ready bool
	until time.Time
}

// WechatProxyHubReady reports whether the upstream hub currently has valid WeChat
// AppID/AppSecret configured. Cached for 30s per hub; network/HTTP errors -> false
// (fail-closed for button display only, never blocks password/SMS login).
func WechatProxyHubReady(ctx context.Context) bool {
	hub := WechatProxyUpstreamOrigin()
	if hub == "" {
		return false
	}
	now := time.Now()
	wxProxyHubReadyCache.Lock()
	if wxProxyHubReadyCache.hub == hub && now.Before(wxProxyHubReadyCache.until) {
		r := wxProxyHubReadyCache.ready
		wxProxyHubReadyCache.Unlock()
		return r
	}
	wxProxyHubReadyCache.Unlock()

	cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, hub+"/api/apiduo/auth/wechat/proxy/status", nil)
	if err != nil {
		return false
	}
	client := &http.Client{
		Timeout: 2500 * time.Millisecond,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	ready := false
	if err == nil {
		defer resp.Body.Close()
		if resp.StatusCode == http.StatusOK {
			var body struct {
				Success bool `json:"success"`
				Data    struct {
					HubReady bool `json:"hub_ready"`
				} `json:"data"`
			}
			if json.NewDecoder(io.LimitReader(resp.Body, 4096)).Decode(&body) == nil && body.Success {
				ready = body.Data.HubReady
			}
		}
	}

	wxProxyHubReadyCache.Lock()
	wxProxyHubReadyCache.hub = hub
	wxProxyHubReadyCache.ready = ready
	wxProxyHubReadyCache.until = time.Now().Add(30 * time.Second)
	wxProxyHubReadyCache.Unlock()
	return ready
}

// ResetWechatProxyHubReadyCacheForTest clears the in-memory readiness cache.
func ResetWechatProxyHubReadyCacheForTest() {
	wxProxyHubReadyCache.Lock()
	wxProxyHubReadyCache.hub = ""
	wxProxyHubReadyCache.ready = false
	wxProxyHubReadyCache.until = time.Time{}
	wxProxyHubReadyCache.Unlock()
}

// NormalizeWechatProxyOrigin parses an origin, rejecting userinfo, query, fragment,
// non-https schemes (except loopback http), and non-standard ports.
func NormalizeWechatProxyOrigin(raw string, allowPath bool) (string, error) {
	s := strings.TrimSpace(strings.TrimRight(raw, "/"))
	if s == "" || len(s) > 200 {
		return "", errors.New("empty or invalid origin")
	}
	u, err := url.Parse(s)
	if err != nil || u.Host == "" || u.User != nil || u.Fragment != "" {
		return "", errors.New("invalid origin syntax")
	}
	if u.RawQuery != "" || u.Opaque != "" {
		return "", errors.New("origin must not contain query or opaque parts")
	}
	if u.Path != "" && u.Path != "/" && !allowPath {
		return "", errors.New("origin must not contain a path")
	}
	if u.Scheme != "https" {
		if u.Scheme == "http" && isLoopbackHost(u.Hostname()) {
			return "http://" + strings.ToLower(u.Host), nil
		}
		return "", errors.New("origin must use https")
	}
	host := strings.ToLower(u.Hostname())
	if strings.Contains(host, "*") {
		return "", errors.New("origin must not contain wildcard")
	}
	if strings.Contains(u.Host, ":") {
		// Only port 443 or explicit :port for non-default allowed in path-less origin;
		// standardize to host without default :443.
		if strings.HasSuffix(strings.ToLower(u.Host), ":443") {
			return "https://" + host, nil
		}
		return "", errors.New("custom ports are not allowed for https origins")
	}
	return "https://" + host, nil
}

// WechatProxyOriginAllowed checks a candidate return origin against the hub's
// allowlist. Subdomain wildcards ("https://*.apiduo.cn") match one or more labels
// under that exact suffix, never the bare root domain itself, and never lookalikes
// such as "evilapiduo.cn" or "apiduo.cn.evil.com".
func WechatProxyOriginAllowed(rawOrigin string) bool {
	norm, err := NormalizeWechatProxyOrigin(rawOrigin, false)
	if err != nil {
		return false
	}
	u, _ := url.Parse(norm)
	host := strings.ToLower(u.Hostname())
	// Built-in self origin (explicit hub callback origin, local BrandSites) is always
	// trusted for first-party sign-in on the hub itself.
	if hubSelf := WechatProxyHubCallbackOrigin(""); hubSelf != "" && hubSelf == norm {
		return true
	}
	// Local BrandSites are always trusted for first-party sign-in on the hub itself.
	if site := common.FindBrandSiteByHost(host); site != nil {
		return true
	}
	for _, pattern := range strings.Split(WechatProxyAllowedOriginsRaw(), ",") {
		p := strings.ToLower(strings.TrimRight(strings.TrimSpace(pattern), "/"))
		if p == "" {
			continue
		}
		if strings.HasPrefix(p, "https://*.") {
			suffix := strings.TrimPrefix(p, "https://*.") // e.g. apiduo.cn
			if strings.Contains(suffix, "*") || suffix == "" || strings.Contains(suffix, ":") || strings.Contains(suffix, "/") {
				continue
			}
			// Must end with "."+suffix AND have non-empty label(s) before the dot,
			// which guarantees a dot separator (blocks evilapiduo.cn).
			if strings.HasSuffix(host, "."+suffix) && len(host) > len(suffix)+1 {
				return true
			}
			continue
		}
		pn, pErr := NormalizeWechatProxyOrigin(p, false)
		if pErr == nil && pn == norm {
			return true
		}
	}
	return false
}

type WechatProxyExchangeResult struct {
	OpenID         string `json:"openid"`
	UnionID        string `json:"unionid"`
	AppID          string `json:"appid"`
	Origin         string `json:"origin"`
	State          string `json:"state"` // satellite's original state token, bound inside the hub flow
	Kind           string `json:"kind,omitempty"`
	ParentPendingID string `json:"parent_pending_id,omitempty"`
}

// ExchangeWechatProxyTicket redeems a one-time ticket at the hub over a direct
// server-to-server POST (never follows redirects -> prevents ticket SSRF/leak).
func ExchangeWechatProxyTicket(ctx context.Context, hubOrigin, ticket, localOrigin string) (*WechatProxyExchangeResult, error) {
	hubNorm, err := NormalizeWechatProxyOrigin(hubOrigin, false)
	if err != nil {
		return nil, err
	}
	originNorm, err := NormalizeWechatProxyOrigin(localOrigin, false)
	if err != nil {
		return nil, err
	}
	if ticket == "" || len(ticket) > 200 {
		return nil, errors.New("invalid ticket")
	}
	body, err := common.Marshal(map[string]string{"ticket": ticket, "origin": originNorm})
	if err != nil {
		return nil, err
	}
	cctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodPost, hubNorm+"/api/apiduo/auth/wechat/proxy/exchange", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")

	client := &http.Client{
		Timeout: 6 * time.Second,
		CheckRedirect: func(_ *http.Request, _ []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("wechat proxy hub unreachable: %w", err)
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 32*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("wechat proxy ticket rejected (http %d)", resp.StatusCode)
	}
	var envelope struct {
		Success bool                      `json:"success"`
		Data    WechatProxyExchangeResult `json:"data"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil || !envelope.Success || envelope.Data.OpenID == "" {
		return nil, errors.New("invalid wechat proxy exchange response")
	}
	return &envelope.Data, nil
}
