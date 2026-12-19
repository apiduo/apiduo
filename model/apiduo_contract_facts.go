package model

import "github.com/QuantumNous/new-api/pkg/modelregistry"

func contractModelFacts(m *Model, operation string, evidence ContractEndpointEvidence) modelregistry.ModelFacts {
	facts := modelregistry.ModelFacts{
		Kind: m.Kind, Capabilities: splitCSV(m.Capabilities), InputModalities: splitCSV(m.InputModalities),
		OutputModalities: splitCSV(m.OutputModalities), ContextLength: m.ContextLength, MaxOutputTokens: m.MaxOutputTokens,
	}
	// The Codex adaptor removes these two fields. Mixed supplies remain conditional.
	if operation == "responses.create" && evidence.codexResponses && !evidence.otherResponses {
		facts.ParameterSupport = map[string]modelregistry.Availability{
			"temperature":       modelregistry.AvailabilityUnsupported,
			"max_output_tokens": modelregistry.AvailabilityUnsupported,
		}
	}
	return facts
}
