package controller

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
	"golang.org/x/sync/errgroup"
	"golang.org/x/sync/singleflight"
)

// P0-c guard for GET /api/uptime/status.
// OWASP ASVS v4.0.3 V4.3 (Unintended Information Disclosure), V12.6 (SSRF).
//
// Problems closed:
//  1. Upstream GetUptimeKumaStatus performed uncached live HTTP fan-out on every
//     anonymous GET (up to 20 groups x 2 requests = 40 outbound connections per
//     anonymous request). Anyone could amplify or exhaust server sockets.
//  2. Upstream used a bare &http.Client{Timeout:10s} with no SSRF protection on
//     URLs taken from UptimeKumaGroups (which root/option:write can set) and did
//     not sanitize slug, allowing path traversal or internal service probing.
//
// Guard invariants:
//  - Response cached for 30s keyed by configuration content hash (edits take
//    effect on the next cache window without cache stampede).
//  - Concurrent misses are coalesced by singleflight.
//  - Strict SSRF policy independent of fetch_setting.enable_ssrf_protection:
//    http/https only, no userinfo, allowlisted web ports, private/loopback/link-
//    local/metadata IPs and transition-embedded IPs blocked at URL parse, DNS
//    resolution, TCP dial and connected-peer verification, plus every redirect hop.
//  - Slug restricted to safe Uptime Kuma slug characters (no "../" or query tricks).
//  - Bounded response size (2 MiB per upstream response), per-group timeout and
//    overall request deadline. Upstream errors never leak internal host/port.

const (
	uptimeGuardCacheTTL      = 30 * time.Second
	uptimeGuardGroupTimeout  = 10 * time.Second
	uptimeGuardMaxGroupSlugs = 20
	uptimeGuardMaxBodyBytes  = 2 << 20 // 2 MiB
)

type uptimeCacheEntry struct {
	key       string
	data      []UptimeGroupResult
	expiresAt time.Time
}

var (
	uptimeCacheMu      sync.RWMutex
	uptimeCacheEntries []uptimeCacheEntry
	uptimeGroupSF      singleflight.Group
	uptimeTotalSF      singleflight.Group
	uptimeGroupSlots   = make(chan struct{}, 4)
)

var uptimeSlugAllowed = func() func(r rune) bool {
	return func(r rune) bool {
		return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.'
	}
}()

func validUptimeSlug(slug string) bool {
	if slug == "" || len(slug) > 64 {
		return false
	}
	for _, r := range slug {
		if !uptimeSlugAllowed(r) {
			return false
		}
	}
	return true
}

func uptimeGuardAllowPrivate() bool {
	return common.GetEnvOrDefaultBool("APIDUO_UPTIME_ALLOW_PRIVATE_UPSTREAM", false)
}

func uptimeGuardProtection() (*common.SSRFProtection, error) {
	allowPrivate := uptimeGuardAllowPrivate()
	allowedPorts := []string{"80", "443", "8080", "8443"}
	if fs := system_setting.GetFetchSetting(); fs != nil && len(fs.AllowedPorts) > 0 {
		allowedPorts = fs.AllowedPorts
	}
	if allowPrivate {
		allowedPorts = []string{"1-65535"}
	}
	return common.NewSSRFProtectionFromFetchSetting(
		allowPrivate,
		false, // domain blacklist
		false, // IP blacklist
		nil,
		nil,
		allowedPorts,
		true, // always resolve & verify IPs
	)
}

func uptimeGuardIsNonCanonicalIP(host string) bool {
	host = strings.TrimSuffix(strings.ToLower(strings.TrimSpace(host)), ".")
	if host == "" || net.ParseIP(host) != nil {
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

func uptimeGuardIPAllowed(protection *common.SSRFProtection, ip net.IP) bool {
	if ip == nil {
		return false
	}
	// Check IPv6 transition prefixes embedding private IPv4 (6to4, NAT64 local use, ::/96).
	if !protection.AllowPrivateIp && ip.To4() == nil {
		if b := ip.To16(); b != nil {
			embedded := func(v4 net.IP) bool { return protection.IsIPAccessAllowed(v4) }
			if b[0] == 0 && b[1] == 0 && b[2] == 0 && b[3] == 0 && b[4] == 0 && b[5] == 0 && !(b[12] == 0 && b[13] == 0 && b[14] == 0 && b[15] <= 1) {
				if !embedded(net.IPv4(b[12], b[13], b[14], b[15])) {
					return false
				}
			}
			if b[0] == 0x20 && b[1] == 0x02 {
				if !embedded(net.IPv4(b[2], b[3], b[4], b[5])) {
					return false
				}
			}
			if b[0] == 0x00 && b[1] == 0x64 && b[2] == 0xff && b[3] == 0x9b && b[4] == 0x00 && b[5] == 0x01 {
				if !embedded(net.IPv4(b[12], b[13], b[14], b[15])) {
					return false
				}
			}
		}
	}
	return protection.IsIPAccessAllowed(ip)
}

var (
	uptimeGuardDialForTest     func(ctx context.Context, network, addr string) (net.Conn, error)
	uptimeGuardResolveForTest  func(ctx context.Context, host string) ([]net.IPAddr, error)
	uptimeGuardClockOffsetNano atomic.Int64 // test-only clock advance hook
)

func uptimeNow() time.Time {
	return time.Now().Add(time.Duration(uptimeGuardClockOffsetNano.Load()))
}

func uptimeGuardValidateURL(rawURL string) error {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Host == "" || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.User != nil {
		return errors.New("uptime URL is not allowed")
	}
	host := strings.TrimSuffix(parsed.Hostname(), ".")
	if host == "" || uptimeGuardIsNonCanonicalIP(host) {
		return errors.New("uptime URL is not allowed")
	}
	protection, err := uptimeGuardProtection()
	if err != nil {
		return errors.New("uptime URL is not allowed")
	}
	port := 80
	if parsed.Scheme == "https" {
		port = 443
	}
	if p := parsed.Port(); p != "" {
		port, err = strconv.Atoi(p)
		if err != nil {
			return errors.New("uptime URL is not allowed")
		}
	}
	if protection.ValidateNetworkTarget(host, port) != nil {
		return errors.New("uptime URL is not allowed")
	}
	if literal := net.ParseIP(host); literal != nil {
		if !uptimeGuardIPAllowed(protection, literal) {
			return errors.New("uptime URL is not allowed")
		}
	}
	return nil
}

func uptimeGuardDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	protection, err := uptimeGuardProtection()
	if err != nil {
		return nil, errors.New("network connection failed")
	}
	host, portText, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, errors.New("network connection failed")
	}
	host = strings.TrimSuffix(host, ".")
	port, err := strconv.Atoi(portText)
	if err != nil || protection.ValidateNetworkTarget(host, port) != nil || uptimeGuardIsNonCanonicalIP(host) {
		return nil, errors.New("network connection failed")
	}

	dialFn := uptimeGuardDialForTest
	if dialFn == nil {
		dialFn = (&net.Dialer{Timeout: 8 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}

	connectVerified := func(ipStr string) (net.Conn, error) {
		conn, derr := dialFn(ctx, network, net.JoinHostPort(ipStr, portText))
		if derr != nil || conn == nil {
			return nil, derr
		}
		remote := conn.RemoteAddr()
		if remote == nil {
			_ = conn.Close()
			return nil, errors.New("network connection failed")
		}
		peerHost, _, serr := net.SplitHostPort(remote.String())
		if serr != nil {
			peerHost = remote.String()
		}
		if !uptimeGuardIPAllowed(protection, net.ParseIP(peerHost)) {
			_ = conn.Close()
			return nil, errors.New("network connection failed")
		}
		return conn, nil
	}

	if literal := net.ParseIP(host); literal != nil {
		if !uptimeGuardIPAllowed(protection, literal) {
			return nil, errors.New("network connection failed")
		}
		return connectVerified(literal.String())
	}

	var addrs []net.IPAddr
	var lerr error
	if uptimeGuardResolveForTest != nil {
		addrs, lerr = uptimeGuardResolveForTest(ctx, host)
	} else {
		addrs, lerr = net.DefaultResolver.LookupIPAddr(ctx, host)
	}
	if lerr != nil || len(addrs) == 0 {
		return nil, errors.New("network connection failed")
	}
	candidates := make([]string, 0, len(addrs))
	for _, a := range addrs {
		if a.IP == nil {
			continue
		}
		if !uptimeGuardIPAllowed(protection, a.IP) {
			return nil, errors.New("network connection failed")
		}
		if (network == "tcp4" && a.IP.To4() == nil) || (network == "tcp6" && a.IP.To4() != nil) {
			continue
		}
		candidates = append(candidates, a.IP.String())
	}
	if len(candidates) == 0 {
		return nil, errors.New("network connection failed")
	}
	for _, ipStr := range candidates {
		if conn, derr := connectVerified(ipStr); derr == nil {
			return conn, nil
		}
	}
	return nil, errors.New("network connection failed")
}

func uptimeGuardHTTPClient() *http.Client {
	return &http.Client{
		Transport: &http.Transport{
			MaxIdleConns:          32,
			MaxIdleConnsPerHost:   4,
			IdleConnTimeout:       20 * time.Second,
			TLSHandshakeTimeout:   8 * time.Second,
			ResponseHeaderTimeout: uptimeGuardGroupTimeout,
			DialContext:           uptimeGuardDialContext,
			Proxy:                 nil,
		},
		Timeout: uptimeGuardGroupTimeout,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 3 || req.URL == nil {
				return errors.New("redirect rejected")
			}
			if uptimeGuardValidateURL(req.URL.String()) != nil {
				return errors.New("redirect rejected")
			}
			return nil
		},
	}
}

func uptimeFetchJSON(ctx context.Context, client *http.Client, fullURL string, out any) error {
	if uptimeGuardValidateURL(fullURL) != nil {
		return errors.New("URL rejected")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fullURL, nil)
	if err != nil {
		return err
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return errors.New("non-200 status")
	}
	limited := io.LimitReader(resp.Body, uptimeGuardMaxBodyBytes+1)
	data, err := io.ReadAll(limited)
	if err != nil {
		return err
	}
	if len(data) > uptimeGuardMaxBodyBytes {
		return errors.New("response too large")
	}
	return common.Unmarshal(data, out)
}

// GuardedGetUptimeKumaStatus replaces controller.GetUptimeKumaStatus on
// GET /api/uptime/status. Response shape is byte-for-byte compatible.
func init() {
	middleware.RegisterGuardedUptimeStatusHandler(GuardedGetUptimeKumaStatus)
}

func GuardedGetUptimeKumaStatus(c *gin.Context) {
	groups := console_setting.GetUptimeKumaGroups()
	encoded, _ := json.Marshal(groups)
	sum := sha256.Sum256(encoded)
	cfgKey := hex.EncodeToString(sum[:])
	now := uptimeNow()

	uptimeCacheMu.RLock()
	for _, e := range uptimeCacheEntries {
		if e.key == cfgKey && now.Before(e.expiresAt) {
			data := e.data
			uptimeCacheMu.RUnlock()
			c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": data})
			return
		}
	}
	uptimeCacheMu.RUnlock()

	resAny, _, _ := uptimeTotalSF.Do(cfgKey, func() (any, error) {
		// Re-check cache inside singleflight.
		uptimeCacheMu.RLock()
		for _, e := range uptimeCacheEntries {
			if e.key == cfgKey && now.Before(e.expiresAt) {
				uptimeCacheMu.RUnlock()
				return e.data, nil
			}
		}
		uptimeCacheMu.RUnlock()

		data := fetchAllUptimeGroupsGuarded(groups, cfgKey)
		uptimeCacheMu.Lock()
		uptimeCacheEntries = []uptimeCacheEntry{{key: cfgKey, data: data, expiresAt: uptimeNow().Add(uptimeGuardCacheTTL)}}
		uptimeCacheMu.Unlock()
		return data, nil
	})

	c.JSON(http.StatusOK, gin.H{"success": true, "message": "", "data": resAny})
}

func fetchAllUptimeGroupsGuarded(groups []map[string]any, cfgKey string) []UptimeGroupResult {
	type groupTask struct {
		url  string
		slug string
		cat  string
	}
	tasks := make([]groupTask, 0, len(groups))
	for _, group := range groups {
		if len(tasks) >= uptimeGuardMaxGroupSlugs {
			break
		}
		rawURL, _ := group["url"].(string)
		slug, _ := group["slug"].(string)
		categoryName, _ := group["categoryName"].(string)
		tasks = append(tasks, groupTask{url: rawURL, slug: slug, cat: categoryName})
	}

	results := make([]UptimeGroupResult, len(tasks))
	var wg sync.WaitGroup
	for i, t := range tasks {
		wg.Add(1)
		go func(idx int, task groupTask) {
			defer wg.Done()
			sfKey := cfgKey + ":" + strconv.Itoa(idx) + ":" + task.url + "|" + task.slug
			resAny, _, _ := uptimeGroupSF.Do(sfKey, func() (any, error) {
				return fetchSingleUptimeGroupGuarded(task.url, task.slug, task.cat), nil
			})
			if out, ok := resAny.(UptimeGroupResult); ok {
				results[idx] = out
			} else {
				results[idx] = UptimeGroupResult{CategoryName: task.cat, Monitors: []Monitor{}}
			}
		}(i, t)
	}
	wg.Wait()
	for i := range results {
		if results[i].Monitors == nil {
			results[i].Monitors = []Monitor{}
		}
	}
	return results
}

func fetchSingleUptimeGroupGuarded(rawURL, slug, categoryName string) UptimeGroupResult {
	empty := UptimeGroupResult{CategoryName: categoryName, Monitors: []Monitor{}}
	trimmedURL := strings.TrimRight(strings.TrimSpace(rawURL), "/")
	if trimmedURL == "" || !validUptimeSlug(slug) || uptimeGuardValidateURL(trimmedURL) != nil {
		return empty
	}

	select {
	case uptimeGroupSlots <- struct{}{}:
		defer func() { <-uptimeGroupSlots }()
	default:
		// Upstream fan-out saturating 4 concurrent groups: return empty (not error)
		// so public endpoint stays fast and cheap.
		return empty
	}

	ctx, cancel := context.WithTimeout(context.Background(), uptimeGuardGroupTimeout+2*time.Second)
	defer cancel()
	client := uptimeGuardHTTPClient()
	defer client.CloseIdleConnections()

	baseURL := trimmedURL
	statusURL := baseURL + apiStatusPath + slug
	heartbeatURL := baseURL + apiHeartbeatPath + slug

	var statusData struct {
		PublicGroupList []struct {
			ID          int    `json:"id"`
			Name        string `json:"name"`
			MonitorList []struct {
				ID   int    `json:"id"`
				Name string `json:"name"`
			} `json:"monitorList"`
		} `json:"publicGroupList"`
	}
	var heartbeatData struct {
		HeartbeatList map[string][]struct {
			Status int `json:"status"`
		} `json:"heartbeatList"`
		UptimeList map[string]float64 `json:"uptimeList"`
	}

	g, gCtx := errgroup.WithContext(ctx)
	g.Go(func() error {
		return uptimeFetchJSON(gCtx, client, statusURL, &statusData)
	})
	g.Go(func() error {
		return uptimeFetchJSON(gCtx, client, heartbeatURL, &heartbeatData)
	})
	if g.Wait() != nil {
		return empty
	}

	result := UptimeGroupResult{CategoryName: categoryName, Monitors: []Monitor{}}
	for _, pg := range statusData.PublicGroupList {
		if len(pg.MonitorList) == 0 {
			continue
		}
		for _, m := range pg.MonitorList {
			monitor := Monitor{Name: m.Name, Group: pg.Name}
			monitorID := strconv.Itoa(m.ID)
			if uptimeVal, exists := heartbeatData.UptimeList[monitorID+uptimeKeySuffix]; exists {
				monitor.Uptime = uptimeVal
			}
			if heartbeats, exists := heartbeatData.HeartbeatList[monitorID]; exists && len(heartbeats) > 0 {
				monitor.Status = heartbeats[0].Status
			}
			result.Monitors = append(result.Monitors, monitor)
		}
	}
	return result
}
