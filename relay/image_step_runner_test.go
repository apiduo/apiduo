package relay

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"image"
	"image/png"
	"io"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	channelconstraints "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
)

func TestRunImageStepRejectsBadInputWithoutTouchingChannel(t *testing.T) {
	ctx := context.Background()
	cases := []struct {
		name string
		info *relaycommon.RelayInfo
		call advancedcustom.ImageStepCall
		want string
	}{
		{
			name: "missing relay info",
			info: nil,
			call: advancedcustom.ImageStepCall{Model: "super-resolution", Reference: "https://cdn/a.png"},
			want: "missing relay info",
		},
		{
			name: "empty model",
			info: &relaycommon.RelayInfo{},
			call: advancedcustom.ImageStepCall{Model: "   ", Reference: "https://cdn/a.png"},
			want: "model is empty",
		},
		{
			name: "missing reference",
			info: &relaycommon.RelayInfo{},
			call: advancedcustom.ImageStepCall{Model: "super-resolution"},
			want: "missing input reference",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, err := runImageStep(ctx, tc.info, tc.call)
			if err == nil {
				t.Fatalf("runImageStep() = nil, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("runImageStep() = %v, want substring %q", err, tc.want)
			}
		})
	}
}

// 选路在无可用渠道时返回 (nil, nil)。不判空就会在 GetNextEnabledKey 上
// 解引用 panic —— 2026-12-02 apiduo.cn 的 new_api_panic 500 就是这个。
func TestRunImageStepReportsMissingChannelInsteadOfPanicking(t *testing.T) {
	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })

	info := &relaycommon.RelayInfo{UsingGroup: "vip"}
	call := advancedcustom.ImageStepCall{
		Model:     "no-such-model-in-any-group",
		Reference: "https://cdn/a.png",
	}
	_, err := runImageStep(context.Background(), info, call)
	if err == nil {
		t.Fatal("runImageStep() = nil, want a missing-channel error")
	}
	var configErr *advancedcustom.ImageStepConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("runImageStep() = %T %v, want *ImageStepConfigError", err, err)
	}
	if configErr.Group != "vip" || configErr.Model != call.Model {
		t.Fatalf("config error = %+v, want model/group of the failed step", configErr)
	}
}

// 图片协议渠道返回 *bytes.Buffer，必须原样当请求体用 —— 再 marshal 一次会把
// 已经编码好的 multipart 变成一段 JSON 字符串。
func TestImageStepBodyKeepsReader(t *testing.T) {
	original := bytes.NewBufferString(`{"model":"x"}`)
	body, err := imageStepBody(original)
	if err != nil {
		t.Fatalf("imageStepBody() = %v", err)
	}
	if body != original {
		t.Fatal("reader must be passed through unchanged")
	}
}

func TestImageStepBodyMarshalsStruct(t *testing.T) {
	body, err := imageStepBody(map[string]string{"model": "x"})
	if err != nil {
		t.Fatalf("imageStepBody() = %v", err)
	}
	raw, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	var decoded map[string]string
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	if decoded["model"] != "x" {
		t.Fatalf("body = %v", decoded)
	}
}

func TestImageStepErrorPreviewTruncates(t *testing.T) {
	long := strings.Repeat("a", 400)
	got := imageStepErrorPreview([]byte(long))
	if len(got) > 210 {
		t.Fatalf("preview length = %d, want a short preview", len(got))
	}
	if !strings.HasSuffix(got, "…") {
		t.Fatalf("preview = %q, want a truncation marker", got)
	}
	if got := imageStepErrorPreview([]byte("  short  ")); got != "short" {
		t.Fatalf("preview = %q, want trimmed original", got)
	}
}

// 8001 的零值事故：ChannelType2APIType(8001) 返回 (0, false)，而 0 就是
// APITypeOpenAI，于是任务渠道会被当成 OpenAI 同步渠道发出去。
//
// 判据不是「8001 一律拒绝」：声明了内置驱动的任务渠道能作为一步（驱动层直接
// 提交 + 轮询，不经计费）；没有驱动的才只能走 HTTP 入口的同步桥，编排用不了。
func TestImageStepChannelSupportRejectsTaskOnlyChannels(t *testing.T) {
	noDriver := &model.Channel{Id: 61, Type: constant.ChannelTypeAdvancedAsync}
	if err := ImageStepChannelSupport("super-resolution", noDriver); err == nil {
		t.Fatal("ImageStepChannelSupport(8001 without driver) = nil, want a rejection")
	}
	withDriver := &model.Channel{
		Id:            61,
		Type:          constant.ChannelTypeAdvancedAsync,
		OtherSettings: `{"advanced_async":{"upstream":"mps","upstream_config":{}}}`,
	}
	if err := ImageStepChannelSupport("super-resolution", withDriver); err != nil {
		t.Fatalf("ImageStepChannelSupport(8001 with driver) = %v, want nil", err)
	}
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAdvancedCustom} {
		if err := ImageStepChannelSupport("m", &model.Channel{Id: 7, Type: channelType}); err != nil {
			t.Fatalf("ImageStepChannelSupport(%d) = %v, want nil", channelType, err)
		}
	}
}

// 同步 adaptor 明确拒绝图片请求、图片能力另经任务插件提供的渠道，运行期判据
// 必须与选路一致地拒绝：否则混池里高优先级的这类渠道会在基座出图并计费之后
// 才失败。
func TestImageStepChannelSupportMatchesRouteFilter(t *testing.T) {
	for _, channelType := range []int{
		constant.ChannelTypeAli, constant.ChannelTypeTaskPlugin, constant.ChannelTypeKling,
		constant.ChannelTypeVidu, constant.ChannelTypeSunoAPI, constant.ChannelTypeDoubaoVideo, constant.ChannelTypeSora,
	} {
		channel := &model.Channel{Id: 31, Type: channelType}
		filter := []channelconstraints.ChannelFilter{{Kind: channelconstraints.FilterImageStepSupport}}
		capable, _ := model.ChannelSatisfiesFilters(channel, "m", filter)
		err := ImageStepChannelSupport("m", channel)
		if capable == (err != nil) {
			t.Fatalf("type %d: route filter capable=%v but support err=%v; the two must agree", channelType, capable, err)
		}
	}
}

// 任务渠道当步骤的两个前置条件各自有明确报错：缺驱动、缺成对密钥。
// 都是在产生任何网络请求之前就停住，所以这两个用例不碰上游。
func TestRunTaskChannelImageStepStopsBeforeNetwork(t *testing.T) {
	ctx := context.Background()
	call := advancedcustom.ImageStepCall{Model: "super-resolution", Reference: "https://cdn/a.png"}

	noDriver := &model.Channel{Id: 61, Type: constant.ChannelTypeAdvancedAsync}
	if _, err := runTaskChannelImageStep(ctx, noDriver, "k", call); err == nil ||
		!strings.Contains(err.Error(), "without a built-in upstream driver") {
		t.Fatalf("runTaskChannelImageStep(no driver) = %v, want a missing-driver error", err)
	}

	withDriver := &model.Channel{
		Id:            61,
		Type:          constant.ChannelTypeAdvancedAsync,
		OtherSettings: `{"advanced_async":{"upstream":"mps","upstream_config":{}}}`,
	}
	if _, err := runTaskChannelImageStep(ctx, withDriver, "single-key", call); err == nil ||
		!strings.Contains(err.Error(), "secretId|secretKey") {
		t.Fatalf("runTaskChannelImageStep(unpaired key) = %v, want a key-shape error", err)
	}
}

// 比例偏差只告警：已达标时仍原样返回，不提交任务、不裁剪、不重编码。
func TestRunTaskChannelImageStepWarnsOnRatioMismatchWithoutChangingImage(t *testing.T) {
	var input bytes.Buffer
	require.NoError(t, png.Encode(&input, image.NewRGBA(image.Rect(0, 0, 320, 180))))
	reference := "data:image/png;base64," + base64.StdEncoding.EncodeToString(input.Bytes())
	channel := &model.Channel{
		Id: 61, Type: constant.ChannelTypeAdvancedAsync,
		OtherSettings: `{"advanced_async":{"upstream":"mps","upstream_config":{"bucket":"fixture-1","region":"ap-singapore"}}}`,
	}
	previous := gin.DefaultErrorWriter
	var messages bytes.Buffer
	gin.DefaultErrorWriter = &messages
	t.Cleanup(func() { gin.DefaultErrorWriter = previous })
	result, err := runTaskChannelImageStep(context.Background(), channel, "fixture-id|fixture-secret", advancedcustom.ImageStepCall{
		Model: "sr", Reference: reference, Size: "256x256",
	})
	require.NoError(t, err)
	assert.Equal(t, reference, result)
	assert.Contains(t, messages.String(), "ratio_mismatch")
	assert.Contains(t, messages.String(), "input=320x180")
	assert.Contains(t, messages.String(), `target="256x256"`)
}

// 步骤声明了分组就按声明的选路：编排是渠道内部实现，客户的分组不该决定
// 内部模型能不能用。
func TestRunImageStepHonoursDeclaredGroup(t *testing.T) {
	previousMemoryCache := common.MemoryCacheEnabled
	common.MemoryCacheEnabled = true
	t.Cleanup(func() { common.MemoryCacheEnabled = previousMemoryCache })

	info := &relaycommon.RelayInfo{UsingGroup: "vip"}
	call := advancedcustom.ImageStepCall{
		Model:     "no-such-model-in-any-group",
		Group:     "pipeline-internal",
		Reference: "https://cdn/a.png",
	}
	_, err := runImageStep(context.Background(), info, call)
	var configErr *advancedcustom.ImageStepConfigError
	if !errors.As(err, &configErr) {
		t.Fatalf("runImageStep() = %T %v, want *ImageStepConfigError", err, err)
	}
	if configErr.Group != "pipeline-internal" {
		t.Fatalf("config error group = %q, want the declared group", configErr.Group)
	}
}
