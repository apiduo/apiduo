package modelregistry

import (
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"
)

type EffectiveParam struct {
	Type       string                    `json:"type"`
	ItemType   string                    `json:"item_type,omitempty"`
	Enum       []any                     `json:"enum,omitempty"`
	Min        *float64                  `json:"min,omitempty"`
	Max        *float64                  `json:"max,omitempty"`
	MinChars   *int                      `json:"min_chars,omitempty"`
	MinItems   *int                      `json:"min_items,omitempty"`
	Properties map[string]EffectiveParam `json:"properties,omitempty"`
	MaxChars   *int                      `json:"max_chars,omitempty"`
	MaxItems   *int                      `json:"max_items,omitempty"`
	Default    any                       `json:"default,omitempty"`
	Required   bool                      `json:"required"`
	Note       string                    `json:"note,omitempty"`
	Source     string                    `json:"source"`
	example    any
}

type Effective struct {
	TemplateID      string                    `json:"template_id"`
	Operation       string                    `json:"operation"`
	Title           string                    `json:"title"`
	EndpointTypes   []string                  `json:"endpoint_types"`
	Method          string                    `json:"method"`
	Path            string                    `json:"path"`
	Execution       string                    `json:"execution"`
	Async           bool                      `json:"async"`
	AsyncOperation  *AsyncOperation           `json:"async_operation,omitempty"`
	ModelSelector   string                    `json:"model_selector"`
	StreamOperation *Route                    `json:"stream_operation,omitempty"`
	Conditional     []string                  `json:"conditional,omitempty"`
	ResponseKind    string                    `json:"response_kind"`
	Required        []string                  `json:"required"`
	Params          map[string]EffectiveParam `json:"params"`
}

var templateParamName = regexp.MustCompile(`^[a-z][A-Za-z0-9_]{0,63}$`)
var paramName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,31}$`)

func clonePtr[T any](p *T) *T {
	if p == nil {
		return nil
	}
	return new(*p)
}

func cloneValue(v any) any {
	switch val := v.(type) {
	case []any:
		items := slices.Clone(val)
		for i, item := range items {
			items[i] = cloneValue(item)
		}
		return items
	case map[string]any:
		obj := maps.Clone(val)
		for key, item := range obj {
			obj[key] = cloneValue(item)
		}
		return obj
	}
	return v
}

func ValidateDelta(tpl Template, d Delta) []Issue {
	_, issues := Resolve(tpl, d)
	return issues
}

func Resolve(tpl Template, d Delta) (*Effective, []Issue) {
	if tpl.ID == "" {
		return nil, []Issue{{"TEMPLATE_NOT_FOUND", "template", "Template not found.", "Choose an ID from the template list."}}
	}
	if tpl.ModelSelector != "" && !tpl.validSelector() {
		return nil, []Issue{{"MODEL_SELECTOR_INVALID", "model_selector", "Model selector does not match the template.", "Check the model field and path placeholders."}}
	}
	raw, encodeErr := d.CanonicalJSON()
	if len(raw) > 32*1024 {
		return nil, []Issue{{"DELTA_TOO_LARGE", "delta", "Canonical delta JSON exceeds 32 KiB.", "Reduce the encoded delta to at most 32768 bytes."}}
	}
	eff := &Effective{
		TemplateID: tpl.ID, Operation: tpl.Operation, Title: tpl.Title,
		EndpointTypes: slices.Clone(tpl.EndpointTypes), ModelSelector: tpl.ModelSelector, StreamOperation: clonePtr(tpl.StreamOperation), Method: tpl.Method, Path: tpl.Path,
		Execution: tpl.Execution, Async: tpl.Execution == "async", AsyncOperation: clonePtr(tpl.AsyncOperation), ResponseKind: tpl.ResponseKind,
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
	if exists && !templateParamName.MatchString(name) || !exists && !paramName.MatchString(name) {
		issues = append(issues, Issue{"PARAM_NAME_INVALID", field, "Invalid parameter name.", "Use a lowercase letter followed by up to 31 lowercase letters, digits or underscores."})
		return EffectiveParam{}, issues
	}
	if override && name == "model" {
		issues = append(issues, Issue{"PARAM_READONLY", field, "The model selector is read-only.", "Remove model from params."})
		return EffectiveParam{}, issues
	}
	if patch.MinChars != nil || patch.MinItems != nil || patch.Properties != nil || patch.ItemType != "" || patch.Example != nil {
		return EffectiveParam{}, []Issue{{"DELTA_UNKNOWN_FIELD", field, "Template-only parameter field.", "Use only parameter overrides."}}
	}
	if len(patch.Enum) > 256 || patch.Enum == nil && len(base.Enum) > 256 {
		return EffectiveParam{}, []Issue{{"ENUM_TOO_LARGE", field + ".enum", "Enum exceeds 256 values.", "Keep at most 256 values for this parameter."}}
	}
	p := EffectiveParam{
		Type: base.Type, ItemType: base.ItemType, MinChars: clonePtr(base.MinChars), MinItems: clonePtr(base.MinItems), Enum: base.Enum, Min: base.Min, Max: base.Max, MaxChars: base.MaxChars, MaxItems: base.MaxItems,
		Default: base.Default, Required: slices.Contains(tpl.Required, name), Note: base.Note, Source: "template", example: base.Example,
	}
	if !exists {
		p.Type = patch.Type
	}
	if p.Type == "" {
		issues = append(issues, Issue{"PARAM_TYPE_REQUIRED", field + ".type", "Parameter type is required.", "Declare the type of this parameter."})
		return EffectiveParam{}, issues
	}
	if !validType(p.Type) && !(exists && p.Type == "object") || patch.Type != "" && !validType(patch.Type) && patch.Type != "object" {
		issues = append(issues, Issue{"PARAM_TYPE_INVALID", field + ".type", "Invalid parameter type.", "Use string, integer, number, boolean or array."})
		return EffectiveParam{}, issues
	}
	if base.Properties != nil && p.Type != "object" {
		return EffectiveParam{}, []Issue{{"PARAM_TYPE_INVALID", field + ".properties", "Only objects have properties.", "Remove properties."}}
	}
	if p.Type == "object" {
		if base.Default != nil || patch.Default != nil {
			return EffectiveParam{}, []Issue{{"DEFAULT_INVALID", field + ".default", "Object defaults are not supported.", "Omit the default."}}
		}
		if base.Enum != nil || patch.Enum != nil {
			return EffectiveParam{}, []Issue{{"ENUM_INVALID", field + ".enum", "Object enums are not supported.", "Use template properties."}}
		}
		p.Properties = make(map[string]EffectiveParam, len(base.Properties))
		for _, key := range slices.Sorted(maps.Keys(base.Properties)) {
			child := base.Properties[key]
			if !validType(child.Type) || child.Type == "array" || child.Properties != nil || child.Default != nil {
				return EffectiveParam{}, []Issue{{"PARAM_TYPE_INVALID", field + ".properties." + key, "Invalid object property.", "Use a scalar without a default."}}
			}
			sub, problems := resolveParam(Template{Params: base.Properties}, Delta{}, key, nil)
			for i := range problems {
				problems[i].Field = field + ".properties." + strings.TrimPrefix(problems[i].Field, "params.")
			}
			if len(problems) > 0 {
				return EffectiveParam{}, problems
			}
			sub.Required = child.Required
			p.Properties[key] = sub
		}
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

	if len(issues) == 0 {
		p.Min, p.Max = clonePtr(p.Min), clonePtr(p.Max)
		p.MaxItems, p.MaxChars = clonePtr(p.MaxItems), clonePtr(p.MaxChars)
		p.Enum = cloneValue(p.Enum).([]any)
		p.Default = cloneValue(p.Default)
		p.example = cloneValue(p.example)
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
	case p.MinItems != nil && (p.Type != "array" || *p.MinItems < 1 || p.MaxItems != nil && *p.MinItems > *p.MaxItems):
		return "min_items"
	case p.MinChars != nil && (p.Type != "string" || *p.MinChars < 1 || p.MaxChars != nil && *p.MinChars > *p.MaxChars):
		return "min_chars"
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
		return ok && (p.MinChars == nil || utf8.RuneCountInString(s) >= *p.MinChars) && (p.MaxChars == nil || utf8.RuneCountInString(s) <= *p.MaxChars)
	case "number", "integer":
		n, ok := numeric(v)
		return ok && p.validNumber(n) && (p.Min == nil || n >= *p.Min) && (p.Max == nil || n <= *p.Max)
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "object":
		if p.Properties != nil {
			obj, ok := v.(map[string]any)
			if !ok || obj == nil {
				return false
			}
			for name, child := range p.Properties {
				value, present := obj[name]
				if !present && child.Required || present && (!child.accepts(value) || child.Enum != nil && !inEnum(child.Enum, value)) {
					return false
				}
			}
			return true
		}
		obj := reflect.ValueOf(v)
		return obj.Kind() == reflect.Map && obj.Type().Key().Kind() == reflect.String && !obj.IsNil()
	case "array":
		a := reflect.ValueOf(v)
		if a.Kind() != reflect.Array && (a.Kind() != reflect.Slice || a.IsNil()) {
			return false
		}
		if p.MinItems != nil && a.Len() < *p.MinItems || p.MaxItems != nil && a.Len() > *p.MaxItems {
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
