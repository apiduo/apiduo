package router

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestPlaygroundContractRoutesRegisteredAndGuarded(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	// Avoid DB calls from UserAuth by testing unauthenticated rejection & route presence first.
	RegisterPlaygroundContractRoutes(r)

	routes := r.Routes()
	paths := map[string]bool{}
	for _, rt := range routes {
		paths[rt.Method+" "+rt.Path] = true
	}
	for _, expected := range []string{
		"POST /pg/contract/sync",
		"POST /pg/contract/async-images",
		"GET /pg/contract/async-images/:task_id",
		"POST /pg/contract/ark-tasks",
		"GET /pg/contract/ark-tasks/:task_id",
		"POST /pg/contract/gemini/:model/:verb",
	} {
		assert.True(t, paths[expected], "missing route %s", expected)
	}

	// Anonymous request must be rejected by UserAuth (401), never reach relay unauthenticated.
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/pg/contract/async-images", strings.NewReader(`{"model":"m","prompt":"x"}`)))
	assert.Equal(t, http.StatusUnauthorized, w.Code)
}

func TestPlaygroundContractSyncPathAllowlist(t *testing.T) {
	assert.True(t, isAllowedContractSyncPath("/v1/images/generations", "POST"))
	assert.True(t, isAllowedContractSyncPath("/v1/chat/completions", "POST"))
	assert.False(t, isAllowedContractSyncPath("/api/user", "POST"))
	assert.False(t, isAllowedContractSyncPath("https://evil.example.com/v1/chat/completions", "POST"))
	assert.False(t, isAllowedContractSyncPath("/v1/images/generations", "GET"))
}

func TestPlaygroundContractPathRewriteMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/pg/contract/sync", playgroundTargetPathRewrite(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"path": c.Request.URL.Path})
	})

	// Disallowed path rejected 400.
	wBad := httptest.NewRecorder()
	reqBad := httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{}`))
	reqBad.Header.Set("X-Apiduo-Contract-Path", "/api/admin")
	r.ServeHTTP(wBad, reqBad)
	assert.Equal(t, http.StatusBadRequest, wBad.Code)

	// Valid globally allowed path that is NOT in the model's operation_contracts must be rejected 400.
	wNotDecl := httptest.NewRecorder()
	reqND := httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{"model":"model-without-image-contract"}`))
	reqND.Header.Set("X-Apiduo-Contract-Path", "/v1/images/generations")
	r.ServeHTTP(wNotDecl, reqND)
	assert.Equal(t, http.StatusBadRequest, wNotDecl.Code)

	// Valid path declared in model's operation_contracts is rewritten to northbound path.
	// Seed minimal DB pricing metadata so modelContractServesPath can verify via contract candidate.
	seedPricingContractForPathTest(t)
	wOK := httptest.NewRecorder()
	reqOK := httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{"model":"pg-contract-test-img"}`))
	reqOK.Header.Set("X-Apiduo-Contract-Path", "/v1/images/generations")
	r.ServeHTTP(wOK, reqOK)
	require.Equal(t, http.StatusOK, wOK.Code)
	var body map[string]string
	require.NoError(t, json.Unmarshal(wOK.Body.Bytes(), &body))
	assert.Equal(t, "/v1/images/generations", body["path"])
}

func TestPlaygroundAsyncImageRewritePreservesTaskAction(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/pg/contract/async-images", playgroundAsyncImagePathRewrite(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{
			"url": c.Request.URL.Path, "action": c.GetString("task_action"),
		})
	})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/pg/contract/async-images", strings.NewReader(`{"model":"m","prompt":"x"}`)))
	require.Equal(t, http.StatusOK, w.Code)
	var m map[string]string
	require.NoError(t, common.Unmarshal(w.Body.Bytes(), &m))
	assert.Equal(t, "/v1/images/generations/async", m["url"])
	assert.NotEmpty(t, m["action"])
}

func seedPricingContractForPathTest(t *testing.T) {
	t.Helper()
	prev := playgroundContractPathLookup
	playgroundContractPathLookup = func(modelName, method, path string) bool {
		return modelName == "pg-contract-test-img" && method == http.MethodPost && path == "/v1/images/generations"
	}
	t.Cleanup(func() { playgroundContractPathLookup = prev })
}

func TestGeminiContractRouteStrictWhitelist(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/pg/contract/gemini/:model/:verb", playgroundGeminiPathRewrite(), func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"path": c.Request.URL.Path, "model": c.Param("model")})
	})

	cases := []struct {
		name       string
		url        string
		body       string
		wantStatus int
	}{
		{"invalid verb rejected", "/pg/contract/gemini/gemini-x:delete/completions", `{}`, http.StatusBadRequest},
		{"path traversal verb rejected", "/pg/contract/gemini/gemini-x/..%2F..%2Fchat", `{}`, http.StatusBadRequest},
		{"non-allowlisted model verb rejected", "/pg/contract/gemini/gemini-x:generateContent", `{}`, http.StatusBadRequest}, // no gemini contract for gemini-x
	}
	for _, tc := range cases {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodPost, tc.url, strings.NewReader(tc.body))
		req.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w, req)
		assert.Contains(t, []int{http.StatusBadRequest, http.StatusNotFound}, w.Code, tc.name+": "+w.Body.String())
	}

	// Valid segment chars allowlist check
	assert.True(t, validGeminiModelSegment("gemini-2.5-pro"))
	assert.False(t, validGeminiModelSegment("gemini/../../admin"))
	assert.False(t, validGeminiModelSegment("gemini:streamGenerateContent"))
	assert.False(t, validGeminiModelSegment("a b"))
}

func TestPlaygroundSyncWhitelistGuardsGeminiAndUnlistedPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/pg/contract/sync", playgroundTargetPathRewrite(), func(c *gin.Context) {
		c.Status(http.StatusOK)
	})

	// Gemini native path via /pg/contract/sync must be rejected (must use dedicated /gemini route).
	wG := httptest.NewRecorder()
	reqG := httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{"model":"m"}`))
	reqG.Header.Set("X-Apiduo-Contract-Path", "/v1beta/models/gemini-x:generateContent")
	r.ServeHTTP(wG, reqG)
	assert.Equal(t, http.StatusBadRequest, wG.Code)
}

func TestPlaygroundContractSessionGroupAndBodyPreservation(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Directly test requestBodyModel and stripGroupFromRequestJSONBody on storage-backed bodies.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{"model":"m1","group":"vip","prompt":"hi"}`))
	c.Request.Header.Set("Content-Type", "application/json")

	assert.Equal(t, "m1", requestBodyModel(c))
	assert.Equal(t, "vip", requestBodyGroup(c))

	// Model must still be readable after peeking body twice (no cursor close/consumption).
	assert.Equal(t, "m1", requestBodyModel(c))

	stripGroupFromRequestJSONBody(c)
	assert.Empty(t, requestBodyGroup(c))
	assert.Equal(t, "m1", requestBodyModel(c))

	// Shared cursor Seek(0) downstream must still see full JSON without "group".
	bs, err := common.GetBodyStorage(c)
	require.NoError(t, err)
	_, _ = bs.Seek(0, io.SeekStart)
	rest := make([]byte, bs.Size())
	n, _ := bs.Read(rest)
	assert.JSONEq(t, `{"model":"m1","prompt":"hi"}`, string(rest[:n]))
}

func TestPlaygroundSyncAllowsModelSelectorNoneToolsContract(t *testing.T) {
	gin.SetMode(gin.TestMode)
	origLookup := playgroundContractPathLookup
	playgroundContractPathLookup = func(modelName, method, path string) bool {
		return modelName == endpoint.ToolsSearchModel && path == "/v1/tools/search" && method == "POST"
	}
	defer func() { playgroundContractPathLookup = origLookup }()

	r := gin.New()
	r.POST("/pg/contract/sync", testBodyStorageCleanup(), playgroundTargetPathRewrite(), func(c *gin.Context) {
		bs, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		raw, _ := bs.Bytes()
		c.JSON(http.StatusOK, gin.H{"path": c.Request.URL.Path, "raw": string(raw)})
	})

	// tools.search contract has model_selector="none": body {"query":"koi"} must be accepted (not model_required).
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{"query":"koi"}`))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Apiduo-Contract-Path", "/v1/tools/search")
	r.ServeHTTP(w, req)
	require.Equal(t, http.StatusOK, w.Code, w.Body.String())
	assert.Contains(t, w.Body.String(), `"path":"/v1/tools/search"`)
	assert.NotContains(t, w.Body.String(), `"model"`, "body model must not be injected for model_selector=none")

	// Even if caller supplies model matching routing model, it is stripped from body before upstream.
	w2 := httptest.NewRecorder()
	req2 := httptest.NewRequest(http.MethodPost, "/pg/contract/sync", strings.NewReader(`{"model":"deepseek-search","query":"koi"}`))
	req2.Header.Set("Content-Type", "application/json")
	req2.Header.Set("X-Apiduo-Contract-Path", "/v1/tools/search")
	r.ServeHTTP(w2, req2)
	require.Equal(t, http.StatusOK, w2.Code)
	assert.NotContains(t, w2.Body.String(), `"model":`, "model field must be stripped from tools body")
}

func testBodyStorageCleanup() gin.HandlerFunc {
	return func(c *gin.Context) {
		defer common.CleanupBodyStorage(c)
		c.Next()
	}
}
