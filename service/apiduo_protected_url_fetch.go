package service

import (
	"bytes"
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

// ProtectedAdminURLFetch fetches a URL supplied by an operator (e.g. OIDC
// discovery) under strict SSRF rules that stay active even when the general
// fetch_setting.enable_ssrf_protection toggle is off.
//
// OWASP ASVS v4.0.3 V12.6 (URL Fetch / SSRF Protection) and OWASP SSRF Prevention
// Cheat Sheet: allowlist schemes (http/https), block internal/loopback/link-local
// and cloud metadata addresses at URL parse, at DNS resolution, at dial time and
// on every redirect hop, restrict ports to web ports, and cap body size.
var (
	ErrProtectedFetchBlockedURL = errors.New("The requested URL is not allowed for security reasons")
	ErrProtectedFetchTooLarge   = errors.New("The response from the remote server is too large")
)

func adminDiscoveryProtection() (*common.SSRFProtection, bool, error) {
	// Port allowlist follows fetch_setting.AllowedPorts (default 80,443,8080,8443),
	// while private/reserved IPs stay blocked independently of any global toggle.
	allowedPorts := []string{"80", "443", "8080", "8443"}
	if fetchSetting := system_setting.GetFetchSetting(); fetchSetting != nil && len(fetchSetting.AllowedPorts) > 0 {
		allowedPorts = fetchSetting.AllowedPorts
	}

	// Explicit narrow escape hatch for self-hosted enterprise OIDC on private IP
	// (never enabled by default; does not follow the global SSRF toggle).
	allowPrivate := false
	if v := strings.TrimSpace(os.Getenv("APIDUO_OIDC_DISCOVERY_ALLOW_PRIVATE_IP")); v == "true" || v == "1" {
		allowPrivate = true
	}

	protection, err := common.NewSSRFProtectionFromFetchSetting(
		allowPrivate,
		false, // domain blacklist mode (do not restrict public domains to an empty whitelist)
		false, // IP blacklist mode (private/reserved nets blocked by isPrivateIP when allowPrivate=false)
		nil,
		nil,
		allowedPorts,
		true, // always resolve & verify domain IPs to stop DNS rebinding
	)
	if err != nil {
		return nil, true, err
	}
	return protection, true, nil
}

func newAdminProtectedHTTPClient() *http.Client {
	// Use a nil proxy for the dial-checked path so every TCP connection is dialed
	// through protectedFetchDialer (IP-verified). HTTP(S)_PROXY env vars are only
	// honored when they themselves point to a non-private or explicitly allowed
	// proxy; to avoid proxy bypass we also validate URL targets before dispatch.
	return newProtectedFetchHTTPClientWithProxy(
		nil,
		nil,
		adminDiscoveryProtection,
		nil,
	)
}

// FetchProtectedAdminHTTPResponse performs an HTTP GET on an operator-supplied URL
// under strict SSRF controls (independent of fetch_setting toggle) and bounds the
// response body to maxBytes via io.LimitReader. Caller must close resp.Body.
func FetchProtectedAdminHTTPResponse(ctx context.Context, rawURL string, timeout time.Duration, maxBytes int64) (*http.Response, error) {
	trimmed := strings.TrimSpace(rawURL)
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return nil, ErrProtectedFetchBlockedURL
	}
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	if maxBytes <= 0 {
		maxBytes = 1 << 20 // 1 MiB default
	}

	protection, _, err := adminDiscoveryProtection()
	if err != nil {
		return nil, err
	}
	host, port, err := net.SplitHostPort(parsed.Host)
	if err != nil {
		host = parsed.Hostname()
		if parsed.Scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	portNum, err := strconv.Atoi(port)
	if err != nil || protection.ValidateNetworkTarget(host, portNum) != nil || adminIsDisguisedPrivateIP(host) || adminLooksLikeNonCanonicalNumericIP(host) {
		return nil, ErrProtectedFetchBlockedURL
	}

	// Build transport with strict IP-verified dialer (re-verifies DNS on every
	// connection and on every redirect target, preventing DNS rebinding).
	transport := &http.Transport{
		MaxIdleConns:          4,
		MaxIdleConnsPerHost:   2,
		IdleConnTimeout:       15 * time.Second,
		TLSHandshakeTimeout:   8 * time.Second,
		ResponseHeaderTimeout: timeout,
		ForceAttemptHTTP2:     false,
		DisableCompression:    false,
		DialContext:           (&adminFetchDialer{getProtection: adminDiscoveryProtection}).DialContext,
	}
	if common.TLSInsecureSkipVerify {
		transport.TLSClientConfig = common.InsecureTLSConfig.Clone()
	}
	defer transport.CloseIdleConnections()

	safeClient := &http.Client{
		Transport: transport,
		Timeout:   timeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return ErrProtectedFetchBlockedURL
			}
			if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.User != nil {
				return ErrProtectedFetchBlockedURL
			}
			host := req.URL.Hostname()
			if adminLooksLikeNonCanonicalNumericIP(host) || adminIsDisguisedPrivateIP(host) {
				return ErrProtectedFetchBlockedURL
			}
			if err := protection.ValidateNetworkTarget(host, portOfURL(req.URL)); err != nil {
				return ErrProtectedFetchBlockedURL
			}
			return nil
		},
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, trimmed, nil)
	if err != nil {
		return nil, ErrProtectedFetchBlockedURL
	}
	httpReq.Header.Set("Accept", "application/json")

	resp, err := safeClient.Do(httpReq)
	if err != nil {
		if errors.Is(err, ErrProtectedFetchBlockedURL) {
			return nil, ErrProtectedFetchBlockedURL
		}
		return nil, errors.New("Unable to connect to the remote server securely")
	}
	// Read at most maxBytes+1 so callers never receive truncated JSON and oversized
	// payloads cannot be used to exhaust memory.
	data, readErr := io.ReadAll(io.LimitReader(resp.Body, maxBytes+1))
	resp.Body.Close()
	if readErr != nil {
		return nil, errors.New("Unable to read the remote server response securely")
	}
	if int64(len(data)) > maxBytes {
		return nil, ErrProtectedFetchTooLarge
	}
	resp.Body = io.NopCloser(bytes.NewReader(data))
	resp.ContentLength = int64(len(data))
	return resp, nil
}

func portOfURL(u *url.URL) int {
	if p := u.Port(); p != "" {
		if n, err := strconv.Atoi(p); err == nil {
			return n
		}
		return 0
	}
	if u.Scheme == "https" {
		return 443
	}
	return 80
}

// IsProtectedFetchBlockedError reports whether an error from
// FetchProtectedAdminHTTPResponse represents an SSRF policy rejection (as
// opposed to a remote network failure).
func IsProtectedFetchBlockedError(err error) bool {
	return errors.Is(err, ErrProtectedFetchBlockedURL)
}

// Test-only seams (nil in production) to verify DNS-rebinding and redirect
// policies deterministically without real external network calls.
var (
	adminFetchDialContextForTest func(ctx context.Context, network, addr string) (net.Conn, error)
	adminFetchResolverForTest    ssrfResolver
)

func adminFetchDialForTest() func(ctx context.Context, network, addr string) (net.Conn, error) {
	if adminFetchDialContextForTest != nil {
		return adminFetchDialContextForTest
	}
	return (&net.Dialer{Timeout: 8 * time.Second}).DialContext
}

// adminFetchDialer resolves and validates every candidate IP before dialing and
// connects to the validated IP address directly (no second unverified DNS lookup).
// Policy rejections are returned as ErrProtectedFetchBlockedURL without embedding
// host/IP details in the error string; operational failures stay plain errors.
type adminFetchDialer struct {
	getProtection func() (*common.SSRFProtection, bool, error)
}

func (d *adminFetchDialer) DialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	protection, enabled, err := d.getProtection()
	if err != nil || !enabled {
		return nil, ErrProtectedFetchBlockedURL
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, ErrProtectedFetchBlockedURL
	}
	port, err := strconv.Atoi(portText)
	if err != nil || protection.ValidateNetworkTarget(host, port) != nil || adminIsDisguisedPrivateIP(host) {
		return nil, ErrProtectedFetchBlockedURL
	}

	dialFn := adminFetchDialForTest()
	if ip := net.ParseIP(host); ip != nil {
		conn, dialErr := dialFn(ctx, network, net.JoinHostPort(ip.String(), portText))
		if dialErr != nil {
			return nil, ErrProtectedFetchUnreachable
		}
		return verifyConnectedPeerIP(conn, protection, host, nil)
	}

	if adminLooksLikeNonCanonicalNumericIP(host) {
		common.SysError(common.LogText("admin OIDC discovery blocked: non-canonical numeric IP literal rejected"))
		return nil, ErrProtectedFetchBlockedURL
	}

	var resolver ssrfResolver = net.DefaultResolver
	if adminFetchResolverForTest != nil {
		resolver = adminFetchResolverForTest
	}
	addresses, lookupErr := resolver.LookupIPAddr(ctx, host)
	if lookupErr != nil || len(addresses) == 0 {
		return nil, ErrProtectedFetchUnreachable
	}
	candidateIPs := make([]net.IP, 0, len(addresses))
	allowedSet := make(map[string]struct{}, len(addresses))
	for _, ipAddr := range addresses {
		ip := ipAddr.IP
		if ip == nil {
			continue
		}
		if protection.ValidateResolvedIP(host, ip) != nil {
			common.SysError(common.LogText("admin OIDC discovery blocked: domain resolves to disallowed IP"))
			return nil, ErrProtectedFetchBlockedURL
		}
		allowedSet[ip.String()] = struct{}{}
		if adminNetworkAllowsIP(network, ip) {
			candidateIPs = append(candidateIPs, ip)
		}
	}
	if len(candidateIPs) == 0 {
		return nil, ErrProtectedFetchUnreachable
	}
	for _, ip := range candidateIPs {
		conn, dialErr := dialFn(ctx, network, net.JoinHostPort(ip.String(), portText))
		if dialErr == nil {
			return verifyConnectedPeerIP(conn, protection, host, allowedSet)
		}
	}
	return nil, ErrProtectedFetchUnreachable
}

var ErrProtectedFetchUnreachable = errors.New("Unable to connect to the remote server securely")

func adminNetworkAllowsIP(network string, ip net.IP) bool {
	switch network {
	case "tcp4":
		return ip.To4() != nil
	case "tcp6":
		return ip.To4() == nil
	default:
		return true
	}
}

// verifyConnectedPeerIP checks the ACTUAL remote IP of the established socket
// against SSRF policy so parser/DNS differences can never route a connection to
// a loopback or private address.
func verifyConnectedPeerIP(conn net.Conn, protection *common.SSRFProtection, host string, allowed map[string]struct{}) (net.Conn, error) {
	if conn == nil {
		return nil, ErrProtectedFetchUnreachable
	}
	remote := conn.RemoteAddr()
	if remote == nil {
		_ = conn.Close()
		return nil, ErrProtectedFetchBlockedURL
	}
	hostOnly := remote.String()
	if h, _, err := net.SplitHostPort(remote.String()); err == nil {
		hostOnly = h
	}
	ip := net.ParseIP(hostOnly)
	if ip == nil || protection.ValidateResolvedIP(host, ip) != nil {
		common.SysError(common.LogText("admin OIDC discovery blocked: connected peer IP failed policy check"))
		_ = conn.Close()
		return nil, ErrProtectedFetchBlockedURL
	}
	if allowed != nil {
		if _, ok := allowed[ip.String()]; !ok {
			_ = conn.Close()
			return nil, ErrProtectedFetchBlockedURL
		}
	}
	return conn, nil
}

// adminLooksLikeNonCanonicalNumericIP detects non-standard numeric host literals
// (octal 0177.0.0.1, hex 0x7f000001, integer 2130706433, short 127.1) that libc
// getaddrinfo and pure-Go DNS resolvers interpret differently.
func adminLooksLikeNonCanonicalNumericIP(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(host), ".")
	if host == "" || net.ParseIP(host) != nil {
		return false
	}
	labels := strings.Split(host, ".")
	if len(labels) == 1 {
		return adminIsAllDigitsOrHexPrefixed(labels[0])
	}
	if len(labels) >= 2 && len(labels) <= 3 {
		for _, label := range labels {
			if !adminIsAllDigitsOrHexPrefixed(label) {
				return false
			}
		}
		return true
	}
	// 4 labels that failed net.ParseIP (e.g. 0177.0.0.1, 256.1.1.1, 127.0.0.1.): if all labels are numeric, treat as malformed IP and block.
	allNumeric := true
	for _, label := range labels {
		if !adminIsAllDigitsOrHexPrefixed(label) {
			allNumeric = false
			break
		}
	}
	return allNumeric
}

func adminIsAllDigitsOrHexPrefixed(s string) bool {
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

// adminIsDisguisedPrivateIP catches IPv6 transition forms (IPv4-compatible ::/96,
// local-use NAT64 64:ff9b:1::/48, 6to4 2002::/16) whose embedded IPv4 address is
// private/loopback/link-local, plus numeric IPs with a trailing root dot.
func adminIsDisguisedPrivateIP(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" {
		return true
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return false
	}
	if v4 := ip.To4(); v4 != nil {
		p, _, err := adminDiscoveryProtection()
		return err != nil || p.ValidateResolvedIP(host, v4) != nil
	}
	b := ip.To16()
	if b == nil {
		return true
	}
	embedded := func(v4 net.IP) bool {
		p, _, err := adminDiscoveryProtection()
		return err != nil || p.ValidateResolvedIP(host, v4) != nil
	}
	// IPv4-compatible ::a.b.c.d (excluding :: and ::1 which are already caught)
	if b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0 && b[4] == 0 && b[5] == 0 &&
		!(b[12] == 0 && b[13] == 0 && b[14] == 0 && b[15] <= 1) {
		return embedded(net.IPv4(b[12], b[13], b[14], b[15]))
	}
	// 6to4 2002:VVVV:VVVV::/48
	if b[0] == 0x20 && b[1] == 0x02 {
		return embedded(net.IPv4(b[2], b[3], b[4], b[5]))
	}
	// Local-use NAT64 64:ff9b:1::/48 (RFC 8215): embedded IPv4 in last 32 bits
	if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0x00 && b[5] == 0x01 {
		return embedded(net.IPv4(b[12], b[13], b[14], b[15]))
	}
	return false
}
