package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApplyPatchTouchesOnlyGivenFields(t *testing.T) {
	mi := &Model{
		ModelName:    "acme-pro",
		Description:  "old",
		Capabilities: "streaming,vision",
		Kind:         "model",
		License:      "open",
	}
	require.NoError(t, mi.ApplyPatch(map[string]any{"description": "new"}))
	assert.Equal(t, "new", mi.Description)
	// 其余字段必须原样保留：这正是 PUT 整体更新最容易踩的坑。
	assert.Equal(t, "streaming,vision", mi.Capabilities)
	assert.Equal(t, "open", mi.License)
	assert.Equal(t, "model", mi.Kind)
	assert.Equal(t, "acme-pro", mi.ModelName)
}

func TestApplyPatchAcceptsArrayAndCSV(t *testing.T) {
	mi := &Model{}
	require.NoError(t, mi.ApplyPatch(map[string]any{
		"capabilities":      []any{"streaming", " vision "},
		"input_modalities":  "text, image",
		"output_modalities": []any{},
	}))
	assert.Equal(t, "streaming,vision", mi.Capabilities)
	assert.Equal(t, "text,image", mi.InputModalities)
	assert.Equal(t, "", mi.OutputModalities)
}

func TestApplyPatchRejectsUnknownFieldAndWrongType(t *testing.T) {
	mi := &Model{}
	err := mi.ApplyPatch(map[string]any{"model_name": "renamed"})
	require.Error(t, err, "model_name 是路由键，只能走整体更新")
	assert.Contains(t, err.Error(), "not patchable")

	err = mi.ApplyPatch(map[string]any{"context_length": "128000"})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "expected an integer")

	err = mi.ApplyPatch(map[string]any{})
	require.Error(t, err)
}
