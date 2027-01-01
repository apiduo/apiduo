package controller

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func setupUptimeGuardTest(t *testing.T) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	prevUptimeGroups := console_setting.GetConsoleSetting().UptimeKumaGroups
	prevCache := uptimeCacheEntries
	prevAllow, hadAllow := os.LookupEnv("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM")

	uptimeCacheMu.Lock()
	uptimeCacheEntries = nil
	uptimeCacheMu.Unlock()

	t.Cleanup(func() {
		console_setting.GetConsoleSetting().UptimeKumaGroups = prevUptimeGroups
		uptimeCacheMu.Lock()
		uptimeCacheEntries = prevCache
		uptimeCacheMu.Unlock()
		uptimeGuardDialForTest = nil
		uptimeGuardResolveForTest = nil
		uptimeGuardClockOffsetNano.Store(0)
		if hadAllow {
			_ = os.Setenv("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM", prevAllow)
		} else {
			_ = os.Unsetenv("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM")
		}
	})
	t.Setenv("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM", "false")
}

func callGuardedUptime(t *testing.T) (int, string) {
	t.Helper()
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/uptime/status", nil)
	GuardedGetUptimeKumaStatus(c)
	return w.Code, w.Body.String()
}

func TestP0cUptimeGuardCachesAndCoalescesConcurrentRequests(t *testing.T) {
	setupUptimeGuardTest(t)

	var statusHits, hbHits atomic.Int32
	var upstreamServer *httptest.Server
	upstreamServer = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(60 * time.Millisecond) // slow upstream to expose uncached fan-out
		if strings.Contains(r.URL.Path, "/api/status-page/heartbeat/") {
			hbHits.Add(1)
			_, _ = w.Write([]byte(`{"heartbeatList":{"1":[{"status":1}]},"uptimeList":{"1_24":99.98}}`))
		} else {
			statusHits.Add(1)
			_, _ = w.Write([]byte(`{"publicGroupList":[{"name":"API","monitorList":[{"id":1,"name":"Gateway"}]}]}`))
		}
	}))
	defer upstreamServer.Close()

	// Allow private ONLY for test loopback transport (we test strict SSRF separately below).
	t.Setenv("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM", "true")
	console_setting.GetConsoleSetting().UptimeKumaGroups = `[{"url":"` + upstreamServer.URL + `","slug":"public","categoryName":"API"}]`

	// 1. 30 concurrent requests must all get 200 with real monitor data, and upstream must be hit AT MOST ONCE per endpoint.
	const concurrency = 30
	var wg sync.WaitGroup
	codes := make([]int, concurrency)
	bodies := make([]string, concurrency)
	for i := 0; i < concurrency; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			codes[idx], bodies[idx] = callGuardedUptime(t)
		}(i)
	}
	wg.Wait()

	for i := 0; i < concurrency; i++ {
		assert.Equal(t, http.StatusOK, codes[i])
		assert.Contains(t, bodies[i], `"Gateway"`)
		assert.Contains(t, bodies[i], `"success":true`)
	}
	assert.Equal(t, int32(1), statusHits.Load(), "30 concurrent cold requests must coalesce into 1 upstream /status fetch")
	assert.Equal(t, int32(1), hbHits.Load(), "30 concurrent cold requests must coalesce into 1 upstream /heartbeat fetch")

	// 2. Another request within TTL must be served from cache (zero new upstream requests).
	_ = runUptime(t)
	assert.Equal(t, int32(1), statusHits.Load())
	assert.Equal(t, int32(1), hbHits.Load())

	// 3. Before TTL expiry (e.g. +20s of 30s TTL): still served from cache.
	uptimeGuardClockOffsetNano.Store(int64(20 * time.Second))
	_ = runUptime(t)
	assert.Equal(t, int32(1), statusHits.Load(), "within 30s TTL must still serve from cache")

	// 4. After TTL expiry (+31s): fresh fetch from upstream WITHOUT clearing cache manually.
	uptimeGuardClockOffsetNano.Store(int64(31 * time.Second))
	_ = runUptime(t)
	assert.Equal(t, int32(2), statusHits.Load(), "after 30s TTL expiry must refresh from upstream")

	// 4. Changing group config changes cache key -> immediate fresh fetch (does not serve old config's cached response).
	console_setting.GetConsoleSetting().UptimeKumaGroups = `[{"url":"` + upstreamServer.URL + `","slug":"other","categoryName":"OTHER"}]`
	_, bodyOther := callGuardedUptime(t)
	assert.Contains(t, bodyOther, `"OTHER"`)
}

func runUptime(t *testing.T) string {
	t.Helper()
	_, b := callGuardedUptime(t)
	return b
}

func TestP0cUptimeGuardBlocksSSRFPrivateMetadataAndBadSlugs(t *testing.T) {
	setupUptimeGuardTest(t)

	// Start a local target server that MUST NEVER receive requests from the guard.
	secretHits := atomic.Int32{}
	internalSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		secretHits.Add(1)
		_, _ = w.Write([]byte(`{"secret":"internal-only"}`))
	}))
	defer internalSrv.Close()

	cases := []map[string]string{
		{"url": internalSrv.URL, "slug": "ok", "categoryName": "SSRF loopback"},                    // 127.0.0.1 loopback
		{"url": "http://169.254.169.254", "slug": "latest", "categoryName": "Metadata"},            // cloud metadata
		{"url": "http://10.0.0.5:6379", "slug": "redis", "categoryName": "Internal"},               // private IP
		{"url": "http://172.16.0.1", "slug": "gw", "categoryName": "Private"},                      // RFC1918
		{"url": "http://[::1]", "slug": "v6", "categoryName": "Loopback6"},                         // IPv6 loopback
		{"url": "http://2130706433", "slug": "dec", "categoryName": "DecIP"},                       // decimal 127.0.0.1
		{"url": "http://0177.0.0.1", "slug": "oct", "categoryName": "OctIP"},                       // octal 127.0.0.1
		{"url": "http://user:pw@127.0.0.1", "slug": "u", "categoryName": "Userinfo"},               // userinfo confusion
		{"url": "http://internal.example:22", "slug": "ssh", "categoryName": "BadPort"},            // non-web port 22
		{"url": "file:///etc/passwd", "slug": "f", "categoryName": "Scheme"},                       // non-http scheme
		{"url": "http://169.254.169.254", "slug": "../../etc/passwd", "categoryName": "Traversal"}, // traversal slug
		{"url": "http://127.0.0.1", "slug": "x?admin=1", "categoryName": "QueryInject"},            // query injection in slug
	}

	for i, tc := range cases {
		raw, err := json.Marshal([]map[string]string{tc})
		require.NoError(t, err)
		console_setting.GetConsoleSetting().UptimeKumaGroups = string(raw)
		uptimeCacheMu.Lock()
		uptimeCacheEntries = nil
		uptimeCacheMu.Unlock()

		// Override dial seam to COUNT any real TCP dial attempt (proves blocked before dialing).
		var dials atomic.Int32
		uptimeGuardDialForTest = func(ctx context.Context, network, addr string) (net.Conn, error) {
			dials.Add(1)
			return nil, errors.New("dial attempted")
		}

		st, body := callGuardedUptime(t)
		require.Equal(t, http.StatusOK, st, "case %d (%s)", i, tc["categoryName"])
		assert.Equal(t, int32(0), dials.Load(), "case %d (%s) URL=%s must not trigger any TCP dial", i, tc["categoryName"], tc["url"])
		assert.Contains(t, body, `"success":true`)
		assert.NotContains(t, body, "internal-only")
		// Response must not leak internal IP addresses or ports to anonymous callers.
		for _, leak := range []string{"127.0.0.1", "169.254.169.254", "10.0.0.5", "6379", "internal-only"} {
			assert.NotContains(t, body, leak)
		}
	}

	assert.Equal(t, int32(0), secretHits.Load())
}

func TestP0cUptimeGuardBlocksDNSRebindingAndRedirectToMetadata(t *testing.T) {
	setupUptimeGuardTest(t)

	// Case A: domain resolves to 127.0.0.1 (DNS rebinding) -> zero dials.
	dials := atomic.Int32{}
	uptimeGuardResolveForTest = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("127.0.0.1")}}, nil
	}
	uptimeGuardDialForTest = func(ctx context.Context, network, addr string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("unexpected dial")
	}

	// Run against a fake public-looking domain that our dial/resolve hooks control.
	client := uptimeGuardHTTPClient()
	defer client.CloseIdleConnections()
	req, err := http.NewRequest(http.MethodGet, "http://rebind-uptime.example.com/api/status-page/test", nil)
	require.NoError(t, err)
	resp, err := client.Do(req)
	if resp != nil {
		_ = resp.Body.Close()
	}
	require.Error(t, err)
	assert.Equal(t, int32(0), dials.Load(), "domain resolving to loopback must never be dialed")

	// Case B: connected peer IP mismatches DNS IP (peer is 127.0.0.1 when DNS said 93.184.216.34).
	uptimeGuardResolveForTest = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	closed := atomic.Bool{}
	uptimeGuardDialForTest = func(ctx context.Context, network, addr string) (net.Conn, error) {
		// Assert the dialer was given the VERIFIED IP (93.184.216.34), not unverified hostname.
		assert.Contains(t, addr, "93.184.216.34")
		return &fakeUptimeConn{remote: &net.TCPAddr{IP: net.ParseIP("127.0.0.1"), Port: 8080}, closed: &closed}, nil
	}
	_, err = uptimeGuardDialContext(context.Background(), "tcp", "uptime-peer.example.com:8080")
	require.Error(t, err, "connected peer IP 127.0.0.1 must be rejected")
	assert.True(t, closed.Load(), "mismatched peer socket must be closed immediately")

	// Case C: Redirect from a public URL to cloud metadata IP is blocked by CheckRedirect.
	uptimeGuardDialForTest = nil
	uptimeGuardResolveForTest = func(ctx context.Context, host string) ([]net.IPAddr, error) {
		return []net.IPAddr{{IP: net.ParseIP("93.184.216.34")}}, nil
	}
	redirErr := client.CheckRedirect(mustNewGetReq(t, "http://169.254.169.254/latest/meta-data/"), []*http.Request{mustNewGetReq(t, "http://public.example.com/")})
	require.Error(t, redirErr, "redirect to cloud metadata 169.254.169.254 must be rejected")

	// Case D: Response size limit enforced (oversized >2MiB body rejected).
	uptimeGuardResolveForTest = nil
	bigServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		chunk := make([]byte, 64<<10)
		for i := 0; i < 40; i++ { // 2.5 MiB
			_, _ = w.Write(chunk)
		}
	}))
	defer bigServer.Close()
	t.Setenv("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM", "true")
	var out map[string]any
	err = uptimeFetchJSON(context.Background(), uptimeGuardHTTPClient(), bigServer.URL+"/big", &out)
	require.Error(t, err, "response > 2 MiB must be rejected")
	assert.Contains(t, err.Error(), "response too large")
}

func mustNewGetReq(t *testing.T, rawURL string) *http.Request {
	t.Helper()
	r, err := http.NewRequest(http.MethodGet, rawURL, nil)
	require.NoError(t, err)
	return r
}

type fakeUptimeConn struct {
	remote net.Addr
	closed *atomic.Bool
}

func (f *fakeUptimeConn) Read(b []byte) (int, error)         { return 0, errors.New("eof") }
func (f *fakeUptimeConn) Write(b []byte) (int, error)        { return len(b), nil }
func (f *fakeUptimeConn) Close() error                       { f.closed.Store(true); return nil }
func (f *fakeUptimeConn) LocalAddr() net.Addr                { return &net.TCPAddr{IP: net.IPv4zero, Port: 0} }
func (f *fakeUptimeConn) RemoteAddr() net.Addr               { return f.remote }
func (f *fakeUptimeConn) SetDeadline(t time.Time) error      { return nil }
func (f *fakeUptimeConn) SetReadDeadline(t time.Time) error  { return nil }
func (f *fakeUptimeConn) SetWriteDeadline(t time.Time) error { return nil }
