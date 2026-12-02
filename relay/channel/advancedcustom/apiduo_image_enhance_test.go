package advancedcustom

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	hostcommon "github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/operation_setting"
)

func enhanceInfo(size, prompt string, cfg *dto.ImageEnhanceConfig) *common.RelayInfo {
	info := &common.RelayInfo{
		ChannelMeta: &common.ChannelMeta{},
		Request:     &dto.ImageRequest{Size: size, Prompt: prompt},
	}
	info.ChannelOtherSettings.ImageProtocol = &dto.ImageProtocolConfig{Enhance: cfg}
	return info
}

func respondWith(t *testing.T, got *[]ImageStepCall, outputs ...string) {
	t.Helper()
	SetImageStepRunner(func(_ context.Context, _ *common.RelayInfo, call ImageStepCall) (string, error) {
		*got = append(*got, call)
		if len(*got) > len(outputs) {
			t.Fatalf("runner called more times than expected: %d", len(*got))
		}
		return outputs[len(*got)-1], nil
	})
	t.Cleanup(func() { SetImageStepRunner(nil) })
}

func TestRunImageEnhanceSkipsWhenDisabledOrEmpty(t *testing.T) {
	for _, cfg := range []*dto.ImageEnhanceConfig{
		nil,
		{Enabled: false, Steps: []dto.ImageEnhanceStep{{Model: "x"}}},
		{Enabled: true},
	} {
		calls := 0
		SetImageStepRunner(func(context.Context, *common.RelayInfo, ImageStepCall) (string, error) {
			calls++
			return "", nil
		})
		decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/a.png"}}}
		if _, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded, ""); err != nil {
			t.Fatalf("runImageEnhance() = %v, want nil", err)
		}
		if calls != 0 {
			t.Fatalf("runner called %d times, want 0", calls)
		}
		if decoded.Data[0].URL != "https://cdn/a.png" {
			t.Fatalf("response mutated: %q", decoded.Data[0].URL)
		}
	}
	SetImageStepRunner(nil)
}

func TestRunImageEnhancePassesTargetAndKeepsOneImage(t *testing.T) {
	var got []ImageStepCall
	respondWith(t, &got, "https://cdn/step1.png")

	cfg := &dto.ImageEnhanceConfig{
		Enabled:   true,
		MaxOutput: 4096,
		Steps:     []dto.ImageEnhanceStep{{Model: "super-resolution"}},
	}
	decoded := &imageResponse{Data: []imageResponseItem{
		{URL: "https://cdn/base.png"},
		{URL: "https://cdn/base-2.png"},
	}}
	changed, err := runImageEnhance(context.Background(), enhanceInfo("8192x6144", "", cfg), decoded, "")
	if err != nil {
		t.Fatalf("runImageEnhance() = %v", err)
	}
	if !changed {
		t.Fatal("runImageEnhance() reported no change, want the response replaced")
	}
	if len(got) != 1 {
		t.Fatalf("runner called %d times, want 1", len(got))
	}
	if got[0].Reference != "https://cdn/base.png" {
		t.Fatalf("reference = %q, want the first base image", got[0].Reference)
	}
	// 8192x6144 被 max_output 截到 4096：能力拿到的必须是截断后的尺寸，且仍是
	// 合法 WxH（裸数字会被 canonical 400 拒掉），另一边按原比例重算。
	if got[0].Size != "4096x3072" {
		t.Fatalf("size = %q, want 4096x3072", got[0].Size)
	}
	if got[0].Prompt != "" {
		t.Fatalf("prompt = %q, want empty (default none)", got[0].Prompt)
	}
	if len(decoded.Data) != 1 || decoded.Data[0].URL != "https://cdn/step1.png" {
		t.Fatalf("decoded = %#v, want a single step result", decoded.Data)
	}
}

func TestRunImageEnhanceChainsReference(t *testing.T) {
	var got []ImageStepCall
	respondWith(t, &got, "https://cdn/s1.png", "https://cdn/s2.png")

	cfg := &dto.ImageEnhanceConfig{
		Enabled: true,
		Steps: []dto.ImageEnhanceStep{
			{Model: "super-resolution", Size: "target"},
			{Model: "watermark-removal", Size: "none", Prompt: "client"},
		},
	}
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.png"}}}
	info := enhanceInfo("3000x2000", "一只橘猫", cfg)
	if _, err := runImageEnhance(context.Background(), info, decoded, ""); err != nil {
		t.Fatalf("runImageEnhance() = %v", err)
	}
	if got[1].Reference != "https://cdn/s1.png" {
		t.Fatalf("second step reference = %q, want the first step output", got[1].Reference)
	}
	if got[1].Size != "" {
		t.Fatalf("size = %q, want empty for size=none", got[1].Size)
	}
	if got[1].Prompt != "一只橘猫" {
		t.Fatalf("prompt = %q, want the client prompt", got[1].Prompt)
	}
}

func TestRunImageEnhanceFailsTheChainOnFailure(t *testing.T) {
	SetImageStepRunner(func(context.Context, *common.RelayInfo, ImageStepCall) (string, error) {
		return "", errors.New("upstream exploded")
	})
	t.Cleanup(func() { SetImageStepRunner(nil) })

	cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "super-resolution"}}}
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.png"}}}
	if _, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded, ""); err == nil {
		t.Fatal("runImageEnhance() = nil, want error")
	}
	// 不拿上一步的图冒充结果。
	if decoded.Data[0].URL != "https://cdn/base.png" {
		t.Fatalf("decoded mutated on failure: %#v", decoded.Data)
	}
}

func TestRunImageEnhanceRejectsEmptyStepOutput(t *testing.T) {
	var got []ImageStepCall
	respondWith(t, &got, "   ")
	cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "super-resolution"}}}
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.png"}}}
	_, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded, "")
	var empty *emptyEnhanceResultError
	if !errors.As(err, &empty) {
		t.Fatalf("runImageEnhance() = %v, want emptyEnhanceResultError", err)
	}
}

func TestSizeLongEdge(t *testing.T) {
	cases := map[string]int{
		"2048x1536":   2048,
		" 1536X2048 ": 2048,
		"2k":          2048,
		"4K":          4096,
		"16:9":        0,
		"auto":        0,
		"":            0,
		"abc":         0,
	}
	for raw, want := range cases {
		if got := sizeLongEdge(raw); got != want {
			t.Fatalf("sizeLongEdge(%q) = %d, want %d", raw, got, want)
		}
	}
}

// 配了编排却没装执行器时必须显式失败：静默退化成单步，运营会以为增强生效了。
func TestRunImageEnhanceFailsWhenRunnerMissing(t *testing.T) {
	SetImageStepRunner(nil)
	cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "super-resolution"}}}
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.png"}}}
	if _, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded, ""); err == nil {
		t.Fatal("runImageEnhance() = nil, want an explicit failure")
	}
}

// 编排的 target 必须能从 canonical 拿到：Gemini 的尺寸在 imageConfig 里，
// 入口请求体是 GeminiChatRequest，从 Request 取会永远空 target 而直出。
func TestRequestedSizePrefersCanonicalOverRequestBody(t *testing.T) {
	cfg := &dto.ImageEnhanceConfig{Enabled: true, MaxOutput: 8192, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}}

	// 请求体没有 size（Gemini / chat 入口就是这样），canonical 给了 8K。
	if got := requestedSize("8192x8192", enhanceInfo("", "", cfg)); got != "8192x8192" {
		t.Fatalf("requestedSize(canonical) = %q, want 8192x8192", got)
	}
	// canonical 为空时回退到 images 请求体。
	if got := requestedSize("", enhanceInfo("2048x1536", "", cfg)); got != "2048x1536" {
		t.Fatalf("requestedSize(fallback) = %q, want 2048x1536", got)
	}
	// 截断仍然生效：对外上限决定派发给下一步的尺寸。
	if got := requestedSize("8192x8192", enhanceInfo("", "", &dto.ImageEnhanceConfig{
		Enabled: true, MaxOutput: 4096, Steps: []dto.ImageEnhanceStep{{Model: "sr"}},
	})); got != "4096x4096" {
		t.Fatalf("requestedSize(capped) = %q, want 4096x4096", got)
	}
}

// 三个非 images 入口（chat / responses / gemini）共用这一个调用点：
// 编排成功要替换载体，失败要映射成入口可用的错误。
func TestRunImageEnhanceForEntryReplacesCarrier(t *testing.T) {
	cfg := &dto.ImageEnhanceConfig{Enabled: true, MaxOutput: 8192, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}}
	info := enhanceInfo("", "", cfg)
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.jpg"}}}

	var calls []ImageStepCall
	respondWith(t, &calls, "https://cdn/upscaled.jpg")

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	if apiErr := runImageEnhanceForEntry(c, info, decoded, "8192x8192", true); apiErr != nil {
		t.Fatalf("runImageEnhanceForEntry() = %v, want nil", apiErr)
	}
	if len(calls) != 1 || calls[0].Size != "8192x8192" {
		t.Fatalf("step calls = %+v, want one call with the canonical target", calls)
	}
	if decoded.Data[0].URL != "https://cdn/upscaled.jpg" {
		t.Fatalf("carrier = %q, want the step product", decoded.Data[0].URL)
	}
}

// 步骤选不到渠道必须回 get_channel_failed，而不是让入口把它当上游坏包。
func TestRunImageEnhanceForEntryMapsConfigError(t *testing.T) {
	cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}}
	info := enhanceInfo("", "", cfg)
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.jpg"}}}

	SetImageStepRunner(func(_ context.Context, _ *common.RelayInfo, _ ImageStepCall) (string, error) {
		return "", &ImageStepConfigError{Model: "sr", Group: "vip"}
	})
	t.Cleanup(func() { SetImageStepRunner(nil) })

	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/chat/completions", nil)

	apiErr := runImageEnhanceForEntry(c, info, decoded, "8192x8192", true)
	if apiErr == nil || apiErr.StatusCode != http.StatusInternalServerError {
		t.Fatalf("apiErr = %+v, want 500 get_channel_failed", apiErr)
	}
}

// 编排的失败不能越过已经成功的基座重放，更不能误停基座渠道。
func TestImageEnhanceFailuresDoNotReplayOrDisableBase(t *testing.T) {
	previousDisable := hostcommon.AutomaticDisableChannelEnabled
	previousRanges := operation_setting.AutomaticDisableStatusCodeRanges
	previousRetryRanges := operation_setting.AutomaticRetryStatusCodeRanges
	previousRunner := imageStepRunner
	t.Cleanup(func() {
		hostcommon.AutomaticDisableChannelEnabled = previousDisable
		operation_setting.AutomaticDisableStatusCodeRanges = previousRanges
		operation_setting.AutomaticRetryStatusCodeRanges = previousRetryRanges
		SetImageStepRunner(previousRunner)
	})
	hostcommon.AutomaticDisableChannelEnabled = true
	operation_setting.AutomaticDisableStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 400, End: 599}}
	operation_setting.AutomaticRetryStatusCodeRanges = []operation_setting.StatusCodeRange{{Start: 400, End: 599}}

	for _, tc := range []struct {
		name   string
		err    error
		status int
		code   types.ErrorCode
	}{
		{"upstream failure", errors.New("enhancement unavailable"), http.StatusBadGateway, types.ErrorCode("image_enhance_failed")},
		{"poll timeout", context.DeadlineExceeded, http.StatusBadGateway, types.ErrorCode("image_enhance_failed")},
		{"missing step channel", &ImageStepConfigError{Model: "sr", Group: "internal"}, http.StatusInternalServerError, types.ErrorCodeGetChannelFailed},
		// 图片来自已成功的基座，不是客户端上传：此时的体积/倍率拒绝不能诬为客户 400。
		{"base product too large", errors.New("base product exceeds step input limit"), http.StatusBadGateway, types.ErrorCode("image_enhance_failed")},
		{"nested channel failure", types.NewError(errors.New("step key unavailable"), types.ErrorCodeChannelNoAvailableKey), http.StatusBadGateway, types.ErrorCode("image_enhance_failed")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			SetImageStepRunner(func(context.Context, *common.RelayInfo, ImageStepCall) (string, error) {
				calls++
				return "", tc.err
			})
			cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}}
			decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://example.invalid/base.png"}}}
			c, _ := gin.CreateTestContext(httptest.NewRecorder())
			c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", nil)
			apiErr := runImageEnhanceForEntry(c, enhanceInfo("8192x8192", "", cfg), decoded, "8192x8192", true)
			require.NotNil(t, apiErr)
			assert.Equal(t, tc.status, apiErr.StatusCode)
			assert.Equal(t, tc.code, apiErr.GetErrorCode())
			assert.True(t, types.IsSkipRetryError(apiErr))
			assert.False(t, service.ShouldRetryRelayError(c, apiErr, 3), "the base image must not be generated again")
			assert.False(t, service.ShouldDisableChannel(apiErr), "the base channel succeeded")
			assert.Equal(t, "local", service.RelayErrorSource(apiErr), "a step failure is not a failure of the base upstream")
			visible := apiErr.ToOpenAIError()
			assert.NotContains(t, visible.Message, "sr")
			assert.NotContains(t, visible.Message, "internal")
			assert.Contains(t, apiErr.Error(), tc.err.Error(), "the cause must remain available in admin logs")
			assert.Equal(t, 1, calls)
			assert.Equal(t, "https://example.invalid/base.png", decoded.Data[0].URL)
		})
	}
}

// 编排步骤原样透传（返回与输入相同的引用）时，不能把 b64_json 改写成
// data URI 塞进 URL 字段；并且仍需把多图收敛成单图。
func TestRunImageEnhancePassThroughPreservesB64Carrier(t *testing.T) {
	// 1x1 透明 PNG
	const b64PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="
	var seenRef string
	SetImageStepRunner(func(_ context.Context, _ *common.RelayInfo, call ImageStepCall) (string, error) {
		seenRef = call.Reference
		return call.Reference, nil
	})
	t.Cleanup(func() { SetImageStepRunner(nil) })

	cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}}
	decoded := &imageResponse{Data: []imageResponseItem{
		{B64JSON: b64PNG},
		{B64JSON: b64PNG},
	}}
	changed, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded, "")
	if err != nil {
		t.Fatalf("runImageEnhance() = %v", err)
	}
	if changed {
		t.Fatal("pass-through must report changed=false")
	}
	if seenRef != "data:image/png;base64,"+b64PNG {
		t.Fatalf("step received %q, want data URI", seenRef)
	}
	if len(decoded.Data) != 1 || decoded.Data[0].B64JSON != b64PNG || decoded.Data[0].URL != "" {
		t.Fatalf("decoded = %+v, want original b64_json preserved as single item", decoded.Data)
	}
}

// 步骤产出 data URI 时应归位到 B64JSON，而不是当成 URL 写进 data[].url。
func TestRunImageEnhanceUnwrapsDataURIIntoB64(t *testing.T) {
	const b64PNG = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="
	var got []ImageStepCall
	respondWith(t, &got, "data:image/png;base64,"+b64PNG)

	cfg := &dto.ImageEnhanceConfig{Enabled: true, Steps: []dto.ImageEnhanceStep{{Model: "sr"}}}
	decoded := &imageResponse{Data: []imageResponseItem{{URL: "https://cdn/base.png"}}}
	changed, err := runImageEnhance(context.Background(), enhanceInfo("4096x4096", "", cfg), decoded, "")
	if err != nil {
		t.Fatalf("runImageEnhance() = %v", err)
	}
	if !changed {
		t.Fatal("want changed=true")
	}
	if len(decoded.Data) != 1 || decoded.Data[0].B64JSON != b64PNG || decoded.Data[0].URL != "" {
		t.Fatalf("decoded = %+v, want unwrapped b64_json", decoded.Data)
	}
}
