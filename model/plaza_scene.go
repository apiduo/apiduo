package model

import (
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/setting/console_setting"
)

// Plaza scene management for agents.
//
// The console edits the same setting through /api/option/, one whole string at
// a time. That is fine for a form but poor for an agent: it has to read the
// stored JSON, merge by hand, and a forgotten field rewrites the chip. These
// helpers expose the operations an operator actually performs — rename, hide,
// add a condition, reorder — and keep the merge in one place.
//
// Storage stays `console_setting.plaza_scenes`, so the console, /api/models and
// this API all read the same value.

const (
	// PlazaScenesOptionKey is the option row this feature owns.
	PlazaScenesOptionKey = "console_setting.plaza_scenes"
	// PlazaSceneBatchLimit matches the model batch endpoint's order of
	// magnitude: a scene list is capped at 12 entries anyway.
	PlazaSceneBatchLimit = 24
)

// plazaSceneWriteMu serialises read-modify-write cycles. Two agents editing two
// scenes at once would otherwise each save a payload built from the old list,
// and the second save would silently undo the first.
var plazaSceneWriteMu sync.Mutex

// PlazaScenePatch is a partial update. Pointers distinguish "not sent" from
// "sent as zero": `{"enabled": false}` must not be confused with `{}`.
type PlazaScenePatch struct {
	Label      *string                                `json:"label"`
	Enabled    *bool                                  `json:"enabled"`
	Icon       *string                                `json:"icon"`
	Conditions *[]console_setting.PlazaSceneCondition `json:"conditions"`
	// Order is the legacy per-row ordering field. Display order now lives in
	// the setting's `order` list; kept so a caller can still nudge one row.
	Order *int `json:"order"`
}

// PlazaScenePatchItem is one entry of a batch request.
type PlazaScenePatchItem struct {
	ID    string          `json:"id"`
	Patch PlazaScenePatch `json:"patch"`
}

// EffectivePlazaScene is a scene as the plaza would render it: built-in
// defaults merged with the stored override, plus the live match count.
type EffectivePlazaScene struct {
	ID         string                                `json:"id"`
	Label      string                                `json:"label"`
	Enabled    bool                                  `json:"enabled"`
	Icon       string                                `json:"icon"`
	Builtin    bool                                  `json:"builtin"`
	Overridden bool                                  `json:"overridden"`
	Conditions []console_setting.PlazaSceneCondition `json:"conditions"`
	// Matched counts models that would carry this chip right now. A disabled
	// scene still reports it, so "is it safe to hide" is answerable.
	Matched int `json:"matched"`
	// Warning explains a scene that the plaza will not render (custom scene
	// without conditions), which is otherwise invisible from the JSON.
	Warning string `json:"warning,omitempty"`
}

// CurrentPlazaSceneSetting returns the stored rows and the explicit order.
func CurrentPlazaSceneSetting() ([]console_setting.PlazaSceneConfig, []string) {
	return console_setting.ParsePlazaSceneSetting(
		console_setting.GetConsoleSetting().PlazaScenes,
	)
}

// PlazaSceneSettingView is the raw stored value plus its parsed shape. Agents
// that want to do their own merge can use Raw; everyone else uses Scenes.
type PlazaSceneSettingView struct {
	Scenes []console_setting.PlazaSceneConfig `json:"scenes"`
	Order  []string                           `json:"order"`
}

// CurrentPlazaSceneSettingView never returns nil slices: an empty list is a
// valid answer and should not require a null check.
func CurrentPlazaSceneSettingView() PlazaSceneSettingView {
	scenes, order := CurrentPlazaSceneSetting()
	if scenes == nil {
		scenes = []console_setting.PlazaSceneConfig{}
	}
	if order == nil {
		order = []string{}
	}
	return PlazaSceneSettingView{Scenes: scenes, Order: order}
}

func savePlazaSceneSetting(scenes []console_setting.PlazaSceneConfig, order []string) error {
	if scenes == nil {
		scenes = []console_setting.PlazaSceneConfig{}
	}
	payload := console_setting.PlazaSceneSetting{Scenes: scenes}
	if len(order) > 0 {
		payload.Order = order
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	if err := console_setting.ValidatePlazaScenes(string(raw)); err != nil {
		return err
	}
	return UpdateOption(PlazaScenesOptionKey, string(raw))
}

// applyPlazaScenePatch is the pure merge: one patch over the stored list.
func applyPlazaScenePatch(
	scenes []console_setting.PlazaSceneConfig,
	id string,
	patch PlazaScenePatch,
) ([]console_setting.PlazaSceneConfig, *console_setting.PlazaSceneConfig, error) {
	id = strings.TrimSpace(id)
	builtin, isBuiltin := console_setting.BuiltinPlazaSceneByID(id)

	index := -1
	for i := range scenes {
		if scenes[i].ID == id {
			index = i
			break
		}
	}
	if index < 0 {
		if !isBuiltin {
			return scenes, nil, fmt.Errorf(
				"scene %q not found; POST /api/models/scenes creates a new one", id,
			)
		}
		// First edit of a built-in row: seed the override with the shipped
		// label so the stored row passes validation. Empty icon and empty
		// conditions mean "use the built-in default", which is what the
		// console writes too.
		enabled := true
		scenes = append(scenes, console_setting.PlazaSceneConfig{
			ID:      id,
			Label:   builtin.Label,
			Enabled: &enabled,
		})
		index = len(scenes) - 1
	}

	next := scenes[index]

	if patch.Label != nil {
		label := strings.TrimSpace(*patch.Label)
		if label == "" {
			return scenes, nil, fmt.Errorf("label must not be empty")
		}
		next.Label = label
	}
	if patch.Enabled != nil {
		enabled := *patch.Enabled
		next.Enabled = &enabled
	}
	if patch.Icon != nil {
		next.Icon = strings.TrimSpace(*patch.Icon)
	}
	if patch.Conditions != nil {
		conditions := make([]console_setting.PlazaSceneCondition, len(*patch.Conditions))
		copy(conditions, *patch.Conditions)
		next.Conditions = conditions
	}
	if patch.Order != nil {
		if isBuiltin {
			return scenes, nil, fmt.Errorf(
				"order is only stored per custom scene; use PUT /api/models/scenes/order for display order",
			)
		}
		next.Order = *patch.Order
	}

	if !isBuiltin && len(next.Conditions) == 0 {
		return scenes, nil, fmt.Errorf(
			"custom scene %q needs at least one condition", id,
		)
	}
	if err := console_setting.ValidatePlazaScene(next); err != nil {
		return scenes, nil, fmt.Errorf("scene %q: %w", id, err)
	}

	// Copy before mutating so a failed validation above never leaks a partial
	// update into the caller's slice.
	merged := make([]console_setting.PlazaSceneConfig, len(scenes))
	copy(merged, scenes)
	merged[index] = next
	return merged, &merged[index], nil
}

// PatchPlazaScene applies one partial update and persists the result.
func PatchPlazaScene(id string, patch PlazaScenePatch) (*console_setting.PlazaSceneConfig, error) {
	plazaSceneWriteMu.Lock()
	defer plazaSceneWriteMu.Unlock()

	scenes, order := CurrentPlazaSceneSetting()
	merged, scene, err := applyPlazaScenePatch(scenes, id, patch)
	if err != nil {
		return nil, err
	}
	if err := savePlazaSceneSetting(merged, order); err != nil {
		return nil, err
	}
	return scene, nil
}

// CreatePlazaScene adds a custom scene. A built-in id is rejected on purpose:
// editing one is a patch, and "create" would silently shadow the shipped label.
func CreatePlazaScene(scene console_setting.PlazaSceneConfig) (*console_setting.PlazaSceneConfig, error) {
	scene.ID = strings.TrimSpace(scene.ID)
	scene.Label = strings.TrimSpace(scene.Label)

	if _, isBuiltin := console_setting.BuiltinPlazaSceneByID(scene.ID); isBuiltin {
		return nil, fmt.Errorf(
			"id %q is a built-in scene; PATCH /api/models/scenes/%s changes it",
			scene.ID, scene.ID,
		)
	}
	if len(scene.Conditions) == 0 {
		return nil, fmt.Errorf("custom scene %q needs at least one condition", scene.ID)
	}
	if err := console_setting.ValidatePlazaScene(scene); err != nil {
		return nil, err
	}

	plazaSceneWriteMu.Lock()
	defer plazaSceneWriteMu.Unlock()

	scenes, order := CurrentPlazaSceneSetting()
	if len(scenes) >= console_setting.MaxPlazaScenes {
		return nil, fmt.Errorf(
			"plaza scenes cannot exceed %d entries", console_setting.MaxPlazaScenes,
		)
	}
	for _, existing := range scenes {
		if existing.ID == scene.ID {
			return nil, fmt.Errorf(
				"scene %q already exists; PATCH /api/models/scenes/%s changes it",
				scene.ID, scene.ID,
			)
		}
	}

	scenes = append(scenes, scene)
	if len(order) > 0 {
		order = append(order, scene.ID)
	}
	if err := savePlazaSceneSetting(scenes, order); err != nil {
		return nil, err
	}
	return &scene, nil
}

// DeletePlazaScene removes a custom scene and hides a built-in one. A built-in
// definition cannot be deleted: it is code in the plaza, and removing the
// override row would just bring the default back.
func DeletePlazaScene(id string) (hidden bool, err error) {
	id = strings.TrimSpace(id)
	_, isBuiltin := console_setting.BuiltinPlazaSceneByID(id)
	if isBuiltin {
		disabled := false
		if _, err := PatchPlazaScene(id, PlazaScenePatch{Enabled: &disabled}); err != nil {
			return false, err
		}
		return true, nil
	}

	plazaSceneWriteMu.Lock()
	defer plazaSceneWriteMu.Unlock()

	scenes, order := CurrentPlazaSceneSetting()
	kept := make([]console_setting.PlazaSceneConfig, 0, len(scenes))
	found := false
	for _, scene := range scenes {
		if scene.ID == id {
			found = true
			continue
		}
		kept = append(kept, scene)
	}
	if !found {
		return false, fmt.Errorf("scene %q not found", id)
	}
	order = removeString(order, id)
	return false, savePlazaSceneSetting(kept, order)
}

// SetPlazaSceneOrder rewrites the display order. Unlisted scenes keep their
// relative position at the end, which is what the console does: a caller may
// send only the ids it wants to move.
func SetPlazaSceneOrder(ids []string) ([]string, error) {
	plazaSceneWriteMu.Lock()
	defer plazaSceneWriteMu.Unlock()

	scenes, _ := CurrentPlazaSceneSetting()
	order, err := normalizePlazaSceneOrder(ids, scenes)
	if err != nil {
		return nil, err
	}
	if err := savePlazaSceneSetting(scenes, order); err != nil {
		return nil, err
	}
	return order, nil
}

// normalizePlazaSceneOrder validates the ids a caller sent and appends every
// scene it did not mention. Pure so the rule is testable without a database.
func normalizePlazaSceneOrder(ids []string, scenes []console_setting.PlazaSceneConfig) ([]string, error) {
	known := make(map[string]struct{}, len(console_setting.BuiltinPlazaScenes)+len(scenes))
	for _, scene := range console_setting.BuiltinPlazaScenes {
		known[scene.ID] = struct{}{}
	}
	for _, scene := range scenes {
		known[scene.ID] = struct{}{}
	}

	seen := make(map[string]struct{}, len(ids))
	order := make([]string, 0, len(known))
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" {
			continue
		}
		if _, ok := known[id]; !ok {
			return nil, fmt.Errorf("scene %q not found", id)
		}
		if _, duplicate := seen[id]; duplicate {
			return nil, fmt.Errorf("order: duplicate id %q", id)
		}
		seen[id] = struct{}{}
		order = append(order, id)
	}

	// Append the rest: built-ins in shipped order, then custom scenes in their
	// stored order. Stable, so a partial order never scrambles the tail.
	for _, scene := range console_setting.BuiltinPlazaScenes {
		if _, ok := seen[scene.ID]; !ok {
			order = append(order, scene.ID)
			seen[scene.ID] = struct{}{}
		}
	}
	for _, scene := range scenes {
		if _, ok := seen[scene.ID]; !ok {
			order = append(order, scene.ID)
			seen[scene.ID] = struct{}{}
		}
	}
	return order, nil
}

// ApplyPlazaScenePatches applies several patches in one save. A bad entry is
// reported without discarding the others, matching POST /api/models/batch.
func ApplyPlazaScenePatches(items []PlazaScenePatchItem) (updated []string, failed []PlazaSceneFailure) {
	plazaSceneWriteMu.Lock()
	defer plazaSceneWriteMu.Unlock()

	scenes, order := CurrentPlazaSceneSetting()
	updated = make([]string, 0, len(items))
	failed = make([]PlazaSceneFailure, 0)

	for _, item := range items {
		merged, _, err := applyPlazaScenePatch(scenes, item.ID, item.Patch)
		if err != nil {
			failed = append(failed, PlazaSceneFailure{ID: item.ID, Error: err.Error()})
			continue
		}
		scenes = merged
		updated = append(updated, item.ID)
	}
	if len(updated) == 0 {
		return updated, failed
	}
	if err := savePlazaSceneSetting(scenes, order); err != nil {
		return []string{}, append(failed, PlazaSceneFailure{Error: err.Error()})
	}
	return updated, failed
}

// PlazaSceneFailure is one rejected entry of a batch.
type PlazaSceneFailure struct {
	ID    string `json:"id,omitempty"`
	Error string `json:"error"`
}

// EffectivePlazaScenes merges built-in defaults with the stored overrides and
// counts matches. Passing a nil model list returns the merge with zero counts,
// which is what a schema/read-only caller wants.
func EffectivePlazaScenes(models []Model) []EffectivePlazaScene {
	scenes, order := CurrentPlazaSceneSetting()
	byID := make(map[string]console_setting.PlazaSceneConfig, len(scenes))
	for _, scene := range scenes {
		byID[scene.ID] = scene
	}

	entries := make([]EffectivePlazaScene, 0, len(console_setting.BuiltinPlazaScenes)+len(scenes))
	seen := make(map[string]struct{}, len(scenes))
	for _, builtin := range console_setting.BuiltinPlazaScenes {
		override, overridden := byID[builtin.ID]
		entry := EffectivePlazaScene{
			ID:         builtin.ID,
			Label:      builtin.Label,
			Enabled:    true,
			Icon:       builtin.Icon,
			Builtin:    true,
			Overridden: overridden,
			Conditions: cloneConditions(builtin.Conditions),
		}
		if overridden {
			seen[builtin.ID] = struct{}{}
			if label := strings.TrimSpace(override.Label); label != "" {
				entry.Label = label
			}
			if override.Enabled != nil {
				entry.Enabled = *override.Enabled
			}
			if icon := strings.TrimSpace(override.Icon); icon != "" {
				entry.Icon = icon
			}
			// Empty conditions mean "the shipped default", not "match nothing":
			// that is how the console stores a rename-only row.
			if len(override.Conditions) > 0 {
				entry.Conditions = cloneConditions(override.Conditions)
			}
		}
		entries = append(entries, entry)
	}

	for _, scene := range scenes {
		if _, ok := seen[scene.ID]; ok {
			continue
		}
		enabled := true
		if scene.Enabled != nil {
			enabled = *scene.Enabled
		}
		entry := EffectivePlazaScene{
			ID:         scene.ID,
			Label:      scene.Label,
			Enabled:    enabled,
			Icon:       scene.Icon,
			Builtin:    false,
			Overridden: true,
			Conditions: cloneConditions(scene.Conditions),
		}
		if len(entry.Conditions) == 0 {
			entry.Warning = "no conditions: the plaza does not render this scene"
		}
		entries = append(entries, entry)
	}

	if len(order) > 0 {
		rank := make(map[string]int, len(order))
		for index, id := range order {
			if _, ok := rank[id]; !ok {
				rank[id] = index
			}
		}
		sort.SliceStable(entries, func(i, j int) bool {
			left, leftOK := rank[entries[i].ID]
			right, rightOK := rank[entries[j].ID]
			if !leftOK {
				left = len(order)
			}
			if !rightOK {
				right = len(order)
			}
			return left < right
		})
	}

	// `all` matches everything including tools; a scene without conditions is
	// hidden by the front end, so it counts zero. Both rules mirror
	// buildPlazaScenes in web/src/features/pricing/lib/plaza.ts.
	for i := range entries {
		if len(models) == 0 {
			continue
		}
		entries[i].Matched = countPlazaSceneMatches(entries[i], models)
	}
	return entries
}

// PlazaSceneMatchesModel is exported for tests and for future server-side
// validation ("this scene matches nothing").
func PlazaSceneMatchesModel(scene EffectivePlazaScene, mi Model) bool {
	if len(scene.Conditions) == 0 {
		return scene.ID == "all"
	}
	for _, condition := range scene.Conditions {
		if !plazaSceneConditionMatches(condition, mi) {
			return false
		}
	}
	return true
}

func countPlazaSceneMatches(scene EffectivePlazaScene, models []Model) int {
	total := 0
	for _, mi := range models {
		if PlazaSceneMatchesModel(scene, mi) {
			total++
		}
	}
	return total
}

func plazaSceneConditionMatches(condition console_setting.PlazaSceneCondition, mi Model) bool {
	switch condition.Field {
	case "kind":
		kind := mi.Kind
		if kind == "" {
			kind = "model"
		}
		return condition.Op == "eq" && kind == conditionValueString(condition.Value)
	case "license":
		return condition.Op == "eq" && mi.License == conditionValueString(condition.Value)
	case "capabilities":
		return condition.Op == "has" &&
			containsCSVValue(mi.Capabilities, conditionValueString(condition.Value))
	case "input_modalities":
		return condition.Op == "has" &&
			containsCSVValue(mi.InputModalities, conditionValueString(condition.Value))
	case "output_modalities":
		return condition.Op == "has" &&
			containsCSVValue(mi.OutputModalities, conditionValueString(condition.Value))
	case "tags":
		return condition.Op == "has" &&
			containsCSVValue(mi.Tags, conditionValueString(condition.Value))
	case "context_length":
		limit, ok := conditionValueFloat(condition.Value)
		if !ok {
			return false
		}
		switch condition.Op {
		case "gte":
			return float64(mi.ContextLength) >= limit
		case "lte":
			return float64(mi.ContextLength) <= limit
		}
	case "release_days":
		limit, ok := conditionValueFloat(condition.Value)
		if !ok {
			return false
		}
		if mi.ReleaseDate == "" {
			return false
		}
		// 发布日期是「日期」不是 UTC 时刻：按本地时区取零点，否则东八区 00:00–08:00 期间
		// 当天发布的模型会落到未来（age < 0）而被判定为「不是最近发布」。
		released, err := time.ParseInLocation("2006-01-02", mi.ReleaseDate, time.Local)
		if err != nil {
			return false
		}
		age := time.Since(released)
		return age >= 0 && age <= time.Duration(limit)*24*time.Hour
	}
	return false
}

func conditionValueString(value any) string {
	if typed, ok := value.(string); ok {
		return strings.TrimSpace(typed)
	}
	return ""
}

func conditionValueFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return parsed, err == nil
	}
	return 0, false
}

func containsCSVValue(values, target string) bool {
	if target == "" {
		return false
	}
	for _, value := range splitCSV(values) {
		if value == target {
			return true
		}
	}
	return false
}

func cloneConditions(source []console_setting.PlazaSceneCondition) []console_setting.PlazaSceneCondition {
	if len(source) == 0 {
		return []console_setting.PlazaSceneCondition{}
	}
	cloned := make([]console_setting.PlazaSceneCondition, len(source))
	copy(cloned, source)
	return cloned
}

func removeString(values []string, target string) []string {
	kept := make([]string, 0, len(values))
	for _, value := range values {
		if value != target {
			kept = append(kept, value)
		}
	}
	return kept
}
