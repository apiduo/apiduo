package controller

import (
	"context"
	"errors"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// P0-a ratio-sync credential-egress and SSRF guard.
// OWASP ASVS v4.0.3 V4.2.1, V4.3.1, V12.6.1, V12.6.2.
//
// Root cause closed here:
// FetchUpstreamRatios previously trusted caller-supplied base_url/endpoint when
// endpoint == "openrouter", attaching channel id's stored key as Bearer token to
// "<base_url>/v1/models" and fetching with a bare http.Transport (no SSRF filter,
// unrestricted cross-origin redirects, PATs allowed via option:write scope).
//
// Invariants enforced:
//  1. PATs (scoped or legacy, use_access_token=true) are rejected with 403
//     AUTH_SESSION_REQUIRED; only browser Root sessions may run ratio-sync fetch.
//  2. A stored channel credential is only attached by the openrouter branch when
//     the target channel row exists AND has type ChannelTypeOpenRouter (20), and
//     its request BaseURL is taken exclusively from the stored channel row (never
//     from the request body), so the Bearer key can never be sent to a
//     caller-chosen origin.
//  3. Non-openrouter branches never attach stored keys; all outbound requests go
//     through a dialer that validates scheme/port/userinfo and rejects private,
//     loopback, link-local, metadata, transition-embedded private, and disguised
//     numeric IP targets on every connection and redirect hop.
//  4. Redirects never forward an Authorization header across origins or from
//     https to http, cap redirect hops to 3, and re-validate every hop target.

const (
	ratioSyncOfficialBaseURL        = "https://openrouter.ai/api"
	ratioSyncCredentialMismatchCode = "CHANNEL_CREDENTIAL_TARGET_MISMATCH"
	ratioSyncSessionRequiredCode    = "AUTH_SESSION_REQUIRED"
	ratioSyncSessionRequiredMessage = "a dashboard login session is required"
	ratioSyncBlockedTargetMessage   = "Network connection failed or server not responding"
)

// Test seams (nil in production): deterministic DNS-rebinding and peer-IP tests.
var (
	ratioSyncDialForTest     func(ctx context.Context, network, addr string) (net.Conn, error)
	ratioSyncResolverForTest interface {
		LookupIPAddr(ctx context.Context, host string) ([]net.IPAddr, error)
	}
)

func guardRatioSyncBeforeFetch(c *gin.Context, client *http.Client, transport *http.Transport, upstreams []dto.UpstreamDTO) ([]dto.UpstreamDTO, bool) {
	if c.GetBool("use_access_token") {
		recordManageAudit(c, "ratio_sync.fetch_blocked", map[string]any{
			"code": ratioSyncSessionRequiredCode,
		})
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
			"success": false,
			"code":    ratioSyncSessionRequiredCode,
			"message": ratioSyncSessionRequiredMessage,
		})
		return nil, false
	}

	out := make([]dto.UpstreamDTO, 0, len(upstreams))
	for _, u := range upstreams {
		if u.Endpoint != "openrouter" {
			out = append(out, u)
			continue
		}
		// Ignore caller-supplied BaseURL for openrouter immediately so non-persisted
		// IDs can never route a credential-bearing request to a chosen host.
		u.BaseURL = ratioSyncOfficialBaseURL
		if u.ID != 0 {
			dbCh, err := model.GetChannelById(u.ID, true)
			if err != nil || dbCh == nil || dbCh.Type != constant.ChannelTypeOpenRouter {
				// Positive IDs must exist and own an OpenRouter key; negative preset
				// IDs (-100/-101) fail model.GetChannelById inside the handler loop
				// before dialing, but we also pin their URL to the official origin.
				if u.ID > 0 {
					recordManageAudit(c, "ratio_sync.credential_target_blocked", map[string]any{
						"code":       ratioSyncCredentialMismatchCode,
						"channel_id": u.ID,
					})
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
						"success": false,
						"code":    ratioSyncCredentialMismatchCode,
						"message": "Channel credential target mismatch",
					})
					return nil, false
				}
			} else {
				storedBase := strings.TrimRight(strings.TrimSpace(dbCh.GetBaseURL()), "/")
				if _, oErr := normalizedOrigin(storedBase); oErr != nil {
					c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
						"success": false,
						"code":    ratioSyncCredentialMismatchCode,
						"message": "Channel credential target mismatch",
					})
					return nil, false
				}
				// Use ONLY the stored channel BaseURL, never chItem.BaseURL.
				u.BaseURL = storedBase
			}
		}
		out = append(out, u)
	}

	if transport != nil {
		transport.DialContext = ratioSyncProtectedDialContext
		transport.Proxy = nil
	}
	if client != nil {
		client.CheckRedirect = ratioSyncCheckRedirect
	}
	return out, true
}

func ratioSyncProtectionPolicy() (*common.SSRFProtection, error) {
	allowPrivate := common.GetEnvOrDefaultBool("APIDUO_RATIO_SYNC_ALLOW_PRIVATE_UPSTREAM", false)
	allowedPorts := []string{"80", "443", "8080", "8443"}
	if fetchSetting := system_setting.GetFetchSetting(); fetchSetting != nil && len(fetchSetting.AllowedPorts) > 0 {
		allowedPorts = fetchSetting.AllowedPorts
	}
	if allowPrivate {
		allowedPorts = []string{"1-65535"}
	}
	return common.NewSSRFProtectionFromFetchSetting(
		allowPrivate,
		false, // domain blacklist mode
		false, // IP blacklist mode (private/reserved blocked by isPrivateIP)
		nil,
		nil,
		allowedPorts,
		true, // always resolve & verify domain IPs (anti DNS-rebinding)
	)
}

// ratioSyncIsDisguisedIP rejects non-canonical numeric hosts (decimal integer
// 2130706433, octal 0177.0.0.1, hex 0x7f000001, short 127.1) and IPv6 transition
// prefixes that embed private/loopback IPv4 (6to4, local-use NAT64, ::/96).
func ratioSyncIsDisguisedIP(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	if ip != nil {
		return false
	}
	isDigitsOrHex := func(s string) bool {
		if s == "" {
			return false
		}
		if strings.HasPrefix(s, "0x") {
			return true
		}
		for _, r := range s {
			if r < '0' || r > '9' {
				return false
			}
		}
		return true
	}
	labels := strings.Split(host, ".")
	if len(labels) == 1 {
		return isDigitsOrHex(labels[0])
	}
	if len(labels) >= 2 && len(labels) <= 4 {
		for _, label := range labels {
			if !isDigitsOrHex(label) {
				return false
			}
		}
		return true
	}
	return false
}

func ratioSyncValidateEmbeddedIPv6(ip net.IP, protection *common.SSRFProtection) bool {
	if protection.AllowPrivateIp || ip == nil || ip.To4() != nil {
		return true
	}
	b := ip.To16()
	if b == nil {
		return false
	}
	checkEmbedded := func(v4 net.IP) bool {
		return protection.IsIPAccessAllowed(v4)
	}
	// IPv4-compatible ::a.b.c.d (excluding :: and ::1 which policy already blocks).
	if b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0 && b[4] == 0 && b[5] == 0 && !(b[12] == 0 && b[13] == 0 && b[14] == 0 && b[15] <= 1) {
		return checkEmbedded(net.IPv4(b[12], b[13], b[14], b[15]))
	}
	// 6to4 2002:VVVV:VVVV::/48.
	if b[0] == 0x20 && b[1] == 0x02 {
		return checkEmbedded(net.IPv4(b[2], b[3], b[4], b[5]))
	}
	// Local-use NAT64 64:ff9b:1::/48 (RFC 8215).
	if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0x00 && b[5] == 0x01 {
		return checkEmbedded(net.IPv4(b[12], b[13], b[14], b[15]))
	}
	return true
}

func ratioSyncIPAllowedByPolicy(protection *common.SSRFProtection, host string, ip net.IP) bool {
	if ip == nil || ratioSyncIsDisguisedIP(ip.String()) {
		return false
	}
	if !ratioSyncValidateEmbeddedIPv6(ip, protection) {
		return false
	}
	return protection.IsIPAccessAllowed(ip)
}

func ratioSyncValidateURLForRequest(rawURL string) bool {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return false
	}
	host := strings.TrimSuffix(parsed.Hostname(), ".")
	if host == "" || ratioSyncIsDisguisedIP(host) {
		return false
	}
	protection, err := ratioSyncProtectionPolicy()
	if err != nil {
		return false
	}
	port := 80
	if parsed.Scheme == "https" {
		port = 443
	}
	if p := parsed.Port(); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil {
			return false
		}
	}
	if protection.ValidateNetworkTarget(host, port) != nil {
		return false
	}
	if literalIP := net.ParseIP(host); literalIP != nil {
		return ratioSyncIPAllowedByPolicy(protection, host, literalIP)
	}
	return true
}

func ratioSyncBlockedDialError() error {
	// Server-side log records policy rejection without returning target details to client.
	common.SysError(common.LogText("[ratio-sync-guard] outbound dial rejected by SSRF policy"))
	return errors.New(ratioSyncBlockedTargetMessage)
}

func ratioSyncProtectedDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	protection, err := ratioSyncProtectionPolicy()
	if err != nil {
		return nil, ratioSyncBlockedDialError()
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ratioSyncBlockedDialError()
	}
	host = strings.TrimSuffix(host, ".")
	port, err := strconv.Atoi(portText)
	if err != nil || protection.ValidateNetworkTarget(host, port) != nil || ratioSyncIsDisguisedIP(host) {
		return nil, ratioSyncBlockedDialError()
	}

	dialFn := ratioSyncDialForTest
	if dialFn == nil {
		dialFn = (&net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}

	connectVerified := func(dialIP string) (net.Conn, error) {
		conn, dialErr := dialFn(ctx, network, net.JoinHostPort(dialIP, portText))
		if dialErr != nil || conn == nil {
			return nil, dialErr
		}
		remote := conn.RemoteAddr()
		if remote == nil {
			_ = conn.Close()
			return nil, errors.New(ratioSyncBlockedTargetMessage)
		}
		peerHost, _, splitErr := net.SplitHostPort(remote.String())
		if splitErr != nil {
			peerHost = remote.String()
		}
		peerIP := net.ParseIP(peerHost)
		if !ratioSyncIPAllowedByPolicy(protection, host, peerIP) {
			_ = conn.Close()
			return nil, errors.New(ratioSyncBlockedTargetMessage)
		}
		return conn, nil
	}

	if ip := net.ParseIP(host); ip != nil {
		if !ratioSyncIPAllowedByPolicy(protection, host, ip) {
			return nil, errors.New(ratioSyncBlockedTargetMessage)
		}
		return connectVerified(ip.String())
	}

	var addresses []net.IPAddr
	var lookupErr error
	if ratioSyncResolverForTest != nil {
		addresses, lookupErr = ratioSyncResolverForTest.LookupIPAddr(ctx, host)
	} else {
		addresses, lookupErr = net.DefaultResolver.LookupIPAddr(ctx, host)
	}
	if lookupErr != nil || len(addresses) == 0 {
		return nil, errors.New(ratioSyncBlockedTargetMessage)
	}
	// Fail closed if ANY resolved IP is private/disallowed (no partial-filtering
	// bypass via multi-A DNS answers).
	candidates := make([]string, 0, len(addresses))
	for _, ipAddr := range addresses {
		ip := ipAddr.IP
		if ip == nil {
			continue
		}
		if !ratioSyncIPAllowedByPolicy(protection, host, ip) {
			return nil, errors.New(ratioSyncBlockedTargetMessage)
		}
		if (network == "tcp4" && ip.To4() == nil) || (network == "tcp6" && ip.To4() != nil) {
			continue
		}
		candidates = append(candidates, ip.String())
	}
	if len(candidates) == 0 {
		return nil, errors.New(ratioSyncBlockedTargetMessage)
	}
	for _, ipStr := range candidates {
		if conn, dialErr := connectVerified(ipStr); dialErr == nil {
			return conn, nil
		}
	}
	return nil, errors.New(ratioSyncBlockedTargetMessage)
}

func ratioSyncCheckRedirect(req *http.Request, via []*http.Request) error {
	if len(via) >= 3 || req.URL == nil {
		return errors.New(ratioSyncBlockedTargetMessage)
	}
	if !ratioSyncValidateURLForRequest(req.URL.String()) {
		common.SysError(common.LogText("[ratio-sync-guard] redirect target blocked by SSRF policy"))
		return errors.New(ratioSyncBlockedTargetMessage)
	}
	hasAuth := req.Header.Get("Authorization") != ""
	for _, prev := range via {
		if prev.Header.Get("Authorization") != "" {
			hasAuth = true
			break
		}
	}
	if hasAuth {
		orig := via[0].URL
		if orig == nil || !strings.EqualFold(orig.Scheme, req.URL.Scheme) || !strings.EqualFold(orig.Host, req.URL.Host) {
			// Block cross-origin and subdomain redirects whenever Authorization is present
			// (Go's default policy otherwise forwards Authorization to subdomains).
			// Return ErrUseLastResponse so no credential leaves the pinned origin.
			return http.ErrUseLastResponse
		}
	}
	return nil
}
