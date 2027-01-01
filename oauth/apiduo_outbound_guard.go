package oauth

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/system_setting"
)

// P0-e: OAuth token exchange and userinfo outbound protection.
//
// generic.go and oidc.go previously used bare &http.Client{Timeout: ...}:
//  - TokenEndpoint receives client_secret in POST body (or Basic Auth header).
//    A 307/308 redirect to another origin (or attacker server) replays the body.
//  - UserInfoEndpoint carries Authorization: Bearer <access_token>.
//  - Neither endpoint URL was validated at token/userinfo fetch time, allowing
//    blind SSRF against loopback, private networks or cloud metadata (169.254.169.254).
//
// This helper enforces strict SSRF policy independent of global fetch_setting
// toggles, plus same-origin redirect checks that never forward credentials cross-origin.

var (
	errOAuthOutboundBlocked = errors.New("oauth outbound target blocked by SSRF policy")
)

var oauthGuardDialContextForTest func(ctx context.Context, network, addr string) (net.Conn, error)

func oauthAllowPrivateForTest() bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv("APIDUO_OAUTH_ALLOW_PRIVATE_UPSTREAM")))
	return v == "true" || v == "1"
}

func oauthOutboundProtection() (*common.SSRFProtection, error) {
	ports := []string{"80", "443", "8080", "8443"}
	if fs := system_setting.GetFetchSetting(); fs != nil && len(fs.AllowedPorts) > 0 {
		ports = fs.AllowedPorts
	}
	if oauthAllowPrivateForTest() {
		ports = []string{"1-65535"}
	}
	return common.NewSSRFProtectionFromFetchSetting(
		oauthAllowPrivateForTest(),
		false,
		false,
		nil,
		nil,
		ports,
		!oauthAllowPrivateForTest(),
	)
}

func oauthURLPreCheck(rawURL string, protection *common.SSRFProtection) error {
	u, err := url.Parse(rawURL)
	if err != nil || u.Host == "" {
		return errOAuthOutboundBlocked
	}
	if !strings.EqualFold(u.Scheme, "https") && !strings.EqualFold(u.Scheme, "http") {
		return errOAuthOutboundBlocked
	}
	if u.User != nil {
		return errOAuthOutboundBlocked
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" || oauthLooksLikeNonCanonicalIP(host) {
		return errOAuthOutboundBlocked
	}
	if u.Port() != "" {
		port, perr := strconv.Atoi(u.Port())
		if perr != nil || protection.ValidateNetworkTarget(host, port) != nil {
			return errOAuthOutboundBlocked
		}
	} else {
		p := 443
		if strings.EqualFold(u.Scheme, "http") {
			p = 80
		}
		if protection.ValidateNetworkTarget(host, p) != nil {
			return errOAuthOutboundBlocked
		}
	}
	if ip := net.ParseIP(host); ip != nil {
		if protection.IsIPAccessAllowed(ip) == false || !oauthEmbeddedIPv4Allowed(ip, protection) {
			return errOAuthOutboundBlocked
		}
	}
	return nil
}

func oauthLooksLikeNonCanonicalIP(host string) bool {
	h := strings.TrimSuffix(host, ".")
	// Strip hex IPv6 brackets
	if strings.HasPrefix(h, "::") || strings.Contains(h, ":") {
		// Allow pure hex/colon IPv6 literals (net.ParseIP validated)
		for _, r := range h {
			if (r < '0' || r > '9') && (r < 'a' || r > 'f') && r != ':' {
				return true
			}
		}
		return false
	}
	// Pure digits (2130706433), hex (0x7f000001), octal (0177.0.0.1), short (127.1)
	allDigitsDots := true
	for _, r := range h {
		if !(r >= '0' && r <= '9') && r != '.' {
			allDigitsDots = false
			break
		}
	}
	if allDigitsDots {
		// Standard dotted quad requires exactly 4 parts and no leading zero on multi-digit octets
		parts := strings.Split(h, ".")
		if len(parts) != 4 {
			return true
		}
		for _, p := range parts {
			if len(p) > 1 && p[0] == '0' {
				return true
			}
		}
		return false
	}
	return strings.Contains(h, "0x") || strings.Contains(h, "0X")
}

func oauthEmbeddedIPv4Allowed(ip net.IP, protection *common.SSRFProtection) bool {
	if protection.AllowPrivateIp || ip == nil || ip.To4() != nil {
		return true
	}
	b := ip.To16()
	if b == nil {
		return false
	}
	// 6to4 2002:xxxx:xxxx::/48
	if b[0] == 0x20 && b[1] == 0x02 {
		return protection.IsIPAccessAllowed(net.IP{b[2], b[3], b[4], b[5]})
	}
	// NAT64 64:ff9b::/96
	if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b {
		return protection.IsIPAccessAllowed(net.IP{b[12], b[13], b[14], b[15]})
	}
	// IPv4-compatible ::x.x.x.x (excluding :: and ::1 loopback already handled)
	if b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0 && b[4] == 0 && b[5] == 0 && b[6] == 0 && b[7] == 0 && b[8] == 0 && b[9] == 0 {
		return protection.IsIPAccessAllowed(net.IP{b[12], b[13], b[14], b[15]})
	}
	return true
}

func oauthProtectedDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	protection, err := oauthOutboundProtection()
	if err != nil {
		return nil, errOAuthOutboundBlocked
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errOAuthOutboundBlocked
	}
	port, err := strconv.Atoi(portText)
	if err != nil || protection.ValidateNetworkTarget(host, port) != nil {
		return nil, errOAuthOutboundBlocked
	}
	dialFn := (&net.Dialer{Timeout: 8 * time.Second}).DialContext
	if oauthGuardDialContextForTest != nil {
		dialFn = oauthGuardDialContextForTest
	}
	if ip := net.ParseIP(host); ip != nil {
		if !oauthEmbeddedIPv4Allowed(ip, protection) {
			return nil, errOAuthOutboundBlocked
		}
		conn, derr := dialFn(ctx, network, net.JoinHostPort(ip.String(), portText))
		if derr != nil {
			return nil, derr
		}
		return oauthVerifyPeer(conn, host, protection)
	}
	ips, lerr := net.DefaultResolver.LookupIPAddr(ctx, host)
	if lerr != nil || len(ips) == 0 {
		return nil, errOAuthOutboundBlocked
	}
	// Fail closed if ANY resolved IP is private/reserved (mixed A-record poisoning).
	allowedIPs := make([]string, 0, len(ips))
	for _, a := range ips {
		if a.IP == nil || protection.ValidateResolvedIP(host, a.IP) != nil || !oauthEmbeddedIPv4Allowed(a.IP, protection) {
			common.SysError(common.LogText("[oauth-guard] outbound blocked: hostname resolves to disallowed IP"))
			return nil, errOAuthOutboundBlocked
		}
		allowedIPs = append(allowedIPs, a.IP.String())
	}
	var lastErr error
	for _, ipStr := range allowedIPs {
		conn, derr := dialFn(ctx, network, net.JoinHostPort(ipStr, portText))
		if derr != nil {
			lastErr = derr
			continue
		}
		verified, verr := oauthVerifyPeer(conn, host, protection)
		if verr != nil {
			_ = conn.Close()
			lastErr = verr
			continue
		}
		return verified, nil
	}
	if lastErr != nil {
		return nil, lastErr
	}
	return nil, errOAuthOutboundBlocked
}

func oauthVerifyPeer(conn net.Conn, expectedHost string, protection *common.SSRFProtection) (net.Conn, error) {
	if tcp, ok := conn.RemoteAddr().(*net.TCPAddr); ok && tcp.IP != nil {
		if protection.IsIPAccessAllowed(tcp.IP) == false || !oauthEmbeddedIPv4Allowed(tcp.IP, protection) {
			_ = conn.Close()
			return nil, errOAuthOutboundBlocked
		}
	}
	return conn, nil
}

func oauthSameOrigin(a, b *url.URL) bool {
	if a == nil || b == nil {
		return false
	}
	return strings.EqualFold(a.Scheme, b.Scheme) && strings.EqualFold(a.Host, b.Host)
}

// doProtectedOAuthHTTPRequest performs an OAuth HTTP request with strict SSRF
// protection and same-origin redirect enforcement, regardless of `client`'s Transport.
func doProtectedOAuthHTTPRequest(client *http.Client, req *http.Request) (*http.Response, error) {
	if req == nil || req.URL == nil {
		return nil, errOAuthOutboundBlocked
	}
	protection, err := oauthOutboundProtection()
	if err != nil {
		return nil, errOAuthOutboundBlocked
	}
	if err := oauthURLPreCheck(req.URL.String(), protection); err != nil {
		common.SysError(common.LogText("[oauth-guard] outbound URL blocked by SSRF policy"))
		return nil, errOAuthOutboundBlocked
	}

	timeout := 15 * time.Second
	if client != nil && client.Timeout > 0 {
		timeout = client.Timeout
	}

	// Buffer small form-encoded bodies (client_secret) so same-origin redirects can replay safely.
	var bodyBytes []byte
	if req.Body != nil {
		bodyBytes, _ = io.ReadAll(io.LimitReader(req.Body, 1<<20))
		_ = req.Body.Close()
		req.Body = io.NopCloser(strings.NewReader(string(bodyBytes)))
	}

	transport := &http.Transport{
		Proxy:                 nil, // Never route OAuth credentials through env proxy
		DialContext:           oauthProtectedDialContext,
		ForceAttemptHTTP2:     true,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: timeout,
	}
	defer transport.CloseIdleConnections()

	outReq, err := http.NewRequestWithContext(req.Context(), req.Method, req.URL.String(), bytesReaderOrNil(bodyBytes))
	if err != nil {
		return nil, err
	}
	for k, vals := range req.Header {
		for _, v := range vals {
			outReq.Header.Add(k, v)
		}
	}

	outClient := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(next *http.Request, via []*http.Request) error {
			if len(via) >= 3 {
				return errOAuthOutboundBlocked
			}
			if err := oauthURLPreCheck(next.URL.String(), protection); err != nil {
				common.SysError(common.LogText("[oauth-guard] redirect target blocked by SSRF policy"))
				return errOAuthOutboundBlocked
			}
			orig := via[0].URL
			// Any cross-origin, subdomain, or HTTPS->HTTP downgrade redirect is
			// NOT followed when carrying credentials (avoids 307 secret replay).
			if !oauthSameOrigin(orig, next.URL) {
				return http.ErrUseLastResponse
			}
			return nil
		},
	}
	return outClient.Do(outReq)
}

func bytesReaderOrNil(b []byte) io.Reader {
	if len(b) == 0 {
		return nil
	}
	return strings.NewReader(string(b))
}
