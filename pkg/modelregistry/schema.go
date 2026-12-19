package modelregistry

import "slices"

func JSONSchema(eff Effective) map[string]any {
	return map[string]any{
		"$schema": "https://json-schema.org/draft/2020-12/schema",
		"type":    "object", "properties": schemaProperties(eff.Params),
		"required": eff.Required, "additionalProperties": true,
	}
}

func schemaProperties(params map[string]EffectiveParam) map[string]any {
	props := make(map[string]any, len(params))
	for name, p := range params {
		prop := map[string]any{"type": p.Type}
		if p.Type == "array" {
			prop["items"] = map[string]any{"type": p.arrayItemType()}
		}
		if p.Type == "object" {
			prop["properties"] = schemaProperties(p.Properties)
			var required []string
			for key, child := range p.Properties {
				if child.Required {
					required = append(required, key)
				}
			}
			if len(required) > 0 {
				slices.Sort(required)
				prop["required"] = required
			}
		}
		if p.MinItems != nil {
			prop["minItems"] = *p.MinItems
		}
		if p.MinChars != nil {
			prop["minLength"] = *p.MinChars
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
	return props
}

func MCPParameters(eff Effective) map[string]any {
	return mcpFields(eff.Params)
}

func mcpFields(params map[string]EffectiveParam) map[string]any {
	out := make(map[string]any, len(params))
	for name, p := range params {
		param := map[string]any{"required": p.Required}
		if p.Type == "object" {
			param["properties"] = mcpFields(p.Properties)
		}
		if p.MinChars != nil {
			param["min_chars"] = *p.MinChars
		}
		if p.MaxChars != nil {
			param["max_chars"] = *p.MaxChars
		}
		if p.MinItems != nil {
			param["min_items"] = *p.MinItems
		}
		if p.MaxItems != nil {
			param["max_items"] = *p.MaxItems
		}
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
