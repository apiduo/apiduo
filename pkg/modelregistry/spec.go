package modelregistry

import (
	"bytes"
	"errors"
	"maps"
	"slices"

	"github.com/QuantumNous/new-api/common"
)

type Issue struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

func (i Issue) Error() string { return i.Field + ": " + i.Message }

type LocalizedText = map[string]string

type ParamSpec struct {
	Type        string                   `json:"type,omitempty"`
	ItemType    string                   `json:"item_type,omitempty"`
	Enum        []any                    `json:"enum,omitempty"`
	EnumLabels  map[string]LocalizedText `json:"enum_labels,omitempty"`
	ValueFormat string                   `json:"value_format,omitempty"`
	Pattern     string                   `json:"pattern,omitempty"`
	UIControl   string                   `json:"ui_control,omitempty"`
	Semantic    string                   `json:"semantic,omitempty"`
	Min         *float64                 `json:"min,omitempty"`
	Max         *float64                 `json:"max,omitempty"`
	MinChars    *int                     `json:"min_chars,omitempty"`
	MinItems    *int                     `json:"min_items,omitempty"`
	Properties  map[string]ParamSpec     `json:"properties,omitempty"`
	MaxChars    *int                     `json:"max_chars,omitempty"`
	MaxItems    *int                     `json:"max_items,omitempty"`
	Default     any                      `json:"default,omitempty"`
	Required    bool                     `json:"required,omitempty"`
	Note        string                   `json:"note,omitempty"`
	Example     any                      `json:"example,omitempty"`
	MinPixels   *int64                   `json:"min_pixels,omitempty"`
	MaxPixels   *int64                   `json:"max_pixels,omitempty"`
	EnumOpen    bool                     `json:"enum_open,omitempty"`
	requiredSet bool
	noteSet     bool
}

var validValueFormats = map[string]bool{
	"pixels": true, "tier": true, "ratio": true,
	"pixels_or_tier": true, "ratio_or_tier": true, "pixels_or_ratio": true,
}

var validUIControls = map[string]bool{
	"textarea": true, "image_upload": true, "size_picker": true, "ratio_picker": true,
	"segmented": true, "select": true, "number": true, "switch": true, "json": true, "text": true,
}

var validSemantics = map[string]bool{
	"prompt": true, "ref_images": true, "size": true, "aspect_ratio": true, "resolution": true,
	"duration_sec": true, "quality": true, "n": true, "voice": true, "response_format": true, "query": true,
}

func narrowValueFormat(base, patch string) bool {
	if base == "" || base == patch {
		return true
	}
	switch base {
	case "pixels_or_tier":
		return patch == "pixels" || patch == "tier"
	case "ratio_or_tier":
		return patch == "ratio" || patch == "tier"
	case "pixels_or_ratio":
		return patch == "pixels" || patch == "ratio"
	}
	return false
}

// Preserve explicit false and empty notes when storing a delta. Emitting
// required:false for an omitted field would invalidate required parameters.
func (p ParamSpec) MarshalJSON() ([]byte, error) {
	type plain ParamSpec
	var required *bool
	var note *string
	if p.requiredSet || p.Required {
		required = &p.Required
	}
	if p.noteSet || p.Note != "" {
		note = &p.Note
	}
	return common.Marshal(struct {
		plain
		Required *bool   `json:"required,omitempty"`
		Note     *string `json:"note,omitempty"`
	}{plain(p), required, note})
}

type Limits struct {
	MaxPromptChars *int `json:"max_prompt_chars,omitempty"`
}

type Delta struct {
	Params map[string]ParamSpec `json:"params,omitempty"`
	Limits *Limits              `json:"limits,omitempty"`
	Async  *bool                `json:"async,omitempty"`
}

func invalidDelta(path, hint string) Issue {
	return Issue{"DELTA_INVALID_JSON", path, "Invalid delta JSON or field type.", hint}
}

func (d *Delta) UnmarshalJSON(data []byte) error {
	var fields map[string]common.RawMessage
	if err := common.Unmarshal(data, &fields); err != nil {
		return invalidDelta("delta", "Use one JSON object with params, limits or async.")
	}
	var out Delta
	var params map[string]common.RawMessage
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		raw := fields[key]
		switch key {
		case "params":
			if err := common.Unmarshal(raw, &params); err != nil || params == nil {
				return invalidDelta(key, "Use a JSON object.")
			}
		case "async":
			if err := common.Unmarshal(raw, &out.Async); err != nil || out.Async == nil {
				return invalidDelta(key, "Use true or false.")
			}
		case "limits":
			var limits map[string]common.RawMessage
			if err := common.Unmarshal(raw, &limits); err != nil || limits == nil {
				return invalidDelta(key, "Use a JSON object.")
			}
			for _, name := range slices.Sorted(maps.Keys(limits)) {
				if name != "max_prompt_chars" {
					return Issue{"DELTA_UNKNOWN_FIELD", "limits." + name, "Unknown limit.", "Use max_prompt_chars."}
				}
			}
			if len(limits) > 0 {
				if err := common.Unmarshal(raw, &out.Limits); err != nil || out.Limits.MaxPromptChars == nil {
					return invalidDelta("limits.max_prompt_chars", "Use an integer.")
				}
			}
		default:
			return Issue{"DELTA_UNKNOWN_FIELD", key, "Unknown delta field.", "Use params, limits or async."}
		}
	}
	if len(params) > 0 {
		out.Params = make(map[string]ParamSpec, len(params))
	}
	for _, name := range slices.Sorted(maps.Keys(params)) {
		raw := params[name]
		path := "params." + name
		var fields map[string]common.RawMessage
		if err := common.Unmarshal(raw, &fields); err != nil {
			return invalidDelta(path, "Check the parameter field types.")
		}
		if fields == nil {
			return invalidDelta(path, "Use a JSON object.")
		}
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			switch k {
			case "type", "enum", "min", "max", "min_chars", "max_chars", "min_items", "max_items", "default", "required", "note", "enum_labels", "value_format":
			case "example", "item_type", "pattern", "ui_control", "semantic", "properties", "min_pixels", "max_pixels", "enum_open":
				return Issue{"DELTA_UNKNOWN_FIELD", path + "." + k, "Template-only parameter field.", "Remove this field or override one of type, enum, bounds, default, required, note, enum_labels or value_format."}
			default:
				return Issue{"DELTA_UNKNOWN_FIELD", path + "." + k, "Unknown delta field.", "Remove this field."}
			}
			if string(fields[k]) == "null" {
				if k == "default" {
					return Issue{"DEFAULT_INVALID", path + ".default", "Null is not a typed default.", "Omit default to inherit."}
				}
				return invalidDelta(path+"."+k, "Omit the field to inherit.")
			}
		}
		var p ParamSpec
		if err := common.Unmarshal(raw, &p); err != nil {
			return invalidDelta(path, "Check the parameter field types.")
		}
		if _, ok := fields["type"]; ok && p.Type == "" {
			return Issue{"PARAM_TYPE_INVALID", path + ".type", "Empty parameter type.", "Use a supported type or omit it for an existing parameter."}
		}
		_, p.requiredSet = fields["required"]
		_, p.noteSet = fields["note"]
		out.Params[name] = p
	}
	*d = out
	return nil
}

func DecodeDelta(data []byte) (Delta, []Issue) {
	if len(data) == 0 {
		return Delta{}, nil
	}
	var d Delta
	if err := common.DecodeJsonStrict(bytes.NewReader(data), &d); err != nil {
		var issue Issue
		if !errors.As(err, &issue) {
			issue = invalidDelta("delta", "Use one JSON object with params, limits or async.")
		}
		return Delta{}, []Issue{issue}
	}
	return d, nil
}

// CanonicalJSON sorts parameter keys and preserves false and zero defaults.
func (d Delta) CanonicalJSON() ([]byte, error) { return common.Marshal(d) }
