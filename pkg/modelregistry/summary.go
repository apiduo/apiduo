package modelregistry

type ContractSummary struct {
	TemplateID     string                    `json:"template_id"`
	Operation      string                    `json:"operation"`
	Title          string                    `json:"title"`
	EndpointType   string                    `json:"endpoint_type"`
	Method         string                    `json:"method"`
	Path           string                    `json:"path"`
	Async          bool                      `json:"async"`
	AsyncOperation *AsyncOperation           `json:"async_operation,omitempty"`
	Source         string                    `json:"source"`
	Required       []string                  `json:"required"`
	Params         map[string]EffectiveParam `json:"params"`
	Example        map[string]any            `json:"example"`
}

func SummaryFor(eff Effective, modelName string) ContractSummary {
	s := ContractSummary{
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
	return s
}
