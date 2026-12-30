package service

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestProtectedAdminURLFetchBlocksPrivateAndMetadataLiteralIPs(t *testing.T) {
	// Even if operator turned OFF general fetch_setting SSRF protection, admin OIDC discovery stays protected.
	fs := system_setting.GetFetchSetting()
	orig := *fs
	t.Cleanup(func() { *fs = orig })
	fs.EnableSSRFProtection = false
	fs.AllowPrivateIp = true

	cases := []string{
		"http://127.0.0.1/openid-configuration",
		"http://127.0.0.1:8123/",
		"http://10.0.0.1/v1",
		"http://172.17.0.1:3306/",
		"http://192.168.16.1:6379/",
		"http://169.254.169.254/latest/meta-data/iam/security-credentials/",
		"http://[::1]:8080/",
		"http://[fd00::1]/",
		"file:///etc/passwd",
		"gopher://127.0.0.1:6379/_INFO",
		"http://user:pass@example.com/discovery",
		"http://example.com:22/",
	}
	for _, u := range cases {
		t.Run(u, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			defer cancel()
			resp, err := FetchProtectedAdminHTTPResponse(ctx, u, 2*time.Second, 1<<20)
			if resp != nil {
				resp.Body.Close()
			}
			require.Error(t, err, "must block %s", u)
			assert.True(t, IsProtectedFetchBlockedError(err), "expected blocked policy error for %s, got %v", u, err)
		})
	}
}


type reportedRemoteAddrConn struct {
	net.Conn
	remote string
}

func (c *reportedRemoteAddrConn) RemoteAddr() net.Addr {
	return &net.TCPAddr{IP: net.ParseIP(strings.Split(c.remote, ":")[0]), Port: 80}
}

func TestProtectedAdminURLFetchBlocksRedirectToInternalTargets(t *testing.T) {
	// Stand up a local redirect server (loopback). We allow test dial to reach our local test server
	// ONLY for the initial hop while keeping policy validation strict, proving redirect validation works.
	// To simulate a public host cleanly: intercept DialContext so requests to "public-oidc.test:80"
	// connect to our local loopback listener AFTER ValidateNetworkTarget approved "public-oidc.test".

	innerTarget := "http://169.254.169.254/latest/meta-data/"
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/redirect-metadata":
			http.Redirect(w, r, innerTarget, http.StatusFound)
		case "/redirect-loopback":
			http.Redirect(w, r, "http://127.0.0.1:8123/query", http.StatusFound)
		case "/redirect-internal-lan":
			http.Redirect(w, r, "http://192.168.1.100/admin", http.StatusFound)
		case "/ok":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"issuer":"https://public-oidc.test","authorization_endpoint":"https://public-oidc.test/auth"}`)
		case "/huge":
			w.WriteHeader(http.StatusOK)
			b := make([]byte, 1024*1024+10)
			for i := range b {
				b[i] = 'a'
			}
			w.Write(b)
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)
	portNum := 0
	fmt.Sscanf(portStr, "%d", &portNum)

	// Relax allowedPorts in the admin fetch allowlist? Better: test via allowed port or override
	// adminDiscoveryProtection reads fetch_setting.AllowedPorts; set allowedPorts to include our test server port.
	fs := system_setting.GetFetchSetting()
	orig := *fs
	t.Cleanup(func() { *fs = orig })
	fs.EnableSSRFProtection = false // prove independent protection
	fs.AllowedPorts = []string{fmt.Sprint(portNum)}

	// Allow initial hop to local test server by dialing loopback for public-oidc.test only,
	// while ValidateResolvedIP sees public IP 93.184.216.34 for the domain.
	adminFetchResolverForTest = staticSSRFResolver{
		"public-oidc.test": {{IP: net.ParseIP("93.184.216.34")}},
		"rebind.test":      {{IP: net.ParseIP("127.0.0.1")}},
	}
	adminFetchDialContextForTest = func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, p, err := net.SplitHostPort(addr)
		if err == nil && host == "93.184.216.34" {
			// Physically connect to our local httptest listener, but report the
			// validated public peer address (as seen through a VPN/proxy tunnel).
			c, dialErr := (&net.Dialer{Timeout: 2 * time.Second}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", p))
			if dialErr != nil {
				return nil, dialErr
			}
			return &reportedRemoteAddrConn{Conn: c, remote: addr}, nil
		}
		return (&net.Dialer{Timeout: 1 * time.Second}).DialContext(ctx, network, addr)
	}
	t.Cleanup(func() {
		adminFetchResolverForTest = nil
		adminFetchDialContextForTest = nil
	})

	ctx := context.Background()
	baseURL := fmt.Sprintf("http://public-oidc.test:%d", portNum)

	// 1. Normal public JSON succeeds through virtual public IP
	resp, err := FetchProtectedAdminHTTPResponse(ctx, baseURL+"/ok", 5*time.Second, 1<<20)
	require.NoError(t, err)
	require.Equal(t, http.StatusOK, resp.StatusCode)
	var payload map[string]any
	require.NoError(t, json.NewDecoder(resp.Body).Decode(&payload))
	resp.Body.Close()
	assert.Equal(t, "https://public-oidc.test", payload["issuer"])

	// 2. Redirect to cloud metadata IP (169.254.169.254) -> BLOCKED
	for _, path := range []string{"/redirect-metadata", "/redirect-loopback", "/redirect-internal-lan"} {
		r, err := FetchProtectedAdminHTTPResponse(ctx, baseURL+path, 5*time.Second, 1<<20)
		if r != nil {
			r.Body.Close()
		}
		require.Error(t, err, "redirect on %s must be blocked", path)
		assert.True(t, IsProtectedFetchBlockedError(err), "redirect %s must be policy blocked, got %v", path, err)
	}

	// 3. DNS rebinding: domain resolves to 127.0.0.1 -> BLOCKED at DNS verification
	r, err := FetchProtectedAdminHTTPResponse(ctx, fmt.Sprintf("http://rebind.test:%d/ok", portNum), 3*time.Second, 1<<20)
	if r != nil {
		r.Body.Close()
	}
	require.Error(t, err, "domain resolving to loopback must be blocked")
	assert.True(t, IsProtectedFetchBlockedError(err), "DNS rebinding to loopback must fail policy validation, got %v", err)

	// 4. Oversize response body rejected explicitly with ErrProtectedFetchTooLarge
	r, err = FetchProtectedAdminHTTPResponse(ctx, baseURL+"/huge", 5*time.Second, 1024)
	if r != nil {
		r.Body.Close()
	}
	require.ErrorIs(t, err, ErrProtectedFetchTooLarge)
}

func TestProtectedAdminURLFetchErrorNeverLeaksInternalAddress(t *testing.T) {
	_, err := FetchProtectedAdminHTTPResponse(context.Background(), "http://127.0.0.1:39111/ping", 2*time.Second, 1024)
	require.Error(t, err)
	msg := err.Error()
	assert.NotContains(t, msg, "127.0.0.1")
	assert.NotContains(t, msg, "39111")
	assert.NotContains(t, strings.ToLower(msg), "dial tcp")
}


// TestProtectedAdminURLFetchDefaultResolverDoesNotPanic reproduces production
// (adminFetchResolverForTest == nil, adminFetchDialContextForTest == nil).
// Before the fix, non-IP hostnames hit protectedFetchDialer with a nil resolver
// and crashed the entire process with SIGSEGV.
func TestProtectedAdminURLFetchDefaultResolverDoesNotPanic(t *testing.T) {
	adminFetchResolverForTest = nil
	adminFetchDialContextForTest = nil

	// Private domain (resolves via DNS or fails cleanly) must never panic and must
	// never return a 200 on private targets. Use an internal-style domain that is
	// not in public DNS to also cover NXDOMAIN on the default resolver path.
	resp, err := FetchProtectedAdminHTTPResponse(context.Background(), "http://nonexistent-admin-e2e.invalid:8080/oidc", 3*time.Second, 1<<20)
	if resp != nil {
		resp.Body.Close()
	}
	require.Error(t, err)
	// For .invalid NXDOMAIN is a network resolution failure (not policy block);
	// for localhost (resolves to 127.0.0.1) it MUST be a policy block.
	resp2, err2 := FetchProtectedAdminHTTPResponse(context.Background(), "http://localhost:8080/oidc", 3*time.Second, 1<<20)
	if resp2 != nil {
		resp2.Body.Close()
	}
	require.Error(t, err2)
	assert.True(t, IsProtectedFetchBlockedError(err2), "localhost resolved to loopback must be blocked as SSRF, got %v", err2)
}


// TestProtectedAdminURLFetchAdditionalBypassPayloads covers advanced SSRF vectors
// not in the first batch: IPv6 unspecified, multicast, link-local IPv6, metadata
// alternative IPs (Alibaba 100.100.100.200, Tencent 169.254.0.23), CGI/semicolon
// tricks, backslash confusion, encoded hostnames, excessive redirects (>5), and
// scheme case tricks.
func TestProtectedAdminURLFetchAdditionalBypassPayloads(t *testing.T) {
	fs := system_setting.GetFetchSetting()
	orig := *fs
	t.Cleanup(func() { *fs = orig })
	fs.EnableSSRFProtection = false
	fs.AllowPrivateIp = true

	blockedAtPolicy := []string{
		"http://[::]:80/api/status",
		"http://0:80/api/status",
		"http://0.0.0.0./api/status",
		"http://0177.0.0.1:8080/",                     // octal IPv4 octets
		"http://127.1:8080/",                           // short IPv4 form
		"http://127.0.1:8080/",                         // 3-part IPv4
		"http://100.100.100.200/latest/meta-data/",     // Alibaba Cloud metadata (100.64/10 CGNAT range)
		"http://169.254.0.23/latest/meta-data/",        // link-local alternative
		"http://[fe80::1]:8080/",                       // IPv6 link-local
		"http://[ff02::1]:8080/",                       // IPv6 multicast
		"http://[fc00::1]:8080/",                       // IPv6 ULA
		"http://[64:ff9b::7f00:1]:8080/",               // NAT64 prefix wrapping 127.0.0.1
		"http://169.254.169.254.nip.io/latest/meta-data", // DNS wildcard mapping to 169.254.169.254 (if resolves)
		"http://example.com:25/",
		"http://example.com:0/",
		"http://example.com:65536/",
		"http://example.com:99999/",
		"HTTPS://127.0.0.1:8080/upper-scheme",
	}
	for _, u := range blockedAtPolicy {
		t.Run(u, func(t *testing.T) {
			resp, err := FetchProtectedAdminHTTPResponse(context.Background(), u, 2*time.Second, 1<<20)
			if resp != nil {
				resp.Body.Close()
			}
			require.Error(t, err, "must not succeed for %s", u)
			// If DNS fails to resolve a special name (e.g. .invalid or wildcard blocked by resolver), err is also fine
			// as long as it never returned a response from an internal target. For all literal IPs must be policy block.
			hostPart := strings.TrimPrefix(strings.ToLower(u), "http://")
			hostPart = strings.TrimPrefix(hostPart, "https://")
			if strings.Contains(hostPart, "[") || strings.Count(strings.Split(hostPart, ":")[0], ".") >= 3 {
				assert.True(t, IsProtectedFetchBlockedError(err), "literal IP %s must be policy-blocked, got %v", u, err)
			}
		})
	}
}

// TestProtectedAdminURLFetchRedirectLimit verifies redirect loops (>5 hops) stop.
func TestProtectedAdminURLFetchRedirectLimit(t *testing.T) {
	var portStr string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, "http://public-loop.test:"+portStr+r.URL.String()+"/loop", http.StatusFound)
	}))
	defer srv.Close()

	_, portStr, err := net.SplitHostPort(srv.Listener.Addr().String())
	require.NoError(t, err)

	fs := system_setting.GetFetchSetting()
	orig := *fs
	t.Cleanup(func() { *fs = orig })
	fs.EnableSSRFProtection = false
	fs.AllowedPorts = append(fs.AllowedPorts, portStr)

	adminFetchResolverForTest = staticSSRFResolver{
		"public-loop.test": {{IP: net.ParseIP("93.184.216.34")}},
	}
	adminFetchDialContextForTest = func(ctx context.Context, network, addr string) (net.Conn, error) {
		h, p, _ := net.SplitHostPort(addr)
		if h == "93.184.216.34" {
			c, dialErr := (&net.Dialer{Timeout: time.Second}).DialContext(ctx, network, net.JoinHostPort("127.0.0.1", p))
			if dialErr != nil {
				return nil, dialErr
			}
			return &reportedRemoteAddrConn{Conn: c, remote: addr}, nil
		}
		return nil, fmt.Errorf("unexpected dial to %s", addr)
	}
	t.Cleanup(func() { adminFetchResolverForTest = nil; adminFetchDialContextForTest = nil })

	resp, err := FetchProtectedAdminHTTPResponse(context.Background(), fmt.Sprintf("http://public-loop.test:%s/start", portStr), 5*time.Second, 1<<20)
	if resp != nil {
		resp.Body.Close()
	}
	require.Error(t, err, "endless redirect chain must not succeed")
	assert.True(t, IsProtectedFetchBlockedError(err), "redirect loop >5 hops must be classified as blocked")
}
