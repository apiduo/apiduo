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
	if envOrigin := strings.TrimRight(strings.TrimSpace(os.Getenv("WECHAT_PROXY_HUB_ORIGIN")), "/"); envOrigin != "" {
		if norm, err := NormalizeWechatProxyOrigin(envOrigin, false); err == nil {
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
	// Built-in self origin (local BrandSites / env brand list) is always trusted for
	// first-party sign-in on the hub itself.
	if site := common.FindBrandSiteByHost(host); site != nil {
		return true
	}
	for _, pattern := range strings.Split(os.Getenv("WECHAT_PROXY_ALLOWED_ORIGINS"), ",") {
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
	OpenID  string `json:"openid"`
	UnionID string `json:"unionid"`
	AppID   string `json:"appid"`
	Origin  string `json:"origin"`
	State   string `json:"state"` // satellite's original state token, bound inside the hub flow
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
