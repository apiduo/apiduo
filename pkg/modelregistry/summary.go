package modelregistry

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

type RequestExample struct {
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body"`
}

type ContractSummary struct {
	TemplateID      string                    `json:"template_id"`
	Operation       string                    `json:"operation"`
	Title           string                    `json:"title"`
	EndpointType    string                    `json:"endpoint_type"`
	Method          string                    `json:"method"`
	Path            string                    `json:"path"`
	Async           bool                      `json:"async"`
	AsyncOperation  *AsyncOperation           `json:"async_operation,omitempty"`
	ModelSelector   string                    `json:"model_selector,omitempty"`
	ResponseKind    string                    `json:"response_kind,omitempty"`
	StreamOperation *Route                    `json:"stream_operation,omitempty"`
	Evidence        string                    `json:"evidence,omitempty"`
	ProtocolMode    string                    `json:"protocol_mode,omitempty"`
	Conditional     []string                  `json:"conditional,omitempty"`
	Source          string                    `json:"source"`
	Required        []string                  `json:"required"`
	Params          map[string]EffectiveParam `json:"params"`
	Example         map[string]any            `json:"example"`
}

func SummaryFor(eff Effective, modelName string) ContractSummary {
	s, _ := BuildSummary(eff, modelName)
	return s
}

func BuildSummary(eff Effective, modelName string) (ContractSummary, []Issue) {
	s := ContractSummary{
		ModelSelector: eff.ModelSelector, ResponseKind: eff.ResponseKind, StreamOperation: clonePtr(eff.StreamOperation), Conditional: eff.Conditional,
		TemplateID: eff.TemplateID, Operation: eff.Operation, Title: eff.Title,
		Method: eff.Method, Path: eff.Path, Async: eff.Async, AsyncOperation: eff.AsyncOperation, Source: "template",
		Required: eff.Required, Params: eff.Params, Example: Example(eff, modelName),
	}
	if eff.Async && eff.AsyncOperation != nil {
		s.Method, s.Path = eff.AsyncOperation.Method, eff.AsyncOperation.Path
	}
	if len(eff.EndpointTypes) > 0 {
		s.EndpointType = eff.EndpointTypes[0]
	}
	if eff.ModelSelector == "path" {
		if strings.TrimSpace(modelName) == "" || modelName == "." || strings.Contains(modelName, "..") ||
			strings.ContainsAny(modelName, ":/\\") || strings.IndexFunc(modelName, unicode.IsControl) >= 0 || !utf8.ValidString(modelName) {
			return s, []Issue{{"MODEL_PATH_INVALID", "model_name", "Model name cannot be used in a single path segment.", "Use a safe model alias."}}
		}
		segment := url.PathEscape(modelName)
		s.Path = strings.Replace(s.Path, "{model}", segment, 1)
		if s.StreamOperation != nil {
			s.StreamOperation.Path = strings.Replace(s.StreamOperation.Path, "{model}", segment, 1)
		}
	}
	return s, nil
}

func RequestExampleFor(eff Effective, modelName string, stream bool) (RequestExample, []Issue) {
	summary, issues := BuildSummary(eff, modelName)
	if len(issues) > 0 {
		return RequestExample{}, issues
	}
	req := RequestExample{Method: summary.Method, Path: summary.Path, Body: summary.Example}
	if stream && summary.StreamOperation != nil {
		req.Method, req.Path = summary.StreamOperation.Method, summary.StreamOperation.Path
		return req, nil
	}
	param, ok := eff.Params["stream"]
	if stream && (!ok || eff.ModelSelector != "body" || param.Type != "boolean" || param.Enum != nil && !inEnum(param.Enum, true)) {
		return RequestExample{}, []Issue{{"STREAM_NOT_SUPPORTED", "stream", "Streaming is unavailable.", "Request a non-streaming example."}}
	}
	if stream || param.Type == "boolean" && req.Body["stream"] == true {
		req.Body["stream"] = stream
	}
	return req, nil
}
