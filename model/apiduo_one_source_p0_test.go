package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCandidateServesModesArkVideoOnlyChannelIsNotAsyncImage(t *testing.T) {
	videoOnly := &Channel{
		Id: 37001, Type: constant.ChannelTypeAdvancedAsync, Status: common.ChannelStatusEnabled,
		OtherSettings: mustOtherSettingsJSON(t, dto.ChannelOtherSettings{
			AdvancedAsync: &dto.AdvancedAsyncConfig{
				Protocol:      dto.AdvancedAsyncProtocolArk,
				IncomingPaths: []string{"/v1/contents/generations/tasks", "/api/v3/contents/generations/tasks"},
				Submit:        dto.AdvancedAsyncSubmit{UpstreamPath: "/api/v3/contents/generations/tasks"},
			},
		}),
	}
	syncOK, asyncOK := candidateServesModes(videoOnly, nil, "t2v", "t2v")
	assert.False(t, syncOK)
	assert.False(t, asyncOK, "Ark video-only async channel must not be inferred as async image provider")

	imgAsync := &Channel{
		Id: 29001, Type: constant.ChannelTypeAdvancedAsync, Status: common.ChannelStatusEnabled,
		OtherSettings: mustOtherSettingsJSON(t, dto.ChannelOtherSettings{
			AdvancedAsync: &dto.AdvancedAsyncConfig{
				Protocol:      dto.AdvancedAsyncProtocolArk,
				IncomingPaths: []string{"/async/v1/images/generations"},
			},
		}),
	}
	_, asyncOKImg := candidateServesModes(imgAsync, nil, "my-img", "my-img")
	assert.True(t, asyncOKImg, "Ark async channel with explicit image incoming_path should support async images")
}

func mustOtherSettingsJSON(t *testing.T, s dto.ChannelOtherSettings) string {
	t.Helper()
	b, err := common.Marshal(s)
	require.NoError(t, err)
	return string(b)
}

func TestNarrowTypesByMasterDeclarationPureVideoAndExplicitImage(t *testing.T) {
	m := &Model{
		ModelName: "t2v", Kind: "model", OutputModalities: "video",
		Endpoints: `{"openai-video":"/v1/contents/generations/tasks"}`,
	}
	types := m.contractEndpoints(ContractEndpointEvidence{
		SupportedTypes:   []constant.EndpointType{constant.EndpointTypeOpenAIVideo, constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI},
		ConfiguredRoutes: []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAIVideo},
	})
	assert.NotContains(t, types, "image-generation", "explicit master endpoints without image-generation must never derive image contract")
	assert.Contains(t, types, "openai-video")

	img := &Model{
		ModelName: "flux-3-image", Kind: "model", OutputModalities: "image",
		Endpoints: `{"image-generation":"/v1/images/generations"}`,
	}
	imgTypes := img.contractEndpoints(ContractEndpointEvidence{
		SupportedTypes:   []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI},
		ConfiguredRoutes: []constant.EndpointType{constant.EndpointTypeImageGeneration, constant.EndpointTypeOpenAI},
	})
	assert.Contains(t, imgTypes, "image-generation")
	assert.NotContains(t, imgTypes, "openai", "image-only master must not derive chat from generic openai channel tag")
	require.NotEmpty(t, imgTypes)
}

func TestContractCandidatesForPureVideoMasterOnlyPublishVideo(t *testing.T) {
	m := &Model{
		ModelName: "t2v", Kind: "model", NameRule: NameRuleExact, OutputModalities: "video",
		Endpoints: `{"openai-video":"/v1/contents/generations/tasks"}`,
	}
	cands := m.ContractCandidates(ContractEndpointEvidence{
		SupportedTypes:   []constant.EndpointType{constant.EndpointTypeOpenAIVideo, constant.EndpointTypeOpenAI},
		ConfiguredRoutes: []constant.EndpointType{constant.EndpointTypeOpenAIVideo},
	})
	for _, c := range cands {
		assert.NotEqual(t, "images.generate", c.Operation, "pure video master must never publish images.generate candidate")
	}
}

func TestSuggestExtensionParamPatchAcceptedByResolve(t *testing.T) {
	tpl, ok := modelregistry.GetTemplate("images.generate@1")
	require.True(t, ok)
	p1, ok1 := suggestExtensionParamPatch("watermark", map[string]any{"enum": []any{true, false}})
	p2, ok2 := suggestExtensionParamPatch("aspect_ratio", map[string]any{"enum": []any{"1:1", "16:9"}})
	require.True(t, ok1 && ok2)
	merged := map[string]any{
		"params": map[string]any{"watermark": p1, "aspect_ratio": p2},
	}
	raw, _ := common.Marshal(merged)
	d, decIssues := modelregistry.DecodeDelta(raw)
	require.Empty(t, decIssues)
	issues := modelregistry.ValidateDelta(tpl, d)
	require.Empty(t, issues, "extension params in suggested delta must pass ValidateDelta: %+v", issues)
	eff, rIssues := modelregistry.Resolve(tpl, d)
	require.Empty(t, rIssues)
	require.Contains(t, eff.Params, "watermark")
	require.Contains(t, eff.Params, "aspect_ratio")
	assert.Equal(t, "boolean", eff.Params["watermark"].Type)
	assert.Equal(t, "string", eff.Params["aspect_ratio"].Type)
}

var _ = modelregistry.Delta{}
