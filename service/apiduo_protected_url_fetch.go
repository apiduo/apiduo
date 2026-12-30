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
	fetchSetting := system_setting.GetFetchSetting()
	allowedPorts := []string{"80", "443", "8080", "8443"}
	if fetchSetting != nil && len(fetchSetting.AllowedPorts) > 0 {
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
	if err != nil || protection.ValidateNetworkTarget(host, portNum) != nil {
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
		DialContext: (&protectedFetchDialer{
			resolver:      adminFetchResolverForTest,
			dialContext:   adminFetchDialForTest(),
			getProtection: adminDiscoveryProtection,
		}).DialContext,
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
				return errors.New("too many redirects")
			}
			if req.URL == nil || (req.URL.Scheme != "http" && req.URL.Scheme != "https") || req.URL.User != nil {
				return ErrProtectedFetchBlockedURL
			}
			if err := protection.ValidateNetworkTarget(req.URL.Hostname(), portOfURL(req.URL)); err != nil {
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
		if errors.Is(err, ErrProtectedFetchBlockedURL) || strings.Contains(err.Error(), "private IP") || strings.Contains(err.Error(), "not allowed") || strings.Contains(err.Error(), "blacklist") || strings.Contains(err.Error(), "whitelist") {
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
