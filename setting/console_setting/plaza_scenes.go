package console_setting

import (
	"fmt"
	"math"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
)

// A plaza scene is a shortcut filter on the public model catalog — the chip row
// above the price list. The built-in ones are code in the front end, because
// each is a predicate over model fields that would be awkward to express as
// data (and worth keeping out of an untyped eval).
//
// This setting exists so operations can add a scene, relabel one, or hide one
// without a release. It is data, not code: a whitelist of fields and operators,
// AND-joined, validated on write. The front end evaluates the same table, so
// the two sides must stay in step — see PRICING_SCENE_FIELDS in
// web/src/features/pricing/lib/plaza.ts.

// PlazaSceneCondition is one clause of a scene. Conditions are ANDed.
type PlazaSceneCondition struct {
	// Field is one of the keys in plazaSceneFieldOps.
	Field string `json:"field"`
	// Op is one of eq / has / gte / lte, restricted per field.
	Op string `json:"op"`
	// Value is a string for eq/has and a number for gte/lte.
	Value any `json:"value"`
}

// PlazaSceneConfig is one chip on the plaza.
type PlazaSceneConfig struct {
	// ID is the URL value (`?scene=<id>`) and the identity used to override a
	// built-in scene. Renaming it breaks shared links, so it is validated.
	ID string `json:"id"`
	// Label is displayed as-is. Built-in labels go through the translation
	// table; a custom label is shown in the language it was written in.
	Label string `json:"label"`
	// Enabled defaults to true; false hides the scene without deleting it.
	Enabled *bool `json:"enabled,omitempty"`
	// Conditions are ANDed. Empty means "matches nothing", which the editor
	// rejects: a scene nobody can match is a dead chip.
	Conditions []PlazaSceneCondition `json:"conditions"`
	// Icon is a name the front end maps to a glyph (see SCENE_ICONS). Unknown
	// names fall back to the built-in default, so this never blocks a save.
	Icon string `json:"icon,omitempty"`
	// Order is the old per-entry ordering of custom scenes. Display order now
	// lives in the payload's `order` list; kept so older configs still load.
	Order int `json:"order,omitempty"`
}

// PlazaSceneSetting is the stored value.
//
//	A bare array  -> scenes only (the original shape)
//	{scenes,order} -> scenes plus an explicit display order
//
// Order lists every scene the operator reordered, built-ins included, because
// "put 工具 before 上新" is a decision that cannot be expressed by sorting
// custom scenes among themselves.
type PlazaSceneSetting struct {
	Scenes []PlazaSceneConfig `json:"scenes"`
	Order  []string           `json:"order,omitempty"`
}

const (
	// MaxPlazaScenes caps a row that has to stay readable at phone width.
	MaxPlazaScenes = 12
	// MaxPlazaSceneConditions keeps one chip from becoming a query builder.
	MaxPlazaSceneConditions = 8
	maxPlazaSceneLabelRunes = 32
	// MaxPlazaSceneOrder covers built-ins plus custom scenes with slack.
	MaxPlazaSceneOrder = 40
)

// plazaSceneFieldOps is the whitelist: field -> allowed operators.
//
// The list is deliberately short. Anything that needs arithmetic, negation or a
// reference to another model belongs in code, where it can be reviewed — this
// table is what an operator can express from a settings page.
var plazaSceneFieldOps = map[string][]string{
	"kind":              {"eq"}, // model | tool | file
	"license":           {"eq"}, // open | closed | ""
	"capabilities":      {"has"},
	"input_modalities":  {"has"},
	"output_modalities": {"has"},
	"tags":              {"has"},
	"context_length":    {"gte", "lte"},
	"release_days":      {"lte"}, // released within N days
}

// Keep these in sync with allowedModelCapabilities and allowedModelModalities in model/model_meta.go.
var plazaSceneCapabilities = []string{
	"function_calling", "streaming", "vision", "json_mode", "structured_output", "reasoning",
	"system_prompt", "web_search", "code_interpreter", "caching", "embeddings",
}
var plazaSceneModalities = []string{"text", "image", "audio", "video", "file"}

var (
	plazaSceneIDRegex   = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,31}$`)
	plazaSceneIconRegex = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)
)

// ParsePlazaScenes reads the setting for delivery.
//
// Malformed entries are dropped rather than failing the catalog: a bad row in a
// settings string must not take the price list down with it. Writes go through
// ValidatePlazaScenes, so this is a second line of defence, not the first.
func ParsePlazaScenes(raw string) []PlazaSceneConfig {
	scenes, _ := ParsePlazaSceneSetting(raw)
	if len(scenes) == 0 {
		return nil
	}
	return scenes
}

// ParsePlazaSceneSetting reads the stored value for delivery: scenes plus the
// explicit display order (nil when the operator never reordered anything).
func ParsePlazaSceneSetting(raw string) ([]PlazaSceneConfig, []string) {
	setting, err := DecodeStoredPlazaScenes(raw)
	if err != nil {
		return nil, nil
	}
	kept := make([]PlazaSceneConfig, 0, len(setting.Scenes))
	seen := make(map[string]struct{}, len(setting.Scenes))
	for _, scene := range setting.Scenes {
		if err := validatePlazaScene(scene); err != nil {
			continue
		}
		if _, duplicate := seen[scene.ID]; duplicate {
			continue
		}
		seen[scene.ID] = struct{}{}
		kept = append(kept, scene)
		if len(kept) == MaxPlazaScenes {
			break
		}
	}

	order := make([]string, 0, len(setting.Order))
	ordered := make(map[string]struct{}, len(setting.Order))
	for _, id := range setting.Order {
		id = strings.TrimSpace(id)
		if !plazaSceneIDRegex.MatchString(id) {
			continue
		}
		if _, duplicate := ordered[id]; duplicate {
			continue
		}
		ordered[id] = struct{}{}
		order = append(order, id)
		if len(order) == MaxPlazaSceneOrder {
			break
		}
	}
	return kept, order
}

// DecodeStoredPlazaScenes keeps edits from silently dropping damaged rows.
func DecodeStoredPlazaScenes(raw string) (PlazaSceneSetting, error) {
	setting, err := decodePlazaSceneSetting(raw)
	if err != nil {
		return PlazaSceneSetting{}, err
	}
	for i := range setting.Scenes {
		if setting.Scenes[i].ID == "all" {
			setting.Scenes[i].Conditions = nil
		}
	}
	return setting, nil
}

// decodePlazaSceneSetting accepts both the legacy bare array and the current
// object shape.
func decodePlazaSceneSetting(raw string) (PlazaSceneSetting, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return PlazaSceneSetting{}, nil
	}
	if strings.HasPrefix(raw, "[") {
		var scenes []PlazaSceneConfig
		if err := common.UnmarshalJsonStr(raw, &scenes); err != nil {
			return PlazaSceneSetting{}, err
		}
		return PlazaSceneSetting{Scenes: scenes}, nil
	}
	var setting PlazaSceneSetting
	if err := common.UnmarshalJsonStr(raw, &setting); err != nil {
		return PlazaSceneSetting{}, err
	}
	return setting, nil
}

// ValidatePlazaScenes checks a value before it is saved.
func ValidatePlazaScenes(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	setting, err := decodePlazaSceneSetting(raw)
	if err != nil {
		return fmt.Errorf("invalid plaza scenes: %w", err)
	}
	if len(setting.Scenes) > MaxPlazaScenes {
		return fmt.Errorf("plaza scenes cannot exceed %d entries", MaxPlazaScenes)
	}
	seen := make(map[string]struct{}, len(setting.Scenes))
	for index, scene := range setting.Scenes {
		if err := validatePlazaScene(scene); err != nil {
			return fmt.Errorf("scene #%d: %w", index+1, err)
		}
		if _, duplicate := seen[scene.ID]; duplicate {
			return fmt.Errorf("scene #%d: duplicate id %q", index+1, scene.ID)
		}
		seen[scene.ID] = struct{}{}
	}
	if len(setting.Order) > MaxPlazaSceneOrder {
		return fmt.Errorf("scene order cannot exceed %d entries", MaxPlazaSceneOrder)
	}
	ordered := make(map[string]struct{}, len(setting.Order))
	for index, id := range setting.Order {
		if !plazaSceneIDRegex.MatchString(id) {
			return fmt.Errorf("order #%d: id %q must be 2-32 chars of lowercase letters, digits or dashes", index+1, id)
		}
		if _, duplicate := ordered[id]; duplicate {
			return fmt.Errorf("order #%d: duplicate id %q", index+1, id)
		}
		ordered[id] = struct{}{}
	}
	return nil
}

func validatePlazaScene(scene PlazaSceneConfig) error {
	if !plazaSceneIDRegex.MatchString(scene.ID) {
		return fmt.Errorf("id %q must be 2-32 chars of lowercase letters, digits or dashes", scene.ID)
	}
	if icon := strings.TrimSpace(scene.Icon); icon != "" && !plazaSceneIconRegex.MatchString(icon) {
		return fmt.Errorf("icon %q must be 1-24 chars of lowercase letters, digits or dashes", icon)
	}
	label := strings.TrimSpace(scene.Label)
	if label == "" {
		return fmt.Errorf("label must not be empty")
	}
	if len([]rune(label)) > maxPlazaSceneLabelRunes {
		return fmt.Errorf("label must be at most %d characters", maxPlazaSceneLabelRunes)
	}
	// 条件可以留空：那是「只改内置场景的名字或把它隐藏」的写法。
	// 新 id 却没有条件时前端会整条忽略，不会变成匹配一切的片子。
	if scene.ID == "all" && len(scene.Conditions) > 0 {
		return fmt.Errorf("scene all cannot have conditions")
	}
	if len(scene.Conditions) > MaxPlazaSceneConditions {
		return fmt.Errorf("conditions cannot exceed %d entries", MaxPlazaSceneConditions)
	}
	for index, condition := range scene.Conditions {
		if err := validatePlazaSceneCondition(condition); err != nil {
			return fmt.Errorf("condition #%d: %w", index+1, err)
		}
	}
	return nil
}

func validatePlazaSceneCondition(condition PlazaSceneCondition) error {
	ops, ok := plazaSceneFieldOps[condition.Field]
	if !ok {
		return fmt.Errorf("field %q is not allowed (allowed: %s)", condition.Field, strings.Join(plazaSceneFields(), ", "))
	}
	if !containsString(ops, condition.Op) {
		return fmt.Errorf("op %q is not allowed for %q (allowed: %s)", condition.Op, condition.Field, strings.Join(ops, ", "))
	}
	switch condition.Op {
	case "eq", "has":
		value, ok := condition.Value.(string)
		if !ok {
			return fmt.Errorf("value for %s must be a string", condition.Op)
		}
		value = strings.TrimSpace(value)
		if value == "" {
			return fmt.Errorf("value must not be empty")
		}
		if condition.Field == "kind" && !containsString([]string{"model", "tool", "file"}, value) {
			return fmt.Errorf("kind must be model, tool or file")
		}
		if condition.Field == "license" && !containsString([]string{"open", "closed"}, value) {
			return fmt.Errorf("license must be open or closed")
		}
		switch condition.Field {
		case "capabilities":
			if !slices.Contains(plazaSceneCapabilities, strings.ToLower(value)) {
				return fmt.Errorf("unknown capability %q", value)
			}
		case "input_modalities", "output_modalities":
			if !slices.Contains(plazaSceneModalities, strings.ToLower(value)) {
				return fmt.Errorf("unknown modality %q", value)
			}
		}
	case "gte", "lte":
		number, ok := toFloat(condition.Value)
		if !ok || math.IsNaN(number) || math.IsInf(number, 0) {
			return fmt.Errorf("value for %s must be a finite number", condition.Op)
		}
		if number < 0 {
			return fmt.Errorf("value for %s must not be negative", condition.Op)
		}
	}
	return nil
}

func plazaSceneFields() []string {
	fields := make([]string, 0, len(plazaSceneFieldOps))
	for field := range plazaSceneFieldOps {
		fields = append(fields, field)
	}
	// map iteration is random; the message is read by an operator.
	for i := 1; i < len(fields); i++ {
		for j := i; j > 0 && fields[j] < fields[j-1]; j-- {
			fields[j], fields[j-1] = fields[j-1], fields[j]
		}
	}
	return fields
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

// toFloat accepts what JSON actually produces for a number (float64) and what a
// hand-written settings payload may carry (int, string digits).
func toFloat(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}
