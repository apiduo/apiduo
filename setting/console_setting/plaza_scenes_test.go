package console_setting

import (
	"math"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func mustJSON(t *testing.T, value any) string {
	t.Helper()
	encoded, err := common.Marshal(value)
	require.NoError(t, err)
	return string(encoded)
}

func TestValidatePlazaScenesAcceptsWhitelistedConditions(t *testing.T) {
	raw := mustJSON(t, []PlazaSceneConfig{
		{
			ID:    "coding",
			Label: "写代码",
			Conditions: []PlazaSceneCondition{
				{Field: "kind", Op: "eq", Value: "model"},
				{Field: "capabilities", Op: "has", Value: "function_calling"},
				{Field: "context_length", Op: "gte", Value: 128000},
				{Field: "release_days", Op: "lte", Value: 30},
				{Field: "tags", Op: "has", Value: "热门"},
			},
		},
	})
	assert.NoError(t, ValidatePlazaScenes(raw))

	// 空条件合法：用于改名或隐藏内置场景（判定仍由前端的内置表提供）。
	assert.NoError(t, ValidatePlazaScenes(mustJSON(t, []PlazaSceneConfig{
		{ID: "audio", Label: "音频", Enabled: boolPtr(false)},
		{ID: "chat", Label: "对话"},
	})))
}

func TestValidatePlazaScenesRejectsBadValues(t *testing.T) {
	for _, field := range []string{"capabilities", "input_modalities", "output_modalities"} {
		assert.Error(t, ValidatePlazaScene(PlazaSceneConfig{ID: "xx", Label: "X", Conditions: []PlazaSceneCondition{
			{Field: field, Op: "has", Value: "unknown"},
		}}))
	}
	for _, value := range []any{"NaN", "Inf", "-Inf", "3days", math.NaN(), math.Inf(1)} {
		assert.Error(t, ValidatePlazaScene(PlazaSceneConfig{ID: "xx", Label: "X", Conditions: []PlazaSceneCondition{
			{Field: "release_days", Op: "lte", Value: value},
		}}))
	}
	assert.ErrorContains(t, ValidatePlazaScenes(`[{"id":"all","label":"All","conditions":[{"field":"kind","op":"eq","value":"tool"}]}]`), "all cannot have conditions")
	cases := map[string][]PlazaSceneConfig{
		"unknown field": {{
			ID: "x1", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "price", Op: "eq", Value: "1"}},
		}},
		"op not allowed for field": {{
			ID: "x2", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "context_length", Op: "has", Value: "1"}},
		}},
		"duplicate id": {
			{ID: "dup", Label: "A", Conditions: []PlazaSceneCondition{{Field: "kind", Op: "eq", Value: "model"}}},
			{ID: "dup", Label: "B", Conditions: []PlazaSceneCondition{{Field: "kind", Op: "eq", Value: "tool"}}},
		},
		"uppercase id": {{
			ID: "BadID", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "kind", Op: "eq", Value: "model"}},
		}},
		"empty label": {{
			ID: "x4", Label: "  ",
			Conditions: []PlazaSceneCondition{{Field: "kind", Op: "eq", Value: "model"}},
		}},
		"bad kind": {{
			ID: "x5", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "kind", Op: "eq", Value: "prompt"}},
		}},
		"bad license": {{
			ID: "x6", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "license", Op: "eq", Value: "mit"}},
		}},
		"negative threshold": {{
			ID: "x7", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "context_length", Op: "gte", Value: -1}},
		}},
		"number where string expected": {{
			ID: "x8", Label: "X",
			Conditions: []PlazaSceneCondition{{Field: "capabilities", Op: "has", Value: 3}},
		}},
	}
	for name, scenes := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, ValidatePlazaScenes(mustJSON(t, scenes)))
		})
	}
}

func TestValidatePlazaScenesLimits(t *testing.T) {
	tooMany := make([]PlazaSceneConfig, 0, MaxPlazaScenes+1)
	for i := 0; i <= MaxPlazaScenes; i++ {
		tooMany = append(tooMany, PlazaSceneConfig{
			ID:    "scene-" + strings.Repeat("a", i%5) + string(rune('a'+i)),
			Label: "S",
			Conditions: []PlazaSceneCondition{
				{Field: "kind", Op: "eq", Value: "model"},
			},
		})
	}
	assert.Error(t, ValidatePlazaScenes(mustJSON(t, tooMany)))

	one := []PlazaSceneConfig{{
		ID:    "long-conditions",
		Label: "S",
		Conditions: append(
			make([]PlazaSceneCondition, 0, MaxPlazaSceneConditions+1),
			repeatedConditions(MaxPlazaSceneConditions+1)...,
		),
	}}
	assert.Error(t, ValidatePlazaScenes(mustJSON(t, one)))
}

func repeatedConditions(count int) []PlazaSceneCondition {
	conditions := make([]PlazaSceneCondition, 0, count)
	for i := 0; i < count; i++ {
		conditions = append(conditions, PlazaSceneCondition{
			Field: "capabilities", Op: "has", Value: "vision",
		})
	}
	return conditions
}

func TestParsePlazaScenesDropsBadEntriesAndDedupes(t *testing.T) {
	raw := mustJSON(t, []PlazaSceneConfig{
		{ID: "ok", Label: "OK", Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
		}},
		{ID: "ok", Label: "duplicate", Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "tool"},
		}},
		{ID: "broken", Label: "B", Conditions: []PlazaSceneCondition{
			{Field: "nope", Op: "eq", Value: "x"},
		}},
		{ID: "also-ok", Label: "A", Enabled: boolPtr(false), Conditions: []PlazaSceneCondition{
			{Field: "license", Op: "eq", Value: "open"},
		}},
	})
	scenes := ParsePlazaScenes(raw)
	require.Len(t, scenes, 2)
	assert.Equal(t, "ok", scenes[0].ID)
	assert.Equal(t, "also-ok", scenes[1].ID)
	assert.False(t, *scenes[1].Enabled)
}

func TestParsePlazaScenesHandlesEmptyAndGarbage(t *testing.T) {
	assert.Nil(t, ParsePlazaScenes(""))
	assert.Nil(t, ParsePlazaScenes("   "))
	// 直写数据库绕过接口时不能让整个目录 500：解析失败只丢场景。
	assert.Nil(t, ParsePlazaScenes("not json"))
	assert.Nil(t, ParsePlazaScenes("{}"))
}

func boolPtr(value bool) *bool { return &value }

func TestPlazaSceneSettingAcceptsObjectWithOrder(t *testing.T) {
	raw := `{"scenes":[{"id":"long-ctx","label":"超长上下文","conditions":[{"field":"context_length","op":"gte","value":100000}]}],"order":["long-ctx","code","chat"]}`
	assert.NoError(t, ValidatePlazaScenes(raw))

	scenes, order := ParsePlazaSceneSetting(raw)
	require.Len(t, scenes, 1)
	assert.Equal(t, "long-ctx", scenes[0].ID)
	assert.Equal(t, []string{"long-ctx", "code", "chat"}, order)

	// 只读场景也要拿到顺序：内置场景改名/隐藏时 order 依然生效。
	scenes, order = ParsePlazaSceneSetting(`{"scenes":[],"order":["tool","new"]}`)
	assert.Empty(t, scenes)
	assert.Equal(t, []string{"tool", "new"}, order)
}

func TestPlazaSceneSettingRejectsBadOrder(t *testing.T) {
	cases := map[string]string{
		"uppercase":  `{"scenes":[],"order":["Bad-ID"]}`,
		"duplicate":  `{"scenes":[],"order":["code","code"]}`,
		"too short":  `{"scenes":[],"order":["a"]}`,
		"not string": `{"scenes":[],"order":[1,2]}`,
	}
	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			assert.Error(t, ValidatePlazaScenes(raw))
		})
	}
}

func TestPlazaSceneIconValidation(t *testing.T) {
	assert.NoError(t, ValidatePlazaScenes(`[{"id":"x1","label":"X","icon":"sparkles","conditions":[{"field":"kind","op":"eq","value":"model"}]}]`))
	assert.NoError(t, ValidatePlazaScenes(`[{"id":"x1","label":"X","conditions":[{"field":"kind","op":"eq","value":"model"}]}]`))
	assert.Error(t, ValidatePlazaScenes(`[{"id":"x1","label":"X","icon":"Sparkles!","conditions":[{"field":"kind","op":"eq","value":"model"}]}]`))
}
