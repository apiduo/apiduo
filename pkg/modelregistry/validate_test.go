package modelregistry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestValidateParamsStrictTypingAndBounds(t *testing.T) {
	tpl, ok := GetTemplate("images.generate@1")
	require.True(t, ok)
	tpl.Params["quality"] = ParamSpec{Type: "integer", Enum: []any{1, 2}, Min: new(float64(1)), Max: new(float64(2)), Note: "quality enum"}
	sizeP := tpl.Params["size"]
	sizeP.Pattern = `^\d+x\d+$`
	tpl.Params["size"] = sizeP
	imgP := tpl.Params["image"]
	imgP.MaxItems = new(2)
	tpl.Params["image"] = imgP
	eff, issues := Resolve(tpl, Delta{Async: new(true)})
	require.Empty(t, issues)

	// 1. Non-numeric string on numeric bounds must fail (checkExtra bypass regression).
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "n": "abc"}, ValidateOpts{})
	require.NotEmpty(t, issues)
	assert.Equal(t, "PARAM_INVALID_TYPE", issues[0].Code)

	// 2. enum [1,2] given string "1" must be rejected.
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "quality": "1"}, ValidateOpts{})
	require.NotEmpty(t, issues)
	assert.Equal(t, "PARAM_OUT_OF_RANGE", issues[0].Code)
	// exact integer 1 accepted.
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "quality": 1}, ValidateOpts{})
	assert.Empty(t, issues)

	// 3. Async n.max=1 and response_format only url.
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "n": 2}, ValidateOpts{})
	require.NotEmpty(t, issues)
	assert.Equal(t, "PARAM_OUT_OF_RANGE", issues[0].Code)
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "response_format": "b64_json"}, ValidateOpts{})
	require.NotEmpty(t, issues)

	// 4. max_items, max_chars rune count, pattern, defaults.
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "image": []any{"a", "b", "c"}}, ValidateOpts{AllowSingleStringImage: true})
	require.NotEmpty(t, issues)
	issues = ValidateParams(*eff, map[string]any{"model": "m", "prompt": "ok", "size": "large"}, ValidateOpts{})
	require.NotEmpty(t, issues)

	// Defaults applied only to declared params with default.
	body := map[string]any{"model": "m", "prompt": "ok"}
	issues = ValidateParams(*eff, body, ValidateOpts{ApplyDefaults: true})
	require.Empty(t, issues)
	assert.Equal(t, float64(1), body["n"])
	_, hasImageDefault := body["image"]
	assert.False(t, hasImageDefault)

	// model_selector none forbids model in body.
	search, _ := GetTemplate("tools.search@1")
	seff, _ := Resolve(search, Delta{})
	issues = ValidateParams(*seff, map[string]any{"model": "x", "query": "hi"}, ValidateOpts{})
	require.NotEmpty(t, issues)
	assert.Equal(t, "MODEL_FORBIDDEN", issues[0].Code)
}

func TestParamSpecNewFieldsAndMinItemsTightening(t *testing.T) {
	tpl, _ := GetTemplate("images.generate@1")
	d, issues := DecodeDelta([]byte(`{"params":{"image":{"min_items":2,"max_items":5,"enum_labels":{"a":{"en":"A"}}},"size":{"value_format":"pixels"}}}`))
	require.Empty(t, issues)
	// image enum_labels invalid because enum is nil -> drop labels in resolve? Labels key not in enum: should error.
	_, issues = Resolve(tpl, d)
	require.NotEmpty(t, issues)

	d2, issues := DecodeDelta([]byte(`{"params":{"image":{"min_items":2,"max_items":5},"size":{"value_format":"pixels"}}}`))
	require.Empty(t, issues)
	eff, issues := Resolve(tpl, d2)
	require.Empty(t, issues)
	require.NotNil(t, eff.Params["image"].MinItems)
	assert.Equal(t, 2, *eff.Params["image"].MinItems)
	assert.Equal(t, "pixels", eff.Params["size"].ValueFormat)

	// min_items cannot loosen below template min_items (messages array min_items=1 -> min_items stays >=1; min_chars loosen rejected).
	prompt := tpl
	prompt.Params["prompt"] = ParamSpec{Type: "string", MinChars: new(10)}
	_, issues = Resolve(prompt, Delta{Params: map[string]ParamSpec{"prompt": {MinChars: new(5)}}})
	require.NotEmpty(t, issues)
	assert.Equal(t, "RANGE_LOOSENS", issues[0].Code)

	// Example exported and JSON-marshaled; no "..." placeholders.
	images, _ := GetTemplate("video.ark.create@1")
	veff, _ := Resolve(images, Delta{})
	ex := Example(*veff, "m")
	assert.NotEqual(t, "...", ex["content"])
	_, hasQuality := ex["quality"]
	assert.False(t, hasQuality)
}

func TestValidateParamsOpenEnumPresetsDefaultsAndPixelBounds(t *testing.T) {
	tpl, ok := GetTemplate("images.generate@1")
	require.True(t, ok)
	minArea, maxArea := int64(921600), int64(4624220)
	maxAR := 16.0
	facts := ModelFacts{
		AllowedEnums:      map[string][]any{"size": {"1K", "1.5K", "2K"}},
		PixelBounds:       map[string][2]int64{"size": {minArea, maxArea}},
		Patterns:          map[string]string{"size": `^[1-9]\d{2,4}x[1-9]\d{2,4}$`},
		EnumOpen:          map[string]bool{"size": true},
		AspectRatioLimits: map[string]float64{"size": maxAR},
		ParameterExamples: map[string]any{"size": "1K"},
		Provenance:        []string{"plugin_facts"},
	}
	eff, issues, _ := ResolveForModel(tpl, Delta{}, facts)
	require.Empty(t, issues)

	// Preset values in enum pass even though pattern only describes WxH.
	for _, s := range []string{"1K", "1.5K", "2K", "1360x768", "1024x1024"} {
		got := ValidateParams(*eff, map[string]any{"model": "m", "prompt": "cat", "size": s}, ValidateOpts{})
		assert.Empty(t, got, "size=%q must be accepted", s)
	}
	// Tier outside enum is rejected; out-of-area pixel string is rejected.
	assert.NotEmpty(t, ValidateParams(*eff, map[string]any{"model": "m", "prompt": "cat", "size": "4K"}, ValidateOpts{}))
	assert.NotEmpty(t, ValidateParams(*eff, map[string]any{"model": "m", "prompt": "cat", "size": "100x100"}, ValidateOpts{}))

	// Explicit delta default "1K" (a preset) must not conflict with the pixel pattern.
	effDef, defIssues, _ := ResolveForModel(tpl, Delta{Params: map[string]ParamSpec{"size": {Default: "1K"}}}, facts)
	require.Empty(t, defIssues, "preset default must be valid under enum_open")
	require.NotNil(t, effDef)

	// Side bounds (alibaba legacy): minSide=512, maxSide=1440, maxAspect=4 (max 16 when unset).
	sideTpl, ok := GetTemplate("images.generate@1")
	require.True(t, ok)
	_ = sideTpl
	sf := ModelFacts{
		SideBounds: map[string][2]int64{"size": {512, 1440}},
	}
	effSide, _, _ := ResolveForModel(tpl, Delta{}, sf)
	assert.Empty(t, ValidateParams(*effSide, map[string]any{"model": "m", "prompt": "x", "size": "512x1440"}, ValidateOpts{}))
	assert.NotEmpty(t, ValidateParams(*effSide, map[string]any{"model": "m", "prompt": "x", "size": "2000x720"}, ValidateOpts{}))
	assert.NotEmpty(t, ValidateParams(*effSide, map[string]any{"model": "m", "prompt": "x", "size": "256x1024"}, ValidateOpts{}))
	// Overflow-safe check for absurd digit strings
	assert.False(t, effSide.Params["size"].acceptsPixels("9999999999x9999999999"))

	// Pixel ratio check with custom MaxAspectRatio=4
	mar := 4.0
	sf2 := ModelFacts{
		SideBounds:        map[string][2]int64{"size": {0, 1440}},
		AspectRatioLimits: map[string]float64{"size": mar},
	}
	effAR, _, _ := ResolveForModel(tpl, Delta{}, sf2)
	assert.Empty(t, ValidateParams(*effAR, map[string]any{"model": "m", "prompt": "x", "size": "400x100"}, ValidateOpts{}))
	assert.NotEmpty(t, ValidateParams(*effAR, map[string]any{"model": "m", "prompt": "x", "size": "600x100"}, ValidateOpts{}))

	// min_items>=1 from facts marks the array required.
	imgP := effSide.Params["image"]
	imgP.MaxItems = new(3)
	effSide.Params["image"] = imgP
	effReq, _, _ := ResolveForModel(tpl, Delta{}, ModelFacts{MinItems: map[string]int{"image": 1}})
	require.Contains(t, effReq.Required, "image")
	issReq := ValidateParams(*effReq, map[string]any{"model": "m", "prompt": "x"}, ValidateOpts{})
	assert.NotEmpty(t, issReq, "image min_items=1 must reject missing image")
}

func TestSafePathModelNameRejectsSeparatorsAndTraversal(t *testing.T) {
	for _, bad := range []string{"", " ", "a/b", "a\\b", "a:b", "../a", "a..b", " a", "a ", "a\nb", "a\x00b"} {
		assert.False(t, SafePathModelName(bad), "expected %q unsafe", bad)
	}
	for _, ok := range []string{"gemini-2.5-pro", "gemini_2.0_flash-exp", "models.v2", "alias %2F"} {
		assert.True(t, SafePathModelName(ok), "expected %q safe", ok)
	}
}

func TestValidateParamsRejectsExplicitNullOnRequiredFields(t *testing.T) {
	tpl, ok := GetTemplate("chat.completions@1")
	require.True(t, ok)
	eff, _, _ := ResolveForModel(tpl, Delta{}, ModelFacts{})
	iss := ValidateParams(*eff, map[string]any{"model": "m", "messages": nil}, ValidateOpts{})
	require.NotEmpty(t, iss, "messages:null must fail on required param")
	assert.Equal(t, "PARAM_INVALID_TYPE", iss[0].Code)

	// Optional param with null remains allowed (clients clearing optional fields).
	issOpt := ValidateParams(*eff, map[string]any{"model": "m", "messages": []any{}, "temperature": nil}, ValidateOpts{})
	for _, i := range issOpt {
		assert.NotEqual(t, "temperature", i.Field)
	}
}
