package model

import (
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// setPlazaScenes swaps the console setting for the duration of one test. The
// merge helpers read the same global the console reads, so this is the only
// fixture they need — no database.
func setPlazaScenes(t *testing.T, raw string) {
	t.Helper()
	setting := console_setting.GetConsoleSetting()
	previous := setting.PlazaScenes
	setting.PlazaScenes = raw
	t.Cleanup(func() { setting.PlazaScenes = previous })
}

func sceneByID(t *testing.T, scenes []EffectivePlazaScene, id string) EffectivePlazaScene {
	t.Helper()
	for _, scene := range scenes {
		if scene.ID == id {
			return scene
		}
	}
	t.Fatalf("scene %q not in %d merged scenes", id, len(scenes))
	return EffectivePlazaScene{}
}

func TestApplyPlazaScenePatchSeedsBuiltinRow(t *testing.T) {
	disabled := false
	merged, scene, err := applyPlazaScenePatch(
		nil, "audio", PlazaScenePatch{Enabled: &disabled},
	)
	require.NoError(t, err)
	require.NotNil(t, scene)
	require.Len(t, merged, 1)
	assert.Equal(t, "audio", scene.ID)
	// The stored row still needs a label: validation rejects an empty one, and
	// the shipped label is the honest value until the operator renames it.
	assert.Equal(t, "Audio", scene.Label)
	assert.False(t, *scene.Enabled)
	// Empty conditions mean "use the shipped default"; the console writes the
	// same shape, so the merge stays one rule.
	assert.Empty(t, scene.Conditions)
}

func TestApplyPlazaScenePatchRejectsUnknownScene(t *testing.T) {
	_, _, err := applyPlazaScenePatch(
		nil, "open-weight", PlazaScenePatch{},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")
	assert.Contains(t, err.Error(), "POST /api/models/scenes")
}

func TestApplyPlazaScenePatchKeepsCustomScenesConditioned(t *testing.T) {
	scenes := []console_setting.PlazaSceneConfig{
		{
			ID:    "open-weight",
			Label: "Open weights",
			Conditions: []console_setting.PlazaSceneCondition{
				{Field: "license", Op: "eq", Value: "open"},
			},
		},
	}
	empty := []console_setting.PlazaSceneCondition{}
	_, _, err := applyPlazaScenePatch(
		scenes, "open-weight", PlazaScenePatch{Conditions: &empty},
	)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "at least one condition")
}

func TestApplyPlazaScenePatchDoesNotMutateInputOnFailure(t *testing.T) {
	scenes := []console_setting.PlazaSceneConfig{
		{ID: "code", Label: "Write code", Icon: "code"},
	}
	badIcon := "Not A Slug"
	_, _, err := applyPlazaScenePatch(
		scenes, "code", PlazaScenePatch{Icon: &badIcon},
	)
	require.Error(t, err)
	assert.Equal(t, "code", scenes[0].Icon)
}

func TestEffectivePlazaScenesMergesOverrides(t *testing.T) {
	setPlazaScenes(t, `{
		"scenes": [
			{"id": "code", "label": "编码", "conditions": []},
			{"id": "audio", "label": "Audio", "enabled": false},
			{"id": "open-weight", "label": "开源权重", "icon": "sparkles",
			 "conditions": [{"field": "license", "op": "eq", "value": "open"}]}
		],
		"order": ["tool", "all"]
	}`)

	scenes := EffectivePlazaScenes(nil)

	code := sceneByID(t, scenes, "code")
	assert.Equal(t, "编码", code.Label)
	assert.True(t, code.Overridden)
	assert.True(t, code.Enabled)
	// An empty condition list in the stored row means "shipped default", not
	// "match nothing": a rename-only row must keep filtering.
	assert.Len(t, code.Conditions, 4)

	audio := sceneByID(t, scenes, "audio")
	assert.False(t, audio.Enabled)
	assert.True(t, audio.Overridden)

	chat := sceneByID(t, scenes, "chat")
	assert.False(t, chat.Overridden)
	assert.Equal(t, "Chat", chat.Label)
	assert.True(t, chat.Enabled)

	custom := sceneByID(t, scenes, "open-weight")
	assert.False(t, custom.Builtin)
	assert.Equal(t, "sparkles", custom.Icon)
	assert.Empty(t, custom.Warning)
	assert.Len(t, custom.Conditions, 1)

	// Explicit order wins; ids it does not mention keep the shipped order.
	require.GreaterOrEqual(t, len(scenes), 3)
	assert.Equal(t, "tool", scenes[0].ID)
	assert.Equal(t, "all", scenes[1].ID)
	assert.Equal(t, "code", scenes[2].ID)
}

func TestEffectivePlazaScenesWarnsAboutConditionlessCustomScene(t *testing.T) {
	setPlazaScenes(t, `{"scenes":[{"id":"draft","label":"Draft"}]}`)

	scenes := EffectivePlazaScenes(nil)

	draft := sceneByID(t, scenes, "draft")
	assert.Equal(t, "no conditions: the plaza does not render this scene", draft.Warning)
}

func TestPlazaSceneConditionMatches(t *testing.T) {
	today := time.Now().Format("2006-01-02")
	mi := Model{
		Kind:             "model",
		License:          "open",
		Capabilities:     "function_calling,reasoning",
		InputModalities:  "text,image",
		OutputModalities: "text",
		Tags:             "agent,long",
		ContextLength:    200000,
		ReleaseDate:      today,
	}

	cases := []struct {
		name      string
		condition console_setting.PlazaSceneCondition
		want      bool
	}{
		{"kind matches", console_setting.PlazaSceneCondition{Field: "kind", Op: "eq", Value: "model"}, true},
		{"kind differs", console_setting.PlazaSceneCondition{Field: "kind", Op: "eq", Value: "tool"}, false},
		{"license matches", console_setting.PlazaSceneCondition{Field: "license", Op: "eq", Value: "open"}, true},
		{"capability matches", console_setting.PlazaSceneCondition{Field: "capabilities", Op: "has", Value: "reasoning"}, true},
		{"capability differs", console_setting.PlazaSceneCondition{Field: "capabilities", Op: "has", Value: "vision"}, false},
		{"input modality matches", console_setting.PlazaSceneCondition{Field: "input_modalities", Op: "has", Value: "image"}, true},
		{"output modality matches", console_setting.PlazaSceneCondition{Field: "output_modalities", Op: "has", Value: "text"}, true},
		{"tag matches", console_setting.PlazaSceneCondition{Field: "tags", Op: "has", Value: "agent"}, true},
		{"context above", console_setting.PlazaSceneCondition{Field: "context_length", Op: "gte", Value: float64(128000)}, true},
		{"context below", console_setting.PlazaSceneCondition{Field: "context_length", Op: "lte", Value: float64(32000)}, false},
		{"released recently", console_setting.PlazaSceneCondition{Field: "release_days", Op: "lte", Value: float64(10)}, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			scene := EffectivePlazaScene{
				ID:         "probe",
				Conditions: []console_setting.PlazaSceneCondition{tc.condition},
			}
			assert.Equal(t, tc.want, PlazaSceneMatchesModel(scene, mi))
		})
	}
}

func TestPlazaSceneMatchesModelDefaultsKindAndCountsAll(t *testing.T) {
	// Rows written before the kind column existed have an empty Kind. They are
	// models, not "unknown": the catalog treats empty as model everywhere else.
	legacy := Model{OutputModalities: "text"}
	modelScene := EffectivePlazaScene{
		ID:         "chat",
		Conditions: []console_setting.PlazaSceneCondition{{Field: "kind", Op: "eq", Value: "model"}},
	}
	assert.True(t, PlazaSceneMatchesModel(modelScene, legacy))

	all := EffectivePlazaScene{ID: "all"}
	assert.True(t, PlazaSceneMatchesModel(all, legacy))

	// A custom scene the operator saved without conditions is not rendered by
	// the plaza; it must not count as "matches everything".
	empty := EffectivePlazaScene{ID: "draft"}
	assert.False(t, PlazaSceneMatchesModel(empty, legacy))
}

func TestReplacePlazaScenesOrder(t *testing.T) {
	setupModelMetaGuardDB(t)
	setPlazaScenes(t, "")
	previousOptions := common.OptionMap
	common.OptionMap = map[string]string{}
	t.Cleanup(func() { common.OptionMap = previousOptions })

	draft := console_setting.PlazaSceneSetting{
		Scenes: []console_setting.PlazaSceneConfig{{ID: "picks", Label: "Picks"}},
		Order:  []string{"picks", "video"},
	}
	require.NoError(t, ReplacePlazaScenes(draft))
	want := []string{"picks", "video"}
	for _, builtin := range console_setting.BuiltinPlazaScenes {
		if builtin.ID != "video" {
			want = append(want, builtin.ID)
		}
	}
	assert.Equal(t, want, CurrentPlazaSceneSettingView().Order)

	draft.Order = []string{"missing"}
	require.EqualError(t, ReplacePlazaScenes(draft), `scene "missing" not found`)
	assert.Equal(t, want, CurrentPlazaSceneSettingView().Order)

	draft.Order = []string{}
	require.NoError(t, ReplacePlazaScenes(draft))
	assert.Empty(t, CurrentPlazaSceneSettingView().Order)
	assert.NotContains(t, common.OptionMap[PlazaScenesOptionKey], `"order"`)
}

func TestNormalizePlazaSceneOrder(t *testing.T) {
	custom := []console_setting.PlazaSceneConfig{
		{ID: "open-weight", Label: "Open weights"},
	}

	order, err := normalizePlazaSceneOrder([]string{"tool", "all"}, custom, nil)
	require.NoError(t, err)
	assert.Equal(t, "tool", order[0])
	assert.Equal(t, "all", order[1])
	// Everything the caller did not mention is appended: built-ins first, then
	// custom rows.
	assert.Contains(t, order, "open-weight")
	assert.Equal(t, "open-weight", order[len(order)-1])
	assert.Len(t, order, len(console_setting.BuiltinPlazaScenes)+1)

	order, err = normalizePlazaSceneOrder([]string{"all"}, custom, []string{"video", "removed", "open-weight", "all", "chat"})
	require.NoError(t, err)
	require.Len(t, order, len(console_setting.BuiltinPlazaScenes)+1)
	assert.Equal(t, []string{"all", "video", "open-weight", "chat", "code"}, order[:5])
	assert.NotContains(t, order, "removed")

	_, err = normalizePlazaSceneOrder([]string{"nope"}, custom, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "not found")

	_, err = normalizePlazaSceneOrder([]string{"all", "all"}, custom, nil)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "duplicate")
}

func TestPlazaSceneCatalogModels(t *testing.T) {
	models := PlazaSceneCatalogModels([]ModelCatalogEntry{
		{ModelName: "main", Status: 1, Tags: "Beta,VIP", License: "Open", Capabilities: []string{"VISION", "reasoning"}, InputModalities: []string{"Image"}, OutputModalities: []string{"text"}},
		{ModelName: "alias", Status: 1, AliasOf: "main"},
		{ModelName: "hidden", Status: 0},
		{ModelName: "orphan", Status: 1, AliasOf: "hidden"},
		{ModelName: "chain", Status: 1, AliasOf: "alias"},
	})
	require.Len(t, models, 3)
	assert.Equal(t, "main", models[0].ModelName)
	assert.Equal(t, "orphan", models[1].ModelName)
	assert.Equal(t, "chain", models[2].ModelName)
	assert.Equal(t, "model", models[0].Kind)
	probe := EffectivePlazaScene{ID: "probe", Conditions: []console_setting.PlazaSceneCondition{
		{Field: "kind", Op: "eq", Value: "MODEL"}, {Field: "license", Op: "eq", Value: "open"},
		{Field: "tags", Op: "has", Value: "vip"}, {Field: "capabilities", Op: "has", Value: "vision"},
		{Field: "input_modalities", Op: "has", Value: "image"}, {Field: "output_modalities", Op: "has", Value: "TEXT"},
	}}
	assert.True(t, PlazaSceneMatchesModel(probe, models[0]))
	setPlazaScenes(t, `[{"id":"all","label":"Everything","enabled":false,"conditions":[{"field":"kind","op":"eq","value":"file"}]}]`)
	all := sceneByID(t, EffectivePlazaScenes(models), "all")
	assert.Equal(t, 3, all.Matched)
	assert.False(t, all.Enabled)
	assert.Empty(t, all.Conditions)
	all.Conditions = probe.Conditions
	assert.True(t, PlazaSceneMatchesModel(all, models[1]))
	_, _, err := applyPlazaScenePatch(nil, "all", PlazaScenePatch{Conditions: &probe.Conditions})
	require.ErrorContains(t, err, "all cannot have conditions")
}

func TestPlazaSceneCatalogEnums(t *testing.T) {
	for field, values := range map[string][]string{
		"capabilities": AllowedModelCapabilities(), "input_modalities": AllowedModelModalities(), "output_modalities": AllowedModelModalities(),
	} {
		for _, value := range values {
			assert.NoError(t, console_setting.ValidatePlazaScene(console_setting.PlazaSceneConfig{
				ID: "test", Label: "Test", Conditions: []console_setting.PlazaSceneCondition{{Field: field, Op: "has", Value: value}},
			}))
		}
	}
}

func TestPlazaSceneReleaseDays(t *testing.T) {
	today := time.Now()
	for _, tc := range []struct {
		days  int
		limit float64
		want  bool
	}{
		{0, 0, true}, {1, 1, true}, {1, 0.99, false}, {2, 1.99, false}, {-1, 45, false},
	} {
		date := today.AddDate(0, 0, -tc.days).Format(time.DateOnly)
		condition := console_setting.PlazaSceneCondition{Field: "release_days", Op: "lte", Value: tc.limit}
		assert.Equal(t, tc.want, plazaSceneConditionMatches(condition, Model{ReleaseDate: date}))
	}
	loc, err := time.LoadLocation("America/New_York")
	require.NoError(t, err)
	for _, day := range []time.Time{time.Date(2026, 3, 8, 0, 0, 0, 0, loc), time.Date(2026, 11, 1, 0, 0, 0, 0, loc)} {
		assert.EqualValues(t, 1, calendarDaysBetween(day, day.AddDate(0, 0, 1)))
	}
}
