package modelregistry

import "slices"

type Availability uint8

const (
	AvailabilityUnknown Availability = iota
	AvailabilitySupported
	AvailabilityUnsupported
)

type ModelFacts struct {
	Kind             string
	Capabilities     []string
	InputModalities  []string
	OutputModalities []string
	ContextLength    int
	MaxOutputTokens  int
	TokenShape       string
	ParameterSupport map[string]Availability
	AllowedEnums     map[string][]any
}

type Diagnostic struct {
	Code      string `json:"code"`
	Severity  string `json:"severity"`
	Field     string `json:"field,omitempty"`
	Operation string `json:"operation,omitempty"`
	Message   string `json:"message"`
	Hint      string `json:"hint,omitempty"`
	Value     any    `json:"value,omitempty"`
}

func (i Issue) Diagnostic(operation string) Diagnostic {
	return Diagnostic{Code: i.Code, Severity: "blocker", Field: i.Field, Operation: operation, Message: i.Message, Hint: i.Hint}
}

func (f ModelFacts) support(name string) Availability {
	if state, ok := f.ParameterSupport[name]; ok {
		return state
	}
	var capability string
	switch name {
	case "tools", "tool_choice", "parallel_tool_calls":
		capability = "function_calling"
	case "reasoning_effort":
		capability = "reasoning"
	case "response_format":
		if slices.Contains(f.Capabilities, "structured_output") {
			return AvailabilitySupported
		}
		capability = "json_mode"
	case "stream":
		capability = "streaming"
	case "instructions", "system":
		capability = "system_prompt"
	default:
		return AvailabilityUnknown
	}
	if slices.Contains(f.Capabilities, capability) {
		return AvailabilitySupported
	}
	return AvailabilityUnknown
}

func IsConversation(operation string) bool {
	switch operation {
	case "chat.completions", "messages.create", "responses.create", "gemini.generate":
		return true
	}
	return false
}
