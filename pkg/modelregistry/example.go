package modelregistry

import (
	"math"
	"strings"
)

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
	case p.example != nil && p.accepts(p.example) && (p.Enum == nil || inEnum(p.Enum, p.example)):
		return cloneValue(p.example)
	case len(p.Enum) > 0:
		return cloneValue(p.Enum[0])
	}
	switch p.Type {
	case "string":
		n := 3
		if p.MinChars != nil {
			n = max(n, *p.MinChars)
		}
		if p.MaxChars != nil {
			n = min(n, *p.MaxChars)
		}
		return strings.Repeat(".", n)
	case "boolean":
		return false
	case "object":
		return exampleFields(p.Properties)
	case "array":
		values := []any{}
		if p.MinItems != nil {
			item := EffectiveParam{Type: p.arrayItemType()}
			for range *p.MinItems {
				values = append(values, item.exampleValue())
			}
		}
		return values
	default:
		value, _ := numeric(p.example)
		if p.Min != nil {
			value = max(value, *p.Min)
		}
		if p.Max != nil {
			value = min(value, *p.Max)
		}
		if p.Type == "integer" {
			if value == 0 {
				return 0
			}
			return int64(math.Trunc(value))
		}
		return value
	}
}
