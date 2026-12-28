package controller

import (
	"bytes"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

func callProbeDraft(t *testing.T, body any) (probeResponseEnvelope, string) {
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

func callProbeSaved(t *testing.T, id string, body any) (probeResponseEnvelope, string) {
	t.Helper()
	raw, err := common.Marshal(body)
	require.NoError(t, err)
	recorder := httptest.NewRecorder()
	ctx, _ := gin.CreateTestContext(recorder)
	ctx.Params = gin.Params{{Key: "id", Value: id}}
	ctx.Request = httptest.NewRequest(http.MethodPost, "/api/channel/"+id+"/probe_endpoints", bytes.NewReader(raw))
	ctx.Request.Header.Set("Content-Type", "application/json")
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

func createProbeTestChannel(t *testing.T, name string, key string, baseURL string, routes []dto.AdvancedCustomRoute) *model.Channel {
	t.Helper()
	db := setupModelListControllerTestDB(t)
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
	assert.Contains(t, response.Data.Endpoints[probeEndpointKeyChat].Detail, "POST {} → 400")
	assert.Contains(t, response.Data.Endpoints[probeEndpointKeyChat].Detail, "Model name not specified")
	assert.NotContains(t, raw, "sk-probe-secret")

	recorded := calls()
	require.Len(t, recorded, 3)
	for _, call := range recorded {
		assert.Equal(t, http.MethodPost, call.Method)
		assert.Equal(t, "{}", call.Body)
		assert.Equal(t, "application/json", call.Headers.Get("Content-Type"))
		assert.Equal(t, "Bearer sk-probe-secret", call.Headers.Get("Authorization"))
		if call.Path == "/v1/messages" {
			assert.Equal(t, "sk-probe-secret", call.Headers.Get("x-api-key"))
			assert.Equal(t, "2023-06-01", call.Headers.Get("anthropic-version"))
		} else {
			assert.Empty(t, call.Headers.Get("x-api-key"))
		}
	}
}

func TestProbeDraftChannelEndpointsStopsAfterAuthFailure(t *testing.T) {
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
	assert.Len(t, calls(), 1, "no request is sent after authentication fails")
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
	db := setupModelListControllerTestDB(t)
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

	response, _ := callProbeSaved(t, strconv.Itoa(channel.Id), probeEndpointsRequest{Key: "request-key-must-be-ignored"})
	require.True(t, response.Success, response.Message)
	assert.Equal(t, "stored-model", response.Data.Model)
	assert.Equal(t, probeStateNative, response.Data.Endpoints[probeEndpointKeyChat].State)
	assert.Equal(t, probeStateMissing, response.Data.Endpoints[probeEndpointKeyResponses].State)

	recorded := calls()
	require.NotEmpty(t, recorded)
	assert.Equal(t, "Bearer stored-secret-key", recorded[0].Headers.Get("Authorization"))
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
	require.Len(t, recorded, 3)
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
	require.Len(t, recorded, 3)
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
	require.Len(t, recorded, 3)
	for _, call := range recorded {
		assert.Equal(t, secret, call.Headers.Get("x-custom-key"), call.Path)
		assert.Empty(t, call.Headers.Get("Authorization"), call.Path)
	}
}

func TestProbeRedactsKeyFromResponseSnippet(t *testing.T) {
	const secret = "sk/leak+key"
	server, _ := newProbeTestServer(t, func(w http.ResponseWriter, _ *http.Request, _ string) {
		w.WriteHeader(http.StatusUnauthorized)
		_, _ = w.Write([]byte(fmt.Sprintf(
			`{"error":{"message":"Incorrect API key provided: %s (encoded %s)"}}`,
			secret, url.QueryEscape(secret),
		)))
	})
	response, raw := callProbeDraft(t, probeEndpointsRequest{BaseURL: &server.URL, Key: secret})
	require.True(t, response.Success, response.Message)
	chat := response.Data.Endpoints[probeEndpointKeyChat]
	assert.Equal(t, probeStateAuthFailed, chat.State)
	assert.Contains(t, chat.Detail, "[REDACTED]")
	assert.NotContains(t, chat.Detail, "leak")
	assert.NotContains(t, chat.Detail, url.QueryEscape(secret))
	assert.NotContains(t, raw, "leak", "the leaked key must not reach the console response")
	assert.True(t, strings.Contains(chat.Detail, "Incorrect API key provided"))
}
