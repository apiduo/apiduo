package mcp

import (
	"encoding/json"
	"errors"
	mcpsdk "github.com/modelcontextprotocol/go-sdk/mcp"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMCPErrorsStrictTypingViaCheckExtra(t *testing.T) {
	m := modelView{
		ID: "m", Kind: "image",
		Params: map[string]ParamSpec{
			"quality":   {Enum: []any{float64(1), float64(2)}, Note: "level"},
			"duration":  {Min: ptrFloat(1), Max: ptrFloat(10)},
			"image":     {MinItems: ptrInt(1), MaxItems: ptrInt(4)},
			"watermark": {Type: "boolean"},
		},
	}
	// enum [1,2] rejects string "1" via strict checkExtra.
	assert.Error(t, checkExtra(m, "quality", "1"))
	assert.NoError(t, checkExtra(m, "quality", float64(1)))
	// Non-numeric "abc" on min/max numeric param rejected (was bypassed before).
	assert.Error(t, checkExtra(m, "duration", "abc"))
	assert.Error(t, checkExtra(m, "duration", "5"))
	// Boolean strict.
	assert.Error(t, checkExtra(m, "watermark", "true"))
	assert.NoError(t, checkExtra(m, "watermark", true))
	// Unknown param checkExtra stays permissive only when undeclared; buildPayload rejects undeclared via Extra allowlist.
	assert.NoError(t, checkExtra(m, "undeclared_param", "whatever"))
}

func ptrInt(v int) *int { return &v }

func TestAdminPreviewCardEqualsProtocolCard(t *testing.T) {
	p := ModelProfile{
		ModelId: "mock-image-model", Kind: "image", Enabled: true, Async: false,
		MaxRefImages: ptrInt(2), Summary: "custom summary", Cost: "$0.01",
		Parameters: `{"size":{"enum":["1024x1024"],"default":"1024x1024"}}`,
		Version:    3, Priority: 10,
	}
	adminCard := ModelCard(p)
	protocolCard := viewFromProfile(p).card()
	assert.Equal(t, protocolCard["id"], adminCard["id"])
	assert.Equal(t, protocolCard["model_id"], adminCard["model_id"])
	assert.Equal(t, protocolCard["kind"], adminCard["kind"])
	assert.Equal(t, protocolCard["execution"], adminCard["execution"])
	assert.Equal(t, protocolCard["parameters"], adminCard["parameters"])
}

func TestCatalogVersionIncludesContractProjection(t *testing.T) {
	base := modelView{ID: "m1", Kind: "image", Version: 1, Enabled: true, Params: map[string]ParamSpec{
		"size": {Enum: []any{"1K"}},
	}}
	v1 := catalogVersionOf([]modelView{base})
	base.Params["size"] = ParamSpec{Enum: []any{"1K", "2K"}}
	v2 := catalogVersionOf([]modelView{base})
	assert.NotEqual(t, v1, v2, "contract enum change must change catalog_version even when profile row version is unchanged")
}

func TestMCPOperationKindMapping(t *testing.T) {
	assert.Equal(t, "image", operationToKind("images.generate"))
	assert.Equal(t, "video", operationToKind("video.ark.create"))
	assert.Equal(t, "audio", operationToKind("audio.speech"))
	assert.Equal(t, "search", operationToKind("tools.search"))
	assert.Equal(t, "fetch", operationToKind("tools.fetch"))
	assert.Empty(t, operationToKind("chat.completions"))
}

func TestModelCatalogHardConstraintValidation(t *testing.T) {
	// Test buildPayloadFromContract when contract params declare max_items, strict enum, and async n=1.
	sum := modelregistrySummaryForImageContract(t)
	m := modelView{
		ID: "seedream-contract", Kind: "image", Async: true, HasContract: true,
		ContractSummary: &sum, ContractModelSelector: "body",
	}
	applyContractToView(&m, sum, "", "desc")

	// n>1 on async contract rejected with CodeParamOutOfRange.
	nTwo := 2
	_, err := buildPayload(m, generateInput{Prompt: "cat", N: &nTwo}, nil)
	require.Error(t, err)
	var pe *paramError
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, CodeParamOutOfRange, pe.Code)

	// Non-numeric n via Extra rejected with PARAM_INVALID.
	_, err = buildPayload(m, generateInput{Prompt: "cat", Extra: map[string]any{"n": "abc"}}, nil)
	require.Error(t, err)
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, CodeParamInvalid, pe.Code)

	// Oversized reference images rejected (plugin max 10).
	refs := make([]string, 11)
	for i := range refs {
		refs[i] = "https://example.com/x.png"
	}
	_, err = buildPayload(m, generateInput{Prompt: "cat"}, refs)
	require.Error(t, err)
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, CodeRefImagesExceed, pe.Code)

	// Valid call builds contract body with size, image array, and no model_selector leakage.
	p, err := buildPayload(m, generateInput{Prompt: "cat", Size: "2K"}, []string{"https://example.com/x.png", "https://example.com/y.png"})
	require.NoError(t, err)
	assert.Equal(t, "seedream-contract", p["model"])
	assert.Equal(t, "cat", p["prompt"])
	assert.Equal(t, "2K", p["size"])
	_, hasContent := p["content"]
	assert.False(t, hasContent)
}

var _ = model.Model{}

func modelregistrySummaryForImageContract(t *testing.T) modelregistry.ContractSummary {
	t.Helper()
	tpl, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	facts := modelregistry.ModelFacts{
		MaxItems:     map[string]int{"image": 10},
		AllowedEnums: map[string][]any{"size": {"1K", "2K"}},
		Provenance:   []string{"plugin_facts"},
	}
	eff, issues, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, facts)
	require.Empty(t, issues)
	s, issues := modelregistry.BuildSummary(*eff, "seedream-contract")
	require.Empty(t, issues)
	// Force async for this contract test.
	tplAsync := true
	d, _ := modelregistry.DecodeDelta([]byte(`{"async":true}`))
	_ = tplAsync
	effAsync, issues, _ := modelregistry.ResolveForModel(tpl, d, facts)
	require.Empty(t, issues)
	s, _ = modelregistry.BuildSummary(*effAsync, "seedream-contract")
	return s
}

func TestMCPGovernanceCapsNeverLoosenedByContract(t *testing.T) {
	maxRef := 3
	maxPrompt := 120
	// Contract has image max_items=10 and prompt without max_chars.
	tpl, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	facts := modelregistry.ModelFacts{MaxItems: map[string]int{"image": 10}}
	eff, issues, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, facts)
	require.Empty(t, issues)
	s, _ := modelregistry.BuildSummary(*eff, "m-gov")
	// Case A: contract declares image param without max_items (unknown ceiling) while MCP caps refs at 3 -> governance cap must survive.
	sNoMaxItems := s
	sNoMaxItems.Params = map[string]modelregistry.EffectiveParam{}
	for k, v := range s.Params {
		sNoMaxItems.Params[k] = v
	}
	imgNoMax := sNoMaxItems.Params["image"]
	imgNoMax.MaxItems = nil
	sNoMaxItems.Params["image"] = imgNoMax
	v := modelView{
		ID: "m-gov", Kind: "image", Enabled: true,
		MaxRefImages: &maxRef, MaxPromptChars: &maxPrompt,
	}
	applyContractToView(&v, sNoMaxItems, "", "")
	require.NotNil(t, v.MaxRefImages, "governance MaxRefImages must survive when contract has image param without max_items")
	assert.Equal(t, 3, *v.MaxRefImages)
	require.NotNil(t, v.Params["image"].MaxItems)
	assert.Equal(t, 3, *v.Params["image"].MaxItems)
	require.NotNil(t, v.MaxPromptChars)
	assert.Equal(t, 120, *v.MaxPromptChars)

	// Case B: contract omits image param entirely -> wire cannot carry reference images (whitelist strips undeclared keys).
	// Effective MaxRefImages must be 0 (never advertise 3 on the card and silently drop refs on the wire).
	delete(sNoMaxItems.Params, "image")
	vNoImg := modelView{ID: "m-gov-noimg", Kind: "image", Enabled: true, MaxRefImages: &maxRef}
	applyContractToView(&vNoImg, sNoMaxItems, "", "")
	require.NotNil(t, vNoImg.MaxRefImages)
	assert.Equal(t, 0, *vNoImg.MaxRefImages)
	_, errRef := buildPayloadFromContract(vNoImg, generateInput{Prompt: "cat"}, []string{"https://example.com/a.png"})
	assert.Error(t, errRef, "passing refs when contract has no image param must error, never silently drop")

	// Governance stricter than contract: MaxRefImages=3 while contract max_items=10 -> effective MaxItems=3 in v.Params too.
	s2 := s
	img := s.Params["image"]
	_ = img
	tpl2, _ := modelregistry.GetTemplate("images.generate@1")
	eff2, _, _ := modelregistry.ResolveForModel(tpl2, modelregistry.Delta{}, facts)
	s3, _ := modelregistry.BuildSummary(*eff2, "m-gov2")
	s2 = s3
	v2 := modelView{ID: "m-gov2", Kind: "image", MaxRefImages: &maxRef, MaxPromptChars: &maxPrompt}
	applyContractToView(&v2, s2, "", "")
	require.NotNil(t, v2.Params["image"].MaxItems)
	assert.Equal(t, 3, *v2.Params["image"].MaxItems, "ValidateParams on Params[image].MaxItems must reject >3")

	// And contract tighter than governance: MaxItems=2 in contract -> effective 2 (never widened to 3).
	d, _ := modelregistry.DecodeDelta([]byte(`{"params":{"image":{"max_items":2}}}`))
	eff3, issues, _ := modelregistry.ResolveForModel(tpl2, d, facts)
	require.Empty(t, issues)
	s4, _ := modelregistry.BuildSummary(*eff3, "m-gov3")
	v3 := modelView{ID: "m-gov3", Kind: "image", MaxRefImages: &maxRef}
	applyContractToView(&v3, s4, "", "")
	assert.Equal(t, 2, *v3.MaxRefImages)
	assert.Equal(t, 2, *v3.Params["image"].MaxItems)
}

func TestMCPContractThreeWayConsistencyAndNoSilentParamDrop(t *testing.T) {
	tpl, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	facts := modelregistry.ModelFacts{
		AllowedEnums:      map[string][]any{"size": {"1K", "2K"}},
		PixelBounds:       map[string][2]int64{"size": {921600, 4624220}},
		Patterns:          map[string]string{"size": `^[1-9]\d{2,4}x[1-9]\d{2,4}$`},
		EnumOpen:          map[string]bool{"size": true},
		ParameterExamples: map[string]any{"size": "1K"},
		MaxItems:          map[string]int{"image": 5},
		EnumLabels: map[string]map[string]modelregistry.LocalizedText{
			"size": {"1K": {"zh": "1K 标清", "en": "1K"}},
		},
	}
	eff, issues, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, facts)
	require.Empty(t, issues)
	sum := modelregistry.SummaryFor(*eff, "m-three-way")
	sum.Source = "contract"

	v := modelView{ID: "m-three-way", Kind: "image", Enabled: true, MaxPromptChars: new(500)}
	applyContractToView(&v, sum, "", "")
	v.InputSchema = modelregistry.JSONSchema(effectiveParamsForView(v))

	// 1. v.Params[size] and ContractSummary.Params[size] and input_schema must agree on enum_open & bounds.
	assert.True(t, v.Params["size"].EnumOpen)
	assert.True(t, v.ContractSummary.Params["size"].EnumOpen)
	require.NotNil(t, v.Params["size"].MinPixels)
	assert.EqualValues(t, 921600, *v.Params["size"].MinPixels)

	props := v.InputSchema["properties"].(map[string]any)
	sizeSchema := props["size"].(map[string]any)
	assert.NotContains(t, sizeSchema, "enum", "open enum must not render a closed enum key")
	assert.Contains(t, sizeSchema, "anyOf", "open enum renders anyOf in JSON schema")

	// UI metadata must be readable in both MCP input_schema and MCPParameters (same snake_case keys).
	mcpFields := modelregistry.MCPParameters(*eff)
	for _, key := range []string{"ui_control", "semantic", "value_format", "enum_open", "enum_labels", "min_pixels", "max_pixels"} {
		assert.Equal(t, mcpFields["size"].(map[string]any)[key], sizeSchema[key], "input_schema vs MCPParameters mismatch on %s", key)
		assert.NotNil(t, sizeSchema[key], "expected %s in input_schema", key)
	}

	// 2. Valid pixel size (1360x768, outside preset enum) must compile and pass through!
	bodyPx, errPx := buildPayloadFromContract(v, generateInput{Prompt: "cat", Size: "1360x768"}, nil)
	require.NoError(t, errPx, "valid pixel size must pass MCP ValidateParams")
	assert.Equal(t, "1360x768", bodyPx["size"])

	// Preset tier "1K" also passes.
	bodyTier, errTier := buildPayloadFromContract(v, generateInput{Prompt: "cat", Size: "1K"}, nil)
	require.NoError(t, errTier)
	assert.Equal(t, "1K", bodyTier["size"])

	// Invalid tier "4K" rejected.
	_, errBad := buildPayloadFromContract(v, generateInput{Prompt: "cat", Size: "4K"}, nil)
	assert.Error(t, errBad)

	// 3. n=2 when n param absent from contract -> explicit error, never silently defaulted to 1.
	vNoN := modelView{ID: "m-no-n", Kind: "image"}
	sumNoN := sum
	sumNoN.Params = map[string]modelregistry.EffectiveParam{}
	for k, val := range sum.Params {
		if k != "n" {
			sumNoN.Params[k] = val
		}
	}
	applyContractToView(&vNoN, sumNoN, "", "")
	_, errN := buildPayloadFromContract(vNoN, generateInput{Prompt: "cat", N: new(2)}, nil)
	assert.Error(t, errN, "n=2 with no n param in contract must fail explicitly")
}

func TestMCPNeverSilentlyDropsPromptAndPreservesContentRoles(t *testing.T) {
	tpl, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	eff, _, _ := modelregistry.ResolveForModel(tpl, modelregistry.Delta{}, modelregistry.ModelFacts{})
	sum := modelregistry.SummaryFor(*eff, "m-no-prompt")
	sum.Source = "contract"
	delete(sum.Params, "prompt")
	v := modelView{ID: "m-no-prompt", Kind: "image"}
	applyContractToView(&v, sum, "", "")

	_, err := buildPayloadFromContract(v, generateInput{Prompt: "cat in hat"}, nil)
	require.Error(t, err, "contract without prompt param + non-empty Prompt must error, never silently drop prompt")
	_, errEmpty := buildPayloadFromContract(v, generateInput{Prompt: "   "}, nil)
	// Whitespace prompt is empty in practical terms; only non-empty must error.
	_ = errEmpty

	// Ark content roles preserved: first_frame and last_frame roles survive compilation.
	vtpl, ok := modelregistry.GetTemplate("video.ark.create@1")
	require.True(t, ok)
	veff, _, _ := modelregistry.ResolveForModel(vtpl, modelregistry.Delta{}, modelregistry.ModelFacts{})
	vsum := modelregistry.SummaryFor(*veff, "m-vid-roles")
	vsum.Source = "contract"
	vv := modelView{ID: "m-vid-roles", Kind: "video"}
	applyContractToView(&vv, vsum, "", "")

	args, _ := json.Marshal(map[string]any{
		"prompt": "animate",
		"content": []any{
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/first.png"}, "role": "first_frame"},
			map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/last.png"}, "role": "last_frame"},
		},
	})
	in := generateInput{Prompt: "animate"}
	absorbUndeclaredParams(&mcpsdk.CallToolRequest{Params: &mcpsdk.CallToolParamsRaw{Arguments: args}}, &in)
	body, errV := buildPayloadFromContract(vv, in, nil)
	require.NoError(t, errV)
	contentArr, ok := body["content"].([]map[string]any)
	require.True(t, ok, "content must be []map[string]any, got %T", body["content"])
	var roles []string
	for _, p := range contentArr {
		if p["type"] == "image_url" {
			roles = append(roles, p["role"].(string))
		}
	}
	assert.Equal(t, []string{"first_frame", "last_frame"}, roles, "caller-specified first_frame/last_frame roles must never be flattened to reference_image")

	// Unroled image parts default to reference_image.
	args2, _ := json.Marshal(map[string]any{
		"content": []any{map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/ref.png"}}},
	})
	in2 := generateInput{}
	absorbUndeclaredParams(&mcpsdk.CallToolRequest{Params: &mcpsdk.CallToolParamsRaw{Arguments: args2}}, &in2)
	body2, errV2 := buildPayloadFromContract(vv, in2, nil)
	require.NoError(t, errV2)
	for _, p := range body2["content"].([]map[string]any) {
		if p["type"] == "image_url" {
			assert.Equal(t, "reference_image", p["role"])
		}
	}
}
