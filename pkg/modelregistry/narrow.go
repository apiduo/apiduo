package modelregistry

import (
	"maps"
	"slices"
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
			case "tools", "tool_choice", "parallel_tool_calls", "reasoning_effort", "response_format", "stream", "logit_bias", "logprobs", "top_logprobs":
				hidden = true
			case "temperature", "top_p", "stop_sequences", "system", "instructions":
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
		if conditional && !p.Required && p.Source != "override" {
			eff.Conditional = append(eff.Conditional, name)
		}
		if conversation && facts.MaxOutputTokens > 0 {
			switch name {
			case "max_tokens", "max_completion_tokens", "max_output_tokens":
				p.capOutput(facts.MaxOutputTokens)
			case "generationConfig":
				if child, ok := p.Properties["maxOutputTokens"]; ok {
					child.capOutput(facts.MaxOutputTokens)
					p.Properties["maxOutputTokens"] = child
				}
			}
		}
		allowed, restricted := facts.AllowedEnums[name]
		if restricted && p.Enum == nil {
			p.Enum = slices.Clone(allowed)
		}
		if p.Enum != nil {
			p.Enum = slices.DeleteFunc(p.Enum, func(value any) bool {
				return !p.accepts(value) || restricted && !inEnum(allowed, value)
			})
		}
		if p.invalidRange() != "" || (restricted || p.Enum != nil) && len(p.Enum) == 0 ||
			p.Default != nil && (!p.accepts(p.Default) || p.Enum != nil && !inEnum(p.Enum, p.Default)) {
			issues = append(issues, Issue{"MODEL_LIMIT_CONFLICT", "params." + name, "Model limits conflict with the parameter range, enum or default.", "Adjust the delta to fit the model limits."})
		}
		eff.Params[name] = p
	}
	if len(issues) > 0 {
		return nil, issues, diagnostics
	}
	return eff, nil, diagnostics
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
