package model

import (
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 图片协议渠道缺 advanced_custom 时保存期必须把空配置归一落库：
// 请求期 resolve() 读的是存储里的 settings，不写回就会保存通过、出图才 500。
func TestValidateSettingsNormalizesEmptyAdvancedCustomForImageProtocol(t *testing.T) {
	cases := []struct {
		name     string
		settings string
	}{
		{
			name: "missing",
			settings: `{"primary_endpoint":"/v1/images/generations",` +
				`"image_protocol":{"enabled":true,"upstream":"ark"},` +
				`"remap_hardening":true,"future_setting":{"keep":true}}`,
		},
		{
			name:     "null",
			settings: `{"image_protocol":{"enabled":true,"upstream":"ark"},"advanced_custom":null}`,
		},
		{
			name:     "empty object",
			settings: `{"image_protocol":{"enabled":true,"upstream":"ark"},"advanced_custom":{}}`,
		},
		{
			name:     "empty routes",
			settings: `{"image_protocol":{"enabled":true,"upstream":"ark"},"advanced_custom":{"advanced_routes":[]}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			channel := &Channel{Type: constant.ChannelTypeAdvancedCustom, OtherSettings: tc.settings}
			require.NoError(t, channel.ValidateSettings())

			var stored map[string]any
			require.NoError(t, common.UnmarshalJsonStr(channel.OtherSettings, &stored))
			custom, ok := stored["advanced_custom"].(map[string]any)
			require.True(t, ok, "advanced_custom must be persisted as an object: %s", channel.OtherSettings)
			routes, ok := custom["advanced_routes"].([]any)
			require.True(t, ok, "advanced_routes must be present as an array: %s", channel.OtherSettings)
			assert.Empty(t, routes)
			require.NotNil(t, channel.GetOtherSettings().AdvancedCustom)

			if tc.name == "missing" {
				assert.Equal(t, "/v1/images/generations", stored["primary_endpoint"])
				assert.Equal(t, true, stored["remap_hardening"])
				assert.Equal(t, map[string]any{"keep": true}, stored["future_setting"],
					"unrelated settings must survive normalization untouched")
				protocol, ok := stored["image_protocol"].(map[string]any)
				require.True(t, ok, channel.OtherSettings)
				assert.Equal(t, true, protocol["enabled"])
			}

			// 重复保存必须幂等：第二次 ValidateSettings 不再改写存储形态。
			normalized := channel.OtherSettings
			require.NoError(t, channel.ValidateSettings())
			assert.Equal(t, normalized, channel.OtherSettings)
		})
	}
}

func TestValidateSettingsRejectsMissingAdvancedCustomWithoutImageProtocol(t *testing.T) {
	raw := `{"image_protocol":{"enabled":false,"upstream":"ark"}}`
	channel := &Channel{Type: constant.ChannelTypeAdvancedCustom, OtherSettings: raw}
	err := channel.ValidateSettings()
	require.Error(t, err)
	assert.Contains(t, err.Error(), "advanced_custom is required")
	assert.Equal(t, raw, channel.OtherSettings, "a rejected save must not rewrite settings")
}

func TestValidateSettingsKeepsNonEmptyAdvancedCustomRoutes(t *testing.T) {
	raw := `{"primary_endpoint":"/v1/images/generations",` +
		`"image_protocol":{"enabled":true,"upstream":"ark"},` +
		`"advanced_custom":{"advanced_routes":[{"incoming_path":"/v1/images/edits"}]}}`
	channel := &Channel{Type: constant.ChannelTypeAdvancedCustom, OtherSettings: raw}
	require.NoError(t, channel.ValidateSettings())
	assert.Equal(t, raw, channel.OtherSettings,
		"non-empty routes must stay byte-identical; primary fallback is a view, not a stored value")
}

func TestValidateSettingsDoesNotPersistPresetAdvancedCustom(t *testing.T) {
	raw := `{"image_protocol":{"enabled":false}}`
	channel := &Channel{Type: constant.ChannelTypeVLLM, OtherSettings: raw}
	require.NoError(t, channel.ValidateSettings())
	assert.Equal(t, raw, channel.OtherSettings, "preset defaults are read-time, never persisted")
	require.NotNil(t, channel.GetOtherSettings().AdvancedCustom)
}
