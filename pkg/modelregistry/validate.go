package modelregistry

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

// ValidateOpts controls parameter validation behavior.
type ValidateOpts struct {
	// ApplyDefaults fills missing parameters that declare a non-nil default.
	// Only declared contract parameters receive defaults.
	ApplyDefaults bool
	// RejectUnknown rejects keys not declared in eff.Params (off by default so
	// channel-specific extension parameters are never stripped or rejected).
	RejectUnknown bool
	// AllowSingleStringImage accepts a bare string for ref-image array params
	// (semantic == "ref_images" or name == "image") to mirror ImageRequest.
	AllowSingleStringImage bool
}

// ValidateParams checks body against eff and returns human-actionable issues.
// When opts.ApplyDefaults is true, missing defaults are written into body.
func ValidateParams(eff Effective, body map[string]any, opts ValidateOpts) []Issue {
	if body == nil {
		body = map[string]any{}
	}
	var issues []Issue

	// model_selector placement and requirement.
	switch eff.ModelSelector {
	case "none":
		if _, present := body["model"]; present {
			issues = append(issues, Issue{"MODEL_FORBIDDEN", "model", "This operation does not accept model in the request body.", "Remove model."})
		}
	case "body":
		v, present := body["model"]
		if !present || v == nil || v == "" {
			// model is required by contract, though relay layer may default it on /pg; callers with explicit contracts supply model.
			issues = append(issues, Issue{"PARAM_REQUIRED", "model", "model is required.", "Provide a model name from the catalog."})
		} else if _, ok := v.(string); !ok {
			issues = append(issues, Issue{"PARAM_INVALID_TYPE", "model", "model must be a string.", "Pass model as a string."})
		}
	}

	if opts.ApplyDefaults {
		for name, p := range eff.Params {
			if _, present := body[name]; !present && p.Default != nil {
				body[name] = cloneValue(p.Default)
			}
		}
	}

	if opts.RejectUnknown {
		for k := range body {
			if _, ok := eff.Params[k]; !ok && k != "model" {
				issues = append(issues, Issue{"PARAM_NOT_DECLARED", k, "Parameter is not declared by the contract.", "Remove this parameter."})
			}
		}
	}

	for _, name := range slices.Sorted(maps.Keys(eff.Params)) {
		p := eff.Params[name]
		v, present := body[name]
		if !present {
			if p.Required {
				issues = append(issues, Issue{"PARAM_REQUIRED", "params." + name, name + " is required.", paramHint(name, p)})
			}
			continue
		}
		if v == nil {
			// An explicit JSON null never satisfies a required parameter ({"prompt":null} must not pass).
			// Optional null is left untouched so clients using null to clear optional fields keep working.
			if p.Required {
				issues = append(issues, Issue{"PARAM_INVALID_TYPE", "params." + name, name + " must not be null.", paramHint(name, p)})
			}
			continue
		}
		// Single-string image compatibility: validate as if wrapped, never mutating caller's body.
		validateValue(eff.Params, name, p, v, name, opts.AllowSingleStringImage, &issues)
	}
	return issues
}

func validateValue(all map[string]EffectiveParam, name string, p EffectiveParam, v any, field string, allowSingleImage bool, issues *[]Issue) {
	// Enum check is type-sensitive. For EnumOpen string params (e.g. size presets + free WxH pixels),
	// a value that matches Enum is a valid preset and skips the free-value Pattern;
	// values outside Enum must satisfy Pattern AND be structurally valid free values (not near-miss presets).
	if len(p.Enum) > 0 && p.EnumOpen {
		if !inEnum(p.Enum, v) {
			s, isStr := v.(string)
			allowedOutsideEnum := false
			if isStr && p.Pattern != "" && regexpMatchString(p.Pattern, s) && !p.hasPixelConstraints() {
				allowedOutsideEnum = true
			} else if isStr && p.hasPixelConstraints() && strings.Contains(s, "x") {
				// Pixel-constrained open enums accept only actual WxH strings (never arbitrary strings that happen to pass a loose pattern).
				allowedOutsideEnum = regexpMatchString(p.Pattern, s)
			}
			if !allowedOutsideEnum {
				*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s value %s is not in the allowed enum.", name, formatValue(v)), nearestEnumHint(p.Enum, v, p.Note)})
				return
			}
		}
	} else if len(p.Enum) > 0 {
		if !inEnum(p.Enum, v) {
			hint := nearestEnumHint(p.Enum, v, p.Note)
			*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s value %s is not in the allowed enum.", name, formatValue(v)), hint})
			// Still check type so agents see both if mismatched type; return avoids duplicate spam.
			if !p.acceptsTypeOnly(v, allowSingleImage) {
				*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, p.Type, v), "Pass a " + p.Type + " value."})
			}
			return
		}
	}
	switch p.Type {
	case "string":
		s, ok := v.(string)
		if !ok {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, "string", v), "Pass a string."})
			return
		}
		n := utf8.RuneCountInString(s)
		if p.MinChars != nil && n < *p.MinChars {
			*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s length %d is below minimum %d.", name, n, *p.MinChars), p.Note})
		}
		if p.MaxChars != nil && n > *p.MaxChars {
			*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s length %d exceeds maximum %d.", name, n, *p.MaxChars), p.Note})
		}
		inOpenEnumPreset := p.EnumOpen && len(p.Enum) > 0 && inEnum(p.Enum, s)
		if p.Pattern != "" && !inOpenEnumPreset && !regexpMatchString(p.Pattern, s) {
			*issues = append(*issues, Issue{"PARAM_PATTERN_MISMATCH", field, fmt.Sprintf("%s does not match required format.", name), "Use format " + p.Pattern + "."})
		}
		if p.hasPixelConstraints() && strings.Contains(s, "x") && !p.acceptsPixels(s) {
			*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s is outside allowed pixel bounds.", name), pixelBoundsHint(p)})
		}
	case "integer":
		n, ok := numericStrict(v)
		if !ok || math.Trunc(n) != n || math.IsNaN(n) || math.IsInf(n, 0) || math.Abs(n) > (1<<53-1) {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, "integer", v), "Pass an integer number (not a quoted string or fraction)."})
			return
		}
		checkNumericBounds(name, n, p, field, issues)
	case "number":
		n, ok := numericStrict(v)
		if !ok || math.IsNaN(n) || math.IsInf(n, 0) {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, "number", v), "Pass a numeric value (not a string like \"abc\")."})
			return
		}
		checkNumericBounds(name, n, p, field, issues)
	case "boolean":
		if _, ok := v.(bool); !ok {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, "boolean", v), "Pass true or false (not a string)."})
		}
	case "array":
		a, ok := sliceValue(v)
		if !ok {
			// Allow bare string on ref-image array when permitted (e.g. gateway ImageRequest.image).
			if allowSingleImage && (p.Semantic == "ref_images" || name == "image") {
				if _, isStr := v.(string); isStr {
					return
				}
			}
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, "array", v), "Pass a JSON array."})
			return
		}
		if p.MinItems != nil && len(a) < *p.MinItems {
			*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s requires at least %d item(s), got %d.", name, *p.MinItems, len(a)), p.Note})
		}
		if p.MaxItems != nil && len(a) > *p.MaxItems {
			*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s accepts at most %d item(s), got %d.", name, *p.MaxItems, len(a)), p.Note})
		}
		itemType := p.arrayItemType()
		if itemType != "" {
			itemParam := EffectiveParam{Type: itemType}
			for i, item := range a {
				subField := fmt.Sprintf("%s[%d]", field, i)
				validateItemType(itemParam, item, subField, issues)
			}
		}
	case "object":
		obj, ok := v.(map[string]any)
		if !ok || obj == nil {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(name, "object", v), "Pass a JSON object."})
			return
		}
		if p.Properties != nil {
			for _, key := range slices.Sorted(maps.Keys(p.Properties)) {
				child := p.Properties[key]
				cv, present := obj[key]
				if !present || cv == nil {
					if child.Required {
						*issues = append(*issues, Issue{"PARAM_REQUIRED", field + "." + key, field + "." + key + " is required.", child.Note})
					}
					continue
				}
				// Delegate to validateValue so nested fields also get enum_open, pattern, pixel and min/max checks.
				validateValue(p.Properties, key, child, cv, field+"."+key, allowSingleImage, issues)
			}
		}
	}
}

func validateItemType(p EffectiveParam, v any, field string, issues *[]Issue) {
	switch p.Type {
	case "string":
		if _, ok := v.(string); !ok {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(field, "string", v), "Array items must be strings."})
		}
	case "integer":
		n, ok := numericStrict(v)
		if !ok || math.Trunc(n) != n {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(field, "integer", v), "Array items must be integers."})
		}
	case "number":
		if _, ok := numericStrict(v); !ok {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(field, "number", v), "Array items must be numbers."})
		}
	case "boolean":
		if _, ok := v.(bool); !ok {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(field, "boolean", v), "Array items must be booleans."})
		}
	case "object":
		if _, ok := v.(map[string]any); !ok {
			*issues = append(*issues, Issue{"PARAM_INVALID_TYPE", field, typeErrorMessage(field, "object", v), "Array items must be objects."})
		}
	}
}

func checkNumericBounds(name string, n float64, p EffectiveParam, field string, issues *[]Issue) {
	if p.Min != nil && n < *p.Min {
		*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, fmt.Sprintf("%s must be >= %g, got %g.", name, *p.Min, n), p.Note})
	}
	if p.Max != nil && n > *p.Max {
		msg := fmt.Sprintf("%s must be <= %g, got %g.", name, *p.Max, n)
		if name == "n" {
			msg += " Split larger batches into separate parallel requests."
		}
		*issues = append(*issues, Issue{"PARAM_OUT_OF_RANGE", field, msg, p.Note})
	}
}

func numericStrict(v any) (float64, bool) {
	// Strings are deliberately rejected for numeric parameters (strict typing).
	switch val := v.(type) {
	case json.Number:
		n, err := val.Float64()
		return n, err == nil
	}
	return numeric(v)
}

func sliceValue(v any) ([]any, bool) {
	if arr, ok := v.([]any); ok {
		return arr, true
	}
	rv := reflect.ValueOf(v)
	if rv.Kind() != reflect.Slice && rv.Kind() != reflect.Array || rv.IsNil() && rv.Kind() == reflect.Slice {
		return nil, false
	}
	out := make([]any, rv.Len())
	for i := range rv.Len() {
		out[i] = rv.Index(i).Interface()
	}
	return out, true
}

func (p EffectiveParam) acceptsTypeOnly(v any, allowSingle bool) bool {
	switch p.Type {
	case "string":
		_, ok := v.(string)
		return ok
	case "integer":
		n, ok := numericStrict(v)
		return ok && math.Trunc(n) == n
	case "number":
		_, ok := numericStrict(v)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	case "array":
		if _, ok := sliceValue(v); ok {
			return true
		}
		if allowSingle {
			_, isStr := v.(string)
			return isStr
		}
		return false
	case "object":
		_, ok := v.(map[string]any)
		return ok
	}
	return true
}

func typeErrorMessage(name, want string, got any) string {
	return fmt.Sprintf("%s expects %s, got %T.", name, want, got)
}

func formatValue(v any) string {
	s, err := json.Marshal(v)
	if err == nil {
		return string(s)
	}
	return fmt.Sprintf("%v", v)
}

func paramHint(name string, p EffectiveParam) string {
	parts := []string{}
	if p.Type != "" {
		parts = append(parts, "type: "+p.Type)
	}
	if len(p.Enum) > 0 {
		parts = append(parts, "allowed: "+enumStringList(p.Enum))
	}
	if p.Note != "" {
		parts = append(parts, p.Note)
	}
	return strings.Join(parts, "; ")
}

func nearestEnumHint(enum []any, v any, note string) string {
	base := "Allowed values: " + enumStringList(enum) + "."
	// Numeric nearest hint for numeric inputs or numeric-looking strings (matches MCP friendly error UX).
	target, isNum := numericStrict(v)
	if !isNum {
		if s, ok := v.(string); ok {
			if parsed, err := strconv.ParseFloat(s, 64); err == nil {
				target, isNum = parsed, true
			}
		}
	}
	if isNum {
		best := ""
		bestDiff := math.MaxFloat64
		for _, e := range enum {
			f, ok := numeric(e)
			if !ok {
				continue
			}
			if d := math.Abs(f - target); d < bestDiff {
				bestDiff = d
				best = formatValue(e)
			}
		}
		if best != "" {
			base = fmt.Sprintf("Allowed values: %s. Closest match: %s.", enumStringList(enum), best)
		}
	}
	if strings.TrimSpace(note) != "" {
		base += " " + note
	}
	return base
}

func enumStringList(enum []any) string {
	parts := make([]string, 0, len(enum))
	for _, e := range enum {
		if s, ok := e.(string); ok {
			parts = append(parts, s)
		} else {
			parts = append(parts, formatValue(e))
		}
	}
	return strings.Join(parts, "/")
}

func regexpMatchString(pattern, s string) bool {
	re, err := regexp.Compile(pattern)
	if err != nil {
		return true
	}
	return re.MatchString(s)
}

func pixelBoundsHint(p EffectiveParam) string {
	maxAR := float64(16)
	if p.MaxAspectRatio != nil && *p.MaxAspectRatio > 0 {
		maxAR = *p.MaxAspectRatio
	}
	hint := fmt.Sprintf("Pixel size WxH must satisfy side bounds and aspect ratio within 1:%g .. %g:1.", maxAR, maxAR)
	if p.MinSidePixels != nil || p.MaxSidePixels != nil {
		hint = fmt.Sprintf("Each side (W and H) must be within pixel bounds and max aspect ratio %g:1. Allowed presets: %s.", maxAR, enumStringList(p.Enum))
	} else if p.MinPixels != nil || p.MaxPixels != nil {
		lo, hi := int64(0), int64(0)
		if p.MinPixels != nil {
			lo = *p.MinPixels
		}
		if p.MaxPixels != nil {
			hi = *p.MaxPixels
		}
		hint = fmt.Sprintf("Use presets (%s) or WxH pixels with area in [%d, %d] and aspect ratio within 1:%g .. %g:1.", enumStringList(p.Enum), lo, hi, maxAR, maxAR)
	}
	return hint
}
