package modelregistry

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"maps"
	"slices"
	"strings"
)

type Issue struct {
	Code    string `json:"code"`
	Field   string `json:"field"`
	Message string `json:"message"`
	Hint    string `json:"hint"`
}

func (i Issue) Error() string { return i.Field + ": " + i.Message }

type ParamSpec struct {
	Type        string   `json:"type,omitempty"`
	Enum        []any    `json:"enum,omitempty"`
	Min         *float64 `json:"min,omitempty"`
	Max         *float64 `json:"max,omitempty"`
	MaxChars    *int     `json:"max_chars,omitempty"`
	MaxItems    *int     `json:"max_items,omitempty"`
	Default     any      `json:"default,omitempty"`
	Required    bool     `json:"required,omitempty"`
	Note        string   `json:"note,omitempty"`
	Example     any      `json:"example,omitempty"`
	requiredSet bool
	noteSet     bool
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
	return json.Marshal(struct {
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

// The registry's standalone codec must reject extra keys and trailing values.
func strictJSON(data []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	if err := d.Decode(dst); err != nil {
		return err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func invalidDelta(path, hint string) Issue {
	return Issue{"DELTA_INVALID_JSON", path, "Invalid delta JSON or field type.", hint}
}

func (d *Delta) UnmarshalJSON(data []byte) error {
	var fields map[string]json.RawMessage
	if err := strictJSON(data, &fields); err != nil {
		return invalidDelta("delta", "Use one JSON object with params, limits or async.")
	}
	var out Delta
	var params map[string]json.RawMessage
	for _, key := range slices.Sorted(maps.Keys(fields)) {
		raw := fields[key]
		switch key {
		case "params":
			if err := strictJSON(raw, &params); err != nil || params == nil {
				return invalidDelta(key, "Use a JSON object.")
			}
		case "async":
			if err := strictJSON(raw, &out.Async); err != nil || out.Async == nil {
				return invalidDelta(key, "Use true or false.")
			}
		case "limits":
			var limits map[string]json.RawMessage
			if err := strictJSON(raw, &limits); err != nil || limits == nil {
				return invalidDelta(key, "Use a JSON object.")
			}
			for _, name := range slices.Sorted(maps.Keys(limits)) {
				if name != "max_prompt_chars" {
					return Issue{"DELTA_UNKNOWN_FIELD", "limits." + name, "Unknown limit.", "Use max_prompt_chars."}
				}
			}
			if len(limits) > 0 {
				if err := strictJSON(raw, &out.Limits); err != nil || out.Limits.MaxPromptChars == nil {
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
		var p struct {
			ParamSpec
			Required *bool `json:"required"`
		}
		if err := strictJSON(raw, &p); err != nil {
			if key, ok := strings.CutPrefix(err.Error(), `json: unknown field "`); ok {
				return Issue{"DELTA_UNKNOWN_FIELD", path + "." + strings.TrimSuffix(key, `"`), "Unknown delta field.", "Remove this field."}
			}
			return invalidDelta(path, "Check the parameter field types.")
		}
		var fields map[string]json.RawMessage
		if err := strictJSON(raw, &fields); err != nil || fields == nil {
			return invalidDelta(path, "Use a JSON object.")
		}
		for _, k := range slices.Sorted(maps.Keys(fields)) {
			v := fields[k]
			if k == "example" || k != strings.ToLower(k) {
				return Issue{"DELTA_UNKNOWN_FIELD", path + "." + k, "Unknown delta field.", "Use only parameter overrides."}
			}
			if string(v) == "null" {
				if k == "default" {
					return Issue{"DEFAULT_INVALID", path + ".default", "Null is not a typed default.", "Omit default to inherit."}
				}
				return invalidDelta(path+"."+k, "Omit the field to inherit.")
			}
			if k == "type" && p.Type == "" {
				return Issue{"PARAM_TYPE_INVALID", path + ".type", "Empty parameter type.", "Use a supported type or omit it for an existing parameter."}
			}
		}
		if p.Required != nil {
			p.ParamSpec.Required = *p.Required
			p.requiredSet = true
		}
		_, p.noteSet = fields["note"]
		out.Params[name] = p.ParamSpec
	}
	*d = out
	return nil
}

func DecodeDelta(data []byte) (Delta, []Issue) {
	if len(data) == 0 {
		return Delta{}, nil
	}
	var d Delta
	if err := strictJSON(data, &d); err != nil {
		var issue Issue
		if !errors.As(err, &issue) {
			issue = invalidDelta("delta", "Use one JSON object with params, limits or async.")
		}
		return Delta{}, []Issue{issue}
	}
	return d, nil
}

// CanonicalJSON sorts parameter keys and preserves false and zero defaults.
func (d Delta) CanonicalJSON() ([]byte, error) { return json.Marshal(d) }
