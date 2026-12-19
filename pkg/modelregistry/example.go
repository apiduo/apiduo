package modelregistry

func Example(eff Effective, modelName string) map[string]any {
	out := map[string]any{}
	for name, p := range eff.Params {
		if !p.Required && p.Default == nil {
			continue
		}
		switch {
		case name == "model":
			out[name] = modelName
		case p.Default != nil:
			out[name] = p.Default
		case p.example != nil:
			out[name] = p.example
		case len(p.Enum) > 0:
			out[name] = p.Enum[0]
		case p.Type == "string":
			out[name] = "..."
		case p.Type == "boolean":
			out[name] = false
		case p.Type == "array":
			out[name] = []any{}
		default:
			out[name] = 0
		}
	}
	return out
}
