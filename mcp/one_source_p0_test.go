package mcp

import (
	"errors"
	"testing"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func buildImageSummaryForTest(t *testing.T, tplID string, delta modelregistry.Delta, facts modelregistry.ModelFacts, source, evidence string) modelregistry.ContractSummary {
	t.Helper()
	tpl, ok := modelregistry.GetTemplate(tplID)
	require.True(t, ok)
	eff, issues, _ := modelregistry.ResolveForModel(tpl, delta, facts)
	require.Empty(t, issues)
	sum, issues := modelregistry.BuildSummary(*eff, "test-model")
	require.Empty(t, issues)
	sum.Source = source
	sum.Evidence = evidence
	return sum
}

func TestTemplateContractPreservesProfileExtensionsAndTightensNMax(t *testing.T) {
	sum := buildImageSummaryForTest(t, "images.generate@1", modelregistry.Delta{}, modelregistry.ModelFacts{}, "template", "configured")

	profile := ModelProfile{
		ModelId: "flux-like", Kind: "image", Enabled: true,
		MaxRefImages: ptrInt(4),
		Parameters:   `{"aspect_ratio":{"enum":["1:1","16:9"]},"resolution":{"enum":["1k","2k"],"default":"1k"},"n":{"min":1,"max":2},"watermark":{"type":"boolean"}}`,
		Cost:         "$0.20/次",
	}
	v := viewFromProfile(profile)
	require.Contains(t, v.Params, "aspect_ratio")
	// Simulate synchronous template summary (async=false).
	sum.Async = false
	applyContractToView(&v, sum, "$0.02/次", "desc")

	require.Contains(t, v.Params, "aspect_ratio")
	require.Contains(t, v.Params, "resolution")
	require.Contains(t, v.ContractSummary.Params, "aspect_ratio")

	nMax := v.Params["n"].Max
	require.NotNil(t, nMax)
	assert.EqualValues(t, 2, *nMax)
	assert.NotNil(t, v.MaxRefImages)
	assert.LessOrEqual(t, *v.MaxRefImages, 4)

	in := generateInput{Prompt: "cat", Extra: map[string]any{"aspect_ratio": "16:9", "resolution": "1k", "watermark": true}}
	body, err := buildPayload(v, in, nil)
	require.NoError(t, err)
	assert.Equal(t, "16:9", body["aspect_ratio"])
	assert.Equal(t, "1k", body["resolution"])
	assert.Equal(t, true, body["watermark"])

	// Omitting resolution must NOT inject profile default "1k" into wire body.
	bodyOmitted, err := buildPayload(v, generateInput{Prompt: "cat"}, nil)
	require.NoError(t, err)
	_, hasRes := bodyOmitted["resolution"]
	assert.False(t, hasRes, "profile extension default must never be auto-injected when caller omitted it")

	_, err = buildPayload(v, generateInput{Prompt: "cat", Extra: map[string]any{"aspect_ratio": "99:1"}}, nil)
	require.Error(t, err)
	var pe *paramError
	require.True(t, errors.As(err, &pe))
	assert.Equal(t, CodeParamOutOfRange, pe.Code)
}

func TestTemplateContractPreservesWatermarkDefaultFalseNotAppliedOnOmittedUnlessDeclaredDefault(t *testing.T) {
	sum := buildImageSummaryForTest(t, "images.generate@1", modelregistry.Delta{}, modelregistry.ModelFacts{}, "template", "configured")
	sum.Async = false
	profile := ModelProfile{
		ModelId: "doubao-flash", Kind: "image", Enabled: true,
		Parameters: `{"watermark":{"type":"boolean"}}`,
	}
	v := viewFromProfile(profile)
	applyContractToView(&v, sum, "", "desc")

	body, err := buildPayload(v, generateInput{Prompt: "ball", Extra: map[string]any{"watermark": false}}, nil)
	require.NoError(t, err)
	w, ok := body["watermark"]
	require.True(t, ok, "watermark=false must survive body compilation")
	assert.Equal(t, false, w)
}

func TestExplicitContractStillExclusiveOverProfileParams(t *testing.T) {
	sum := buildImageSummaryForTest(t, "images.generate@1", modelregistry.Delta{
		Params: map[string]modelregistry.ParamSpec{
			"quality": {Enum: []any{"low"}, Default: "low"},
		},
	}, modelregistry.ModelFacts{}, "contract", "explicit")
	sum.Async = false

	profile := ModelProfile{
		ModelId: "explicit-img", Kind: "image", Enabled: true,
		Parameters: `{"aspect_ratio":{"enum":["16:9"]},"n":{"max":2}}`,
	}
	v := viewFromProfile(profile)
	applyContractToView(&v, sum, "$0.02/次", "desc")
	assert.NotContains(t, v.Params, "aspect_ratio")
	_, err := buildPayload(v, generateInput{Prompt: "cat", Extra: map[string]any{"aspect_ratio": "16:9"}}, nil)
	require.Error(t, err)
}

func TestHumanPriceSummaryPrefersTieredExprOverModelPriceAndCostOverride(t *testing.T) {
	row := &model.Pricing{
		ModelName: "tiered-img", QuotaType: 1, ModelPrice: 0.02,
		BillingMode: "tiered_expr", BillingExpr: `tier("standard", p*5 + c*30)`,
	}
	got := humanPriceSummary(row)
	assert.NotEqual(t, "$0.0200/次", got)
	assert.Contains(t, got, "计费")

	profile := ModelProfile{ModelId: "tiered-img", Kind: "image", Cost: "$0.02/次"}
	v := viewFromProfile(profile)
	assert.Equal(t, "$0.02/次", v.CostOverride)
	applyContractToView(&v, modelregistry.ContractSummary{Operation: "images.generate", Source: "template", Path: "/v1/images/generations", Method: "POST", Params: map[string]modelregistry.EffectiveParam{}}, got, "")
	assert.NotEqual(t, "$0.02/次", v.Cost)
}
