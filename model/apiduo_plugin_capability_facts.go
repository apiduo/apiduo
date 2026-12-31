package model

// Transitional plugin capability profile supplement.
//
// Death condition (P3): delete every entry that `Meta.paramConstraints` exposes
// natively once QuantumNous/new-api merges paramConstraints into UsageFieldSchema
// or Meta. Fields already present in `Meta.UsageForModel` (for example video
// `resolution` enum and enumLabels) are read dynamically at runtime in
// `applyPluginUsageSchema` and never duplicated here.
//
// Every numeric bound in this file is verified against the real plugin JS engine
// by TestPluginCapabilityFactsMatchPluginEngine: boundary values inside the bound
// must pass the plugin validator and boundary+1 (or an unknown tier) must fail.

import (
	"regexp"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/pkg/modelregistry"
)

// ModelCapabilityProfile captures execution constraints enforced by a task plugin
// that are not part of Meta.UsageForModel billing dimensions.
type ModelCapabilityProfile struct {
	PluginKey string `json:"plugin_key"`
	Model     string `json:"model"`
	// SizeTiers are the size presets accepted by the upstream (e.g. 1K, 2K).
	SizeTiers []string `json:"size_tiers,omitempty"`
	// SizeFormat describes the size wire format: pixels, tier, or pixels_or_tier.
	SizeFormat string `json:"size_format,omitempty"`
	// PixelPattern constrains custom WxH strings.
	PixelPattern string `json:"pixel_pattern,omitempty"`
	MinPixels    int64  `json:"min_pixels,omitempty"`
	MaxPixels    int64  `json:"max_pixels,omitempty"`
	// AspectRatioLimit bounds max(w/h, h/w) for pixel sizes (0 means default 16).
	AspectRatioLimit float64 `json:"aspect_ratio_limit,omitempty"`
	// MinSidePixels / MaxSidePixels bound each pixel side independently (e.g. legacy 512..1440).
	MinSidePixels int64 `json:"min_side_pixels,omitempty"`
	MaxSidePixels int64 `json:"max_side_pixels,omitempty"`
	// MaxRefImages bounds the `image` array. nil = unknown, 0 = unsupported.
	MaxRefImages *int `json:"max_ref_images,omitempty"`
	// MinRefImages marks edit-only models.
	MinRefImages *int `json:"min_ref_images,omitempty"`
	// NMax caps request n (Seedream OpenAI images only allows n=1).
	NMax *int `json:"n_max,omitempty"`
	// Resolutions, Durations (explicit allowed set) or DurationMin/DurationMax for video.
	Resolutions []string `json:"resolutions,omitempty"`
	Durations   []int    `json:"durations,omitempty"`
	DurationMin *int     `json:"duration_min,omitempty"`
	DurationMax *int     `json:"duration_max,omitempty"`
	// AcceptedRatios for video.ark.create ratio parameter, when known.
	AcceptedRatios []string `json:"accepted_ratios,omitempty"`
	// SupportsLayerDecomposition / OutputFormat indicate optional Seedream booleans.
	SupportsLayerDecomposition bool `json:"supports_layer_decomposition,omitempty"`
	SupportsOutputFormat       bool `json:"supports_output_format,omitempty"`
	// UnsupportedFields lists parameters the model does not accept (e.g. size on legacy_imageedit).
	UnsupportedFields []string `json:"unsupported_fields,omitempty"`
	// SizeExample and QualityExample provide facts-verified sample values.
	SizeExample    string `json:"size_example,omitempty"`
	QualityExample string `json:"quality_example,omitempty"`
}

var alibabaDateSuffix = regexp.MustCompile(`-\d{4}-\d{2}-\d{2}$`)

var (
	doubaoPresetLabels = map[string]modelregistry.LocalizedText{
		"1K":   {"en": "1K", "zh": "1K 标清"},
		"1.5K": {"en": "1.5K", "zh": "1.5K 高清"},
		"2K":   {"en": "2K", "zh": "2K 超清"},
		"3K":   {"en": "3K", "zh": "3K 超清"},
		"4K":   {"en": "4K", "zh": "4K 超清"},
	}
)

func intPtr(v int) *int { return &v }

// buildDoubaoImageProfiles mirrors IMAGE_MODELS in plugins/tasks/doubao/plugin.js.
func buildDoubaoImageProfiles() []ModelCapabilityProfile {
	rows := []struct {
		model   string
		presets []string
		minPx   int64
		maxPx   int64
		maxRef  int
		layers  bool
		outFmt  bool
	}{
		{"doubao-seedream-5-5-261028", []string{"1K", "1.5K", "2K"}, 921600, 4624220, 10, true, true},
		{"doubao-seedream-5-0-pro-260628", []string{"1K", "1.5K", "2K"}, 921600, 4624220, 10, true, true},
		{"doubao-seedream-5-0-flash-260915", []string{"1K", "1.5K", "2K"}, 921600, 4624220, 10, true, true},
		{"doubao-seedream-5-0-lite-260128", []string{"2K", "3K", "4K"}, 3686400, 16777216, 14, false, true},
		{"doubao-seedream-5-0-260128", []string{"2K", "3K", "4K"}, 3686400, 16777216, 14, false, true},
		{"doubao-seedream-4-5-251128", []string{"2K", "4K"}, 3686400, 16777216, 14, false, false},
		{"doubao-seedream-4-0-250828", []string{"1K", "2K", "4K"}, 921600, 16777216, 14, false, false},
	}
	out := make([]ModelCapabilityProfile, 0, len(rows))
	for _, r := range rows {
		out = append(out, ModelCapabilityProfile{
			PluginKey: "doubao", Model: r.model, SizeTiers: r.presets,
			SizeFormat: "pixels_or_tier", PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`,
			MinPixels: r.minPx, MaxPixels: r.maxPx, AspectRatioLimit: 16,
			MaxRefImages: intPtr(r.maxRef), NMax: intPtr(1),
			SupportsLayerDecomposition: r.layers, SupportsOutputFormat: r.outFmt,
			SizeExample: r.presets[0],
		})
	}
	return out
}

// buildAlibabaImageProfiles mirrors QWEN_IMAGE_LIMITS and image size validation in plugins/tasks/alibaba/plugin.js.
func buildAlibabaImageProfiles() []ModelCapabilityProfile {
	type qwenRow struct {
		model        string
		maxN, maxRef int
		minRef       bool
	}
	rows := []qwenRow{
		{"qwen-image", 1, 0, false}, {"qwen-image-plus", 1, 0, false}, {"qwen-image-max", 1, 0, false},
		{"qwen-image-2.0", 6, 3, false}, {"qwen-image-2.0-pro", 6, 3, false},
		{"qwen-image-3.0", 6, 3, false}, {"qwen-image-3.0-pro", 6, 3, false},
		{"qwen-image-edit", 1, 3, true}, {"qwen-image-edit-plus", 6, 3, true}, {"qwen-image-edit-max", 6, 3, true},
		{"z-image-turbo", 1, 0, false},
	}
	out := make([]ModelCapabilityProfile, 0, len(rows)+12)
	for _, r := range rows {
		// qwen plugin enforces 512^2 <= WxH <= 2048^2, ratio <= 8; tiers 1K/2K are not accepted for qwen profile.
		p := ModelCapabilityProfile{
			PluginKey: "alibaba", Model: r.model, SizeFormat: "pixels",
			PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinPixels: 512 * 512, MaxPixels: 2048 * 2048, AspectRatioLimit: 8,
			MaxRefImages: intPtr(r.maxRef), NMax: intPtr(r.maxN), SizeExample: "1024x1024",
		}
		if r.minRef {
			p.MinRefImages = intPtr(1)
		}
		out = append(out, p)
	}
	// Wan image profiles: image27 (wan2.7-image, wan2.7-image-pro), image26, legacy, legacy_edit.
	for _, m := range []string{"wan2.7-image", "wan2.7-image-pro"} {
		maxPx := int64(2048 * 2048)
		tiers := []string{"1K", "2K"}
		if m == "wan2.7-image-pro" {
			maxPx = 4096 * 4096
			tiers = append(tiers, "4K")
		}
		out = append(out, ModelCapabilityProfile{
			PluginKey: "alibaba", Model: m, SizeTiers: tiers, SizeFormat: "pixels_or_tier",
			PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinPixels: 0, MaxPixels: maxPx, AspectRatioLimit: 8,
			MaxRefImages: intPtr(9), SizeExample: "1024x1024",
		})
	}
	out = append(out, ModelCapabilityProfile{
		PluginKey: "alibaba", Model: "wan2.6-image", SizeTiers: []string{"1K", "2K"}, SizeFormat: "pixels_or_tier",
		PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MaxPixels: 2048 * 2048, AspectRatioLimit: 4,
		MaxRefImages: intPtr(4), MinRefImages: intPtr(1), SizeExample: "1024x1024",
	})
	// Non-preview legacy t2i (profile == "legacy" && imageKey != "wan2.5-t2i-preview"):
	// plugin checks 512 <= width,height <= 1440 and does NOT apply area/ratio branch.
	// NOTE: plugin n cap for legacy is 4 (default maxN=4 in convertImage).
	for _, m := range []string{"wan2.2-t2i-flash", "wan2.2-t2i-plus", "wanx2.1-t2i-turbo", "wanx2.1-t2i-plus", "wanx2.0-t2i-turbo"} {
		out = append(out, ModelCapabilityProfile{
			PluginKey: "alibaba", Model: m, SizeFormat: "pixels",
			PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinSidePixels: 512, MaxSidePixels: 1440,
			MaxRefImages: intPtr(0), NMax: intPtr(4), SizeExample: "1024x1024",
		})
	}
	// wan2.5-t2i-preview: legacySize is false in plugin.js -> area <= 1440^2, ratio <= 4 (minPixels = 0).
	// Missing from legacy loop in previous revision; add explicitly.
	out = append(out, ModelCapabilityProfile{
		PluginKey: "alibaba", Model: "wan2.5-t2i-preview", SizeFormat: "pixels",
		PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinPixels: 0, MaxPixels: 1440 * 1440, AspectRatioLimit: 4,
		MaxRefImages: intPtr(0), NMax: intPtr(4), SizeExample: "1024x1024",
	})
	// wan2.6-t2i (profile == "t2i"): ratio <= 4, minPixels = 0, maxPixels = 1440^2, maxRef = 0, n <= 4.
	out = append(out, ModelCapabilityProfile{
		PluginKey: "alibaba", Model: "wan2.6-t2i", SizeFormat: "pixels",
		PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinPixels: 0, MaxPixels: 1440 * 1440, AspectRatioLimit: 4,
		MaxRefImages: intPtr(0), NMax: intPtr(4), SizeExample: "1024x1024",
	})
	// wan2.5-i2i-preview (profile == "legacy_edit"): 1..3 reference images required; pixels < 1440*1440? Verified by engine below.
	out = append(out, ModelCapabilityProfile{
		PluginKey: "alibaba", Model: "wan2.5-i2i-preview", SizeFormat: "pixels",
		PixelPattern: `^[1-9]\d{2,4}x[1-9]\d{2,4}$`, MinPixels: 0, MaxPixels: 1280 * 1280, AspectRatioLimit: 4,
		MaxRefImages: intPtr(3), MinRefImages: intPtr(1), NMax: intPtr(4), SizeExample: "1024x1024",
	})
	out = append(out, ModelCapabilityProfile{
		PluginKey: "alibaba", Model: "wanx2.1-imageedit", SizeFormat: "pixels",
		MaxRefImages: intPtr(1), MinRefImages: intPtr(1), UnsupportedFields: []string{"size"},
	})
	return out
}

// buildAlibabaVideoProfiles mirrors WAN_MODELS in plugins/tasks/alibaba/plugin.js.
func buildAlibabaVideoProfiles() []ModelCapabilityProfile {
	type row struct {
		model     string
		maxDur    int
		durations []int
		res       []string
	}
	p := func(s ...string) []string { return s }
	ip := func(ns ...int) []int { return ns }
	rows := []row{
		{"wan3.0-video", 30, nil, p("480P", "720P", "1080P")},
		{"wan3.0-video-prime", 30, nil, p("480P", "720P", "1080P")},
		{"happywan", 45, nil, p("480P", "720P", "1080P")},
		{"wan2.7-t2v", 15, nil, p("720P", "1080P")},
		{"wan2.7-i2v", 15, nil, p("720P", "1080P")},
		{"wan2.6-t2v", 15, nil, p("720P", "1080P")},
		{"wan2.6-t2v-us", 0, ip(5, 10, 15), p("720P", "1080P")},
		{"wan2.6-i2v", 15, nil, p("720P", "1080P")},
		{"wan2.6-i2v-flash", 15, nil, p("720P", "1080P")},
		{"wan2.6-i2v-us", 0, ip(5, 10, 15), p("720P", "1080P")},
		{"wan2.5-t2v-preview", 0, ip(5, 10), p("480P", "720P", "1080P")},
		{"wan2.5-i2v-preview", 0, ip(5, 10), p("480P", "720P", "1080P")},
		{"wan2.2-t2v-plus", 0, ip(5), p("480P", "1080P")},
		{"wan2.2-i2v-flash", 0, ip(5), p("480P", "720P", "1080P")},
		{"wan2.2-i2v-plus", 0, ip(5), p("480P", "1080P")},
		{"wan2.2-kf2v-flash", 0, ip(5), p("480P", "720P", "1080P")},
		{"wan2.2-s2v", 0, nil, p("480P", "720P")},
		{"wanx2.1-t2v-plus", 0, ip(5), p("720P")},
		{"wanx2.1-t2v-turbo", 0, ip(5), p("480P", "720P")},
		{"wanx2.1-i2v-plus", 0, ip(5), p("720P")},
		{"wanx2.1-i2v-turbo", 0, ip(3, 4, 5), p("480P", "720P")},
	}
	out := make([]ModelCapabilityProfile, 0, len(rows))
	for _, r := range rows {
		c := ModelCapabilityProfile{PluginKey: "alibaba", Model: r.model, Resolutions: r.res, Durations: r.durations, AcceptedRatios: []string{"16:9", "9:16", "1:1", "4:3", "3:4"}}
		if r.maxDur > 0 {
			c.DurationMax = intPtr(r.maxDur)
		} else if len(r.durations) > 0 {
			maxD := slices.Max(r.durations)
			c.DurationMax = &maxD
		}
		out = append(out, c)
	}
	return out
}

// buildHailuoVideoProfiles mirrors H3_SPECS and validateHailuoCombo in plugins/tasks/hailuo/plugin.js.
func buildHailuoVideoProfiles() []ModelCapabilityProfile {
	minD, maxD := 4, 15
	min5 := 5
	return []ModelCapabilityProfile{
		{PluginKey: "hailuo", Model: "MiniMax-H3", Resolutions: []string{"768P", "2K"}, DurationMin: &minD, DurationMax: &maxD},
		{PluginKey: "hailuo", Model: "MiniMax-H3-Max", Resolutions: []string{"480P", "768P"}, DurationMin: &min5, DurationMax: &maxD},
		{PluginKey: "hailuo", Model: "MiniMax-Hailuo-2.3", Resolutions: []string{"768P", "1080P"}, Durations: []int{6, 10}, DurationMax: intPtr(10)},
		{PluginKey: "hailuo", Model: "MiniMax-Hailuo-2.3-Fast", Resolutions: []string{"768P", "1080P"}, Durations: []int{6, 10}, DurationMax: intPtr(10)},
		{PluginKey: "hailuo", Model: "MiniMax-Hailuo-02", Resolutions: []string{"768P", "1080P"}, Durations: []int{6, 10}, DurationMax: intPtr(10)},
		{PluginKey: "hailuo", Model: "T2V-01-Director", Durations: []int{6}, DurationMax: intPtr(6)},
		{PluginKey: "hailuo", Model: "T2V-01", Durations: []int{6}, DurationMax: intPtr(6)},
		{PluginKey: "hailuo", Model: "I2V-01-Director", Durations: []int{6}, DurationMax: intPtr(6)},
		{PluginKey: "hailuo", Model: "I2V-01-live", Durations: []int{6}, DurationMax: intPtr(6)},
		{PluginKey: "hailuo", Model: "I2V-01", Durations: []int{6}, DurationMax: intPtr(6)},
		{PluginKey: "hailuo", Model: "S2V-01", Durations: []int{6}, DurationMax: intPtr(6)},
	}
}

var pluginCapabilityProfiles = buildAllPluginCapabilityProfiles()

func buildDoubaoVideoProfiles() []ModelCapabilityProfile {
	// Resolutions come dynamically from plugin.Meta.UsageForModel; only maxDuration
	// (enforced/estimated by plugin videoProfile) is supplemented here.
	rows := []struct {
		model string
		max   int
	}{
		{"doubao-seedance-1-0-pro-250528", 12},
		{"doubao-seedance-1-0-lite-t2v", 12},
		{"doubao-seedance-1-0-lite-i2v", 12},
		{"doubao-seedance-1-5-pro-251215", 12},
		{"doubao-seedance-2-0-260128", 15},
		{"doubao-seedance-2-0-fast-260128", 15},
		{"doubao-seedance-2-0-mini-260615", 15},
		{"doubao-seedance-2-5-260628", 30},
	}
	out := make([]ModelCapabilityProfile, 0, len(rows))
	for _, r := range rows {
		out = append(out, ModelCapabilityProfile{PluginKey: "doubao", Model: r.model, DurationMax: intPtr(r.max)})
	}
	return out
}

func buildAllPluginCapabilityProfiles() []ModelCapabilityProfile {
	out := buildDoubaoImageProfiles()
	out = append(out, buildDoubaoVideoProfiles()...)
	out = append(out, buildAlibabaImageProfiles()...)
	out = append(out, buildAlibabaVideoProfiles()...)
	out = append(out, buildHailuoVideoProfiles()...)
	return out
}

// pluginProfileKey indexes capability profiles by plugin key + ASCII-folded model.
func pluginProfileKey(pluginKey, model string) string {
	return pluginKey + "\x00" + strings.ToLower(strings.TrimSpace(model))
}

var pluginProfileIndex = buildPluginProfileIndex()

func buildPluginProfileIndex() map[string]ModelCapabilityProfile {
	out := make(map[string]ModelCapabilityProfile, len(pluginCapabilityProfiles))
	for _, p := range pluginCapabilityProfiles {
		out[pluginProfileKey(p.PluginKey, p.Model)] = p
	}
	return out
}

// builtinPluginProfileForModel looks up an exact (non-mapping-guessed) plugin
// capability profile from a known declared plugin model spelling.
func builtinPluginProfileForModel(pluginKey, declaredModel string) (ModelCapabilityProfile, bool) {
	p, ok := pluginProfileIndex[pluginProfileKey(pluginKey, declaredModel)]
	if ok || pluginKey != "alibaba" {
		return p, ok
	}
	// Alibaba modelKey(): strip -YYYY-MM-DD suffix and normalize wan2.1- to wanx2.1-.
	key := alibabaDateSuffix.ReplaceAllString(declaredModel, "")
	key = strings.Replace(key, "wan2.1-", "wanx2.1-", 1)
	p, ok = pluginProfileIndex[pluginProfileKey(pluginKey, key)]
	return p, ok
}
