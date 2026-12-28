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
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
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
)

const (
	probeStateNative     = "native"
	probeStateMissing    = "missing"
	probeStateAuthFailed = "auth_failed"
	probeStateUnknown    = "unknown"
	probeStateSkipped    = "skipped"
)

const (
	probeEndpointTimeout = 5 * time.Second
	probeBodyLimit       = 8 << 10
	probeDetailRuneLimit = 120
)

var probeEndpointTargets = []struct {
	key  string
	path string
}{
	{key: probeEndpointKeyChat, path: "/v1/chat/completions"},
	{key: probeEndpointKeyResponses, path: "/v1/responses"},
	{key: probeEndpointKeyMessages, path: "/v1/messages"},
}

type probeEndpointResult struct {
	State      string `json:"state"`
	StatusCode int    `json:"status_code,omitempty"`
	Detail     string `json:"detail,omitempty"`
}

type probeEndpointsData struct {
	Model     string                         `json:"model,omitempty"`
	Endpoints map[string]probeEndpointResult `json:"endpoints"`
}

type probeEndpointsRequest struct {
	BaseURL        *string `json:"base_url"`
	Key            string  `json:"key"`
	Model          string  `json:"model"`
	Proxy          *string `json:"proxy"`
	HeaderOverride *string `json:"header_override"`
}

// ProbeChannelEndpoints probes the three text endpoints of a saved Advanced
// Custom channel with its stored base URL, key and proxy/TLS settings.
func ProbeChannelEndpoints(c *gin.Context) {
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
	data := probeUpstreamEndpoints(channel, probeRequestModel(channel, request.Model))
	common.ApiSuccess(c, data)
}

// ProbeDraftChannelEndpoints probes an unsaved channel form: nothing is read
// from or written to the database.
func ProbeDraftChannelEndpoints(c *gin.Context) {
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
	channel := &model.Channel{
		Type:    constant.ChannelTypeAdvancedCustom,
		Key:     firstNonEmptyKeyLine(request.Key),
		BaseURL: &baseURL,
	}
	if proxy != "" {
		settings := channel.GetSetting()
		settings.Proxy = proxy
		channel.SetSetting(settings)
	}
	if request.HeaderOverride != nil {
		raw := strings.TrimSpace(*request.HeaderOverride)
		channel.HeaderOverride = &raw
	}
	data := probeUpstreamEndpoints(channel, probeRequestModel(channel, request.Model))
	common.ApiSuccess(c, data)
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

func probeUpstreamEndpoints(channel *model.Channel, modelName string) probeEndpointsData {
	baseURL := strings.TrimRight(strings.TrimSpace(channel.GetBaseURL()), "/")
	apiKey := probeChannelAPIKey(channel)
	data := probeEndpointsData{
		Model:     modelName,
		Endpoints: make(map[string]probeEndpointResult, len(probeEndpointTargets)),
	}
	authFailed := false
	for _, target := range probeEndpointTargets {
		if authFailed {
			data.Endpoints[target.key] = probeEndpointResult{
				State:  probeStateSkipped,
				Detail: "skipped after authentication failure",
			}
			continue
		}
		result := probeOneEndpoint(channel, baseURL, apiKey, target.key, target.path)
		data.Endpoints[target.key] = result
		if result.State == probeStateAuthFailed {
			authFailed = true
		}
	}
	return data
}

func probeOneEndpoint(channel *model.Channel, baseURL string, apiKey string, endpointKey string, path string) probeEndpointResult {
	ctx, cancel := context.WithTimeout(context.Background(), probeEndpointTimeout)
	defer cancel()

	requestURL := baseURL + path
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, requestURL, strings.NewReader("{}"))
	if err != nil {
		return probeEndpointResult{State: probeStateUnknown, Detail: "invalid probe request"}
	}
	headers := http.Header{}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "application/json")
	if apiKey != "" {
		headers.Set("Authorization", "Bearer "+apiKey)
	}
	if endpointKey == probeEndpointKeyMessages {
		if apiKey != "" {
			headers.Set("x-api-key", apiKey)
		}
		headers.Set("anthropic-version", "2023-06-01")
	}
	if err := applyFetchModelsHeaderOverrides(channel, apiKey, headers); err != nil {
		return probeEndpointResult{State: probeStateUnknown, Detail: "invalid header override"}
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
		return probeEndpointResult{State: probeStateUnknown, Detail: "failed to build HTTP client"}
	}
	response, err := client.Do(request)
	if err != nil {
		return probeNetworkFailure(err, apiKey, requestURL)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, probeBodyLimit))
	return classifyProbeResponse(response.StatusCode, response.Header.Get("Content-Type"), body)
}

func probeNetworkFailure(err error, apiKey string, requestURL string) probeEndpointResult {
	var netErr net.Error
	if errors.Is(err, context.DeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
		return probeEndpointResult{State: probeStateUnknown, Detail: "probe timed out"}
	}
	sanitized := sanitizeAdvancedCustomRequestError(err, apiKey, requestURL)
	message := strings.TrimSpace(sanitized.Error())
	if message == "" {
		message = "request failed"
	}
	return probeEndpointResult{
		State:  probeStateUnknown,
		Detail: truncateProbeRunes("network error: "+message, probeDetailRuneLimit),
	}
}

func classifyProbeResponse(status int, contentType string, body []byte) probeEndpointResult {
	base := fmt.Sprintf("POST {} → %d", status)
	snippet := probeResponseSnippet(body)
	withSnippet := func(label string) string {
		if snippet == "" {
			return base + " · " + label
		}
		return base + " · " + label + ": " + snippet
	}

	switch {
	case status >= 200 && status < 300:
		if strings.Contains(strings.ToLower(contentType), "text/html") {
			return probeEndpointResult{State: probeStateMissing, StatusCode: status, Detail: base + " · HTML response, not an API endpoint"}
		}
		return probeEndpointResult{State: probeStateNative, StatusCode: status, Detail: withSnippet("endpoint responded")}
	case status == http.StatusUnauthorized || status == http.StatusForbidden:
		return probeEndpointResult{State: probeStateAuthFailed, StatusCode: status, Detail: withSnippet("authentication failed")}
	case status == http.StatusNotFound || status == http.StatusMethodNotAllowed || status == http.StatusNotImplemented:
		return probeEndpointResult{State: probeStateMissing, StatusCode: status, Detail: withSnippet("not found")}
	case status == http.StatusBadRequest, status == http.StatusRequestEntityTooLarge, status == http.StatusUnprocessableEntity, status == http.StatusTooManyRequests:
		// Some gateways answer a missing path with 400 "Invalid URL" the way
		// OpenAI does; everything else at these statuses means the route
		// exists and only the parameters or the quota failed.
		if status == http.StatusBadRequest && probeMessageMentionsMissingRoute(snippet) {
			return probeEndpointResult{State: probeStateMissing, StatusCode: status, Detail: withSnippet("not found")}
		}
		return probeEndpointResult{State: probeStateNative, StatusCode: status, Detail: withSnippet("endpoint exists")}
	default:
		return probeEndpointResult{State: probeStateUnknown, StatusCode: status, Detail: withSnippet("unexpected status")}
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

func probeResponseSnippet(body []byte) string {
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
			return truncateProbeRunes(text, probeDetailRuneLimit)
		}
		if message := strings.TrimSpace(envelope.Message); message != "" {
			return truncateProbeRunes(message, probeDetailRuneLimit)
		}
	}
	return truncateProbeRunes(strings.Join(strings.Fields(trimmed), " "), probeDetailRuneLimit)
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
