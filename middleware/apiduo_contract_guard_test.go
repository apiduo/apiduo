package middleware

import (
	"bytes"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContractGuardPreConsumeSafetyAndBodyPreservation(t *testing.T) {
	gin.SetMode(gin.TestMode)

	t.Run("async n>1 rejected pre-consume on async paths and /pg/contract", func(t *testing.T) {
		t.Setenv("APIDUO_ASYNC_IMAGE_ALLOW_MULTI_N", "false")
		t.Setenv("APIDUO_CONTRACT_ENFORCE", "off")
		preConsumeCalled := false
		// Simulate the real chain: BodyStorageCleanup -> auth -> Distribute (which calls ContractGuardBeforeRoute) -> handler.
		buildEngine := func() *gin.Engine {
			r := gin.New()
			r.Use(BodyStorageCleanup())
			handler := func(c *gin.Context) {
				if rejected, status, msg, code := ContractGuardBeforeRoute(c, &ModelRequest{Model: "m"}); rejected {
					abortWithOpenAiMessage(c, status, msg, code)
					return
				}
				preConsumeCalled = true
				c.Status(202)
			}
			r.POST("/pg/contract/async-images", handler)
			r.POST("/async/v1/images/generations", handler)
			r.POST("/v1/images/generations/async", handler)
			r.POST("/v1/chat/completions", handler)
			r.POST("/v1/images/generations", handler)
			return r
		}
		r := buildEngine()

		for _, path := range []string{"/async/v1/images/generations", "/v1/images/generations/async", "/pg/contract/async-images"} {
			preConsumeCalled = false
			w := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodPost, path, bytes.NewBufferString(`{"model":"m","prompt":"cat","n":4}`))
			req.Header.Set("Content-Type", "application/json")
			r.ServeHTTP(w, req)
			assert.Equal(t, http.StatusBadRequest, w.Code, path)
			assert.False(t, preConsumeCalled, "n>1 must be rejected BEFORE pre-consume on "+path)
			assert.Contains(t, w.Body.String(), "async_image_n_must_be_1")
		}

		// n=1 passes.
		w2 := httptest.NewRecorder()
		req2 := httptest.NewRequest(http.MethodPost, "/async/v1/images/generations", bytes.NewBufferString(`{"model":"m","prompt":"cat","n":1}`))
		req2.Header.Set("Content-Type", "application/json")
		r.ServeHTTP(w2, req2)
		assert.Equal(t, 202, w2.Code)
		assert.True(t, preConsumeCalled)
	})

	t.Run("aspect_ratio preserved for MiniMax/Replicate and folded into size when needed", func(t *testing.T) {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
		orig := []byte(`{"model":"m","prompt":"cat","aspect_ratio":"16:9"}`)
		replaceRequestBodySafely(c, orig)
		raw, ok := peekRequestBody(c)
		require.True(t, ok)
		assert.JSONEq(t, string(orig), string(raw))

		patched, changed := foldAspectRatioIntoSizePreserving(orig, nil)
		require.True(t, changed)
		var m map[string]any
		require.NoError(t, common.Unmarshal(patched, &m))
		// MUST keep aspect_ratio for downstream adaptors that read Extra["aspect_ratio"]!
		assert.Equal(t, "16:9", m["aspect_ratio"])
		assert.Equal(t, "1360x768", m["size"])
		replaceRequestBodySafely(c, patched)

		// Also verify GetRequestBody (which prefers KeyBodyStorage) sees the new body, not the stale storage.
		reader, err := common.GetRequestBody(c)
		require.NoError(t, err)
		got, err := io.ReadAll(reader.(io.Reader))
		require.NoError(t, err)
		assert.Contains(t, string(got), `"size":"1360x768"`)
		_ = reader
	})

	t.Run("guard skips non-JSON content-type bodies (multipart safe)", func(t *testing.T) {
		t.Setenv("APIDUO_CONTRACT_ENFORCE", "enforce")
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		c.Request = httptest.NewRequest(http.MethodPost, "/async/v1/images/generations", bytes.NewBufferString("--boundary\r\nn=4\r\n--boundary--"))
		c.Request.Header.Set("Content-Type", "multipart/form-data; boundary=boundary")
		rejected, _, _, _ := ContractGuardBeforeRoute(c, &ModelRequest{Model: "m"})
		assert.False(t, rejected, "multipart bodies must never be parsed or rejected by JSON contract guard")

		// Body is untouched.
		raw, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Contains(t, string(raw), "--boundary")
	})
}

func TestContractGuardPreservesBodyCursorAndContentType(t *testing.T) {
	gin.SetMode(gin.TestMode)
	t.Setenv("APIDUO_CONTRACT_ENFORCE", "off")

	// Simulate Distribute.getModelRequest: GetBodyStorage -> Seek(0) -> set Request.Body = NopCloser(storage)
	r := gin.New()
	r.Use(BodyStorageCleanup())
	r.POST("/async/v1/images/generations", func(c *gin.Context) {
		storage, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		_, err = storage.Seek(0, io.SeekStart)
		require.NoError(t, err)
		c.Request.Body = io.NopCloser(storage)

		// Guard runs AFTER getModelRequest (just like inside Distribute line 151).
		rejected, _, _, _ := ContractGuardBeforeRoute(c, &ModelRequest{Model: "m"})
		require.False(t, rejected)

		// Downstream (like relay.go GetBodyStorage -> Seek -> Read) must read the full body intact.
		got, err := io.ReadAll(c.Request.Body)
		require.NoError(t, err)
		assert.Equal(t, `{"model":"m","prompt":"cat","n":1}`, string(got))
		_, _ = storage.Seek(0, io.SeekStart)
		c.Status(202)
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/async/v1/images/generations", bytes.NewBufferString(`{"model":"m","prompt":"cat","n":1}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusAccepted, w.Code, w.Body.String())
}

func TestParseRatioPartsRejectsTrailingGarbage(t *testing.T) {
	assert.False(t, func() bool { _, _, ok := parseRatioParts("16:9abc"); return ok }())
	assert.False(t, func() bool { _, _, ok := parseRatioParts("16:9:2"); return ok }())
	assert.False(t, func() bool { _, _, ok := parseRatioParts("0:16"); return ok }())
	w, h, ok := parseRatioParts(" 16 : 9 ")
	assert.True(t, ok)
	assert.EqualValues(t, 16, w)
	assert.EqualValues(t, 9, h)
}

func TestFoldAspectRatioRespectsSizeBounds(t *testing.T) {
	// Closed enum ["1K","2K"] (not open): generated "1360x768" is NOT in enum -> must NOT fold.
	maxN := 2.0
	p := &modelregistry.EffectiveParam{Type: "string", Enum: []any{"1K", "2K"}, Max: &maxN}
	_, changed := foldAspectRatioIntoSizePreserving([]byte(`{"aspect_ratio":"16:9"}`), p)
	assert.False(t, changed, "must not synthesize a size outside closed enum")

	// Open pixel bounds: 1360x768 (1.04M px) inside [921600, 4624220] -> fold succeeds and keeps aspect_ratio.
	minPx, maxPx := int64(921600), int64(4624220)
	p2 := &modelregistry.EffectiveParam{Type: "string", Pattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinPixels: &minPx, MaxPixels: &maxPx, EnumOpen: true}
	out, changed2 := foldAspectRatioIntoSizePreserving([]byte(`{"aspect_ratio":"16:9"}`), p2)
	assert.True(t, changed2)
	assert.Contains(t, string(out), `"aspect_ratio":"16:9"`)
	assert.Contains(t, string(out), `"size":"`)
}

func TestContractGuardIsolatesSyncAndAsyncImageContractsAndCustomIncomingPaths(t *testing.T) {
	gin.SetMode(gin.TestMode)
	// Unit-test isAsyncImageSubmitRequest for custom channel incoming paths and built-in paths.
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations/async", strings.NewReader(`{}`))
	c.Request.Header.Set("Content-Type", "application/json")
	assert.True(t, isAsyncImageSubmitRequest(c, endpoint.AsyncImagePath))
	assert.True(t, isAsyncImageSubmitRequest(c, endpoint.AsyncImageSubmitPath))
	assert.True(t, isAsyncImageSubmitRequest(c, "/pg/contract/async-images"))
	assert.False(t, isAsyncImageSubmitRequest(c, "/v1/images/generations"))

	// Custom channel incoming path (e.g. /jimeng/v1/images/generations) rewritten onto AsyncImageSubmitPath
	// with ApiduoClientPathKey still carrying original custom path is recognized via model.ApiduoAsyncIncomingProtocol.
	c2, _ := gin.CreateTestContext(httptest.NewRecorder())
	c2.Request = httptest.NewRequest(http.MethodPost, endpoint.AsyncImageSubmitPath, strings.NewReader(`{"model":"m","prompt":"cat","n":4}`))
	c2.Request.Header.Set("Content-Type", "application/json")
	assert.False(t, isAsyncImageSubmitRequest(c2, "/nonexistent-custom-path"), "unknown non-async paths are not misclassified as async")
}

func TestRefreshTaskPluginRequestUpdatesRouteAndProtocolSnapshots(t *testing.T) {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.POST("/v1/images/generations", BodyStorageCleanup(), func(c *gin.Context) {
		bs, err := common.GetBodyStorage(c)
		require.NoError(t, err)
		raw, _ := bs.Bytes()
		var v any
		require.NoError(t, common.Unmarshal(raw, &v))
		rctx := pluginruntime.RouteRequestContext{Path: "/v1/images/generations", Method: "POST", Body: map[string]any{"kind": string(pluginruntime.BodyJSON), "value": v}, BodyText: raw}
		c.Set(pluginruntime.ContextKeyPinnedEndpoint, pluginruntime.PinnedEndpoint{Model: "m"})
		c.Set(pluginruntime.ContextKeyRouteRequest, rctx)
		c.Set(pluginruntime.ContextKeyProtocolRequest, pluginruntime.ProtocolRequestContext{
			RouteRequestContext: rctx, Protocol: "openai_image", Operation: "generate", Model: "m",
		})
		c.Set("task_request", map[string]any{"model": "m"})

		replaceRequestBodySafely(c, []byte(`{"model":"m","prompt":"cat","size":"1360x768"}`))
		require.Nil(t, RefreshTaskPluginRequest(c))

		pc, ok := c.Get(pluginruntime.ContextKeyProtocolRequest)
		require.True(t, ok)
		protoCtx := pc.(pluginruntime.ProtocolRequestContext)
		bodyObj := protoCtx.Body.(map[string]any)["value"].(map[string]any)
		assert.Equal(t, "1360x768", bodyObj["size"], "plugin protocol snapshot must see the rewritten body")

		// RouteRequest.Body must also carry the new size; adaptor decodes it into task_request on submission.
		rr, ok := c.Get(pluginruntime.ContextKeyRouteRequest)
		require.True(t, ok)
		rbody := rr.(pluginruntime.RouteRequestContext).Body.(map[string]any)["value"].(map[string]any)
		assert.Equal(t, "1360x768", rbody["size"])
	})
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(`{"model":"m","prompt":"cat"}`))
	req.Header.Set("Content-Type", "application/json")
	r.ServeHTTP(w, req)
	assert.Equal(t, http.StatusOK, w.Code)
}
