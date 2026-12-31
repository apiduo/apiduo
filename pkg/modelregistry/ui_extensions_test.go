package modelregistry

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestJSONSchemaPreservesUIExtensions(t *testing.T) {
	eff := Effective{
		Required: []string{"size"},
		Params: map[string]EffectiveParam{
			"size": {
				Type:           "string",
				Enum:           []any{"1K", "2K"},
				EnumOpen:       true,
				Pattern:        "^[1-9]\\d{2,4}x[1-9]\\d{2,4}$",
				UIControl:      "size_picker",
				Semantic:       "size",
				ValueFormat:    "pixels_or_tier",
				EnumLabels:     map[string]LocalizedText{"1K": {"zh": "1K 标清", "en": "1K"}, "2K": {"zh": "2K 超清", "en": "2K"}},
				MinPixels:      new(int64(262144)),
				MaxPixels:      new(int64(4194304)),
				MaxAspectRatio: new(float64(8)),
				MinSidePixels:  new(int64(512)),
				MaxSidePixels:  new(int64(4096)),
				Required:       true,
				Source:         "facts",
			},
			"cfg": {
				Type: "object",
				Properties: map[string]EffectiveParam{
					"ref": {Type: "array", UIControl: "image_upload", Semantic: "ref_images", MaxItems: new(4)},
				},
			},
		},
	}
	props := JSONSchema(eff)["properties"].(map[string]any)
	size := props["size"].(map[string]any)

	assert.Equal(t, "size_picker", size["ui_control"])
	assert.Equal(t, "size", size["semantic"])
	assert.Equal(t, "pixels_or_tier", size["value_format"])
	assert.Equal(t, true, size["enum_open"])
	assert.Equal(t, map[string]LocalizedText{"1K": {"zh": "1K 标清", "en": "1K"}, "2K": {"zh": "2K 超清", "en": "2K"}}, size["enum_labels"])
	assert.EqualValues(t, 262144, size["min_pixels"])
	assert.EqualValues(t, 4194304, size["max_pixels"])
	assert.Equal(t, 8.0, size["max_aspect_ratio"])
	assert.EqualValues(t, 512, size["min_side_pixels"])
	assert.EqualValues(t, 4096, size["max_side_pixels"])

	// Open-enum JSON Schema projection (anyOf, not closed enum) must stay intact.
	assert.Contains(t, size, "anyOf")
	assert.NotContains(t, size, "enum")

	nested := props["cfg"].(map[string]any)["properties"].(map[string]any)["ref"].(map[string]any)
	assert.Equal(t, "image_upload", nested["ui_control"])
	assert.Equal(t, "ref_images", nested["semantic"])
	assert.Equal(t, 4, nested["maxItems"])
	// Standard camelCase keywords only; snake_case aliases are not duplicated.
	assert.NotContains(t, nested, "max_items")
}

func TestResponseForImagesArtifactPathsExcludeVideo(t *testing.T) {
	for _, async := range []bool{false, true} {
		r := responseFor(Effective{ResponseKind: "images", Async: async})
		require.NotNil(t, r)
		assert.Equal(t, []string{"data[].url", "data[].b64_json", "result_url"}, r.ArtifactPaths)
		assert.NotContains(t, r.ArtifactPaths, "content.video_url")
		if async {
			assert.NotEmpty(t, r.TaskIDPaths)
		}
	}
	task := responseFor(Effective{ResponseKind: "task", Async: true})
	require.NotNil(t, task)
	assert.Contains(t, task.ArtifactPaths, "content.video_url")
}
