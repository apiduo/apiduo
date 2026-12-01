package advancedcustom

import (
	"context"
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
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
		if _, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded); err != nil {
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
	changed, err := runImageEnhance(context.Background(), enhanceInfo("8192x6144", "", cfg), decoded)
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
	if _, err := runImageEnhance(context.Background(), info, decoded); err != nil {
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
	if _, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded); err == nil {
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
	_, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded)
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
	if _, err := runImageEnhance(context.Background(), enhanceInfo("2048x2048", "", cfg), decoded); err == nil {
		t.Fatal("runImageEnhance() = nil, want an explicit failure")
	}
}
