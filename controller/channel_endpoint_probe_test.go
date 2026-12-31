package controller

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

type probeTestCall struct {
	Method  string
	Path    string
	Query   url.Values
	Headers http.Header
	Body    string
}

func newProbeTestServer(t *testing.T, handler func(http.ResponseWriter, *http.Request, string)) (*httptest.Server, func() []probeTestCall) {
	t.Helper()
	var (
		mu    sync.Mutex
		calls []probeTestCall
	)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		mu.Lock()
		calls = append(calls, probeTestCall{
			Method:  r.Method,
			Path:    r.URL.Path,
			Query:   r.URL.Query(),
			Headers: r.Header.Clone(),
			Body:    string(body),
		})
		mu.Unlock()
		handler(w, r, r.URL.Path)
	}))
	t.Cleanup(server.Close)
	return server, func() []probeTestCall {
		mu.Lock()
		defer mu.Unlock()
		return append([]probeTestCall(nil), calls...)
	}
}

// probeDraftRaw invokes the draft handler without changing the SSRF settings.
func probeDraftRaw(t *testing.T, body any) (probeResponseEnvelope, string) {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/probe_endpoints", bytes.NewReader(raw))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ProbeDraftChannelEndpoints(ctx)
	var response probeResponseEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response, recorder.Body.String()
}

// callProbeDraft allows loopback targets so httptest upstreams stay probeable.
func callProbeDraft(t *testing.T, body any) (probeResponseEnvelope, string) {
	t.Helper()
	t.Setenv("CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK", "true")
	return probeDraftRaw(t, body)
}

func callProbeSaved(t *testing.T, id string, body any) (probeResponseEnvelope, string) {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: id}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/"+id+"/probe_endpoints", bytes.NewReader(raw))
	ctx.Request.Header.Set("Content-Type", "application/json")
	ctx.Set("role", common.RoleRootUser)
	ProbeChannelEndpoints(ctx)
	var response probeResponseEnvelope
	require.NoError(t, common.Unmarshal(recorder.Body.Bytes(), &response))
	return response, recorder.Body.String()
}

type probeResponseEnvelope struct {
	Success bool               `json:"success"`
	Message string             `json:"message"`
	Data    probeEndpointsData `json:"data"`
}

// setupProbeDB prepares a SQLite database with the tables the probe handlers
// touch, including the audit trail written by recordManageAudit.
func setupProbeDB(t *testing.T) *gorm.DB {
	t.Helper()
	db := setupModelListControllerTestDB(t)
	require.NoError(t, db.AutoMigrate(&model.User{}, &model.AuditLog{}))
	return db
}

func createProbeTestChannel(t *testing.T, name string, key string, baseURL string, routes []dto.AdvancedCustomRoute) *model.Channel {
	t.Helper()
	db := setupProbeDB(t)
	otherSettings := dto.ChannelOtherSettings{
		AdvancedCustom: &dto.AdvancedCustomConfig{Routes: routes},
	}
	encoded, err := common.Marshal(otherSettings)
	require.NoError(t, err)
	channel := &model.Channel{
		Type:          constant.ChannelTypeAdvancedCustom,
		Name:          name,
		Key:           key,
		BaseURL:       &baseURL,
		Models:        "stored-model",
		OtherSettings: string(encoded),
	}
	require.NoError(t, db.Create(channel).Error)
	return channel
}

func TestProbeDraftChannelEndpointsClassifiesUpstreams(t *testing.T) {
	setupProbeDB(t)
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		switch path {
		case "/v1/chat/completions":
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified","type":"new_api_error"}}`))
		case "/v1/responses":
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL (POST /v1/responses)"}}`))
		case "/v1/messages":
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"invalid_request_error","message":"max_tokens is required"}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	})

	response, raw := callProbeDraft(t, probeEndpointsRequest{
		BaseURL: &server.URL,
		Key:     "sk-probe-secret",
		Model:   "deepseek-v4.1-flash-1214",
	})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, "deepseek-v4.1-flash-1214", response.Data.Model)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyResponses].State)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyMessages].State)
	assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyGemini].State)
	assert.Contains(t, response.Data.Endpoints[probeEndpointKeyChat].Detail, "POST {} → 400")
	assert.Contains(t, response.Data.Endpoints[probeEndpointKeyChat].Detail, "Model name not specified")
	assert.Equal(t, probeDetailEndpointExists, response.Data.Endpoints[probeEndpointKeyChat].DetailCode)
	assert.Equal(t, "Model name not specified", response.Data.Endpoints[probeEndpointKeyChat].DetailSnippet)
	assert.Equal(t, probeDetailNotFound, response.Data.Endpoints[probeEndpointKeyResponses].DetailCode)
	assert.Equal(t, probeDetailNotFound, response.Data.Endpoints[probeEndpointKeyGemini].DetailCode)
	assert.NotContains(t, raw, "sk-probe-secret")

	recorded := calls()
	require.Len(t, recorded, 4)
	for _, call := range recorded {
		assert.Equal(t, http.MethodPost, call.Method)
		assert.Equal(t, "{}", call.Body)
		assert.Equal(t, "application/json", call.Headers.Get("Content-Type"))
	}
	byPath := map[string]probeTestCall{}
	for _, call := range recorded {
		byPath[call.Path] = call
	}
	for _, path := range []string{"/v1/chat/completions", "/v1/responses"} {
		assert.Equal(t, "Bearer sk-probe-secret", byPath[path].Headers.Get("Authorization"), path)
		assert.Empty(t, byPath[path].Headers.Get("x-api-key"), path)
	}
	messages := byPath["/v1/messages"]
	assert.Equal(t, "Bearer sk-probe-secret", messages.Headers.Get("Authorization"))
	assert.Equal(t, "sk-probe-secret", messages.Headers.Get("x-api-key"))
	assert.Equal(t, "2023-06-01", messages.Headers.Get("anthropic-version"))
	gemini := byPath["/v1beta/models/deepseek-v4.1-flash-1214:generateContent"]
	assert.Equal(t, "sk-probe-secret", gemini.Query.Get("key"))
	assert.Empty(t, gemini.Headers.Get("Authorization"), "the Gemini default auth is the key query parameter")
	assert.Empty(t, gemini.Headers.Get("x-api-key"))
}

func TestProbeDraftChannelEndpointsStopsAfterAuthFailure(t *testing.T) {
	setupProbeDB(t)
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid token"}}`))
			return
		}
		w.WriteHeader(http.StatusOK)
	})

	response, _ := callProbeDraft(t, probeEndpointsRequest{BaseURL: &server.URL, Key: "bad-key"})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, probeStateAuthFailed, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateSkipped, response.Data.Endpoints[probeEndpointKeyResponses].State)
	assert.Equal(t, probeStateSkipped, response.Data.Endpoints[probeEndpointKeyMessages].State)
	assert.NotEmpty(t, calls())
	assert.LessOrEqual(t, len(calls()), 4, "probes run concurrently; at most the four endpoints are contacted once")
	assert.Equal(t, "skipped after authentication failure", response.Data.Endpoints[probeEndpointKeyResponses].Detail)
}

func TestProbeDraftChannelEndpointsAuthFailureCancelsInFlightProbes(t *testing.T) {
	setupProbeDB(t)
	release := make(chan struct{})
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, r *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusUnauthorized)
			_, _ = w.Write([]byte(`{"error":{"message":"Invalid token"}}`))
			return
		}
		select {
		case <-release:
		case <-r.Context().Done():
		case <-time.After(2 * time.Second):
		}
		w.WriteHeader(http.StatusOK)
	})
	defer close(release)

	started := time.Now()
	response, _ := callProbeDraft(t, probeEndpointsRequest{BaseURL: &server.URL, Key: "bad-key"})
	elapsed := time.Since(started)
	require.True(t, response.Success, response.Message)
	assert.Equal(t, probeStateAuthFailed, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateSkipped, response.Data.Endpoints[probeEndpointKeyResponses].State)
	assert.Equal(t, probeStateSkipped, response.Data.Endpoints[probeEndpointKeyMessages].State)
	assert.Less(t, elapsed, time.Second, "in-flight probes are cancelled once one endpoint reports an auth failure")
	assert.NotEmpty(t, calls())
}

func TestProbeDraftChannelEndpointsRejectsPrivateTargets(t *testing.T) {
	t.Setenv("CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK", "false")
	for _, baseURL := range []string{
		"http://127.0.0.1:8000",
		"http://localhost:8080",
		"http://10.0.0.10/v1",
		"http://192.168.1.2:9000",
		"http://169.254.169.254/latest/meta-data",
		"http://[::1]:8080",
	} {
		response, _ := probeDraftRaw(t, probeEndpointsRequest{BaseURL: &baseURL, Key: "k"})
		assert.False(t, response.Success, baseURL)
		assert.Contains(t, response.Message, "not allowed", baseURL)
		assert.Contains(t, response.Message, "CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK", baseURL)
	}
}

func TestProbeDraftGuardAllowsPublicAndHonorsProxy(t *testing.T) {
	t.Setenv("CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK", "false")
	guard := newProbeDraftGuard("")
	require.NotNil(t, guard)
	assert.NoError(t, guard("http://8.8.8.8:8080/v1/chat/completions"))
	assert.Error(t, guard("http://169.254.169.254/latest/meta-data"))
	assert.Error(t, guard("http://[::1]:8080/v1/messages"))

	proxied := newProbeDraftGuard("http://127.0.0.1:3128")
	require.NotNil(t, proxied)
	assert.Error(t, proxied("http://10.0.0.1/v1/chat/completions"), "literal private targets stay blocked behind a proxy")
	assert.NoError(t, proxied("http://intranet.invalid/v1/chat/completions"), "domains are resolved by the proxy, not locally")

	t.Setenv("CHANNEL_PROBE_ALLOW_PRIVATE_NETWORK", "true")
	assert.Nil(t, newProbeDraftGuard(""))
}

func TestProbeEndpointTimeoutHonorsEnv(t *testing.T) {
	t.Setenv("CHANNEL_PROBE_TIMEOUT_SECONDS", "")
	assert.Equal(t, 5*time.Second, probeEndpointTimeout())
	t.Setenv("CHANNEL_PROBE_TIMEOUT_SECONDS", "9")
	assert.Equal(t, 9*time.Second, probeEndpointTimeout())
	t.Setenv("CHANNEL_PROBE_TIMEOUT_SECONDS", "0")
	assert.Equal(t, time.Second, probeEndpointTimeout())
	t.Setenv("CHANNEL_PROBE_TIMEOUT_SECONDS", "999")
	assert.Equal(t, 30*time.Second, probeEndpointTimeout())
}

func TestProbeDraftChannelEndpointsStatusClassification(t *testing.T) {
	tests := []struct {
		name       string
		status     int
		content    string
		body       string
		wantStates map[string]string
	}{
		{
			name:    "gateway answers missing route with 400 Invalid URL",
			status:  http.StatusBadRequest,
			content: "application/json",
			body:    `{"error":{"message":"Invalid URL (POST /v1/chat/completions)"}}`,
			wantStates: map[string]string{
				probeEndpointKeyChat: probeStateMissing,
			},
		},
		{
			name:    "html fallback page is not an api endpoint",
			status:  http.StatusOK,
			content: "text/html; charset=utf-8",
			body:    "<!doctype html><html></html>",
			wantStates: map[string]string{
				probeEndpointKeyChat: probeStateMissing,
			},
		},
		{
			name:    "json success response counts as existing",
			status:  http.StatusOK,
			content: "application/json",
			body:    `{"ok":true}`,
			wantStates: map[string]string{
				probeEndpointKeyChat: probeStateNative,
			},
		},
		{
			name:    "rate limited endpoint still exists",
			status:  http.StatusTooManyRequests,
			content: "application/json",
			body:    `{"error":{"message":"rate limit"}}`,
			wantStates: map[string]string{
				probeEndpointKeyChat: probeStateNative,
			},
		},
		{
			name:    "server error is inconclusive",
			status:  http.StatusBadGateway,
			content: "text/plain",
			body:    "bad gateway",
			wantStates: map[string]string{
				probeEndpointKeyChat: probeStateUnknown,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupProbeDB(t)
			server, _ := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
				if path == "/v1/chat/completions" {
					w.Header().Set("Content-Type", tc.content)
					w.WriteHeader(tc.status)
					_, _ = w.Write([]byte(tc.body))
					return
				}
				w.WriteHeader(http.StatusNotFound)
				_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
			})
			response, _ := callProbeDraft(t, probeEndpointsRequest{BaseURL: &server.URL, Key: "k"})
			require.True(t, response.Success, response.Message)
			for endpoint, want := range tc.wantStates {
				assert.Equal(t, want, response.Data.Endpoints[endpoint].State, endpoint)
			}
			assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyResponses].State)
		})
	}
}

func TestProbeDraftChannelEndpointsValidatesBaseURL(t *testing.T) {
	for _, baseURL := range []string{"", "ftp://example.com", "/v1", "not a url"} {
		t.Run(baseURL, func(t *testing.T) {
			response, _ := callProbeDraft(t, probeEndpointsRequest{BaseURL: &baseURL, Key: "k"})
			assert.False(t, response.Success)
			assert.NotEmpty(t, response.Message)
		})
	}
}

func TestProbeSavedChannelUsesStoredKeyAndModel(t *testing.T) {
	db := setupProbeDB(t)
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
	})

	baseURL := server.URL
	channel := &model.Channel{
		Type:    constant.ChannelTypeAdvancedCustom,
		Name:    "probe-saved",
		Key:     "stored-secret-key",
		BaseURL: &baseURL,
		Models:  "stored-model",
	}
	require.NoError(t, db.Create(channel).Error)

	response, _ := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, "stored-model", response.Data.Model)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyResponses].State)
	assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyGemini].State)

	recorded := calls()
	require.Len(t, recorded, 4)
	byPath := map[string]probeTestCall{}
	for _, call := range recorded {
		byPath[call.Path] = call
	}
	assert.Equal(t, "Bearer stored-secret-key", byPath["/v1/chat/completions"].Headers.Get("Authorization"))
	gemini := byPath["/v1beta/models/stored-model:generateContent"]
	assert.Equal(t, "stored-secret-key", gemini.Query.Get("key"))
	assert.Empty(t, gemini.Headers.Get("Authorization"))
}

func TestProbeSavedChannelUsesRouteAuth(t *testing.T) {
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
	})
	const secret = "route-auth-secret"
	routes := []dto.AdvancedCustomRoute{
		{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
			Converter:    "none",
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-custom-key", Value: "{api_key}"},
		},
		{
			IncomingPath: "/v1/responses",
			UpstreamPath: "/v1/responses",
			Converter:    "none",
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeQuery, Name: "api-key", Value: "{api_key}"},
		},
		{
			IncomingPath: "/v1/messages",
			UpstreamPath: "/v1/messages",
			Converter:    "none",
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-api-key", Value: "{api_key}"},
		},
	}
	channel := createProbeTestChannel(t, "probe-route-auth", secret, server.URL, routes)

	response, raw := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyResponses].State)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyMessages].State)
	assert.NotContains(t, raw, secret, "the response must not leak the channel key")

	recorded := calls()
	require.Len(t, recorded, 4)
	byPath := map[string]probeTestCall{}
	for _, call := range recorded {
		byPath[call.Path] = call
	}

	chat := byPath["/v1/chat/completions"]
	assert.Equal(t, secret, chat.Headers.Get("x-custom-key"))
	assert.Empty(t, chat.Headers.Get("Authorization"), "route auth replaces the default bearer header")
	assert.Empty(t, chat.Query.Get("api-key"))

	responses := byPath["/v1/responses"]
	assert.Equal(t, secret, responses.Query.Get("api-key"))
	assert.Empty(t, responses.Headers.Get("Authorization"))

	messages := byPath["/v1/messages"]
	assert.Equal(t, secret, messages.Headers.Get("x-api-key"))
	assert.Empty(t, messages.Headers.Get("Authorization"))
	assert.Equal(t, "2023-06-01", messages.Headers.Get("anthropic-version"))

	gemini := byPath["/v1beta/models/stored-model:generateContent"]
	assert.Equal(t, secret, gemini.Headers.Get("x-custom-key"), "no Gemini route: falls back to the explicit route auth")
	assert.Empty(t, gemini.Headers.Get("Authorization"))
	assert.Empty(t, gemini.Query.Get("key"))
}

func TestProbeSavedChannelHonorsRouteWithoutAuth(t *testing.T) {
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
	})
	const secret = "saved-secret"
	routes := []dto.AdvancedCustomRoute{
		{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/api/v3/chat/completions",
			Converter:    "none",
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeNone},
		},
		{
			IncomingPath: "/v1/messages",
			UpstreamPath: "/v1/messages",
			Converter:    "none",
		},
	}
	channel := createProbeTestChannel(t, "probe-route-none-auth", secret, server.URL, routes)

	response, _ := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{})
	require.True(t, response.Success, response.Message)
	recorded := calls()
	require.Len(t, recorded, 4)
	byPath := map[string]probeTestCall{}
	for _, call := range recorded {
		byPath[call.Path] = call
	}

	chat := byPath["/v1/chat/completions"]
	assert.Empty(t, chat.Headers.Get("Authorization"), "auth type none sends no credential")
	assert.Empty(t, chat.Headers.Get("x-api-key"))

	responses := byPath["/v1/responses"]
	assert.Empty(t, responses.Headers.Get("Authorization"), "fallback follows the channel's explicit no-auth route")

	messages := byPath["/v1/messages"]
	assert.Equal(t, "Bearer "+secret, messages.Headers.Get("Authorization"), "a route without auth keeps the default headers")
	assert.Equal(t, secret, messages.Headers.Get("x-api-key"))
	assert.Equal(t, "2023-06-01", messages.Headers.Get("anthropic-version"))

	gemini := byPath["/v1beta/models/stored-model:generateContent"]
	assert.Empty(t, gemini.Headers.Get("Authorization"), "fallback follows the explicit no-auth route")
	assert.Empty(t, gemini.Query.Get("key"))
}

func TestProbeSavedChannelFallsBackToExplicitRouteAuth(t *testing.T) {
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
	})
	const secret = "fallback-secret"
	routes := []dto.AdvancedCustomRoute{
		{
			IncomingPath: "/v1/chat/completions",
			UpstreamPath: "/v1/chat/completions",
			Converter:    "none",
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-custom-key", Value: "{api_key}"},
		},
	}
	channel := createProbeTestChannel(t, "probe-route-fallback-auth", secret, server.URL, routes)

	response, _ := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyResponses].State)

	recorded := calls()
	require.Len(t, recorded, 4)
	for _, call := range recorded {
		assert.Equal(t, secret, call.Headers.Get("x-custom-key"), call.Path)
		assert.Empty(t, call.Headers.Get("Authorization"), call.Path)
	}
}

func TestProbeRedactsKeyFromResponseSnippet(t *testing.T) {
	setupProbeDB(t)
	const secret = "sk/leak+key"
	chatReleased := make(chan struct{})
	server, _ := newProbeTestServer(t, func(w http.ResponseWriter, r *http.Request, path string) {
		// Deterministic ordering without touching production code:
		// non-chat endpoints hold until the chat probe's 401 triggers parent context cancellation.
		// That makes chat ALWAYS produce auth_failed (with redacted detail) and siblings skipped.
		if !strings.Contains(path, "/chat/completions") {
			select {
			case <-r.Context().Done():
				return
			case <-chatReleased:
			}
		}
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"error":{"message":"Incorrect API key provided: %s (encoded %s)"}}`,
			secret, url.QueryEscape(secret),
		)))
	})
	defer close(chatReleased)

	response, raw := callProbeDraft(t, probeEndpointsRequest{BaseURL: &server.URL, Key: secret})
	require.True(t, response.Success, response.Message)
	chat := response.Data.Endpoints[probeEndpointKeyChat]
	require.Equal(t, probeStateAuthFailed, chat.State, "chat endpoint must be the deterministic auth-failed probe")
	assert.Contains(t, chat.Detail, "[REDACTED]")
	assert.Contains(t, chat.DetailSnippet, "[REDACTED]")
	assert.Equal(t, probeDetailAuthenticationFailed, chat.DetailCode)
	assert.Contains(t, chat.Detail, "Incorrect API key provided")
	assert.NotContains(t, chat.Detail, "leak")
	assert.NotContains(t, chat.Detail, url.QueryEscape(secret))
	// Every non-chat endpoint must be skipped after the first 401 and never leak credentials.
	for key, ep := range response.Data.Endpoints {
		if key == probeEndpointKeyChat {
			continue
		}
		assert.Equal(t, probeStateSkipped, ep.State, "non-chat endpoint %s must be skipped after auth failure", key)
		assert.NotContains(t, ep.Detail, "leak")
		assert.NotContains(t, ep.DetailSnippet, "leak")
		assert.NotContains(t, ep.Detail, url.QueryEscape(secret))
	}
	assert.NotContains(t, raw, "leak", "the leaked key must not reach the console response")
}

func decodeAuditParam(t *testing.T, params model.AuditFields, key string, target any) {
	t.Helper()
	value, ok := params[key]
	require.True(t, ok, "missing audit param %q", key)
	raw, ok := value.(json.RawMessage)
	require.True(t, ok, "audit param %q is raw JSON, got %T", key, value)
	require.NoError(t, common.Unmarshal(raw, target), "decode audit param %q", key)
}

func TestProbeDraftChannelEndpointsRecordAudit(t *testing.T) {
	db := setupProbeDB(t)
	server, _ := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
	})

	const secret = "sk-audit-draft-secret"
	response, _ := callProbeDraft(t, probeEndpointsRequest{
		BaseURL: &server.URL,
		Key:     secret,
		Model:   "audit-model",
	})
	require.True(t, response.Success, response.Message)

	var entries []model.AuditLog
	require.NoError(t, db.Where("action = ?", "channel.probe_endpoints").Find(&entries).Error)
	require.Len(t, entries, 1)
	entry := entries[0]
	require.NotNil(t, entry.Other.Op)
	assert.Equal(t, model.AuditCategoryOperation, entry.Category)
	assert.Equal(t, "channel.probe_endpoints", entry.Action)

	var mode, modelName, baseURL string
	decodeAuditParam(t, entry.Other.Op.Params, "mode", &mode)
	decodeAuditParam(t, entry.Other.Op.Params, "model", &modelName)
	decodeAuditParam(t, entry.Other.Op.Params, "base_url", &baseURL)
	assert.Equal(t, "draft", mode)
	assert.Equal(t, "audit-model", modelName)
	assert.Equal(t, server.URL, baseURL)
	var endpoints map[string]string
	decodeAuditParam(t, entry.Other.Op.Params, "endpoints", &endpoints)
	assert.Equal(t, probeStateNative, endpoints[probeEndpointKeyChat])
	assert.Equal(t, probeStateMissing, endpoints[probeEndpointKeyResponses])
	assert.NotContains(t, entry.Content, secret)
	assert.NotContains(t, fmt.Sprint(entry.Other.Op.Params), secret)
}

func TestProbeSavedChannelRecordsAudit(t *testing.T) {
	server, _ := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/messages" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"max_tokens is required"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
	})
	const secret = "sk-audit-saved-secret"
	channel := createProbeTestChannel(t, "probe-audit-saved", secret, server.URL, []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/messages",
		UpstreamPath: "/v1/messages",
		Converter:    "none",
		Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-api-key", Value: "{api_key}"},
	}})

	response, raw := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{})
	require.True(t, response.Success, response.Message)
	assert.NotContains(t, raw, secret)

	var entries []model.AuditLog
	require.NoError(t, model.LOG_DB.Where("action = ?", "channel.probe_endpoints").Find(&entries).Error)
	require.Len(t, entries, 1)
	entry := entries[0]
	require.NotNil(t, entry.Other.Op)
	var mode string
	var channelID int
	decodeAuditParam(t, entry.Other.Op.Params, "mode", &mode)
	decodeAuditParam(t, entry.Other.Op.Params, "channel_id", &channelID)
	assert.Equal(t, "saved", mode)
	assert.Equal(t, channel.Id, channelID)
	var endpoints map[string]string
	decodeAuditParam(t, entry.Other.Op.Params, "endpoints", &endpoints)
	assert.Equal(t, probeStateNative, endpoints[probeEndpointKeyMessages])
	assert.NotContains(t, entry.Content, secret)
	assert.NotContains(t, fmt.Sprint(entry.Other.Op.Params), secret)
}

func TestProbeSavedChannelUsesUnsavedFormOverrides(t *testing.T) {
	storedServer, storedCalls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"stored server"}}`))
	})
	formServer, formCalls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"form server"}}`))
	})
	routes := []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
		Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "Authorization", Value: "Bearer {api_key}"},
	}}
	channel := createProbeTestChannel(t, "probe-form-overrides", "stored-key", storedServer.URL, routes)

	formBaseURL := formServer.URL + "/"
	formPrimary := ""
	formConfig := &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
		Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-form-key", Value: "{api_key}"},
	}}}
	response, raw := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{
		BaseURL:         &formBaseURL,
		Key:             "typed-form-key",
		Model:           "form-model",
		PrimaryEndpoint: &formPrimary,
		AdvancedCustom:  formConfig,
	})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, "form-model", response.Data.Model)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.NotContains(t, raw, "typed-form-key")

	assert.Empty(t, storedCalls(), "the stored base URL must not be contacted when the form overrides it")
	formRecorded := formCalls()
	require.Len(t, formRecorded, 4)
	byPath := map[string]probeTestCall{}
	for _, call := range formRecorded {
		byPath[call.Path] = call
	}
	chat := byPath["/v1/chat/completions"]
	assert.Equal(t, "typed-form-key", chat.Headers.Get("x-form-key"), "form route auth is used for the probe")
	assert.Empty(t, chat.Headers.Get("Authorization"))
	// Endpoints without a matching form route fall back to the form's explicit
	// route auth (the credential style is shared across endpoints).
	messages := byPath["/v1/messages"]
	assert.Equal(t, "typed-form-key", messages.Headers.Get("x-form-key"))
	assert.Empty(t, messages.Headers.Get("Authorization"))
	gemini := byPath["/v1beta/models/form-model:generateContent"]
	assert.Equal(t, "typed-form-key", gemini.Headers.Get("x-form-key"))

	// Probe must never persist form overrides onto the stored channel.
	stored, err := model.GetChannelById(channel.Id, true)
	require.NoError(t, err)
	assert.Equal(t, storedServer.URL, stored.GetBaseURL())
	assert.Equal(t, "stored-key", stored.Key)
	assert.Equal(t, "stored-model", stored.Models)
	assert.NotContains(t, stored.OtherSettings, "x-form-key")
}

func TestProbeSavedChannelEmptyOverridesKeepStoredValues(t *testing.T) {
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
	})
	channel := createProbeTestChannel(t, "probe-empty-overrides", "stored-key", server.URL, []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}})

	empty := "   "
	response, _ := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{BaseURL: &empty, Key: "  "})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, "stored-model", response.Data.Model)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	recorded := calls()
	require.Len(t, recorded, 4)
	for _, call := range recorded {
		if call.Path == "/v1beta/models/stored-model:generateContent" {
			assert.Equal(t, "stored-key", call.Query.Get("key"), call.Path)
			assert.Empty(t, call.Headers.Get("Authorization"), call.Path)
			continue
		}
		assert.Equal(t, "Bearer stored-key", call.Headers.Get("Authorization"), call.Path)
	}
}

func TestProbeSavedChannelRejectsInvalidOverrideBaseURL(t *testing.T) {
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusOK)
	})
	channel := createProbeTestChannel(t, "probe-invalid-override", "stored-key", server.URL, []dto.AdvancedCustomRoute{{
		IncomingPath: "/v1/chat/completions",
		UpstreamPath: "/v1/chat/completions",
		Converter:    "none",
	}})

	bad := "ftp://example.com"
	response, _ := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{BaseURL: &bad})
	assert.False(t, response.Success)
	assert.Contains(t, response.Message, "http")
	assert.Empty(t, calls(), "an invalid override must fail before any request is sent")
}

func TestProbeDraftChannelUsesRouteAuthAndPrimaryEndpointFromForm(t *testing.T) {
	setupProbeDB(t)
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
	})
	primary := "/v1/responses"
	config := &dto.AdvancedCustomConfig{Routes: []dto.AdvancedCustomRoute{
		{
			IncomingPath: "/v1/chat/completions",
			Converter:    "none",
			Auth:         &dto.AdvancedCustomRouteAuth{Type: dto.AdvancedCustomAuthTypeHeader, Name: "x-draft-key", Value: "{api_key}"},
		},
	}}
	response, raw := callProbeDraft(t, probeEndpointsRequest{
		BaseURL:         &server.URL,
		Key:             "draft-key",
		Model:           "draft-model",
		PrimaryEndpoint: &primary,
		AdvancedCustom:  config,
	})
	require.True(t, response.Success, response.Message)
	assert.NotContains(t, raw, "draft-key")
	recorded := calls()
	require.Len(t, recorded, 4)
	byPath := map[string]probeTestCall{}
	for _, call := range recorded {
		byPath[call.Path] = call
	}
	chat := byPath["/v1/chat/completions"]
	assert.Equal(t, "draft-key", chat.Headers.Get("x-draft-key"))
	assert.Empty(t, chat.Headers.Get("Authorization"))
	// Endpoints without a matching route fall back to the channel's explicit
	// route auth (the credential style is shared across endpoints).
	responses := byPath["/v1/responses"]
	assert.Equal(t, "draft-key", responses.Headers.Get("x-draft-key"))
	assert.Empty(t, responses.Headers.Get("Authorization"))
	gemini := byPath["/v1beta/models/draft-model:generateContent"]
	assert.Equal(t, "draft-key", gemini.Headers.Get("x-draft-key"))
	assert.Empty(t, gemini.Headers.Get("Authorization"))
}

func TestProbeGeminiEndpointRequiresModel(t *testing.T) {
	setupProbeDB(t)
	server, calls := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, path string) {
		if path == "/v1/chat/completions" {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Model name not specified"}}`))
			return
		}
		w.WriteHeader(http.StatusNotFound)
		_, _ = w.Write([]byte(`{"error":{"message":"Invalid URL"}}`))
	})
	baseURL := server.URL
	response, _ := callProbeDraft(t, probeEndpointsRequest{BaseURL: &baseURL, Key: "k"})
	require.True(t, response.Success, response.Message)
	gemini := response.Data.Endpoints[probeEndpointKeyGemini]
	assert.Equal(t, probeStateUnknown, gemini.State)
	assert.Equal(t, probeDetailModelRequired, gemini.DetailCode)
	assert.Equal(t, 0, gemini.StatusCode)
	require.Len(t, calls(), 3, "the Gemini probe is skipped without a model name")
	for _, call := range calls() {
		assert.NotContains(t, call.Path, ":generateContent")
	}
}

func TestProbeTargetPathExpandsModelTemplate(t *testing.T) {
	assert.Equal(t, "/v1/chat/completions", probeTargetPath(probeEndpointKeyChat, "/v1/chat/completions", "m"))
	assert.Equal(t, "/v1beta/models/gemini-2.5-flash:generateContent",
		probeTargetPath(probeEndpointKeyGemini, "/v1beta/models/{model}:generateContent", "gemini-2.5-flash"))
	assert.Equal(t, "", probeTargetPath(probeEndpointKeyGemini, "/v1beta/models/{model}:generateContent", "  "))
}

func TestClassifyProbeResponseDetailCodes(t *testing.T) {
	tests := []struct {
		name        string
		status      int
		content     string
		body        string
		wantState   string
		wantCode    string
		wantSnippet string
	}{
		{name: "successful json", status: 200, content: "application/json", body: `{"ok":true}`, wantState: probeStateNative, wantCode: probeDetailEndpointResponded, wantSnippet: `{"ok":true}`},
		{name: "html fallback", status: 200, content: "text/html", body: "<html></html>", wantState: probeStateMissing, wantCode: probeDetailHTMLResponse},
		{name: "missing route 404", status: 404, content: "application/json", body: `{"error":{"message":"Invalid URL"}}`, wantState: probeStateMissing, wantCode: probeDetailNotFound, wantSnippet: "Invalid URL"},
		{name: "param error 400", status: 400, content: "application/json", body: `{"error":{"message":"Model name not specified"}}`, wantState: probeStateNative, wantCode: probeDetailEndpointExists, wantSnippet: "Model name not specified"},
		{name: "auth 401", status: 401, content: "application/json", body: `{"error":{"message":"Invalid token"}}`, wantState: probeStateAuthFailed, wantCode: probeDetailAuthenticationFailed, wantSnippet: "Invalid token"},
		{name: "rate limited", status: 429, content: "application/json", body: `{"error":{"message":"rate limit"}}`, wantState: probeStateNative, wantCode: probeDetailEndpointExists, wantSnippet: "rate limit"},
		{name: "server error", status: 502, content: "text/plain", body: "bad gateway", wantState: probeStateUnknown, wantCode: probeDetailUnexpectedStatus, wantSnippet: "bad gateway"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			result := classifyProbeResponse(tc.status, tc.content, []byte(tc.body), "sk-detail-secret")
			assert.Equal(t, tc.wantState, result.State)
			assert.Equal(t, tc.wantCode, result.DetailCode)
			assert.Equal(t, tc.wantSnippet, result.DetailSnippet)
			assert.NotEmpty(t, result.Detail)
		})
	}
}
