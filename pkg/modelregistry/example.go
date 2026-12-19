package modelregistry

import "math"

func Example(eff Effective, modelName string) map[string]any {
	out := map[string]any{}
	for name, p := range eff.Params {
		if !p.Required && p.Default == nil {
			continue
		}
		switch {
		case name == "model" && p.Source == "template":
			out[name] = modelName
		case p.Default != nil:
			out[name] = p.Default
		case p.example != nil && p.accepts(p.example) && (p.Enum == nil || inEnum(p.Enum, p.example)):
			out[name] = p.example
		case len(p.Enum) > 0:
			out[name] = p.Enum[0]
		case p.Type == "string":
			value := "..."
			if p.MaxChars != nil && *p.MaxChars < len(value) {
				value = value[:*p.MaxChars]
			}
			out[name] = value
		case p.Type == "boolean":
			out[name] = false
		case p.Type == "array":
			out[name] = []any{}
		case p.Type == "integer":
			out[name] = 0
			if p.Min != nil && *p.Min > 0 {
				out[name] = int64(math.Ceil(*p.Min))
			} else if p.Max != nil && *p.Max < 0 {
				out[name] = int64(math.Floor(*p.Max))
			}
		case p.Type == "number":
			value := 0.0
			if p.Min != nil {
				value = max(value, *p.Min)
			}
			if p.Max != nil {
				value = min(value, *p.Max)
			}
			out[name] = value
		}
	}
	return out
}
