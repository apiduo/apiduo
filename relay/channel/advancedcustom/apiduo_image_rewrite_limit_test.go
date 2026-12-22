package advancedcustom

import (
	"bytes"
	"context"
	"io"
	"mime"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	hostcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func hardenedImageInfo(remapped, hardening bool) *common.RelayInfo {
	return &common.RelayInfo{
		OriginModelName: "banana",
		ChannelMeta: &common.ChannelMeta{
			ChannelId:         1,
			IsModelMapped:     remapped,
			UpstreamModelName: "google/gemini-nano-banana-2.1",
			ChannelOtherSettings: dto.ChannelOtherSettings{
				RemapHardening: hardening,
				ImageProtocol: &dto.ImageProtocolConfig{
					Enabled:  true,
					Upstream: dto.ImageUpstreamOpenAI,
				},
			},
		},
	}
}

func imageGinContext(path string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	return c, recorder
}

func TestCheckImageResponseSizeOnlyForHardenedRemappedRequests(t *testing.T) {
	c, _ := imageGinContext("/v1/chat/completions")

	cases := []struct {
		name       string
		size       int
		info       *common.RelayInfo
		wantReject bool
	}{
		{name: "over limit on hardened remapped request", size: imageRewriteLimit + 1, info: hardenedImageInfo(true, true), wantReject: true},
		{name: "at limit", size: imageRewriteLimit, info: hardenedImageInfo(true, true), wantReject: false},
		{name: "hardening off", size: imageRewriteLimit + 1, info: hardenedImageInfo(true, false), wantReject: false},
		{name: "mapping missed", size: imageRewriteLimit + 1, info: hardenedImageInfo(false, true), wantReject: false},
		{name: "no relay info", size: imageRewriteLimit + 1, info: nil, wantReject: false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			apiErr := checkImageResponseSize(c, tc.info, tc.size)
			if !tc.wantReject {
				if apiErr != nil {
					t.Fatalf("unexpected rejection: %v", apiErr)
				}
				return
			}
			if apiErr == nil {
				t.Fatal("oversized hardened render must be rejected")
			}
			if apiErr.StatusCode != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502", apiErr.StatusCode)
			}
			if apiErr.GetErrorCode() != types.ErrorCodeResponseTooLarge {
				t.Fatalf("code = %s, want %s", apiErr.GetErrorCode(), types.ErrorCodeResponseTooLarge)
			}
			if !types.IsSkipRetryError(apiErr) {
				t.Fatal("oversized render must not be retried on another channel")
			}
			if got := service.RelayErrorSource(apiErr); got != "local" {
				t.Fatalf("error source = %s, want local", got)
			}
			// The client identity stays the one the hardening writer used to
			// emit after settlement, including the catalog message.
			apiErr.SetClientFacing("req_size")
			got := apiErr.ToOpenAIError()
			if got.Code != types.ClientCodeResponseTooLarge {
				t.Fatalf("client code = %v, want %s", got.Code, types.ClientCodeResponseTooLarge)
			}
			if got.Type != "server_error" {
				t.Fatalf("client type = %v, want server_error", got.Type)
			}
			if strings.Contains(got.Message, "byte") {
				t.Fatalf("internal size detail leaked to client: %s", got.Message)
			}
		})
	}
}

// The image protocol may render a larger body than it read: an upstream URL is
// downloaded and base64-encoded (4/3 expansion) before the envelope is built.
// The threshold is chosen between the URL-only reply and the expanded reply, so
// the rejection can only come from the expansion. It must happen before
// anything is written or the handler can settle billing.
func TestFinishImageResponsesRejectOversizedRenderBeforeWrite(t *testing.T) {
	previousLimit := imageRewriteLimit
	previousFetch := artifactFetchBytes
	t.Cleanup(func() {
		imageRewriteLimit = previousLimit
		artifactFetchBytes = previousFetch
	})

	const upstreamBody = `{"created":1,"data":[{"url":"https://cdn.example.com/a.png"}]}`
	finish := map[string]func(c *gin.Context, info *common.RelayInfo) (any, *types.NewAPIError){
		"images": func(c *gin.Context, info *common.RelayInfo) (any, *types.NewAPIError) {
			return finishImageNativeResponse(c, &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(upstreamBody)),
			}, info, &Adaptor{})
		},
		"chat": func(c *gin.Context, info *common.RelayInfo) (any, *types.NewAPIError) {
			return finishImageChatResponse(c, &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(upstreamBody)),
			}, info, "banana", 1, false, false, "")
		},
		"responses": func(c *gin.Context, info *common.RelayInfo) (any, *types.NewAPIError) {
			return finishImageResponsesResponse(c, &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(upstreamBody)),
			}, info, &Adaptor{})
		},
		"gemini": func(c *gin.Context, info *common.RelayInfo) (any, *types.NewAPIError) {
			return finishImageGeminiResponse(c, &http.Response{
				StatusCode: http.StatusOK,
				Body:       io.NopCloser(strings.NewReader(upstreamBody)),
			}, info, &Adaptor{})
		},
	}

	for name, run := range finish {
		t.Run(name, func(t *testing.T) {
			// 1) Tiny upstream image: the reply stays small. The Gemini entry
			// refuses to emit a URL carrier ("no inline image to return"), so
			// every entry starts from a successful inline download.
			artifactFetchBytes = func(context.Context, string) ([]byte, string, error) {
				return bytes.Repeat([]byte("x"), 12), "image/png", nil
			}
			compactCtx, compactRec := imageGinContext("/v1/images/generations")
			compactUsage, compactErr := run(compactCtx, hardenedImageInfo(true, false))
			if compactErr != nil || compactUsage == nil {
				t.Fatalf("compact baseline failed: usage=%v err=%v", compactUsage, compactErr)
			}
			compactLen := compactRec.Body.Len()

			// 2) A 300-byte image becomes 400 base64 characters (hardening
			// off): measure the expanded reply and place the limit between the
			// two sizes, so only the expansion can trip it.
			fetchCalls := 0
			artifactFetchBytes = func(context.Context, string) ([]byte, string, error) {
				fetchCalls++
				return bytes.Repeat([]byte("x"), 300), "image/png", nil
			}
			expandedCtx, expandedRec := imageGinContext("/v1/images/generations")
			expandedUsage, expandedErr := run(expandedCtx, hardenedImageInfo(true, false))
			if expandedErr != nil || expandedUsage == nil {
				t.Fatalf("expanded baseline failed: usage=%v err=%v", expandedUsage, expandedErr)
			}
			expandedLen := expandedRec.Body.Len()
			if expandedLen <= compactLen+200 {
				t.Fatalf("base64 expansion did not grow the reply: compact=%d expanded=%d", compactLen, expandedLen)
			}
			imageRewriteLimit = compactLen + (expandedLen-compactLen)/2

			// 3) Hardening on: the expanded reply is rejected before any write.
			fetchCalls = 0
			c, recorder := imageGinContext("/v1/images/generations")
			info := hardenedImageInfo(true, true)
			usage, apiErr := run(c, info)

			if apiErr == nil {
				t.Fatal("expanded reply over the lowered limit must be rejected")
			}
			if usage != nil {
				t.Fatalf("usage returned with error: %#v", usage)
			}
			if apiErr.StatusCode != http.StatusBadGateway || apiErr.GetErrorCode() != types.ErrorCodeResponseTooLarge {
				t.Fatalf("error = status %d code %s", apiErr.StatusCode, apiErr.GetErrorCode())
			}
			if !types.IsSkipRetryError(apiErr) {
				t.Fatal("oversized render must not be retried")
			}
			if recorder.Body.Len() != 0 {
				t.Fatalf("partial or oversized body reached the client: %d bytes", recorder.Body.Len())
			}
			if recorder.Header().Get("Content-Type") != "" {
				t.Fatalf("headers written before rejection: %q", recorder.Header().Get("Content-Type"))
			}
			if info.ImageRequestCount != 0 {
				t.Fatalf("image request marked for billing: %d", info.ImageRequestCount)
			}
			if fetchCalls == 0 {
				t.Fatal("URL carrier was never converted to base64; expansion path not exercised")
			}
		})
	}
}

// Same render passes when the channel does not rewrite the response: the
// buffer ceiling only exists for remap_hardening.
func TestFinishImageResponseSkipsLimitWhenHardeningOff(t *testing.T) {
	previousLimit := imageRewriteLimit
	previousFetch := artifactFetchBytes
	t.Cleanup(func() {
		imageRewriteLimit = previousLimit
		artifactFetchBytes = previousFetch
	})
	imageRewriteLimit = 128
	artifactFetchBytes = func(context.Context, string) ([]byte, string, error) {
		return []byte(strings.Repeat("x", 96)), "image/png", nil
	}

	const upstreamBody = `{"created":1,"data":[{"url":"https://cdn.example.com/a.png"}]}`
	c, recorder := imageGinContext("/v1/chat/completions")
	usage, apiErr := finishImageChatResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}, hardenedImageInfo(true, false), "banana", 1, false, false, "")

	if apiErr != nil {
		t.Fatalf("hardening-off channel must not be limited: %v", apiErr)
	}
	if usage == nil {
		t.Fatal("successful render returned no usage")
	}
	if recorder.Body.Len() <= imageRewriteLimit {
		t.Fatalf("rendered body = %d bytes, expected over the reduced limit", recorder.Body.Len())
	}
}

// SSE replies are streamed line by line by the hardening writer and never fill
// its whole-body buffer; the 64 MiB ceiling must not reject them. The JSON
// array carrier of :streamGenerateContent is a whole body and stays guarded.
func TestFinishImageSSECarriersSkipRewriteCeiling(t *testing.T) {
	previousLimit := imageRewriteLimit
	previousFetch := artifactFetchBytes
	t.Cleanup(func() {
		imageRewriteLimit = previousLimit
		artifactFetchBytes = previousFetch
	})
	imageRewriteLimit = 32
	artifactFetchBytes = func(context.Context, string) ([]byte, string, error) {
		return []byte(strings.Repeat("x", 96)), "image/png", nil
	}
	const upstreamBody = `{"created":1,"data":[{"url":"https://cdn.example.com/a.png"}]}`

	t.Run("chat sse", func(t *testing.T) {
		c, recorder := imageGinContext("/v1/chat/completions")
		usage, apiErr := finishImageChatResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(upstreamBody)),
		}, hardenedImageInfo(true, true), "banana", 1, true, false, "")
		if apiErr != nil {
			t.Fatalf("chat SSE must not be held to the buffer ceiling: %v", apiErr)
		}
		if usage == nil {
			t.Fatal("missing usage")
		}
		body := recorder.Body.String()
		if !strings.HasPrefix(body, "data: ") || !strings.Contains(body, "data: [DONE]") {
			t.Fatalf("chat SSE body = %q", body)
		}
	})

	t.Run("gemini sse", func(t *testing.T) {
		c, recorder := imageGinContext("/v1beta/models/banana:streamGenerateContent?alt=sse")
		usage, apiErr := finishImageGeminiResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(upstreamBody)),
		}, hardenedImageInfo(true, true), &Adaptor{})
		if apiErr != nil {
			t.Fatalf("alt=sse must not be held to the buffer ceiling: %v", apiErr)
		}
		if usage == nil {
			t.Fatal("missing usage")
		}
		if got := recorder.Body.String(); !strings.HasPrefix(got, "data: ") {
			t.Fatalf("gemini SSE body missing data frame: %q", got)
		}
	})

	t.Run("gemini json array remains guarded", func(t *testing.T) {
		c, recorder := imageGinContext("/v1beta/models/banana:streamGenerateContent")
		usage, apiErr := finishImageGeminiResponse(c, &http.Response{
			StatusCode: http.StatusOK,
			Body:       io.NopCloser(strings.NewReader(upstreamBody)),
		}, hardenedImageInfo(true, true), &Adaptor{})
		if apiErr == nil || usage != nil {
			t.Fatalf("oversized JSON array must be rejected: usage=%v err=%v", usage, apiErr)
		}
		if recorder.Body.Len() != 0 {
			t.Fatalf("body written before rejection: %d bytes", recorder.Body.Len())
		}
	})
}

// A reply plugin rewriting the body after the handler's pre-write size check
// can push the hardening writer over its buffer. The handler must consume that
// overflow right after writing and return a local error before usage, instead
// of letting Finalize emit a 502 after settlement. The real writer-chain
// walk is covered in relay/helper; here the overflow report is injected.
func TestFinishImageChatRejectsResponseGrownAfterSizeCheck(t *testing.T) {
	previousLimit := imageRewriteLimit
	previousFetch := artifactFetchBytes
	previousConsume := consumeHardeningOverflow
	t.Cleanup(func() {
		imageRewriteLimit = previousLimit
		artifactFetchBytes = previousFetch
		consumeHardeningOverflow = previousConsume
	})
	artifactFetchBytes = func(context.Context, string) ([]byte, string, error) {
		return []byte(strings.Repeat("x", 96)), "image/png", nil
	}
	const upstreamBody = `{"created":1,"data":[{"url":"https://cdn.example.com/a.png"}]}`

	// Measure the rendered reply without hardening, then let the pre-write
	// check pass exactly at that size.
	baseCtx, baseRec := imageGinContext("/v1/chat/completions")
	if usage, apiErr := finishImageChatResponse(baseCtx, &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}, hardenedImageInfo(true, false), "banana", 1, false, false, ""); apiErr != nil || usage == nil {
		t.Fatalf("baseline: usage=%v err=%v", usage, apiErr)
	}
	imageRewriteLimit = baseRec.Body.Len()

	consumeCalls := 0
	consumeHardeningOverflow = func(c *gin.Context) bool {
		consumeCalls++
		return true // the downstream rewriter pushed the writer over its buffer
	}
	c, _ := imageGinContext("/v1/chat/completions")
	info := hardenedImageInfo(true, true)

	usage, apiErr := finishImageChatResponse(c, &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(strings.NewReader(upstreamBody)),
	}, info, "banana", 1, false, false, "")

	if apiErr == nil {
		t.Fatal("reply grown past the buffer after the size check must be rejected")
	}
	if usage != nil {
		t.Fatalf("usage returned with error: %#v", usage)
	}
	if apiErr.GetErrorCode() != types.ErrorCodeResponseTooLarge || !types.IsSkipRetryError(apiErr) {
		t.Fatalf("error = code %s skipRetry=%v", apiErr.GetErrorCode(), types.IsSkipRetryError(apiErr))
	}
	if got := service.RelayErrorSource(apiErr); got != "local" {
		t.Fatalf("error source = %s, want local", got)
	}
	if info.ImageRequestCount != 0 {
		t.Fatalf("image request marked for billing: %d", info.ImageRequestCount)
	}
	if consumeCalls != 1 {
		t.Fatalf("overflow consumed %d times, want 1", consumeCalls)
	}
}

func TestGeminiDownstreamResponseSizeMatchesWrittenBytes(t *testing.T) {
	body := []byte(`{"candidates":[]}`)

	c, _ := imageGinContext("/v1beta/models/banana:generateContent")
	if got, want := geminiDownstreamResponseSize(c, len(body)), len(body); got != want {
		t.Fatalf("non-stream accounted %d bytes, want %d", got, want)
	}

	for _, path := range []string{
		"/v1beta/models/banana:generateContent?alt=sse",
		"/v1beta/models/banana:streamGenerateContent",
		"/v1beta/models/banana:streamGenerateContent?alt=sse",
	} {
		c, recorder := imageGinContext(path)
		want := geminiDownstreamResponseSize(c, len(body))
		writeGeminiStreamResponse(c, body)
		if got := recorder.Body.Len(); got != want {
			t.Fatalf("%s: accounted %d bytes, writer emitted %d", path, want, got)
		}
	}
}

// :streamGenerateContent without alt=sse answers a JSON array, not SSE. The
// SSE keep-alive ping must be off for that carrier: its headers and ': PING'
// frame would turn the reply into text/event-stream and the hardening writer
// would hold the newline-less array in its SSE carry buffer.
func TestPrepareImageProtocolDisablesPingForGeminiJSONArray(t *testing.T) {
	for _, tc := range []struct {
		path            string
		wantDisablePing bool
	}{
		{path: "/v1beta/models/banana:streamGenerateContent", wantDisablePing: true},
		{path: "/v1beta/models/banana:streamGenerateContent?alt=sse", wantDisablePing: false},
		{path: "/v1beta/models/banana:generateContent", wantDisablePing: true},
		{path: "/v1beta/models/banana:generateContent?alt=sse", wantDisablePing: true},
	} {
		gin.SetMode(gin.TestMode)
		recorder := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, tc.path, bytes.NewReader([]byte(`{}`)))
		c.Request.Header.Set("Content-Type", "application/json")

		info := &common.RelayInfo{
			RelayMode: relayconstant.RelayModeGemini,
			Request:   geminiImageConfigRequest("1:1", "1K"),
			ChannelMeta: &common.ChannelMeta{
				UpstreamModelName: "google/gemini-nano-banana-2.1",
				ChannelOtherSettings: dto.ChannelOtherSettings{
					ImageProtocol: &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamGemini},
				},
			},
		}
		info.IsStream = true
		adaptor := &Adaptor{}
		if _, handled, err := adaptor.prepareImageProtocol(c, info); err != nil || !handled {
			t.Fatalf("%s: prepareImageProtocol handled=%v err=%v", tc.path, handled, err)
		}
		if info.DisablePing != tc.wantDisablePing {
			t.Fatalf("%s: DisablePing = %v, want %v", tc.path, info.DisablePing, tc.wantDisablePing)
		}
	}
}

func TestImageProtocolDownstreamCarriers(t *testing.T) {
	type capturedRequest struct {
		Header http.Header
		body   []byte
		err    error
	}
	const response = `{"created":1,"data":[{"b64_json":"aGVsbG8="}]}`
	const gemini = "/v1beta/models/banana:"
	stream := true
	chat := &dto.GeneralOpenAIRequest{Model: "banana", Stream: &stream, Messages: []dto.Message{{Role: "user", Content: "draw"}}}
	responses := &dto.OpenAIResponsesRequest{Model: "banana", Stream: &stream, Input: []byte(`"draw"`)}
	image := &dto.ImageRequest{Model: "banana", Prompt: "draw", Stream: &stream}
	for _, tc := range []struct {
		name    string
		path    string
		mode    int
		request dto.Request
		sse     bool
		prefix  string
	}{
		{"gemini object", gemini + "generateContent?alt=sse", relayconstant.RelayModeGemini, geminiImageConfigRequest("1:1", "1K"), false, "{"},
		{"gemini array", gemini + "streamGenerateContent", relayconstant.RelayModeGemini, geminiImageConfigRequest("1:1", "1K"), false, "["},
		{"gemini sse", gemini + "streamGenerateContent?alt=sse", relayconstant.RelayModeGemini, geminiImageConfigRequest("1:1", "1K"), true, "data: "},
		{"generations", "/v1/images/generations", relayconstant.RelayModeImagesGenerations, image, false, "{"},
		{"edits", "/v1/images/edits", relayconstant.RelayModeImagesEdits, image, false, "{"},
		{"chat sse", "/v1/chat/completions", relayconstant.RelayModeChatCompletions, chat, true, "data: "},
		{"responses sse", "/v1/responses", relayconstant.RelayModeResponses, responses, true, "event: response.created"},
		{"chat object despite IsStream", "/v1/chat/completions", relayconstant.RelayModeChatCompletions, &dto.GeneralOpenAIRequest{Model: "banana", Messages: chat.Messages}, false, "{"},
		{"responses object despite IsStream", "/v1/responses", relayconstant.RelayModeResponses, &dto.OpenAIResponsesRequest{Input: responses.Input}, false, "{"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			previousLimit := imageRewriteLimit
			t.Cleanup(func() { imageRewriteLimit = previousLimit })
			received := make(chan capturedRequest, 1)
			upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				body, err := io.ReadAll(r.Body)
				received <- capturedRequest{r.Header.Clone(), body, err}
				w.Header().Set("Content-Type", "application/json")
				_, _ = io.WriteString(w, response)
			}))
			defer upstream.Close()
			c, rec := imageGinContext(tc.path)
			defer hostcommon.CleanupBodyStorage(c)
			input := bytes.NewBufferString(`{"model":"banana","prompt":"draw","stream":true}`)
			contentType := "application/json"
			if tc.mode == relayconstant.RelayModeImagesEdits {
				input, contentType = apiduoTestMultipartBody(t,
					[][2]string{{"model", "banana"}, {"prompt", "draw"}, {"stream", "true"}},
					[]apiduoTestPart{{field: "image", filename: "a.png", contentType: "image/png", data: apiduoTestPNG}})
			}
			c.Request = httptest.NewRequest(http.MethodPost, tc.path, input)
			c.Request.Header.Set("Content-Type", contentType)
			c.Request.Header.Set("Accept", "text/event-stream")
			info := hardenedImageInfo(true, true)
			info.RelayMode, info.Request, info.IsStream = tc.mode, tc.request, true
			info.ChannelId = 0 // No artifact storage for the loopback channel.
			info.ChannelBaseUrl = upstream.URL
			info.RequestURLPath = tc.path
			info.ChannelOtherSettings.AdvancedCustom = &dto.AdvancedCustomConfig{}
			writer := helper.NewRemapHardeningWriter(c.Writer, func() (string, bool) { return info.OriginModelName, true })
			c.Writer = writer
			a := &Adaptor{}
			resp, handled, err := a.doImageProtocolRequest(c, info)
			require.NoError(t, err)
			require.True(t, handled)
			assert.Equal(t, !tc.sse, info.DisablePing)
			assert.True(t, info.IsStream)
			assert.Equal(t, "text/event-stream", c.Request.Header.Get("Accept"))
			assert.Equal(t, contentType, c.Request.Header.Get("Content-Type"))

			r := <-received
			assert.Equal(t, "application/json", r.Header.Get("Accept"))
			body, err := r.body, r.err
			assert.NoError(t, err)
			assert.NotContains(t, string(body), `"stream"`)
			mediaType, params, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			require.NoError(t, err)
			const upstreamModel = "google/gemini-nano-banana-2.1"
			switch mediaType {
			case "application/json":
				var fields map[string]any
				require.NoError(t, hostcommon.Unmarshal(body, &fields))
				assert.Equal(t, upstreamModel, fields["model"])
			case "multipart/form-data":
				form, err := multipart.NewReader(bytes.NewReader(body), params["boundary"]).ReadForm(1 << 20)
				require.NoError(t, err)
				defer form.RemoveAll()
				assert.Equal(t, []string{upstreamModel}, form.Value["model"])
			default:
				t.Fatalf("unexpected upstream content type %q", mediaType)
			}

			imageRewriteLimit = 1
			if !tc.sse {
				assert.Empty(t, c.Writer.Header().Get("Content-Type"))
				// Simulate headers left by an earlier streaming attempt.
				helper.SetEventStreamHeaders(c)
				usage, apiErr, handled := a.doImageProtocolResponse(c, &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(response))}, info)
				require.True(t, handled)
				require.NotNil(t, apiErr)
				assert.Equal(t, types.ErrorCodeResponseTooLarge, apiErr.GetErrorCode())
				assert.Nil(t, usage)
				assert.False(t, c.Writer.Written())
				imageRewriteLimit = previousLimit
			}
			usage, apiErr, handled := a.doImageProtocolResponse(c, resp.(*http.Response), info)
			require.True(t, handled)
			require.Nil(t, apiErr)
			require.NotNil(t, usage)
			writer.Finalize()
			header := rec.Result().Header
			assert.True(t, strings.HasPrefix(rec.Body.String(), tc.prefix), "got %s", rec.Body.String())
			assert.NotContains(t, rec.Body.String(), upstreamModel)
			switch tc.mode {
			case relayconstant.RelayModeChatCompletions, relayconstant.RelayModeResponses:
				assert.Contains(t, rec.Body.String(), `"model":"banana"`)
			case relayconstant.RelayModeGemini:
				assert.Contains(t, rec.Body.String(), `"modelVersion":"banana"`)
			}
			if tc.sse {
				assert.Contains(t, header.Get("Content-Type"), "text/event-stream")
				assert.Contains(t, rec.Body.String(), "data: ")
				return
			}
			assert.Equal(t, "application/json; charset=utf-8", header.Get("Content-Type"))
			for _, name := range []string{"Cache-Control", "Connection", "Transfer-Encoding", "X-Accel-Buffering"} {
				assert.Empty(t, header.Get(name), name)
			}
			var decoded any
			require.NoError(t, hostcommon.Unmarshal(rec.Body.Bytes(), &decoded))
			assert.Contains(t, rec.Body.String(), "aGVsbG8=")
		})
	}
}
