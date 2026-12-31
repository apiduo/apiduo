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
		if len(p.Enum) > 0 && p.EnumOpen {
			enumSchema := map[string]any{"enum": p.Enum}
			patternSchema := map[string]any{"type": "string"}
			if p.Pattern != "" {
				patternSchema["pattern"] = p.Pattern
			}
			if p.MaxChars != nil {
				patternSchema["maxLength"] = *p.MaxChars
			}
			delete(prop, "type")
			delete(prop, "pattern")
			delete(prop, "minLength")
			delete(prop, "maxLength")
			prop["anyOf"] = []any{enumSchema, patternSchema}
		} else if p.Enum != nil {
			prop["enum"] = p.Enum
		}
		if p.Pattern != "" && !p.EnumOpen {
			prop["pattern"] = p.Pattern
		}
		if p.Example != nil {
			prop["examples"] = []any{p.Example}
		}
		if p.Note != "" {
			prop["description"] = p.Note
		}
		applySchemaUIExtensions(prop, p)
		props[name] = prop
	}
	return props
}

// applySchemaUIExtensions adds non-standard UI metadata keywords alongside standard
// JSON Schema keywords. JSON Schema 2020-12 validators ignore unknown keywords, while
// MCP clients and form renderers can read the same snake_case keys as MCPParameters.
func applySchemaUIExtensions(prop map[string]any, p EffectiveParam) {
	if p.UIControl != "" {
		prop["ui_control"] = p.UIControl
	}
	if p.Semantic != "" {
		prop["semantic"] = p.Semantic
	}
	if p.ValueFormat != "" {
		prop["value_format"] = p.ValueFormat
	}
	if p.EnumOpen {
		prop["enum_open"] = true
	}
	if len(p.EnumLabels) > 0 {
		prop["enum_labels"] = p.EnumLabels
	}
	if p.MinPixels != nil {
		prop["min_pixels"] = *p.MinPixels
	}
	if p.MaxPixels != nil {
		prop["max_pixels"] = *p.MaxPixels
	}
	if p.MaxAspectRatio != nil {
		prop["max_aspect_ratio"] = *p.MaxAspectRatio
	}
	if p.MinSidePixels != nil {
		prop["min_side_pixels"] = *p.MinSidePixels
	}
	if p.MaxSidePixels != nil {
		prop["max_side_pixels"] = *p.MaxSidePixels
	}
}

// MCPParameters projects effective parameters into MCP model card parameter specs.
// Keys mirror modelregistry field names plus "type" and "semantic" so callers do not
// have to guess types; legacy consumers ignore unknown keys.
func MCPParameters(eff Effective) map[string]any {
	return mcpFields(eff.Params)
}

func mcpFields(params map[string]EffectiveParam) map[string]any {
	out := make(map[string]any, len(params))
	for name, p := range params {
		param := map[string]any{"type": p.Type, "required": p.Required}
		if p.ItemType != "" {
			param["item_type"] = p.arrayItemType()
		}
		if p.Semantic != "" {
			param["semantic"] = p.Semantic
		}
		if p.ValueFormat != "" {
			param["value_format"] = p.ValueFormat
		}
		if p.Pattern != "" {
			param["pattern"] = p.Pattern
		}
		if p.UIControl != "" {
			param["ui_control"] = p.UIControl
		}
		if p.EnumOpen {
			param["enum_open"] = true
		}
		if p.MinPixels != nil {
			param["min_pixels"] = *p.MinPixels
		}
		if p.MaxPixels != nil {
			param["max_pixels"] = *p.MaxPixels
		}
		if p.MaxAspectRatio != nil {
			param["max_aspect_ratio"] = *p.MaxAspectRatio
		}
		if p.MinSidePixels != nil {
			param["min_side_pixels"] = *p.MinSidePixels
		}
		if p.MaxSidePixels != nil {
			param["max_side_pixels"] = *p.MaxSidePixels
		}
		if len(p.EnumLabels) > 0 {
			param["enum_labels"] = p.EnumLabels
		}
		if p.Example != nil {
			param["example"] = p.Example
		}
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
