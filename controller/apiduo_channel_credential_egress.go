package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// Credential-egress guard (OWASP ASVS v4.0.3 V4.2 / V4.3 / V12.6).
//
// Root cause of the bypass: /probe_endpoints and /fetch_models accept request-time
// overrides of base_url / upstream_path / proxy / header_override while reusing the
// credential stored in the database. That turns non-secret "operate" endpoints into
// an oracle that ships stored secrets to an arbitrary destination without step-up
// proof, quota or IP binding, and with zero audit of the overridden target.
//
// Invariant enforced here:
//   1. A stored credential is only ever sent to the destination origin(s) it is
//      already bound to in the saved channel configuration, and never through a
//      caller-supplied proxy or cross-origin redirect.
//   2. Overriding connection destination / proxy / auth headers on a saved channel
//      requires ChannelSensitiveWrite (matching PUT /channel/) and never reuses the
//      stored key at a different origin.
//   3. Changing base_url on a channel while keeping its existing key updates the
//      origin binding and is protected by session-IP consistency plus full audit
//      of the old and new target.

const channelCredentialTargetMismatchCode = "CHANNEL_CREDENTIAL_TARGET_MISMATCH"
const channelCredentialProofRequiredCode = "CHANNEL_CREDENTIAL_PROOF_REQUIRED"

func channelEgressAbort(c *gin.Context, status int, code, msg string) {
	c.Set("security_error_code", code)
	body := gin.H{"success": false, "code": code, "message": msg}
	if strings.TrimSpace(msg) != "" {
		body["message_key"] = msg
	}
	c.AbortWithStatusJSON(status, body)
}

// normalizedOrigin reduces an http(s) URL to scheme://host[:port] without trailing dot.
func normalizedOrigin(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", errors.New("empty URL")
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", errors.New("invalid URL")
	}
	scheme := strings.ToLower(u.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", errors.New("unsupported scheme")
	}
	host := strings.TrimSuffix(strings.ToLower(u.Hostname()), ".")
	if host == "" {
		return "", errors.New("empty host")
	}
	port := u.Port()
	if port == "" {
		if scheme == "https" {
			port = "443"
		} else {
			port = "80"
		}
	}
	if strings.Contains(host, ":") {
		host = "[" + host + "]"
	}
	return scheme + "://" + net.JoinHostPort(strings.Trim(host, "[]"), port), nil
}

func sanitizedBaseURLForAudit(raw string) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

func storedBaseURLString(ch *model.Channel) string {
	if ch == nil {
		return ""
	}
	base := strings.TrimSpace(ch.GetBaseURL())
	return strings.TrimRight(base, "/")
}

// modelListEffectiveURL resolves the actual URL that /v1/models fetch would hit
// for a given baseURL and otherSettings JSON (mirrors buildRouteURL host choice).
func modelListEffectiveURL(baseURL string, otherSettingsJSON string) string {
	trimmedBase := strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if strings.TrimSpace(otherSettingsJSON) != "" {
		var settings dto.ChannelOtherSettings
		if err := common.UnmarshalJsonStr(otherSettingsJSON, &settings); err == nil && settings.AdvancedCustom != nil {
			if route, ok := settings.AdvancedCustom.WithPrimaryFallback(settings.PrimaryEndpoint).ModelListRoute(); ok {
				up := strings.TrimSpace(route.UpstreamPath)
				if strings.HasPrefix(up, "http://") || strings.HasPrefix(up, "https://") {
					if u, err := url.Parse(up); err == nil && u.Host != "" {
						return u.Scheme + "://" + u.Host + u.Path
					}
				}
			}
		}
	}
	return trimmedBase + "/v1/models"
}

func storedCredentialOrigins(ch *model.Channel) map[string]bool {
	origins := make(map[string]bool)
	if ch == nil {
		return origins
	}
	base := storedBaseURLString(ch)
	if origin, err := normalizedOrigin(base); err == nil {
		origins[origin] = true
	}
	// Only the *stored* model-list absolute target is trusted, never a request override.
	if settings := strings.TrimSpace(ch.OtherSettings); settings != "" {
		var st dto.ChannelOtherSettings
		if err := common.UnmarshalJsonStr(settings, &st); err == nil && st.AdvancedCustom != nil {
			if route, ok := st.AdvancedCustom.WithPrimaryFallback(st.PrimaryEndpoint).ModelListRoute(); ok {
				up := strings.TrimSpace(route.UpstreamPath)
				if strings.HasPrefix(up, "http://") || strings.HasPrefix(up, "https://") {
					if o, err := normalizedOrigin(up); err == nil {
						origins[o] = true
					}
				}
			}
		}
	}
	return origins
}

func readJSONBodyMap(c *gin.Context) (map[string]any, error) {
	raw, err := c.GetRawData()
	if err != nil {
		return nil, err
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
	if len(bytes.TrimSpace(raw)) == 0 {
		return map[string]any{}, nil
	}
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, err
	}
	if m == nil {
		m = map[string]any{}
	}
	return m, nil
}

func strFromMap(m map[string]any, key string) (string, bool) {
	v, ok := m[key]
	if !ok || v == nil {
		return "", false
	}
	s, ok := v.(string)
	return s, ok
}

// checkChannelProbeDraftEgressAllowed restricts proxy overrides on draft probes
// to sensitive-write callers (proxy mode disables DNS IP resolution in the draft guard).
func checkChannelProbeDraftEgressAllowed(c *gin.Context) bool {
	bodyMap, err := readJSONBodyMap(c)
	if err != nil {
		channelEgressAbort(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return false
	}
	if proxyOverriddenByCaller(bodyMap) && c.GetInt("role") != common.RoleRootUser && !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) {
		channelEgressAbort(c, http.StatusForbidden, "CHANNEL_CREDENTIAL_TARGET_MISMATCH", "Probe proxy overrides require sensitive-write permission")
		return false
	}
	return true
}

func proxyOverriddenByCaller(m map[string]any) bool {
	p, ok := strFromMap(m, "proxy")
	return ok && strings.TrimSpace(p) != ""
}

func headerOverrideUsesKey(raw string) bool {
	return strings.Contains(strings.ToLower(raw), "{api_key}")
}

// storedKeyUsed reports whether a probe/model-fetch request would fall back to
// the stored credential rather than a caller-supplied non-empty key.
func usesStoredKey(reqBody map[string]any) bool {
	k, ok := strFromMap(reqBody, "key")
	return !ok || strings.TrimSpace(k) == ""
}

func storedProxyURL(ch *model.Channel) string {
	return strings.TrimSpace(ch.GetSetting().Proxy)
}

func reqProxyOverride(reqBody map[string]any, ch *model.Channel) string {
	if p, ok := strFromMap(reqBody, "proxy"); ok {
		return strings.TrimSpace(p)
	}
	return storedProxyURL(ch)
}

// checkChannelProbeEgressAllowed enforces the credential-egress invariant on
// POST /api/channel/:id/probe_endpoints. Returns false after writing the error.
func checkChannelProbeEgressAllowed(c *gin.Context) bool {
	// Probe uses saved credentials when key override is empty, and never mutates state.
	channelID, err := strconv.Atoi(c.Param("id"))
	if err != nil || channelID <= 0 {
		channelEgressAbort(c, http.StatusBadRequest, "SECURITY_CONTEXT_INVALID", service.ErrVerificationContextInvalid.Error())
		return false
	}
	originChannel, err := model.GetChannelById(channelID, true)
	if err != nil {
		channelEgressAbort(c, http.StatusOK, "CHANNEL_NOT_FOUND", "Channel does not exist")
		return false
	}
	bodyMap, err := readJSONBodyMap(c)
	if err != nil {
		channelEgressAbort(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return false
	}
	storedBase := storedBaseURLString(originChannel)
	reqBase := storedBase
	if b, ok := strFromMap(bodyMap, "base_url"); ok && strings.TrimSpace(b) != "" {
		reqBase = strings.TrimRight(strings.TrimSpace(b), "/")
		if err := validateProbeBaseURL(reqBase); err != nil {
			common.ApiError(c, err)
			return false
		}
	}
	storedOrigin, errStored := normalizedOrigin(storedBase)
	reqOrigin, errReq := normalizedOrigin(reqBase)
	originChanged := errReq != nil || errStored != nil || reqOrigin != storedOrigin

	proxyChanged := false
	if p, ok := strFromMap(bodyMap, "proxy"); ok {
		proxyChanged = strings.TrimSpace(p) != storedProxyURL(originChannel)
	}
	headerOverrideChanged := false
	if h, ok := strFromMap(bodyMap, "header_override"); ok {
		storedHeader := ""
		if originChannel.HeaderOverride != nil {
			storedHeader = *originChannel.HeaderOverride
		}
		headerOverrideChanged = strings.TrimSpace(h) != strings.TrimSpace(storedHeader)
	}

	hasConnOverride := originChanged || proxyChanged || headerOverrideChanged
	if proxyOverriddenByCaller(bodyMap) && c.GetInt("role") != common.RoleRootUser && !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) {
		channelEgressAbort(c, http.StatusForbidden, "CHANNEL_CREDENTIAL_TARGET_MISMATCH", "Probe proxy overrides require sensitive-write permission on saved channels")
		return false
	}
	if hasConnOverride && c.GetInt("role") != common.RoleRootUser && !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) {
		recordManageAudit(c, "channel.probe_endpoints_blocked", map[string]any{
			"channel_id":      channelID,
			"code":            "CHANNEL_SENSITIVE_WRITE_REQUIRED",
			"base_url_origin": sanitizedBaseURLForAudit(reqBase),
		})
		channelEgressAbort(c, http.StatusForbidden, "CHANNEL_SENSITIVE_WRITE_REQUIRED", "Channel destination changes require sensitive-write permission")
		return false
	}

	if usesStoredKey(bodyMap) {
		// Stored key may ONLY go to the origin(s) already bound to this channel.
		allowedOrigins := storedCredentialOrigins(originChannel)
		if errReq != nil || !allowedOrigins[reqOrigin] {
			recordManageAudit(c, "channel.probe_endpoints_blocked", map[string]any{
				"channel_id":      channelID,
				"code":            channelCredentialTargetMismatchCode,
				"base_url_origin": sanitizedBaseURLForAudit(reqBase),
			})
			channelEgressAbort(c, http.StatusForbidden, channelCredentialTargetMismatchCode, "Channel credential target mismatch")
			return false
		}
		if proxyChanged && reqProxyOverride(bodyMap, originChannel) != storedProxyURL(originChannel) {
			channelEgressAbort(c, http.StatusForbidden, channelCredentialTargetMismatchCode, "Channel credential target mismatch")
			return false
		}
		if headerOverrideChanged {
			if h, ok := strFromMap(bodyMap, "header_override"); ok && headerOverrideUsesKey(h) {
				channelEgressAbort(c, http.StatusForbidden, channelCredentialTargetMismatchCode, "Channel credential target mismatch")
				return false
			}
		}
	} else {
		// Caller supplied an explicit non-stored key: still block non-sensitive admins
		// from using probe as an internal-network SSRF scanner.
		if !authz.Can(c.GetInt("id"), c.GetInt("role"), authz.ChannelSensitiveWrite) && originChanged {
			if err := validatePublicEgressURL(reqBase); err != nil {
				channelEgressAbort(c, http.StatusForbidden, "OIDC_DISCOVERY_URL_BLOCKED", "Probe destination is not allowed")
				return false
			}
		}
	}
	return true
}

func validatePublicEgressURL(raw string) error {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return errors.New("invalid URL")
	}
	ips, err := net.LookupIP(u.Hostname())
	if err != nil || len(ips) == 0 {
		return errors.New("unresolvable host")
	}
	p, err := common.NewSSRFProtectionFromFetchSetting(false, false, false, nil, nil, []string{"1-65535"}, true)
	if err != nil {
		return err
	}
	for _, ip := range ips {
		if !p.IsIPAccessAllowed(ip) {
			return errors.New("private IP")
		}
	}
	return nil
}

// GuardFetchModelsPreview wraps controller.FetchModels so saved keys are only
// ever sent to their stored origin, even when channel_id + advanced_custom are sent.
func GuardFetchModelsPreview(next gin.HandlerFunc) gin.HandlerFunc {
	return func(c *gin.Context) {
		if !checkFetchModelsEgressAllowed(c) {
			return
		}
		next(c)
	}
}

func checkFetchModelsEgressAllowed(c *gin.Context) bool {
	bodyMap, err := readJSONBodyMap(c)
	if err != nil {
		channelEgressAbort(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return false
	}
	cidRaw, hasCID := bodyMap["channel_id"]
	var channelID int
	if hasCID && cidRaw != nil {
		switch n := cidRaw.(type) {
		case float64:
			channelID = int(n)
		}
	}
	if channelID <= 0 {
		// Pure draft (no channel_id): FetchModels uses the caller-supplied key.
		return true
	}
	saved, err := model.GetChannelById(channelID, true)
	if err != nil {
		channelEgressAbort(c, http.StatusOK, "CHANNEL_NOT_FOUND", "Channel does not exist")
		return false
	}
	// IMPORTANT: buildAdvancedCustomModelPreviewChannel always replaces channel with
	// the saved row when channel_id > 0, ignoring req.Key. So this path ALWAYS sends
	// the STORED key. The destination origin and proxy must therefore match storage.
	baseOverride, baseProvided := strFromMap(bodyMap, "base_url")
	effBase := storedBaseURLString(saved)
	if baseProvided && strings.TrimSpace(baseOverride) != "" {
		effBase = strings.TrimRight(strings.TrimSpace(baseOverride), "/")
	}
	effOtherSettings := saved.OtherSettings
	if ac, ok := strFromMap(bodyMap, "advanced_custom"); ok && strings.TrimSpace(ac) != "" {
		settings := saved.GetOtherSettings()
		var cfg dto.AdvancedCustomConfig
		if err := common.UnmarshalJsonStr(ac, &cfg); err == nil {
			settings.AdvancedCustom = &cfg
			effOtherSettings = jsonString(settings)
		}
	}
	effModelURL := modelListEffectiveURL(effBase, effOtherSettings)
	effOrigin, originErr := normalizedOrigin(effModelURL)
	storedOrigins := storedCredentialOrigins(saved)

	if originErr != nil || !storedOrigins[effOrigin] {
		recordManageAudit(c, "channel.fetch_models_preview_blocked", map[string]any{
			"channel_id": channelID,
			"code":       channelCredentialTargetMismatchCode,
			"origin":     sanitizedBaseURLForAudit(effModelURL),
		})
		channelEgressAbort(c, http.StatusForbidden, channelCredentialTargetMismatchCode, "Channel credential target mismatch")
		return false
	}
	if reqProxyOverride(bodyMap, saved) != storedProxyURL(saved) {
		channelEgressAbort(c, http.StatusForbidden, channelCredentialTargetMismatchCode, "Channel credential target mismatch")
		return false
	}
	return true
}

func jsonString(v any) string {
	b, _ := common.Marshal(v)
	return string(b)
}

// ChannelCredentialEgressMiddleware is mounted on the AdminAuth /channel group
// (single APIDUO block in router/channel-router.go) and enforces credential-origin
// binding on routes whose handlers live in upstream-owned channel.go.
func ChannelCredentialEgressMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		path := c.FullPath()
		switch {
		case c.Request.Method == http.MethodPut && strings.HasSuffix(path, "/channel/"):
			if !checkChannelUpdateEgressAllowed(c) {
				return
			}
		case c.Request.Method == http.MethodGet && strings.Contains(path, "/channel/fetch_models/"):
			if !checkFetchUpstreamModelsAllowed(c) {
				return
			}
		case c.Request.Method == http.MethodPost && strings.HasSuffix(path, "/channel/fetch_models"):
			if !checkFetchModelsEgressAllowed(c) {
				return
			}
		}
		c.Next()
	}
}

func checkChannelUpdateEgressAllowed(c *gin.Context) bool {
	bodyMap, err := readJSONBodyMap(c)
	if err != nil {
		channelEgressAbort(c, http.StatusBadRequest, "INVALID_REQUEST", "Invalid request body")
		return false
	}
	var channelID int
	if f, ok := bodyMap["id"].(float64); ok {
		channelID = int(f)
	}
	b, baseProvided := strFromMap(bodyMap, "base_url")
	if channelID > 0 && baseProvided {
		saved, err := model.GetChannelById(channelID, true)
		if err == nil {
			storedBase := strings.TrimRight(strings.TrimSpace(saved.GetBaseURL()), "/")
			newBase := strings.TrimRight(strings.TrimSpace(b), "/")
			if newBase != storedBase {
				// Changing the destination while keeping the stored key is a
				// credential-redirection action: bind it to the login session IP.
				if code, _ := sessionIPBindingBlocked(c); code != "" {
					msg := "Changing channel base URL is not allowed from a different IP than the sign-in session. Sign in again from this network to continue."
					recordManageAudit(c, "channel.update_base_url_blocked", map[string]any{
						"id":           channelID,
						"code":         code,
						"old_base_url": sanitizedBaseURLForAudit(storedBase),
						"new_base_url": sanitizedBaseURLForAudit(newBase),
					})
					channelEgressAbort(c, http.StatusForbidden, code, msg)
					return false
				}
				defer func() {
					if c.Writer.Status() == http.StatusOK {
						recordManageAudit(c, "channel.update_base_url_target", map[string]any{
							"id":           channelID,
							"old_base_url": sanitizedBaseURLForAudit(storedBase),
							"new_base_url": sanitizedBaseURLForAudit(newBase),
							"proxy":        strings.TrimSpace(saved.GetSetting().Proxy) != "" && bodyMap["setting"] != nil,
						})
					}
				}()
			}
		}
	}
	return true
}

func sessionIPBindingBlocked(c *gin.Context) (string, string) {
	// PAT credentials enforce their own allow_ips and scope lists.
	if c.GetBool("use_access_token") {
		return "", ""
	}
	return service.CheckChannelKeyViewIPAfterProof(c.GetString("session_id"), c.ClientIP())
}

func checkFetchUpstreamModelsAllowed(c *gin.Context) bool {
	id, err := strconv.Atoi(c.Param("id"))
	if err == nil && id > 0 {
		if code, _ := sessionIPBindingBlocked(c); code != "" {
			msg := "Changing channel base URL is not allowed from a different IP than the sign-in session. Sign in again from this network to continue."
			recordManageAudit(c, "channel.fetch_models_blocked", map[string]any{
				"channel_id": id, "code": code,
			})
			channelEgressAbort(c, http.StatusForbidden, code, msg)
			return false
		}
	}
	return true
}

// channelFetchModelsEgressHTTPClient returns a shallow copy of the client's HTTP
// client that refuses to forward credentials across origins on redirect.
func channelFetchModelsEgressHTTPClient(base *http.Client, allowedOrigin string) *http.Client {
	if base == nil {
		base = &http.Client{Timeout: 15 * time.Second}
	}
	clone := *base
	allowed, _ := normalizedOrigin(allowedOrigin)
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("stopped after 5 redirects")
		}
		targetOrigin, err := normalizedOrigin(req.URL.String())
		if err != nil || targetOrigin != allowed {
			// Do not follow cross-origin redirects on credential-bearing management
			// requests; returning ErrUseLastResponse makes client return the 3xx as-is.
			return http.ErrUseLastResponse
		}
		if p, err := common.NewSSRFProtectionFromFetchSetting(false, false, false, nil, nil, []string{"1-65535"}, true); err == nil {
			if ips, lerr := net.LookupIP(req.URL.Hostname()); lerr == nil {
				for _, ip := range ips {
					if !p.IsIPAccessAllowed(ip) {
						return errors.New("redirect target not allowed")
					}
				}
			}
		}
		return nil
	}
	return &clone
}

// safeProbeHTTPClient wraps a probe HTTP client with same-origin-only redirect policy.
func safeProbeHTTPClient(base *http.Client, allowedOrigin string) *http.Client {
	if base == nil {
		base = &http.Client{Timeout: probeEndpointTimeout()}
	}
	clone := *base
	allowed, _ := normalizedOrigin(allowedOrigin)
	clone.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 3 {
			return errors.New("stopped after 3 redirects")
		}
		targetOrigin, err := normalizedOrigin(req.URL.String())
		if err != nil || targetOrigin != allowed {
			// Never carry probe Authorization / x-api-key / ?key= across origins.
			return http.ErrUseLastResponse
		}
		if base.CheckRedirect != nil {
			return base.CheckRedirect(req, via)
		}
		return nil
	}
	return &clone
}
