package modelregistry

import (
	"net/url"
	"strings"
	"unicode"
	"unicode/utf8"
)

// SafePathModelName reports whether modelName is safe to embed in a single URL path segment
// (no traversal dots, colons, slashes, backslashes, whitespace or control characters).
func SafePathModelName(modelName string) bool {
	if strings.TrimSpace(modelName) == "" || modelName == "." || modelName == ".." ||
		strings.Contains(modelName, "..") || strings.TrimSpace(modelName) != modelName ||
		strings.ContainsAny(modelName, ":/\\") ||
		strings.IndexFunc(modelName, unicode.IsControl) >= 0 || !utf8.ValidString(modelName) {
		return false
	}
	return true
}

const SchemaVersion = "1.1"

type RequestExample struct {
	Method string         `json:"method"`
	Path   string         `json:"path"`
	Body   map[string]any `json:"body"`
}

type ResponseSpec struct {
	SyncImageFields []string `json:"sync_image_fields,omitempty"`
	TaskIDPaths     []string `json:"task_id_paths,omitempty"`
	ArtifactPaths   []string `json:"artifact_paths,omitempty"`
}

type ExecutionPolicy struct {
	PendingHTTP       []int               `json:"pending_http"`
	TerminalHTTP      int                 `json:"terminal_http"`
	StatusVocabulary  map[string][]string `json:"status_vocabulary,omitempty"`
	PollIntervalMS    int                 `json:"poll_interval_ms"`
	ResultCardinality int                 `json:"result_cardinality,omitempty"`
}

type ContractSummary struct {
	TemplateID       string                    `json:"template_id"`
	Operation        string                    `json:"operation"`
	Title            string                    `json:"title"`
	EndpointType     string                    `json:"endpoint_type"`
	Method           string                    `json:"method"`
	Path             string                    `json:"path"`
	Async            bool                      `json:"async"`
	AsyncOperation   *AsyncOperation           `json:"async_operation,omitempty"`
	ModelSelector    string                    `json:"model_selector,omitempty"`
	ResponseKind     string                    `json:"response_kind,omitempty"`
	StreamOperation  *Route                    `json:"stream_operation,omitempty"`
	Evidence         string                    `json:"evidence,omitempty"`
	ProtocolMode     string                    `json:"protocol_mode,omitempty"`
	Conditional      []string                  `json:"conditional,omitempty"`
	Source           string                    `json:"source"`
	Required         []string                  `json:"required"`
	Params           map[string]EffectiveParam `json:"params"`
	Example          map[string]any            `json:"example"`
	SchemaVersion    string                    `json:"schema_version,omitempty"`
	Verified         bool                      `json:"verified,omitempty"`
	Provenance       []string                  `json:"provenance,omitempty"`
	ChannelVariance  bool                      `json:"channel_variance,omitempty"`
	ExecutionPolicy  *ExecutionPolicy          `json:"execution_policy,omitempty"`
	Response         *ResponseSpec             `json:"response,omitempty"`
	TaskUsageBilling bool                      `json:"task_usage_billing,omitempty"`
}

func SummaryFor(eff Effective, modelName string) ContractSummary {
	s, _ := BuildSummary(eff, modelName)
	return s
}

func PolicyFor(eff Effective) *ExecutionPolicy {
	p := &ExecutionPolicy{
		PendingHTTP:    []int{202},
		TerminalHTTP:   200,
		PollIntervalMS: 2000,
		StatusVocabulary: map[string][]string{
			"queued":    {"queued", "NOT_START", "SUBMITTED", "QUEUED", "pending"},
			"running":   {"running", "IN_PROGRESS", "processing", "PROCESSING"},
			"succeeded": {"succeeded", "SUCCESS", "succeeded", "completed"},
			"failure":   {"failure", "failed", "FAILURE", "FAILED", "error"},
			"cancelled": {"cancelled", "canceled", "CANCELLED", "CANCELED"},
			"expired":   {"expired", "EXPIRED", "timeout", "TIMEOUT"},
		},
	}
	if eff.Async || eff.ResponseKind == "task" || eff.Operation == "video.ark.create" {
		p.ResultCardinality = 1
	}
	return p
}

func responseFor(eff Effective) *ResponseSpec {
	switch eff.ResponseKind {
	case "images":
		r := &ResponseSpec{
			SyncImageFields: []string{"url", "b64_json"},
			ArtifactPaths:   []string{"data[].url", "data[].b64_json", "result_url"},
		}
		if eff.Async {
			r.TaskIDPaths = []string{"task_id", "id", "data.task_id"}
			r.ArtifactPaths = append(r.ArtifactPaths, "content.video_url")
		}
		return r
	case "task":
		return &ResponseSpec{
			TaskIDPaths:   []string{"id", "task_id", "data.id", "data.task_id"},
			ArtifactPaths: []string{"content.video_url", "data[].url", "result_url"},
		}
	}
	return nil
}

func taskUsageBillingFor(eff Effective) bool {
	return eff.ResponseKind == "task" || eff.Async || eff.Operation == "video.ark.create"
}

func BuildSummary(eff Effective, modelName string) (ContractSummary, []Issue) {
	s := ContractSummary{
		ModelSelector: eff.ModelSelector, ResponseKind: eff.ResponseKind, StreamOperation: clonePtr(eff.StreamOperation), Conditional: slicesCloneStrings(eff.Conditional),
		TemplateID: eff.TemplateID, Operation: eff.Operation, Title: eff.Title,
		Method: eff.Method, Path: eff.Path, Async: eff.Async, AsyncOperation: clonePtr(eff.AsyncOperation), Source: "template",
		Required: slicesCloneStrings(eff.Required), Params: cloneEffectiveParams(eff.Params), Example: Example(eff, modelName),
		SchemaVersion: SchemaVersion, Verified: eff.Verified, Provenance: slicesCloneStrings(eff.Provenance), ChannelVariance: eff.ChannelVariance,
		ExecutionPolicy: PolicyFor(eff), Response: responseFor(eff), TaskUsageBilling: taskUsageBillingFor(eff),
	}
	if eff.Async && eff.AsyncOperation != nil {
		s.Method, s.Path = eff.AsyncOperation.Method, eff.AsyncOperation.Path
	}
	if len(eff.EndpointTypes) > 0 {
		s.EndpointType = eff.EndpointTypes[0]
	}
	if eff.ModelSelector == "path" {
		if !SafePathModelName(modelName) {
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

func slicesCloneStrings(in []string) []string {
	if in == nil {
		return nil
	}
	out := make([]string, len(in))
	copy(out, in)
	return out
}

func cloneEffectiveParams(in map[string]EffectiveParam) map[string]EffectiveParam {
	if in == nil {
		return nil
	}
	out := make(map[string]EffectiveParam, len(in))
	for k, p := range in {
		if p.Properties != nil {
			p.Properties = cloneEffectiveParams(p.Properties)
		}
		p.Enum = cloneValue(p.Enum).([]any)
		if v, ok := cloneValue(p.Example).(any); ok {
			p.Example = v
		}
		p.Default = cloneValue(p.Default)
		out[k] = p
	}
	return out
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
