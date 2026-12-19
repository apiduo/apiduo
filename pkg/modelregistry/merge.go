package modelregistry

import (
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"unicode/utf8"
)

type EffectiveParam struct {
	Type     string   `json:"type"`
	ItemType string   `json:"item_type,omitempty"`
	Enum     []any    `json:"enum,omitempty"`
	Min      *float64 `json:"min,omitempty"`
	Max      *float64 `json:"max,omitempty"`
	MaxChars *int     `json:"max_chars,omitempty"`
	MaxItems *int     `json:"max_items,omitempty"`
	Default  any      `json:"default,omitempty"`
	Required bool     `json:"required"`
	Note     string   `json:"note,omitempty"`
	Source   string   `json:"source"`
	example  any
}

type Effective struct {
	TemplateID     string                    `json:"template_id"`
	Operation      string                    `json:"operation"`
	Title          string                    `json:"title"`
	EndpointTypes  []string                  `json:"endpoint_types"`
	Method         string                    `json:"method"`
	Path           string                    `json:"path"`
	Execution      string                    `json:"execution"`
	Async          bool                      `json:"async"`
	AsyncOperation *AsyncOperation           `json:"async_operation,omitempty"`
	ResponseKind   string                    `json:"response_kind"`
	Required       []string                  `json:"required"`
	Params         map[string]EffectiveParam `json:"params"`
}

var paramName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func ValidateDelta(tpl Template, d Delta) []Issue {
	_, issues := Resolve(tpl, d)
	return issues
}

func Resolve(tpl Template, d Delta) (*Effective, []Issue) {
	if tpl.ID == "" {
		return nil, []Issue{{"TEMPLATE_NOT_FOUND", "template", "Template not found.", "Choose an ID from the template list."}}
	}
	raw, encodeErr := d.CanonicalJSON()
	if len(raw) > 32*1024 {
		return nil, []Issue{{"DELTA_TOO_LARGE", "delta", "Canonical delta JSON exceeds 32 KiB.", "Reduce the encoded delta to at most 32768 bytes."}}
	}
	eff := &Effective{
		TemplateID: tpl.ID, Operation: tpl.Operation, Title: tpl.Title,
		EndpointTypes: tpl.EndpointTypes, Method: tpl.Method, Path: tpl.Path,
		Execution: tpl.Execution, Async: tpl.Execution == "async", AsyncOperation: tpl.AsyncOperation, ResponseKind: tpl.ResponseKind,
		Required: []string{}, Params: make(map[string]EffectiveParam, len(tpl.Params)+len(d.Params)),
	}
	var issues []Issue
	a := tpl.AsyncOperation
	if tpl.Execution != "sync" && ((tpl.Execution != "async" && tpl.Execution != "sync_or_async") ||
		a == nil || a.Method == "" || a.Path == "" || a.Poll.Method == "" || a.Poll.Path == "") {
		return nil, []Issue{{"ASYNC_NOT_OVERRIDABLE", "execution", "Invalid execution mode or missing asynchronous routes.", "Check template registration."}}
	}
	if d.Async != nil {
		if tpl.Execution != "sync_or_async" && *d.Async != eff.Async {
			issues = append(issues, Issue{"ASYNC_NOT_OVERRIDABLE", "async", "Template has a fixed execution mode.", "Omit async."})
		}
		eff.Async = *d.Async
	}
	var limit *int
	if d.Limits != nil {
		limit = d.Limits.MaxPromptChars
		if limit != nil && (*limit < 1 || *limit > 32000) {
			issues = append(issues, Issue{"LIMIT_INVALID", "limits.max_prompt_chars", "Invalid prompt length.", "Use an integer between 1 and 32000."})
		}
	}
	names := slices.AppendSeq(slices.Clone(tpl.Required), maps.Keys(tpl.Params))
	names = slices.AppendSeq(names, maps.Keys(d.Params))
	slices.Sort(names)
	names = slices.Compact(names)
	if len(names) > 64 {
		return nil, []Issue{{"PARAM_LIMIT_EXCEEDED", "params", "The effective contract exceeds 64 parameters.", "Remove extension parameters until the template and extensions total at most 64."}}
	}
	for _, name := range names {
		p, problems := resolveParam(tpl, d, name, limit)
		if len(problems) > 0 {
			issues = append(issues, problems...)
			continue
		}
		if p.Required {
			eff.Required = append(eff.Required, name)
		}
		eff.Params[name] = p
	}
	if len(issues) > 0 {
		return nil, issues
	}
	if encodeErr != nil {
		return nil, []Issue{invalidDelta("delta", "Use JSON-encodable parameter values.")}
	}
	return eff, nil
}

func resolveParam(tpl Template, d Delta, name string, limit *int) (EffectiveParam, []Issue) {
	var issues []Issue
	base, exists := tpl.Params[name]
	patch, override := d.Params[name]
	field := "params." + name
	if !paramName.MatchString(name) {
		issues = append(issues, Issue{"PARAM_NAME_INVALID", field, "Invalid parameter name.", "Use a lowercase letter followed by up to 31 lowercase letters, digits or underscores."})
		return EffectiveParam{}, issues
	}
	if override && name == "model" {
		issues = append(issues, Issue{"PARAM_READONLY", field, "The model selector is read-only.", "Remove model from params."})
		return EffectiveParam{}, issues
	}
	if len(patch.Enum) > 256 || patch.Enum == nil && len(base.Enum) > 256 {
		return EffectiveParam{}, []Issue{{"ENUM_TOO_LARGE", field + ".enum", "Enum exceeds 256 values.", "Keep at most 256 values for this parameter."}}
	}
	p := EffectiveParam{
		Type: base.Type, ItemType: base.ItemType, Enum: base.Enum, Min: base.Min, Max: base.Max, MaxChars: base.MaxChars, MaxItems: base.MaxItems,
		Default: base.Default, Required: slices.Contains(tpl.Required, name), Note: base.Note, Source: "template", example: base.Example,
	}
	if !exists {
		p.Type = patch.Type
	}
	if p.Type == "" {
		issues = append(issues, Issue{"PARAM_TYPE_REQUIRED", field + ".type", "Parameter type is required.", "Declare the type of this parameter."})
		return EffectiveParam{}, issues
	}
	if !validType(p.Type) || patch.Type != "" && !validType(patch.Type) {
		issues = append(issues, Issue{"PARAM_TYPE_INVALID", field + ".type", "Invalid parameter type.", "Use string, integer, number, boolean or array."})
		return EffectiveParam{}, issues
	}
	if p.Type == "array" {
		p.ItemType = p.arrayItemType()
	}
	if p.ItemType != "" && (p.Type != "array" || !slices.Contains([]string{"string", "integer", "number", "boolean", "object"}, p.ItemType)) {
		return EffectiveParam{}, []Issue{{"PARAM_TYPE_INVALID", field + ".item_type", "Invalid array item type.", "Use string, integer, number, boolean or object on an array."}}
	}
	if override {
		p.Source = "override"
		if patch.Type != "" && patch.Type != p.Type {
			issues = append(issues, Issue{"PARAM_TYPE_MISMATCH", field + ".type", "Parameter type differs from template.", "Omit type or keep " + p.Type + "."})
		}
		if patch.requiredSet && !patch.Required && p.Required {
			issues = append(issues, Issue{"REQUIRED_NOT_LOOSENABLE", field + ".required", "A required parameter cannot become optional.", "Omit required or set it to true."})
		}
		p.Required = p.Required || patch.Required
		if patch.Enum != nil {
			if len(base.Enum) > 0 && (len(patch.Enum) == 0 || slices.ContainsFunc(patch.Enum, func(v any) bool { return !inEnum(base.Enum, v) })) {
				issues = append(issues, Issue{"ENUM_NOT_SUBSET", field + ".enum", "Enum must narrow the template.", "Choose a nonempty subset of template values."})
				return EffectiveParam{}, issues
			}
			p.Enum = patch.Enum
		}
		if patch.Min != nil && base.Min != nil && p.validNumber(*patch.Min) && *patch.Min < *base.Min {
			issues = append(issues, looserRange(field+".min"))
		}
		if patch.Max != nil && base.Max != nil && p.validNumber(*patch.Max) && *patch.Max > *base.Max {
			issues = append(issues, looserRange(field+".max"))
		}
		if patch.MaxChars != nil && base.MaxChars != nil && *patch.MaxChars > *base.MaxChars {
			issues = append(issues, looserRange(field+".max_chars"))
		}
		if patch.MaxItems != nil && base.MaxItems != nil && *patch.MaxItems > *base.MaxItems {
			issues = append(issues, looserRange(field+".max_items"))
		}
		if patch.Min != nil {
			p.Min = patch.Min
		}
		if patch.Max != nil {
			p.Max = patch.Max
		}
		if patch.MaxItems != nil {
			p.MaxItems = patch.MaxItems
		}
		if patch.MaxChars != nil {
			p.MaxChars = patch.MaxChars
		}
		if patch.Default != nil {
			p.Default = patch.Default
		}
		if patch.noteSet || patch.Note != "" {
			p.Note = patch.Note
		}
	}
	if limit != nil && name == "prompt" && p.Type == "string" && (p.MaxChars == nil || *limit < *p.MaxChars) {
		p.MaxChars = limit
	}
	if utf8.RuneCountInString(base.Note) > 280 || utf8.RuneCountInString(p.Note) > 280 {
		issues = append(issues, Issue{"NOTE_TOO_LONG", field + ".note", "Note exceeds 280 characters.", "Shorten the note."})
	}
	if invalid := p.invalidRange(); invalid != "" {
		issues = append(issues, Issue{"RANGE_INVALID", field + "." + invalid, "Invalid range for this type.", "Check the bound types, order and length limits."})
	}
	if p.Enum != nil && (len(p.Enum) == 0 || slices.ContainsFunc(p.Enum, func(v any) bool { return !p.accepts(v) })) {
		issues = append(issues, Issue{"ENUM_INVALID", field + ".enum", "Invalid enum.", "Supply one or more values matching the parameter."})
	}
	if p.Default != nil && (!p.accepts(p.Default) || p.Enum != nil && !inEnum(p.Enum, p.Default)) {
		issues = append(issues, Issue{"DEFAULT_INVALID", field + ".default", "Default does not match the effective constraints.", "Set a valid default within the narrowed range or enum."})
	}

	return p, issues
}

func (p EffectiveParam) invalidRange() string {
	switch {
	case p.Min != nil && !p.validNumber(*p.Min):
		return "min"
	case p.Max != nil && !p.validNumber(*p.Max):
		return "max"
	case p.Min != nil && p.Max != nil && (*p.Min > *p.Max || p.Type == "integer" && math.Ceil(*p.Min) > math.Floor(*p.Max)):
		return "max"
	case p.MaxItems != nil && (p.Type != "array" || *p.MaxItems < 1):
		return "max_items"
	case p.MaxChars != nil && (p.Type != "string" || *p.MaxChars < 1):
		return "max_chars"
	}
	return ""
}

func (p EffectiveParam) validNumber(n float64) bool {
	const maxSafeInteger = 1<<53 - 1
	if math.IsNaN(n) || math.IsInf(n, 0) {
		return false
	}
	return p.Type == "number" || p.Type == "integer" && math.Trunc(n) == n && math.Abs(n) <= maxSafeInteger
}

func (p EffectiveParam) arrayItemType() string {
	if p.ItemType == "" {
		return "string"
	}
	return p.ItemType
}

func looserRange(field string) Issue {
	return Issue{"RANGE_LOOSENS", field, "Bound loosens the template.", "Keep or tighten the template bound."}
}

func validType(t string) bool {
	switch t {
	case "integer", "number", "boolean", "string", "array":
		return true
	}
	return false
}

func numeric(v any) (float64, bool) {
	switch reflect.ValueOf(v).Kind() {
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64, reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Float32, reflect.Float64:
		return reflect.ValueOf(v).Convert(reflect.TypeFor[float64]()).Float(), true
	}
	return 0, false
}

func inEnum(values []any, v any) bool {
	n, isNumber := numeric(v)
	return slices.ContainsFunc(values, func(other any) bool {
		if isNumber {
			f, ok := numeric(other)
			return ok && n == f
		}
		return reflect.DeepEqual(v, other)
	})
}

func (p EffectiveParam) accepts(v any) bool {
	switch p.Type {
	case "string":
		s, ok := v.(string)
		return ok && (p.MaxChars == nil || utf8.RuneCountInString(s) <= *p.MaxChars)
	case "number", "integer":
		n, ok := numeric(v)
		return ok && p.validNumber(n) && (p.Min == nil || n >= *p.Min) && (p.Max == nil || n <= *p.Max)
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		obj := reflect.ValueOf(v)
		return obj.Kind() == reflect.Map && obj.Type().Key().Kind() == reflect.String && !obj.IsNil()
	case "array":
		a := reflect.ValueOf(v)
		if a.Kind() != reflect.Array && (a.Kind() != reflect.Slice || a.IsNil()) {
			return false
		}
		if p.MaxItems != nil && a.Len() > *p.MaxItems {
			return false
		}
		item := EffectiveParam{Type: p.arrayItemType()}
		for i := range a.Len() {
			if !item.accepts(a.Index(i).Interface()) {
				return false
			}
		}
		return true
	}
	return false
}
