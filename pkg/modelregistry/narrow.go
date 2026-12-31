package modelregistry

import (
	"maps"
	"slices"
	"strings"
)

// ResolveForModel validates the original delta against the protocol before
// intersecting its constraints with model facts. A lower model cap is not a
// request to rewrite the stored delta.
func ResolveForModel(tpl Template, delta Delta, facts ModelFacts) (*Effective, []Issue, []Diagnostic) {
	chat := tpl.Operation == "chat.completions"
	if chat && tpl.Params != nil && facts.support("tools") == AvailabilitySupported {
		tpl.Params = maps.Clone(tpl.Params)
		// The registered v1 JSON only lists tools. Expose the scalar Chat controls with confirmed function calling.
		for name, spec := range map[string]ParamSpec{
			"tool_choice":         {Type: "string", Note: "Tool selection mode."},
			"parallel_tool_calls": {Type: "boolean", Note: "Allow parallel tool calls."},
		} {
			if _, ok := tpl.Params[name]; !ok {
				tpl.Params[name] = spec
			}
		}
	}
	eff, issues := Resolve(tpl, delta)
	if len(issues) > 0 {
		return nil, issues, nil
	}
	var diagnostics []Diagnostic
	conversation := IsConversation(tpl.Operation)
	if conversation && len(facts.Capabilities) == 0 {
		diagnostics = append(diagnostics, Diagnostic{Code: "CAPABILITY_UNKNOWN", Severity: "info", Field: "capabilities", Operation: tpl.Operation, Message: "Model capabilities have not been declared.", Hint: "Confirm capabilities before enabling optional parameters."})
	}
	if eff.StreamOperation != nil && facts.support("stream") != AvailabilitySupported {
		eff.StreamOperation = nil
	}
	if chat {
		shape, problem := chatTokenParameter(eff.Params, facts)
		if problem != nil {
			return nil, []Issue{*problem}, diagnostics
		}
		for _, name := range []string{"max_tokens", "max_completion_tokens"} {
			if name != shape {
				delete(eff.Params, name)
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(eff.Params)) {
		p := eff.Params[name]
		state := facts.ParameterSupport[name]
		if conversation {
			state = facts.support(name)
		}
		conditional := false
		hidden := state == AvailabilityUnsupported
		if name == "stream" && conversation && (tpl.ModelSelector != "body" || p.Type != "boolean" || p.Enum != nil && !inEnum(p.Enum, false)) {
			issues = append(issues, Issue{"PARAM_UNAVAILABLE", "params.stream", "The stream override does not allow the non-streaming request shape.", "Keep the template streaming mechanism and permit false."})
			continue
		}
		if conversation && state == AvailabilityUnknown {
			switch name {
			case "tools", "tool_choice", "parallel_tool_calls", "reasoning_effort", "response_format", "logit_bias", "logprobs", "top_logprobs":
				hidden = true
			case "stream", "temperature", "top_p", "stop_sequences", "system", "instructions":
				// stream is a core OpenAI-compatible capability: keep visible (conditional) when undeclared.
				conditional = true
			case "max_tokens", "max_completion_tokens", "max_output_tokens":
				conditional = facts.TokenShape == "" || facts.TokenShape == "unknown"
			}
		}
		if hidden {
			if p.Required || p.Default != nil || p.Source == "override" {
				issues = append(issues, Issue{"PARAM_UNAVAILABLE", "params." + name, "Parameter is unavailable for this model.", "Confirm model support or remove this override."})
			}
			delete(eff.Params, name)
			continue
		}
		if name == "dimensions" && tpl.Operation == "embeddings.create" && state == AvailabilityUnknown ||
			name == "reasoning_effort" && facts.AllowedEnums[name] == nil {
			conditional = true
		}
		if facts.Conditional[name] {
			conditional = true
		}
		if conditional && !p.Required && p.Source != "override" {
			eff.Conditional = append(eff.Conditional, name)
		}
		if facts.ChannelVariance {
			eff.ChannelVariance = true
		}
		factTightened := false
		if conversation && facts.MaxOutputTokens > 0 {
			switch name {
			case "max_tokens", "max_completion_tokens", "max_output_tokens":
				before := clonePtr(p.Max)
				p.capOutput(facts.MaxOutputTokens)
				factTightened = before == nil || *p.Max < *before
			case "generationConfig":
				if child, ok := p.Properties["maxOutputTokens"]; ok {
					before := clonePtr(child.Max)
					child.capOutput(facts.MaxOutputTokens)
					p.Properties["maxOutputTokens"] = child
					factTightened = before == nil || *child.Max < *before
				}
			}
		}
		allowed, restricted := facts.AllowedEnums[name]
		if restricted && p.Enum == nil {
			p.Enum = slices.Clone(allowed)
			p.Source = "facts"
			factTightened = true
		}
		if p.Enum != nil && !p.EnumOpen {
			before := slices.Clone(p.Enum)
			p.Enum = slices.DeleteFunc(p.Enum, func(value any) bool {
				return !p.accepts(value) || restricted && !inEnum(allowed, value)
			})
			if restricted && len(p.Enum) < len(before) {
				factTightened = true
			}
		} else if p.Enum != nil && p.EnumOpen && restricted {
			// Open-enum presets still narrow by allowed enum values (free values are governed by pattern below).
			before := slices.Clone(p.Enum)
			p.Enum = slices.DeleteFunc(p.Enum, func(value any) bool { return !inEnum(allowed, value) })
			if len(p.Enum) < len(before) {
				factTightened = true
			}
		}
		// Intersect fact bounds with current bounds: facts may only narrow, never loosen.
		if v, ok := facts.MaxItems[name]; ok && p.Type == "array" {
			if v <= 0 {
				if p.Required || p.Default != nil {
					issues = append(issues, Issue{"MODEL_LIMIT_CONFLICT", "params." + name, "Required parameter is unsupported by model facts.", "Adjust the delta or disable reference images."})
				} else {
					delete(eff.Params, name)
					continue
				}
			}
			if p.MaxItems == nil || v < *p.MaxItems {
				p.MaxItems = new(v)
				factTightened = true
			}
		}
		if v, ok := facts.MinItems[name]; ok && p.Type == "array" && v >= 1 {
			if p.MinItems == nil || v > *p.MinItems {
				p.MinItems = new(v)
				factTightened = true
			}
			// An array param with min_items >= 1 from facts is mandatory in practice:
			// omitting it is equivalent to sending 0 items. Mark Required so forms and ValidateParams agree.
			if !p.Required {
				p.Required = true
				eff.Required = append(eff.Required, name)
				factTightened = true
			}
		}
		if v, ok := facts.MaxChars[name]; ok && p.Type == "string" && v >= 1 {
			if p.MaxChars == nil || v < *p.MaxChars {
				p.MaxChars = new(v)
				factTightened = true
			}
		}
		if v, ok := facts.Min[name]; ok {
			if p.Min == nil || v > *p.Min {
				p.Min = new(v)
				factTightened = true
			}
		}
		if v, ok := facts.Max[name]; ok {
			if p.Max == nil || v < *p.Max {
				p.Max = new(v)
				factTightened = true
			}
		}
		if pattern := facts.Patterns[name]; pattern != "" {
			p.Pattern = pattern
			factTightened = true
		}
		if facts.EnumOpen[name] {
			p.EnumOpen = true
			factTightened = true
		}
		if bounds, ok := facts.PixelBounds[name]; ok && p.Type == "string" {
			lo, hi := bounds[0], bounds[1]
			if lo > 0 && (p.MinPixels == nil || lo > *p.MinPixels) {
				p.MinPixels = &lo
				factTightened = true
			}
			if hi > 0 && (p.MaxPixels == nil || hi < *p.MaxPixels) {
				p.MaxPixels = &hi
				factTightened = true
			}
		}
		if bounds, ok := facts.SideBounds[name]; ok && p.Type == "string" {
			lo, hi := bounds[0], bounds[1]
			if lo > 0 && (p.MinSidePixels == nil || lo > *p.MinSidePixels) {
				p.MinSidePixels = &lo
				factTightened = true
			}
			if hi > 0 && (p.MaxSidePixels == nil || hi < *p.MaxSidePixels) {
				p.MaxSidePixels = &hi
				factTightened = true
			}
			factTightened = true
		}
		if maxAR, ok := facts.AspectRatioLimits[name]; ok && p.Type == "string" && maxAR > 0 {
			if p.MaxAspectRatio == nil || maxAR < *p.MaxAspectRatio {
				v := maxAR
				p.MaxAspectRatio = &v
				factTightened = true
			}
		}
		if vf := facts.ValueFormats[name]; vf != "" {
			p.ValueFormat = vf
			factTightened = true
		}
		if labels := facts.EnumLabels[name]; len(labels) > 0 {
			merged := cloneEnumLabels(p.EnumLabels)
			if merged == nil {
				merged = map[string]LocalizedText{}
			}
			for k, v := range labels {
				merged[k] = v
			}
			p.EnumLabels = merged
			factTightened = true
		}
		if extraNote := facts.ParameterNotes[name]; extraNote != "" && !strings.Contains(p.Note, extraNote) {
			if p.Note != "" {
				p.Note += " "
			}
			p.Note += extraNote
		}
		if ex, ok := facts.ParameterExamples[name]; ok && p.Example == nil {
			p.Example = ex
		}
		if factTightened && p.Source == "template" {
			p.Source = "facts"
		}
		// Prune labels that fell out of a narrowed enum, and clear a default that no longer fits.
		if len(p.EnumLabels) > 0 && p.Enum != nil {
			for k := range p.EnumLabels {
				if !inEnum(p.Enum, k) {
					delete(p.EnumLabels, k)
				}
			}
			if len(p.EnumLabels) == 0 {
				p.EnumLabels = nil
			}
		}

		if restricted && len(p.Enum) == 0 && (!p.EnumOpen || p.Pattern == "") {
			issues = append(issues, Issue{"MODEL_LIMIT_CONFLICT", "params." + name, "Allowed enum and model facts have no overlap.", "Adjust the delta enum to include supported model values."})
		}
		if p.invalidRange() != "" || (p.Enum != nil && !p.EnumOpen && len(p.Enum) == 0) ||
			p.Default != nil && !p.acceptsEffectiveValue(p.Default) {
			issues = append(issues, Issue{"MODEL_LIMIT_CONFLICT", "params." + name, "Model limits conflict with the parameter range, enum or default.", "Adjust the delta to fit the model limits."})
		}
		eff.Params[name] = p
	}
	if facts.AsyncOverride != nil && tpl.Execution == "sync_or_async" {
		// Operator explicit async=false is only allowed if facts permit sync; otherwise facts win for safety.
		if *facts.AsyncOverride {
			eff.Async = true
		} else if !eff.Async {
			eff.Async = false
		}
	}
	if len(facts.Diagnostics) > 0 {
		diagnostics = append(diagnostics, facts.Diagnostics...)
	}
	if tpl.Operation == "images.generate" && eff.Async {
		eff.Provenance = appendUniqueString(eff.Provenance, "gateway_facts")
		clampAsyncImageParams(eff)
	}
	if len(issues) > 0 {
		return nil, issues, diagnostics
	}
	eff.Provenance = slices.Compact(append(slices.Clone(eff.Provenance), facts.Provenance...))
	// Verified must come from real capability evidence (plugin facts or operator
	// delta), never from the generic async single-image clamp alone — otherwise
	// every async template candidate (including mis-inferred video models)
	// claims verified=true.
	hasHardFactProvenance := slices.Contains(eff.Provenance, "plugin_facts") ||
		slices.Contains(eff.Provenance, "override") ||
		slices.Contains(eff.Provenance, "operator_delta")
	eff.Verified = hasHardFactProvenance
	return eff, nil, diagnostics
}

func appendUniqueString(list []string, value string) []string {
	if slices.Contains(list, value) {
		return list
	}
	return append(list, value)
}

func (p *EffectiveParam) capOutput(limit int) {
	if p.Max == nil || *p.Max > float64(limit) {
		p.Max = new(float64(limit))
	}
}

func chatTokenParameter(params map[string]EffectiveParam, facts ModelFacts) (string, *Issue) {
	const legacy, completion = "max_tokens", "max_completion_tokens"
	a, b := params[legacy], params[completion]
	needA, needB := a.Required || a.Default != nil, b.Required || b.Default != nil
	if needA && needB {
		return "", &Issue{"PARAM_CONFLICT", "params.max_completion_tokens", "Both Chat output limits would be sent.", "Set a default or require only one output limit."}
	}
	choice := legacy
	switch {
	case needB:
		choice = completion
	case needA || a.Source == "override":
		choice = legacy
	case b.Source == "override" || facts.TokenShape == "completion" || facts.ParameterSupport[legacy] == AvailabilityUnsupported:
		choice = completion
	}
	if facts.TokenShape == "legacy" && choice == completion || facts.TokenShape == "completion" && choice == legacy {
		return "", &Issue{"PARAM_UNAVAILABLE", "params." + choice, "Output parameter conflicts with the known Chat shape.", "Use the model's supported output parameter."}
	}
	return choice, nil
}
