package console_setting

// The built-in scenes are predicates in the front end (PLAZA_SCENES in
// web/src/features/pricing/lib/plaza.ts), because each one is a small rule over
// model fields. An agent managing the plaza through the admin API still needs
// to know that these chips exist, what their default label and icon are, and
// what conditions they stand for — otherwise "hide 音频" requires reading the
// front end source.
//
// This table is the server-side copy of that definition. It is read-only
// documentation for the agent API and the merge baseline for an override row;
// it never evaluates anything. When a built-in label, icon or default condition
// changes in plaza.ts, change it here too: the two are checked against each
// other by the plaza counts, and drift shows up as an override that no longer
// matches the shipped chip.

// BuiltinPlazaScene is the shipped definition of one chip.
type BuiltinPlazaScene struct {
	// ID is stable and is what a stored override row refers to.
	ID string
	// Label is the English source string; the console translates it.
	Label string
	// Icon is a name from web/src/features/pricing/lib/scene-icons.ts.
	Icon string
	// Conditions are the defaults, in the same field/op/value shape operators
	// edit. `all` has none: it is the identity scene.
	Conditions []PlazaSceneCondition
}

// BuiltinPlazaScenes is ordered: this is the default chip order.
var BuiltinPlazaScenes = []BuiltinPlazaScene{
	{ID: "all", Label: "All", Icon: "grid"},
	{
		ID:    "code",
		Label: "Write code",
		Icon:  "code",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "output_modalities", Op: "has", Value: "text"},
			{Field: "capabilities", Op: "has", Value: "function_calling"},
			{Field: "capabilities", Op: "has", Value: "json_mode"},
		},
	},
	{
		ID:    "chat",
		Label: "Chat",
		Icon:  "message",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "output_modalities", Op: "has", Value: "text"},
		},
	},
	{
		ID:    "long",
		Label: "Long context",
		Icon:  "file-text",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "output_modalities", Op: "has", Value: "text"},
			{Field: "context_length", Op: "gte", Value: 128000},
		},
	},
	{
		ID:    "reason",
		Label: "Reasoning tasks",
		Icon:  "brain",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "capabilities", Op: "has", Value: "reasoning"},
		},
	},
	{
		ID:    "vision",
		Label: "Read images",
		Icon:  "eye",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "input_modalities", Op: "has", Value: "image"},
			{Field: "output_modalities", Op: "has", Value: "text"},
		},
	},
	{
		ID:    "image",
		Label: "Generate images",
		Icon:  "image",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "output_modalities", Op: "has", Value: "image"},
		},
	},
	{
		ID:    "video",
		Label: "Generate video",
		Icon:  "video",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "output_modalities", Op: "has", Value: "video"},
		},
	},
	{
		ID:    "audio",
		Label: "Audio",
		Icon:  "audio",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "input_modalities", Op: "has", Value: "audio"},
		},
	},
	{
		ID:    "new",
		Label: "New",
		Icon:  "sparkles",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "model"},
			{Field: "release_days", Op: "lte", Value: 45},
		},
	},
	{
		ID:    "tool",
		Label: "Tools & APIs",
		Icon:  "wrench",
		Conditions: []PlazaSceneCondition{
			{Field: "kind", Op: "eq", Value: "tool"},
		},
	},
}

// BuiltinPlazaSceneByID looks up a shipped scene. The boolean distinguishes
// "not built-in" from "built-in with an empty table entry".
func BuiltinPlazaSceneByID(id string) (BuiltinPlazaScene, bool) {
	for _, scene := range BuiltinPlazaScenes {
		if scene.ID == id {
			return scene, true
		}
	}
	return BuiltinPlazaScene{}, false
}

// BuiltinPlazaSceneIDs is the default order, returned by the schema endpoint.
func BuiltinPlazaSceneIDs() []string {
	ids := make([]string, 0, len(BuiltinPlazaScenes))
	for _, scene := range BuiltinPlazaScenes {
		ids = append(ids, scene.ID)
	}
	return ids
}

// SceneFieldOps publishes the whitelist without exposing the map itself.
// Keys are sorted so an agent-facing payload is stable across requests.
func SceneFieldOps() map[string][]string {
	ops := make(map[string][]string, len(plazaSceneFieldOps))
	for field, allowed := range plazaSceneFieldOps {
		ops[field] = append([]string(nil), allowed...)
	}
	return ops
}

// SceneFieldNames is the sorted field list.
func SceneFieldNames() []string {
	return plazaSceneFields()
}

// MaxPlazaSceneLabelRunes is published in the scene schema. It is the same
// limit validatePlazaScene enforces, named once.
const MaxPlazaSceneLabelRunes = maxPlazaSceneLabelRunes

// plazaSceneIconNames mirrors SCENE_ICONS in
// web/src/features/pricing/lib/scene-icons.ts. An unknown name is not an error
// (the plaza falls back to the built-in glyph), but publishing the list keeps
// an agent from inventing names that silently do nothing.
var plazaSceneIconNames = []string{
	"grid", "code", "message", "file-text", "brain", "eye",
	"image", "video", "audio", "sparkles", "wrench",
}

// SceneIconNames returns a copy so a caller cannot reorder the table.
func SceneIconNames() []string {
	return append([]string(nil), plazaSceneIconNames...)
}

// ValidatePlazaScene exposes the single-row check so the agent API can name the
// row it rejected instead of returning a whole-payload error.
func ValidatePlazaScene(scene PlazaSceneConfig) error {
	return validatePlazaScene(scene)
}
