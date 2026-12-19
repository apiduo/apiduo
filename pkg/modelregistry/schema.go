package modelregistry

func JSONSchema(eff Effective) map[string]any {
	props := make(map[string]any, len(eff.Params))
	for name, p := range eff.Params {
		prop := map[string]any{"type": p.Type}
		if p.Type == "array" {
			itemType := "string"
			if eff.Operation == "video.ark.create" && name == "content" {
				itemType = "object"
			}
			prop["items"] = map[string]any{"type": itemType}
		}
		if p.Min != nil {
			prop["minimum"] = *p.Min
		}
		if p.Max != nil {
			prop["maximum"] = *p.Max
		}
		if p.MaxChars != nil {
			prop["maxLength"] = *p.MaxChars
		}
		if p.MaxItems != nil {
			prop["maxItems"] = *p.MaxItems
		}
		if p.Default != nil {
			prop["default"] = p.Default
		}
		if p.Enum != nil {
			prop["enum"] = p.Enum
		}
		if p.Note != "" {
			prop["description"] = p.Note
		}
		props[name] = prop
	}
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type":    "object", "properties": props,
		"required": eff.Required, "additionalProperties": true,
	}
}

func MCPParameters(eff Effective) map[string]any {
	out := make(map[string]any, len(eff.Params))
	for name, p := range eff.Params {
		param := map[string]any{"required": p.Required}
		if p.Min != nil {
			param["min"] = *p.Min
		}
		if p.Max != nil {
			param["max"] = *p.Max
		}
		if p.Default != nil {
			param["default"] = p.Default
		}
		if p.Enum != nil {
			param["enum"] = p.Enum
		}
		if p.Note != "" {
			param["note"] = p.Note
		}
		out[name] = param
	}
	return out
}
