package model

import (
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/console_setting"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	// PlazaScenesOptionKey is the option row this feature owns.
	PlazaScenesOptionKey = "console_setting.plaza_scenes"
	// PlazaSceneBatchLimit matches the model batch endpoint's order of
	// magnitude: a scene list is capped at 12 entries anyway.
	PlazaSceneBatchLimit = 24
)

// Keep local publication in commit order. The database serializes writers across nodes.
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
	common.OptionMapRWMutex.RLock()
	raw := console_setting.GetConsoleSetting().PlazaScenes
	common.OptionMapRWMutex.RUnlock()
	return console_setting.ParsePlazaSceneSetting(raw)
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

func mutatePlazaSceneSetting(change func(*console_setting.PlazaSceneSetting) error) error {
	plazaSceneWriteMu.Lock()
	defer plazaSceneWriteMu.Unlock()

	var raw string
	err := DB.Transaction(func(tx *gorm.DB) error {
		row := Option{Key: PlazaScenesOptionKey, Value: ""}
		if err := tx.Clauses(clause.OnConflict{DoNothing: true}).Create(&row).Error; err != nil {
			return err
		}
		// The insert also acquires SQLite's write lock before the first read.
		if err := lockForUpdate(tx).Where(commonKeyCol+" = ?", row.Key).First(&row).Error; err != nil {
			return err
		}
		setting, err := console_setting.DecodeStoredPlazaScenes(row.Value)
		if err != nil {
			return err
		}
		if err := change(&setting); err != nil {
			return err
		}
		if setting.Scenes == nil {
			setting.Scenes = []console_setting.PlazaSceneConfig{}
		}
		encoded, err := common.Marshal(setting)
		if err != nil {
			return err
		}
		raw = string(encoded)
		if err := console_setting.ValidatePlazaScenes(raw); err != nil {
			return err
		}
		return tx.Model(&Option{}).Where(commonKeyCol+" = ?", row.Key).Update("value", raw).Error
	})
	if err != nil {
		return err
	}
	err = updateOptionMap(PlazaScenesOptionKey, raw)
	BumpSyncTopic(SyncTopicOptions)
	return err
}

func ReplacePlazaScenes(draft console_setting.PlazaSceneSetting) error {
	if draft.Scenes == nil {
		return errors.New("scenes must be an array")
	}
	return mutatePlazaSceneSetting(func(setting *console_setting.PlazaSceneSetting) error {
		if len(draft.Order) > 0 {
			for _, id := range draft.Order {
				if id == "" || id != strings.TrimSpace(id) {
					return fmt.Errorf("scene %q not found", id)
				}
			}
			order, err := normalizePlazaSceneOrder(draft.Order, draft.Scenes, nil)
			if err != nil {
				return err
			}
			draft.Order = order
		}
		*setting = draft
		return nil
	})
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
		if id == "all" && len(*patch.Conditions) > 0 {
			return scenes, nil, fmt.Errorf("scene all cannot have conditions")
		}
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
	var scene *console_setting.PlazaSceneConfig
	err := mutatePlazaSceneSetting(func(setting *console_setting.PlazaSceneSetting) error {
		var err error
		setting.Scenes, scene, err = applyPlazaScenePatch(setting.Scenes, id, patch)
		return err
	})
	if err != nil {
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

	err := mutatePlazaSceneSetting(func(setting *console_setting.PlazaSceneSetting) error {
		for _, existing := range setting.Scenes {
			if existing.ID == scene.ID {
				return fmt.Errorf("scene %q already exists; PATCH /api/models/scenes/%s changes it", scene.ID, scene.ID)
			}
		}
		setting.Scenes = append(setting.Scenes, scene)
		if len(setting.Order) > 0 && !slices.Contains(setting.Order, scene.ID) {
			setting.Order = append(setting.Order, scene.ID)
		}
		return nil
	})
	if err != nil {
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

	return false, mutatePlazaSceneSetting(func(setting *console_setting.PlazaSceneSetting) error {
		for i, scene := range setting.Scenes {
			if scene.ID == id {
				setting.Scenes = slices.Delete(setting.Scenes, i, i+1)
				setting.Order = removeString(setting.Order, id)
				return nil
			}
		}
		return fmt.Errorf("scene %q not found", id)
	})
}

// SetPlazaSceneOrder rewrites the display order. Unlisted scenes keep their
// relative position at the end, which is what the console does: a caller may
// send only the ids it wants to move.
func SetPlazaSceneOrder(ids []string) ([]string, error) {
	var order []string
	err := mutatePlazaSceneSetting(func(setting *console_setting.PlazaSceneSetting) error {
		var err error
		order, err = normalizePlazaSceneOrder(ids, setting.Scenes, setting.Order)
		setting.Order = order
		return err
	})
	if err != nil {
		return nil, err
	}
	return order, nil
}

// normalizePlazaSceneOrder validates the ids a caller sent and appends every
// scene it did not mention. Pure so the rule is testable without a database.
func normalizePlazaSceneOrder(ids []string, scenes []console_setting.PlazaSceneConfig, baseOrder []string) ([]string, error) {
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

	// The effective tail is the saved order followed by any unlisted defaults and custom rows.
	for _, id := range baseOrder {
		if _, exists := known[id]; !exists {
			continue
		}
		if _, ok := seen[id]; !ok {
			order = append(order, id)
			seen[id] = struct{}{}
		}
	}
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
func ApplyPlazaScenePatches(items []PlazaScenePatchItem) (updated []string, failed []PlazaSceneFailure, err error) {
	updated = make([]string, 0, len(items))
	failed = make([]PlazaSceneFailure, 0)
	noUpdates := errors.New("no valid scene patches")
	err = mutatePlazaSceneSetting(func(setting *console_setting.PlazaSceneSetting) error {
		for _, item := range items {
			merged, _, err := applyPlazaScenePatch(setting.Scenes, item.ID, item.Patch)
			if err != nil {
				failed = append(failed, PlazaSceneFailure{ID: item.ID, Error: err.Error()})
				continue
			}
			setting.Scenes = merged
			updated = append(updated, item.ID)
		}
		if len(updated) == 0 {
			return noUpdates
		}
		return nil
	})
	if err != nil && !errors.Is(err, noUpdates) {
		return []string{}, failed, err
	}
	return updated, failed, nil
}

// PlazaSceneFailure is one rejected entry of a batch.
type PlazaSceneFailure struct {
	ID    string `json:"id,omitempty"`
	Error string `json:"error"`
}

// PlazaSceneCatalogModels folds aliases only when their main model is also for sale.
func PlazaSceneCatalogModels(catalog []ModelCatalogEntry) []Model {
	mains := make(map[string]bool, len(catalog))
	for _, entry := range catalog {
		if entry.Status == 1 && entry.AliasOf == "" {
			mains[entry.ModelName] = true
		}
	}
	models := make([]Model, 0, len(catalog))
	for _, entry := range catalog {
		if entry.Status != 1 || (entry.AliasOf != "" && mains[entry.AliasOf]) {
			continue
		}
		kind := entry.Kind
		if kind == "" {
			kind = "model"
		}
		models = append(models, Model{
			ModelName: entry.ModelName, Kind: kind, License: entry.License, Tags: entry.Tags,
			ContextLength: entry.ContextLength, ReleaseDate: entry.ReleaseDate,
			Capabilities:     strings.Join(entry.Capabilities, ","),
			InputModalities:  strings.Join(entry.InputModalities, ","),
			OutputModalities: strings.Join(entry.OutputModalities, ","),
		})
	}
	return models
}

// EffectivePlazaScenes merges built-in defaults with the stored overrides and
// counts matches. Passing a nil model list returns the merge with zero counts,
// which is what a schema/read-only caller wants.
func EffectivePlazaScenes(models []Model) []EffectivePlazaScene {
	return CurrentPlazaSceneSettingView().EffectiveScenes(models)
}

func (view PlazaSceneSettingView) EffectiveScenes(models []Model) []EffectivePlazaScene {
	scenes, order := view.Scenes, view.Order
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
			if builtin.ID != "all" && len(override.Conditions) > 0 {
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
	if scene.ID == "all" {
		return true
	}
	if len(scene.Conditions) == 0 {
		return false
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
		return condition.Op == "eq" && strings.EqualFold(kind, conditionValueString(condition.Value))
	case "license":
		return condition.Op == "eq" && strings.EqualFold(mi.License, conditionValueString(condition.Value))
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
		if condition.Op != "lte" || mi.ReleaseDate == "" {
			return false
		}
		released, err := time.ParseInLocation("2006-01-02", mi.ReleaseDate, time.Local)
		if err != nil {
			return false
		}
		y, m, d := time.Now().Date()
		today := time.Date(y, m, d, 0, 0, 0, 0, time.Local)
		ageDays := calendarDaysBetween(released, today)
		return ageDays >= 0 && float64(ageDays) <= limit
	}
	return false
}

// Compare calendar dates at UTC midnight so DST cannot add or remove a day.
func calendarDaysBetween(from, to time.Time) int64 {
	y, m, d := from.Date()
	start := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	y, m, d = to.Date()
	end := time.Date(y, m, d, 0, 0, 0, 0, time.UTC)
	return (end.Unix() - start.Unix()) / 86400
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
		if strings.EqualFold(value, target) {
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
