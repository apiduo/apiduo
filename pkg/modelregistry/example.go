package modelregistry

import (
	"fmt"
	"math"
	"strings"
)

func fmtInt(v int) string { return fmt.Sprintf("%d", v) }

// Example builds a representative request body for the contract.
//
// Optional parameters without a declared default are omitted so callers never
// mistake "unset (follow upstream default)" for a filled value. Required
// parameters always receive a type-correct value that satisfies constraints —
// never a "..." placeholder.
func Example(eff Effective, modelName string) map[string]any {
	out := exampleFields(eff.Params)
	if eff.ModelSelector == "body" {
		out["model"] = modelName
	}
	return out
}

func exampleFields(params map[string]EffectiveParam) map[string]any {
	out := map[string]any{}
	for name, p := range params {
		if p.Required || p.Default != nil {
			out[name] = p.exampleValue()
		}
	}
	return out
}

func (p EffectiveParam) exampleValue() any {
	switch {
	case p.Default != nil:
		return cloneValue(p.Default)
	case p.Example != nil && p.acceptsEffectiveValue(p.Example):
		return cloneValue(p.Example)
	case len(p.Enum) > 0:
		return cloneValue(p.Enum[0])
	}
	switch p.Type {
	case "string":
		return p.stringExample()
	case "boolean":
		return false
	case "object":
		return exampleFields(p.Properties)
	case "array":
		count := 0
		if p.MinItems != nil {
			count = max(count, *p.MinItems)
		}
		item := EffectiveParam{Type: p.arrayItemType()}
		values := make([]any, 0, count)
		for range count {
			values = append(values, item.exampleValue())
		}
		return values
	default:
		value, _ := numeric(p.Example)
		if p.Min != nil {
			value = max(value, *p.Min)
		}
		if p.Max != nil {
			value = min(value, *p.Max)
		}
		if p.Type == "integer" {
			return int64(math.Trunc(value))
		}
		return value
	}
}

func (p EffectiveParam) stringExample() string {
	s := "example"
	switch {
	case p.Semantic == "prompt":
		s = "Describe what you want to create."
	case p.Semantic == "query":
		s = "search query"
	case p.Semantic == "size" || p.ValueFormat == "pixels":
		s = "1024x1024"
	case p.ValueFormat == "tier":
		s = "2K"
	case p.Semantic == "aspect_ratio" || p.ValueFormat == "ratio":
		s = "16:9"
	case p.Semantic == "resolution":
		s = "1080p"
	case p.Semantic == "voice":
		s = "alloy"
	}
	if p.Pattern != "" && strings.Contains(p.Pattern, "x") {
		s = "1024x1024"
		if p.MinPixels != nil {
			area := int64(1024 * 1024)
			if area < *p.MinPixels {
				side := int(math.Ceil(math.Sqrt(float64(*p.MinPixels))))
				s = fmtInt(side) + "x" + fmtInt(side)
			}
		}
	}
	if p.MinChars != nil && len([]rune(s)) < *p.MinChars {
		s = strings.Repeat("a", *p.MinChars)
	}
	if p.MaxChars != nil {
		runes := []rune(s)
		s = string(runes[:min(len(runes), max(1, *p.MaxChars))])
	}
	return s
}
