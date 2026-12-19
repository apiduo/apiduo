package model

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// Only retain facts about inbound routes, never channel identifiers or upstream configuration.
type ContractEndpointEvidence struct {
	SupportedTypes   []constant.EndpointType
	ConfiguredRoutes []constant.EndpointType
	converted        []constant.EndpointType
	unconfirmed      []constant.EndpointType
	codexResponses   bool
	otherResponses   bool
}

type ContractCandidate struct {
	Operation    string `json:"operation"`
	TemplateID   string `json:"template_id,omitempty"`
	EndpointType string `json:"endpoint_type,omitempty"`
	Evidence     string `json:"evidence"`
	ProtocolMode string `json:"protocol_mode,omitempty"`
	Publishable  bool   `json:"publishable"`
	Reason       string `json:"reason,omitempty"`
}

func buildContractEvidence(abilities []AbilityWithChannel, configs map[int]*dto.AdvancedCustomConfig) map[string]ContractEndpointEvidence {
	index := make(map[string]ContractEndpointEvidence)
	for _, ability := range abilities {
		name := ability.Model
		evidence := index[name]
		var config *dto.AdvancedCustomConfig
		if pricingUsesRelayRoutes(ability.ChannelType) {
			config = configs[ability.ChannelId]
		} else if ability.ChannelType == constant.ChannelTypeSGLang || ability.ChannelType == constant.ChannelTypeVLLM {
			config = common.GetAdvancedCustomPreset(ability.ChannelType)
		}
		for _, typ := range getPricingEndpointTypesForAbility(ability, configs) {
			if !slices.Contains(evidence.SupportedTypes, typ) {
				evidence.SupportedTypes = append(evidence.SupportedTypes, typ)
			}
			// Generic gateway channels advertise every protocol they can adapt,
			// so none of those labels confirms a native route on its own.
			unconfirmed := ability.ChannelType == constant.ChannelTypeNewAPI || ability.ChannelType == constant.ChannelTypeSub2API
			if config != nil {
				info, ok := common.GetDefaultEndpointInfo(typ)
				if !ok {
					continue
				}
				route, matched := config.MatchPathForModel(strings.Replace(info.Path, "{model}", name, 1), name)
				if matched && !route.IsNative() {
					if !slices.Contains(evidence.converted, typ) {
						evidence.converted = append(evidence.converted, typ)
					}
					continue
				}
				unconfirmed = !matched
			}
			if unconfirmed {
				if !slices.Contains(evidence.unconfirmed, typ) {
					evidence.unconfirmed = append(evidence.unconfirmed, typ)
				}
				continue
			}
			if config != nil || typ == constant.EndpointTypeAnthropic || typ == constant.EndpointTypeGemini {
				if !slices.Contains(evidence.ConfiguredRoutes, typ) {
					evidence.ConfiguredRoutes = append(evidence.ConfiguredRoutes, typ)
				}
			}
			if typ == constant.EndpointTypeOpenAIResponse {
				if ability.ChannelType == constant.ChannelTypeCodex {
					evidence.codexResponses = true
				} else {
					evidence.otherResponses = true
				}
			}
		}
		index[name] = evidence
	}
	return index
}

// ContractEvidenceFor reads the published snapshot without warming or refreshing it.
func ContractEvidenceFor(name string) ContractEndpointEvidence {
	if snapshot := pricingCache.Load(); snapshot != nil {
		e := snapshot.contracts[name]
		e.SupportedTypes = slices.Clone(e.SupportedTypes)
		e.ConfiguredRoutes = slices.Clone(e.ConfiguredRoutes)
		return e
	}
	return ContractEndpointEvidence{}
}

// Both pricing and contracts parse the model's own object, before pricing merges shared keys.
func customEndpointRoutes(raw string) map[string]common.EndpointInfo {
	routes := make(map[string]common.EndpointInfo)
	var custom map[string]any
	if raw == "" || common.UnmarshalJsonStr(raw, &custom) != nil {
		return routes
	}
	for key, value := range custom {
		ep := common.EndpointInfo{Method: "POST"}
		switch val := value.(type) {
		case string:
			ep.Path = val
		case map[string]any:
			ep.Path, _ = val["path"].(string)
			if method, ok := val["method"].(string); ok {
				ep.Method = strings.ToUpper(method)
			}
		default:
			continue
		}
		routes[key] = ep
	}
	return routes
}

func (m *Model) declaredContractRoutes() map[string]common.EndpointInfo {
	if !strings.HasPrefix(strings.TrimSpace(m.Endpoints), "[") {
		return customEndpointRoutes(m.Endpoints)
	}
	names, _ := declaredEndpointNames(m.Endpoints)
	routes := make(map[string]common.EndpointInfo, len(names))
	for _, name := range names {
		routes[name], _ = common.GetDefaultEndpointInfo(constant.EndpointType(name))
	}
	return routes
}

// D1(b): the bare openai tag is a temporary Chat example only for exact,
// text-producing models without a specialist operation or embedding/rerank signals.
func legacyOpenAIChatInferred(m *Model, types []string) bool {
	if m == nil || m.NameRule != NameRuleExact || !slices.Contains(types, "openai") || !m.conversationModel() {
		return false
	}
	for _, typ := range types {
		switch typ {
		case "embeddings", "jina-rerank", "image-generation", "openai-video", "audio", "audio-speech", "audio-transcription", "audio-translation", "file-upload", "deepseek-tools-search", "deepseek-tools-fetch":
			return false
		}
	}
	return true
}

func (m *Model) conversationModel() bool {
	if m.Kind != "" && m.Kind != "model" || slices.Contains(splitCSV(m.Capabilities), "embeddings") || endpoint.IsSynthetic(m.ModelName) {
		return false
	}
	if outputs := splitCSV(m.OutputModalities); len(outputs) > 0 && !slices.Contains(outputs, "text") {
		return false
	}
	name := strings.ToLower(m.ModelName)
	return !strings.Contains(name, "embed") && !strings.Contains(name, "rerank") && !strings.Contains(name, "re-rank") &&
		!common.IsImageGenerationModel(name) && !strings.HasPrefix(name, "imagen") &&
		!strings.HasPrefix(name, "veo-") && !strings.HasPrefix(name, "sora-")
}

func (m *Model) contractEndpoints(evidence ContractEndpointEvidence) []string {
	types := m.ContractEndpointTypes(evidence.SupportedTypes)
	fixed, ok := endpoint.Lookup(strings.TrimPrefix(m.ModelName, endpoint.Prefix))
	if ok && !fixed.Family {
		for _, typ := range fixed.Endpoints {
			types = appendPricingEndpoint(types, string(typ))
		}
	}
	slices.Sort(types)
	return types
}

func (m *Model) ContractCandidates(evidence ContractEndpointEvidence) []ContractCandidate {
	return m.contractCandidates(m.contractEndpoints(evidence), evidence)
}

func (m *Model) contractCandidates(types []string, evidence ContractEndpointEvidence) []ContractCandidate {
	routes := m.declaredContractRoutes()
	var candidates []ContractCandidate
	for _, tpl := range modelregistry.DeriveTemplates(types) {
		key := tpl.MatchingEndpoint(types)
		typ := constant.EndpointType(key)
		route, declared := routes[key]
		matches := route.Method == tpl.Method && (route.Path == tpl.Path ||
			tpl.Operation == "video.ark.create" && route.Path == "/api/v3/contents/generations/tasks" ||
			tpl.Operation == "gemini.generate" && route.Path == strings.Replace(tpl.Path, "{model}", m.ModelName, 1))
		configured := slices.Contains(evidence.ConfiguredRoutes, typ)
		if !slices.Contains(evidence.unconfirmed, typ) && !slices.Contains(evidence.converted, typ) {
			switch typ {
			case constant.EndpointTypeAnthropic, constant.EndpointTypeGemini, constant.EndpointTypeOpenAIResponse,
				constant.EndpointTypeDeepSeekToolsSearch, constant.EndpointTypeDeepSeekToolsFetch:
				configured = true
			}
		}
		c := ContractCandidate{Operation: tpl.Operation, TemplateID: tpl.ID, EndpointType: key, ProtocolMode: "native", Publishable: true}
		switch {
		case modelregistry.IsConversation(tpl.Operation) && slices.Contains(evidence.converted, typ):
			c.Evidence, c.Publishable, c.Reason, c.ProtocolMode = "unknown", false, "PROTOCOL_CONVERSION_LOSS", "converted"
			if configured {
				c.ProtocolMode = "mixed"
			}
		case matches:
			c.Evidence = "declared"
		case declared:
			c.Evidence, c.Publishable, c.Reason = "conflict", false, "ENDPOINT_PATH_MISMATCH"
		case tpl.Operation == "images.generate":
			c.Evidence = "configured"
		case tpl.Operation == "video.ark.create":
			c.Evidence, c.Publishable, c.Reason = "unknown", false, "OPERATION_UNCONFIRMED"
		case configured && (tpl.Operation == "chat.completions" || !modelregistry.IsConversation(tpl.Operation) || m.conversationModel()):
			c.Evidence = "configured"
		case tpl.Operation == "chat.completions" && legacyOpenAIChatInferred(m, types):
			c.Evidence = "inferred"
		default:
			c.Evidence, c.Publishable, c.Reason = "unknown", false, "OPERATION_UNCONFIRMED"
		}
		candidates = append(candidates, c)
	}
	return candidates
}
