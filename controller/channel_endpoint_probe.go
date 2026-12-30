package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

// APIDUO:endpoint-probe:BEGIN
//
// Endpoint probing answers one question for the Advanced Custom route editor:
// does the upstream actually serve /v1/chat/completions, /v1/responses and
// /v1/messages? It sends one empty JSON body (`POST {}`) per endpoint: routing
// runs before authentication and parameter validation, so an endpoint that
// exists answers 400/401/429 (no tokens are generated, nothing is billed) while
// a missing path answers 404. GET is not usable for this: endpoints that only
// accept POST answer 404 to GET even when they exist.

const (
	probeEndpointKeyChat      = "chat"
	probeEndpointKeyResponses = "responses"
	probeEndpointKeyMessages  = "messages"
	probeEndpointKeyGemini    = "gemini"
)

const (
	probeStateNative     = "native"
	probeStateMissing    = "missing"
	probeStateAuthFailed = "auth_failed"
	probeStateUnknown    = "unknown"
	probeStateSkipped    = "skipped"
)

const (
	probeDefaultTimeoutSeconds = 5
	probeMinTimeoutSeconds     = 1
	probeMaxTimeoutSeconds     = 30
	probeBodyLimit             = 8 << 10
	probeDetailRuneLimit       = 120
)

// Machine-readable reasons for a probe detail line. The console renders the
// localized label for the code and appends detail_snippet (already redacted and
// truncated upstream text); detail keeps the English sentence for audit and
// older clients.
const (
	probeDetailEndpointExists        = "endpoint_exists"
	probeDetailEndpointResponded     = "endpoint_responded"
	probeDetailNotFound              = "not_found"
	probeDetailAuthenticationFailed  = "authentication_failed"
	probeDetailHTMLResponse          = "html_response"
	probeDetailUnexpectedStatus      = "unexpected_status"
	probeDetailTimedOut              = "probe_timed_out"
	probeDetailNetworkError          = "network_error"
	probeDetailSkippedAuthFailed     = "skipped_auth_failed"
	probeDetailInvalidRequest        = "invalid_probe_request"
	probeDetailInvalidHeaderOverride = "invalid_header_override"
	probeDetailClientUnavailable     = "client_unavailable"
	probeDetailModelRequired         = "model_required"
)

var probeEndpointTargets = []struct {
	key  string
	path string
}{
	{key: probeEndpointKeyChat, path: "/v1/chat/completions"},
	{key: probeEndpointKeyResponses, path: "/v1/responses"},
	{key: probeEndpointKeyMessages, path: "/v1/messages"},
	{key: probeEndpointKeyGemini, path: "/v1beta/models/{model}:generateContent"},
}

type probeEndpointResult struct {
	State         string `json:"state"`
	StatusCode    int    `json:"status_code,omitempty"`
	Detail        string `json:"detail,omitempty"`
	DetailCode    string `json:"detail_code,omitempty"`
	DetailSnippet string `json:"detail_snippet,omitempty"`
}

type probeEndpointsData struct {
	Model     string                         `json:"model,omitempty"`
	Endpoints map[string]probeEndpointResult `json:"endpoints"`
}

type probeEndpointsRequest struct {
	BaseURL         *string                   `json:"base_url"`
	Key             string                    `json:"key"`
	Model           string                    `json:"model"`
	Proxy           *string                   `json:"proxy"`
	HeaderOverride  *string                   `json:"header_override"`
	PrimaryEndpoint *string                   `json:"primary_endpoint"`
	AdvancedCustom  *dto.AdvancedCustomConfig `json:"advanced_custom"`
}

// probeRouteAuth is the credential placement a probe request should mirror:
// the auth template of the channel route that serves this endpoint, rendered
// with the channel key. A nil auth keeps the default headers (Authorization:
// Bearer, plus x-api-key and anthropic-version for /v1/messages).
type probeRouteAuth struct {
	Type  string
	Name  string
	Value string
}

// ProbeChannelEndpoints probes the three text endpoints of a saved Advanced
// Custom channel. Anything left empty falls back to the stored channel; the
// request may carry the editor's unsaved form values (base_url, key, proxy,
// header override, primary endpoint, route table) so probing reflects what the
// operator sees before saving. Nothing is written back.
func ProbeChannelEndpoints(c *gin.Context) {
	// APIDUO:credential-egress:BEGIN
	if !checkChannelProbeEgressAllowed(c) {
		return
	}
	// APIDUO:credential-egress:END
	id, err := strconv.Atoi(c.Param("id"))
	if err != nil {
		common.ApiError(c, err)
		return
	}
	channel, err := model.GetChannelById(id, true)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	if channel.Type != constant.ChannelTypeAdvancedCustom {
		common.ApiError(c, fmt.Errorf("channel %d is not an advanced custom channel", id))
		return
	}
	request := probeEndpointsRequest{}
	_ = c.ShouldBindJSON(&request)
	probeChannel, err := applyProbeRequestOverrides(channel, request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	data := probeUpstreamEndpoints(probeChannel, probeRequestModel(probeChannel, request.Model), nil)
	recordManageAudit(c, "channel.probe_endpoints", map[string]any{
		"channel_id": channel.Id,
		"mode":       "saved",
		"model":      data.Model,
		"endpoints":  probeEndpointStateSummary(data),
		// APIDUO:credential-egress:BEGIN
		"target_base_url": sanitizedBaseURLForAudit(probeChannel.GetBaseURL()),
		"proxy_used":      probeChannel.GetSetting().Proxy != "" && probeChannel.GetSetting().Proxy != channel.GetSetting().Proxy,
		// APIDUO:credential-egress:END
	})
	common.ApiSuccess(c, data)
}

// ProbeDraftChannelEndpoints probes an unsaved channel form: nothing is read
// from or written to the database.
func ProbeDraftChannelEndpoints(c *gin.Context) {
	// APIDUO:credential-egress:BEGIN
	if !checkChannelProbeDraftEgressAllowed(c) {
		return
	}
	// APIDUO:credential-egress:END
	request := probeEndpointsRequest{}
	if err := c.ShouldBindJSON(&request); err != nil {
		common.ApiError(c, err)
		return
	}
	baseURL := ""
	if request.BaseURL != nil {
		baseURL = strings.TrimRight(strings.TrimSpace(*request.BaseURL), "/")
	}
	if err := validateProbeBaseURL(baseURL); err != nil {
		common.ApiError(c, err)
		return
	}
	proxy := ""
	if request.Proxy != nil {
		proxy = strings.TrimSpace(*request.Proxy)
	}
	guard := newProbeDraftGuard(proxy)
	if guard != nil {
		if err := guard(baseURL); err != nil {
			common.ApiError(c, err)
			return
		}
	}
	channel, err := applyProbeRequestOverrides(&model.Channel{
		Type:    constant.ChannelTypeAdvancedCustom,
		BaseURL: &baseURL,
	}, request)
	if err != nil {
		common.ApiError(c, err)
		return
	}
	data := probeUpstreamEndpoints(channel, probeRequestModel(channel, request.Model), guard)
	recordManageAudit(c, "channel.probe_endpoints", map[string]any{
		"mode":      "draft",
		"base_url":  sanitizeProbeAuditBaseURL(baseURL),
		"model":     data.Model,
		"endpoints": probeEndpointStateSummary(data),
	})
	common.ApiSuccess(c, data)
}

// probeEndpointStateSummary reduces a probe result to the per-endpoint verdict
// names for the audit trail (no response bodies, no credentials).
func probeEndpointStateSummary(data probeEndpointsData) map[string]string {
	summary := make(map[string]string, len(data.Endpoints))
	for key, result := range data.Endpoints {
		summary[key] = result.State
	}
	return summary
}

// sanitizeProbeAuditBaseURL keeps scheme, host and path for the audit trail and
// drops userinfo, query and fragment that may carry credentials.
func sanitizeProbeAuditBaseURL(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	parsed.User = nil
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String()
}

// probeEndpointTimeout reads the per-endpoint probe timeout from
// CHANNEL_PROBE_TIMEOUT_SECONDS (default 5s, clamped to 1..30s).
func probeEndpointTimeout() time.Duration {
	seconds := common.GetEnvOrDefault("CHANNEL_PROBE_TIMEOUT_SECONDS", probeDefaultTimeoutSeconds)
	seconds = min(max(seconds, probeMinTimeoutSeconds), probeMaxTimeoutSeconds)
	return time.Duration(seconds) * time.Second
}

// probeDraftSSRFProtection is built once: it carries the standard private and
// reserved IP ranges, no domain or IP filters, and every port allowed so
// self-hosted upstreams on custom ports stay probeable.
var probeDraftSSRFProtection = sync.OnceValue(func() *common.SSRFProtection {
	protection, err := common.NewSSRFProtectionFromFetchSetting(
		false, false, false, nil, nil, []string{"1-65535"}, true,
	)
	if err != nil {
		return nil
	}
	return protection
})

// newProbeDraftGuard blocks draft probes (the base URL and any redirect target)
// from reaching loopback, private, link-local or metadata addresses. Saved
// channels skip the guard: their base URL was stored by a channel writer and is
// already reachable through relay and the channel test endpoint. When the draft
// declares a proxy, domain resolution happens at the proxy, so only literal
// addresses are checked. Set CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK=true to allow
// private network targets (self-hosted upstreams on an intranet).
func newProbeDraftGuard(proxy string) func(string) error {
	if common.GetEnvOrDefaultBool("CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK", false) {
		return nil
	}
	base := probeDraftSSRFProtection()
	if base == nil {
		return func(string) error { return errors.New("probe target validation is unavailable") }
	}
	protection := *base
	if strings.TrimSpace(proxy) != "" {
		protection.ApplyIPFilterForDomain = false
	}
	return func(rawURL string) error {
		if err := protection.ValidateURL(rawURL); err != nil {
			return fmt.Errorf("target URL is not allowed: %v; set CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK=true to allow private network targets", err)
		}
		return nil
	}
}

// applyProbeRequestOverrides returns a copy of channel carrying the form
// values sent with a probe request. Empty base_url/key overrides keep the
// stored value; pointer fields (proxy, header override, primary endpoint) and
// advanced_custom apply as sent. The stored channel is never modified or saved.
func applyProbeRequestOverrides(channel *model.Channel, request probeEndpointsRequest) (*model.Channel, error) {
	probeChannel := *channel
	if request.BaseURL != nil {
		baseURL := strings.TrimRight(strings.TrimSpace(*request.BaseURL), "/")
		if baseURL != "" {
			if err := validateProbeBaseURL(baseURL); err != nil {
				return nil, err
			}
			probeChannel.BaseURL = &baseURL
		}
	}
	if key := firstNonEmptyKeyLine(request.Key); key != "" {
		probeChannel.Key = key
		probeChannel.ChannelInfo.IsMultiKey = false
	}
	if request.Proxy != nil {
		settings := probeChannel.GetSetting()
		settings.Proxy = strings.TrimSpace(*request.Proxy)
		probeChannel.SetSetting(settings)
	}
	if request.HeaderOverride != nil {
		raw := strings.TrimSpace(*request.HeaderOverride)
		probeChannel.HeaderOverride = &raw
	}
	if request.PrimaryEndpoint != nil || request.AdvancedCustom != nil {
		otherSettings, err := probeOtherSettingsWithOverrides(probeChannel.OtherSettings, request.PrimaryEndpoint, request.AdvancedCustom)
		if err != nil {
			return nil, err
		}
		probeChannel.OtherSettings = otherSettings
	}
	return &probeChannel, nil
}

// probeOtherSettingsWithOverrides merges the form's primary endpoint and route
// table into the channel's stored other-settings JSON for the probe copy only.
func probeOtherSettingsWithOverrides(current string, primaryEndpoint *string, advancedCustom *dto.AdvancedCustomConfig) (string, error) {
	settings := dto.ChannelOtherSettings{}
	if strings.TrimSpace(current) != "" {
		if err := common.UnmarshalJsonStr(current, &settings); err != nil {
			return "", errors.New("channel settings are not valid JSON")
		}
	}
	if primaryEndpoint != nil {
		settings.PrimaryEndpoint = strings.TrimSpace(*primaryEndpoint)
	}
	if advancedCustom != nil {
		settings.AdvancedCustom = advancedCustom
	}
	encoded, err := common.Marshal(settings)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func probeRequestModel(channel *model.Channel, requested string) string {
	if modelName := strings.TrimSpace(requested); modelName != "" {
		return modelName
	}
	if channel != nil {
		for _, name := range channel.GetModels() {
			if trimmed := strings.TrimSpace(name); trimmed != "" {
				return trimmed
			}
		}
	}
	return ""
}

func validateProbeBaseURL(baseURL string) error {
	if baseURL == "" {
		return errors.New("base_url is required")
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Host == "" {
		return errors.New("base_url must be an absolute http(s) URL")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return errors.New("base_url must use http or https")
	}
	return nil
}

func firstNonEmptyKeyLine(key string) string {
	for _, line := range strings.Split(key, "\n") {
		if trimmed := strings.TrimSpace(line); trimmed != "" {
			return trimmed
		}
	}
	return ""
}

func probeChannelAPIKey(channel *model.Channel) string {
	if key, _, apiErr := channel.GetNextEnabledKey(); apiErr == nil {
		if trimmed := firstNonEmptyKeyLine(key); trimmed != "" {
			return trimmed
		}
	}
	return firstNonEmptyKeyLine(channel.Key)
}

// probeAdvancedCustomConfig reads the saved channel's route table, including
// the primary-endpoint fallback, so probes authenticate the same way relay
// requests do.
func probeAdvancedCustomConfig(channel *model.Channel) *dto.AdvancedCustomConfig {
	if channel == nil || strings.TrimSpace(channel.OtherSettings) == "" {
		return nil
	}
	settings := &dto.ChannelOtherSettings{}
	if err := common.UnmarshalJsonStr(channel.OtherSettings, settings); err != nil {
		return nil
	}
	if settings.AdvancedCustom == nil {
		return nil
	}
	return settings.AdvancedCustom.WithPrimaryFallback(settings.PrimaryEndpoint)
}

// probeAuthForEndpoint picks the auth template a probe for endpointPath should
// use: the route serving this incoming path first, otherwise the first route
// with an explicit auth (the channel's upstream credential style is shared).
func probeAuthForEndpoint(cfg *dto.AdvancedCustomConfig, modelName string, endpointPath string) *probeRouteAuth {
	if cfg == nil {
		return nil
	}
	if route, ok := cfg.MatchPathForModel(endpointPath, modelName); ok {
		return probeAuthFromRoute(route.Auth)
	}
	if modelName != "" {
		for _, route := range cfg.Routes {
			if route.Auth != nil && route.AcceptsModel(modelName) {
				return probeAuthFromRoute(route.Auth)
			}
		}
	}
	for _, route := range cfg.Routes {
		if route.Auth != nil {
			return probeAuthFromRoute(route.Auth)
		}
	}
	return nil
}

func probeAuthFromRoute(auth *dto.AdvancedCustomRouteAuth) *probeRouteAuth {
	if auth == nil {
		return nil
	}
	return &probeRouteAuth{
		Type:  strings.TrimSpace(auth.Type),
		Name:  strings.TrimSpace(auth.Name),
		Value: auth.Value,
	}
}

// probeUpstreamEndpoints sends one empty request per endpoint concurrently:
// the slowest upstream sets the total latency instead of the sum of three
// timeouts. When any endpoint answers 401/403 the remaining in-flight probes
// are cancelled and every other endpoint is reported as skipped, so the result
// is deterministic regardless of which probe finished first.
func probeUpstreamEndpoints(channel *model.Channel, modelName string, guard func(string) error) probeEndpointsData {
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	apiKey := probeChannelAPIKey(channel)
	cfg := probeAdvancedCustomConfig(channel)
	timeout := probeEndpointTimeout()
	data := probeEndpointsData{
		Model:     modelName,
		Endpoints: make(map[string]probeEndpointResult, len(probeEndpointTargets)),
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	results := make([]probeEndpointResult, len(probeEndpointTargets))
	var wg sync.WaitGroup
	for i, target := range probeEndpointTargets {
		path := probeTargetPath(target.key, target.path, modelName)
		if path == "" {
			results[i] = probeEndpointResult{
				State:      probeStateUnknown,
				Detail:     "model name is required to probe the Gemini endpoint",
				DetailCode: probeDetailModelRequired,
			}
			continue
		}
		auth := probeAuthForEndpoint(cfg, modelName, path)
		wg.Add(1)
		go func(index int, targetKey string, probePath string, routeAuth *probeRouteAuth) {
			defer wg.Done()
			result := probeOneEndpoint(ctx, timeout, channel, baseURL, apiKey, targetKey, probePath, routeAuth, guard)
			results[index] = result
			if result.State == probeStateAuthFailed {
				cancel()
			}
		}(i, target.key, path, auth)
	}
	wg.Wait()

	authFailed := false
	for _, result := range results {
		if result.State == probeStateAuthFailed {
			authFailed = true
			break
		}
	}
	for i, target := range probeEndpointTargets {
		result := results[i]
		if authFailed && result.State != probeStateAuthFailed {
			result = probeEndpointResult{
				State:      probeStateSkipped,
				Detail:     "skipped after authentication failure",
				DetailCode: probeDetailSkippedAuthFailed,
			}
		}
		data.Endpoints[target.key] = result
	}
	return data
}

// probeTargetPath resolves the {model} placeholder for templated probe paths.
// The Gemini generateContent path carries the model in the URL itself, so
// without a model name there is nothing valid to probe.
func probeTargetPath(endpointKey string, pathTemplate string, modelName string) string {
	if !strings.Contains(pathTemplate, "{model}") {
		return pathTemplate
	}
	if strings.TrimSpace(modelName) == "" {
		return ""
	}
	return strings.ReplaceAll(pathTemplate, "{model}", modelName)
}

func probeAuthValue(template string, apiKey string) string {
	return strings.ReplaceAll(template, "{api_key}", apiKey)
}

func probeURLWithQuery(rawURL string, name string, value string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return rawURL
	}
	query := parsed.Query()
	query.Set(name, value)
	parsed.RawQuery = query.Encode()
	return parsed.String()
}

// probeRequestAuth applies the route auth to the probe request the way the
// advanced custom adaptor does: header/query/none, or the default headers when
// the route does not declare one.
func probeRequestAuth(headers http.Header, requestURL string, endpointKey string, apiKey string, auth *probeRouteAuth) string {
	authType := ""
	if auth != nil {
		authType = strings.ToLower(strings.TrimSpace(auth.Type))
	}
	switch authType {
	case dto.AdvancedCustomAuthTypeNone:
	case dto.AdvancedCustomAuthTypeHeader:
		if auth.Name != "" {
			headers.Set(auth.Name, probeAuthValue(auth.Value, apiKey))
		}
	case dto.AdvancedCustomAuthTypeQuery:
		if auth.Name != "" {
			requestURL = probeURLWithQuery(requestURL, auth.Name, probeAuthValue(auth.Value, apiKey))
		}
	default:
		if endpointKey == probeEndpointKeyGemini {
			if apiKey != "" {
				requestURL = probeURLWithQuery(requestURL, "key", apiKey)
			}
		} else {
			if apiKey != "" {
				headers.Set("Authorization", "Bearer "+apiKey)
			}
			if endpointKey == probeEndpointKeyMessages && apiKey != "" {
				headers.Set("x-api-key", apiKey)
			}
		}
	}
	if endpointKey == probeEndpointKeyMessages && headers.Get("anthropic-version") == "" {
		headers.Set("anthropic-version", "2023-06-01")
	}
	return requestURL
}

func probeOneEndpoint(parent context.Context, timeout time.Duration, channel *model.Channel, baseURL string, apiKey string, endpointKey string, path string, auth *probeRouteAuth, guard func(string) error) probeEndpointResult {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()

	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	requestURL := probeRequestAuth(headers, baseURL+path, endpointKey, apiKey, auth)
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, strings.NewReader("{}"))
	if err != nil {
		return probeEndpointResult{State: probeStateUnknown, Detail: "invalid probe request", DetailCode: probeDetailInvalidRequest}
	}
	if err := applyFetchModelsHeaderOverrides(channel, apiKey, headers); err != nil {
		return probeEndpointResult{State: probeStateUnknown, Detail: "invalid header override", DetailCode: probeDetailInvalidHeaderOverride}
	}
	for name, values := range headers {
		for _, value := range values {
			request.Header.Add(name, value)
		}
		if strings.EqualFold(name, "Host") {
			request.Host = headers.Get(name)
		}
	}

	setting := channel.GetSetting()
	client, err := service.GetHttpClientWithProxySettings(setting.Proxy, setting)
	if err != nil {
		return probeEndpointResult{State: probeStateUnknown, Detail: "failed to build HTTP client", DetailCode: probeDetailClientUnavailable}
	}
	// APIDUO:credential-egress:BEGIN
	client = safeProbeHTTPClient(client, baseURL)
	// APIDUO:credential-egress:END
	if guard != nil {
		guarded := *client
		guarded.CheckRedirect = func(req *http.Request, via []*http.Request) error {
			if len(via) >= 5 {
				return errors.New("stopped after 5 redirects")
			}
			return guard(req.URL.String())
		}
		client = &guarded
	}
	response, err := client.Do(request)
	if err != nil {
		if parent.Err() != nil && errors.Is(err, context.Canceled) {
			return probeEndpointResult{State: probeStateSkipped, Detail: "skipped after authentication failure", DetailCode: probeDetailSkippedAuthFailed}
		}
		return probeNetworkFailure(err, apiKey, requestURL)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, probeBodyLimit))
	return classifyProbeResponse(response.StatusCode, response.Header.Get("Content-Type"), body, apiKey)
}

func probeNetworkFailure(err error, apiKey string, requestURL string) probeEndpointResult {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return probeEndpointResult{State: probeStateUnknown, Detail: "probe timed out", DetailCode: probeDetailTimedOut}
	}
	sanitized := sanitizeAdvancedCustomRequestError(err, apiKey, requestURL)
	message := strings.TrimSpace(sanitized.Error())
	if message == "" {
		message = "request failed"
	}
	return probeEndpointResult{
		State:         probeStateUnknown,
		Detail:        truncateProbeRunes("network error: "+message, probeDetailRuneLimit),
		DetailCode:    probeDetailNetworkError,
		DetailSnippet: truncateProbeRunes(message, probeDetailRuneLimit),
	}
}

func classifyProbeResponse(status int, contentType string, body []byte, apiKey string) probeEndpointResult {
	base := fmt.Sprintf("POST {} → %d", status)
	snippet := probeResponseSnippet(body, apiKey)
	withSnippet := func(label string) string {
		if snippet == "" {
			return base + " · " + label
		}
		return base + " · " + label + ": " + snippet
	}

	switch {
	case status >= 200 && status < 300:
		if strings.Contains(strings.ToLower(contentType), "text/html") {
			return probeEndpointResult{
				State:      probeStateMissing,
				StatusCode: status,
				Detail:     base + " · HTML response, not an API endpoint",
				DetailCode: probeDetailHTMLResponse,
			}
		}
		return probeEndpointResult{
			State:         probeStateNative,
			StatusCode:    status,
			Detail:        withSnippet("endpoint responded"),
			DetailCode:    probeDetailEndpointResponded,
			DetailSnippet: snippet,
		}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return probeEndpointResult{
			State:         probeStateAuthFailed,
			StatusCode:    status,
			Detail:        withSnippet("authentication failed"),
			DetailCode:    probeDetailAuthenticationFailed,
			DetailSnippet: snippet,
		}
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented:
		return probeEndpointResult{
			State:         probeStateMissing,
			StatusCode:    status,
			Detail:        withSnippet("not found"),
			DetailCode:    probeDetailNotFound,
			DetailSnippet: snippet,
		}
	case status == http.StatusBadRequest, status == http.StatusRequestEntityTooLarge, status == http.StatusUnprocessableEntity, status == http.StatusTooManyRequests:
		// Some gateways answer a missing path with 400 "Invalid URL" the way
		// OpenAI does; everything else at these statuses means the route
		// exists and only the parameters or the quota failed.
		if status == http.StatusBadRequest && probeMessageMentionsMissingRoute(snippet) {
			return probeEndpointResult{
				State:         probeStateMissing,
				StatusCode:    status,
				Detail:        withSnippet("not found"),
				DetailCode:    probeDetailNotFound,
				DetailSnippet: snippet,
			}
		}
		return probeEndpointResult{
			State:         probeStateNative,
			StatusCode:    status,
			Detail:        withSnippet("endpoint exists"),
			DetailCode:    probeDetailEndpointExists,
			DetailSnippet: snippet,
		}
	default:
		return probeEndpointResult{
			State:         probeStateUnknown,
			StatusCode:    status,
			Detail:        withSnippet("unexpected status"),
			DetailCode:    probeDetailUnexpectedStatus,
			DetailSnippet: snippet,
		}
	}
}

func probeMessageMentionsMissingRoute(snippet string) bool {
	lower := strings.ToLower(snippet)
	for _, marker := range []string{"invalid url", "not found", "no route", "cannot post", "unknown path"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

func probeResponseSnippet(body []byte, apiKey string) string {
	trimmed := strings.TrimSpace(string(body))
	if trimmed == "" {
		return ""
	}
	var envelope struct {
		Error   any    `json:"error"`
		Message string `json:"message"`
	}
	if err := common.UnmarshalJsonStr(trimmed, &envelope); err == nil {
		if text := probeNestedErrorMessage(envelope.Error); text != "" {
			return truncateProbeRunes(redactProbeSecret(text, apiKey), probeDetailRuneLimit)
		}
		if message := strings.TrimSpace(envelope.Message); message != "" {
			return truncateProbeRunes(redactProbeSecret(message, apiKey), probeDetailRuneLimit)
		}
	}
	return truncateProbeRunes(redactProbeSecret(strings.Join(strings.Fields(trimmed), " "), apiKey), probeDetailRuneLimit)
}

// redactProbeSecret removes the channel key from upstream response snippets:
// gateways routinely echo the rejected credential back (e.g. "Incorrect API
// key provided: sk-...") and the snippet is returned to the console.
func redactProbeSecret(text string, secret string) string {
	if text == "" || len(secret) < 4 {
		// Real API keys are far longer than four characters; replacing shorter
		// strings would mangle ordinary words in the upstream message.
		return text
	}
	text = strings.ReplaceAll(text, secret, "[REDACTED]")
	if escaped := url.QueryEscape(secret); escaped != secret {
		text = strings.ReplaceAll(text, escaped, "[REDACTED]")
	}
	if escaped := url.PathEscape(secret); escaped != secret {
		text = strings.ReplaceAll(text, escaped, "[REDACTED]")
	}
	return text
}

func probeNestedErrorMessage(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case map[string]any:
		if message, ok := typed["message"].(string); ok {
			return strings.TrimSpace(message)
		}
		if message, ok := typed["detail"].(string); ok {
			return strings.TrimSpace(message)
		}
	}
	return ""
}

func truncateProbeRunes(text string, limit int) string {
	runes := []rune(text)
	if len(runes) <= limit {
		return text
	}
	return string(runes[:limit]) + "…"
}

// APIDUO:endpoint-probe:END
