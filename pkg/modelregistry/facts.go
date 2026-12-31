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
	// MaxItems tightens array bounds from execution facts (for example plugin maxReferenceImages).
	// A value of 0 means reference images are unsupported and hides optional image parameters.
	MaxItems map[string]int
	MinItems map[string]int
	MaxChars map[string]int
	Min      map[string]float64
	Max      map[string]float64
	// ValueFormats overrides the display format hint when facts prove the wire format (pixels vs tier).
	ValueFormats map[string]string
	// EnumLabels supplies human-readable labels keyed by string enum value.
	EnumLabels map[string]map[string]LocalizedText
	EnumOpen   map[string]bool
	Patterns   map[string]string
	// ParameterNotes appends operator-facing explanation to a parameter's note (for example conservative channel intersection).
	ParameterNotes map[string]string
	// ParameterExamples provides fact-verified sample values.
	ParameterExamples map[string]any
	// PixelBounds constrains pixel-area bounds [minPixels, maxPixels] for size parameters.
	PixelBounds map[string][2]int64
	// AspectRatioLimits bounds max(w/h, h/w) for pixel sizes (for example 4, 8, 16).
	AspectRatioLimits map[string]float64
	// SideBounds constrains each pixel side w and h to [minSide, maxSide] (some upstreams bound sides, not area).
	SideBounds map[string][2]int64
	// Conditional marks parameters that only work on some candidate channels.
	Conditional map[string]bool
	// Provenance lists fact sources that tightened this contract (plugin_facts, gateway_facts, mcp_profile).
	Provenance []string
	// ChannelVariance marks parameters whose constraints differ across candidate channels.
	ChannelVariance bool
	// AsyncOverride tightens execution mode from channel facts: true forces async,
	// false forces sync. Only honored when the template supports sync_or_async.
	AsyncOverride *bool
	// Diagnostics carries fact-level diagnostics (e.g. CAPABILITY_VARIES_BY_CHANNEL).
	Diagnostics []Diagnostic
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
