package dto

import (
	"strings"
	"testing"
)

func TestImageEnhanceValidateAcceptsDefaults(t *testing.T) {
	cases := []struct {
		name string
		cfg  *ImageEnhanceConfig
	}{
		{name: "nil", cfg: nil},
		{name: "disabled", cfg: &ImageEnhanceConfig{Enabled: false, Steps: []ImageEnhanceStep{{Model: ""}}}},
		{
			name: "one step with implicit size and prompt",
			cfg: &ImageEnhanceConfig{
				Enabled:   true,
				MaxOutput: 4096,
				Steps:     []ImageEnhanceStep{{Model: "super-resolution"}},
			},
		},
		{
			name: "no max_output means unlimited",
			cfg: &ImageEnhanceConfig{
				Enabled: true,
				Steps:   []ImageEnhanceStep{{Model: "a"}, {Model: "b", Size: "none", Prompt: "client"}},
			},
		},
		{
			name: "fixed prompt with value",
			cfg: &ImageEnhanceConfig{
				Enabled: true,
				Steps:   []ImageEnhanceStep{{Model: "x", Prompt: "fixed", PromptValue: "remove the watermark"}},
			},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := tc.cfg.Validate(); err != nil {
				t.Fatalf("Validate() = %v, want nil", err)
			}
		})
	}
}

func TestImageEnhanceValidateRejects(t *testing.T) {
	cases := []struct {
		name string
		cfg  *ImageEnhanceConfig
		want string
	}{
		{
			name: "max_output below floor",
			cfg:  &ImageEnhanceConfig{Enabled: true, MaxOutput: 128},
			want: "max_output",
		},
		{
			name: "negative output pixel limit",
			cfg:  &ImageEnhanceConfig{Enabled: true, MaxOutputPixels: -1},
			want: "max_output_pixels",
		},
		{
			name: "timeout out of range",
			cfg:  &ImageEnhanceConfig{Enabled: true, TimeoutSeconds: 5},
			want: "timeout_seconds",
		},
		{
			name: "more steps than allowed",
			cfg: &ImageEnhanceConfig{Enabled: true, Steps: []ImageEnhanceStep{
				{Model: "a"}, {Model: "b"}, {Model: "c"},
			}},
			want: "at most",
		},
		{
			name: "empty model",
			cfg:  &ImageEnhanceConfig{Enabled: true, Steps: []ImageEnhanceStep{{Model: "  "}}},
			want: "model is required",
		},
		{
			name: "unknown size",
			cfg:  &ImageEnhanceConfig{Enabled: true, Steps: []ImageEnhanceStep{{Model: "a", Size: "cap"}}},
			want: "size must be",
		},
		{
			name: "fixed prompt without value",
			cfg:  &ImageEnhanceConfig{Enabled: true, Steps: []ImageEnhanceStep{{Model: "a", Prompt: "fixed"}}},
			want: "prompt_value is required",
		},
		{
			name: "unknown prompt mode",
			cfg:  &ImageEnhanceConfig{Enabled: true, Steps: []ImageEnhanceStep{{Model: "a", Prompt: "inherit"}}},
			want: "prompt must be one of",
		},
		{
			// 基座比对外上限还大，等于声明了一个不存在的落差：不是配置错误就是
			// 把 max_output 当成基座上限填了。
			name: "base_max_size above max_output",
			cfg:  &ImageEnhanceConfig{Enabled: true, MaxOutput: 4096, BaseMaxSize: 8192},
			want: "base_max_size",
		},
		{
			name: "base_max_size below floor",
			cfg:  &ImageEnhanceConfig{Enabled: true, BaseMaxSize: 128},
			want: "base_max_size",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := tc.cfg.Validate()
			if err == nil {
				t.Fatalf("Validate() = nil, want error containing %q", tc.want)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("Validate() = %v, want substring %q", err, tc.want)
			}
		})
	}
}

func TestImageEnhanceNormalizesStorageValues(t *testing.T) {
	for _, raw := range []string{"", "  ", "TARGET", "Target"} {
		if got := NormalizeEnhanceSize(raw); got != EnhanceSizeTarget {
			t.Fatalf("NormalizeEnhanceSize(%q) = %q, want %q", raw, got, EnhanceSizeTarget)
		}
	}
	for _, raw := range []string{" NONE ", "None"} {
		if got := NormalizeEnhanceSize(raw); got != EnhanceSizeNone {
			t.Fatalf("NormalizeEnhanceSize(%q) = %q, want %q", raw, got, EnhanceSizeNone)
		}
	}
	for _, raw := range []string{"", "None"} {
		if got := NormalizeEnhancePrompt(raw); got != EnhancePromptNone {
			t.Fatalf("NormalizeEnhancePrompt(%q) = %q, want %q", raw, got, EnhancePromptNone)
		}
	}
}

func TestImageEnhanceEffectiveTimeout(t *testing.T) {
	var nilCfg *ImageEnhanceConfig
	if got := nilCfg.EffectiveTimeout(); got != DefaultEnhanceTimeoutSeconds {
		t.Fatalf("nil.EffectiveTimeout() = %d, want %d", got, DefaultEnhanceTimeoutSeconds)
	}
	if got := (&ImageEnhanceConfig{}).EffectiveTimeout(); got != DefaultEnhanceTimeoutSeconds {
		t.Fatalf("zero.EffectiveTimeout() = %d, want %d", got, DefaultEnhanceTimeoutSeconds)
	}
	if got := (&ImageEnhanceConfig{TimeoutSeconds: 180}).EffectiveTimeout(); got != 180 {
		t.Fatalf("explicit.EffectiveTimeout() = %d, want 180", got)
	}
}

func TestImageProtocolValidateCarriesEnhanceError(t *testing.T) {
	cfg := &ImageProtocolConfig{
		Enabled:  true,
		Upstream: ImageUpstreamARK,
		Enhance:  &ImageEnhanceConfig{Enabled: true, MaxOutput: 100},
	}
	err := cfg.Validate()
	if err == nil || !strings.Contains(err.Error(), "enhance.max_output") {
		t.Fatalf("Validate() = %v, want enhance.max_output error", err)
	}
}
