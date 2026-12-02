package relay

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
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
// APITypeOpenAI，于是任务渠道会被当成 OpenAI 同步渠道发出去。这里锁住拒绝。
func TestImageStepChannelSupportRejectsTaskOnlyChannels(t *testing.T) {
	if err := ImageStepChannelSupport("super-resolution", 61, constant.ChannelTypeAdvancedAsync); err == nil {
		t.Fatal("ImageStepChannelSupport(8001) = nil, want a rejection")
	}
	for _, channelType := range []int{constant.ChannelTypeOpenAI, constant.ChannelTypeAdvancedCustom} {
		if err := ImageStepChannelSupport("m", 7, channelType); err != nil {
			t.Fatalf("ImageStepChannelSupport(%d) = %v, want nil", channelType, err)
		}
	}
}
