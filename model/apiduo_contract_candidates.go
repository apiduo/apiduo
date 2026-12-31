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
	candidates       []modelRouteCandidate
	allowedGroups    []string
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
	channelsByID := loadEnabledChannelMap(abilities)
	routeCandidates := buildModelRouteCandidates(abilities, configs, channelsByID)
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
		if cands, ok := routeCandidates[name]; ok {
			evidence.candidates = cands
			evidence.addImageRouteEvidence(cands)
		}
		index[name] = evidence
	}
	for name, cands := range routeCandidates {
		evidence, ok := index[name]
		if !ok {
			evidence = ContractEndpointEvidence{}
		}
		evidence.candidates = cands
		evidence.addImageRouteEvidence(cands)
		index[name] = evidence
	}
	return index
}

// loadEnabledChannelMap reads enabled channels referenced by enabled abilities.
// It prefers the in-memory cache when populated (zero extra DB queries during
// pricing refresh) and falls back to DB only when memory cache is disabled.
func loadEnabledChannelMap(abilities []AbilityWithChannel) map[int]*Channel {
	out := make(map[int]*Channel)
	if DB == nil {
		return out
	}
	missing := make([]int, 0, 4)
	seenMissing := map[int]bool{}
	allCached := true
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		for _, ab := range abilities {
			if _, exists := out[ab.ChannelId]; exists {
				continue
			}
			if ch, ok := channelsIDM[ab.ChannelId]; ok && ch != nil {
				out[ch.Id] = ch
			} else {
				allCached = false
			}
		}
		channelSyncLock.RUnlock()
		if allCached {
			return out
		}
	}
	for _, ab := range abilities {
		if _, inCache := out[ab.ChannelId]; !inCache && !seenMissing[ab.ChannelId] {
			seenMissing[ab.ChannelId] = true
			missing = append(missing, ab.ChannelId)
		}
	}
	if len(missing) == 0 {
		return out
	}
	channels, err := GetChannelsByIds(missing)
	if err != nil {
		return out
	}
	for _, ch := range channels {
		if ch != nil {
			out[ch.Id] = ch
		}
	}
	return out
}

// ContractEvidenceFor reads the published snapshot without warming or refreshing it.
func ContractEvidenceFor(name string) ContractEndpointEvidence {
	if snapshot := pricingCache.Load(); snapshot != nil {
		e := snapshot.contracts[name]
		e.SupportedTypes = slices.Clone(e.SupportedTypes)
		e.ConfiguredRoutes = slices.Clone(e.ConfiguredRoutes)
		e.candidates = slices.Clone(e.candidates)
		e.allowedGroups = slices.Clone(e.allowedGroups)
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
	if m.Kind != "" && m.Kind != "model" || m.speechSynthesisModel() || slices.Contains(splitCSV(m.Capabilities), "embeddings") || endpoint.IsSynthetic(m.ModelName) {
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
	// audio.speech uses the dedicated derivation key "audio-speech" so multimodal
	// chat models tagged "audio" never derive TTS. Add it only when the model
	// declares /v1/audio/speech or only emits audio (no text output modality).
	if m.speechSynthesisModel() {
		types = appendPricingEndpoint(types, "audio-speech")
	}
	types = m.narrowTypesByMasterDeclaration(types)
	slices.Sort(types)
	return types
}

// narrowTypesByMasterDeclaration applies L0 master metadata as a hard boundary
// over channel-inferred endpoint evidence. Channel routes can prove extra
// capabilities, but they must not invent image output for a pure video master
// or chat/image contracts outside an explicitly declared endpoints map.
func (m *Model) narrowTypesByMasterDeclaration(types []string) []string {
	// An explicit master endpoints map is authoritative: channel-inferred
	// protocols not listed by the operator must not publish derived contracts.
	// Exception: models with no endpoint declarations keep legacy inference.
	if declared, hasExplicit := m.explicitDeclaredEndpointNames(); hasExplicit {
		allowed := make(map[string]bool, len(declared))
		for _, name := range declared {
			allowed[name] = true
		}
		types = slices.DeleteFunc(slices.Clone(types), func(t string) bool {
			return !allowed[t]
		})
	}
	return types
}

func (m *Model) explicitDeclaredEndpointNames() ([]string, bool) {
	raw := strings.TrimSpace(m.Endpoints)
	if raw == "" {
		return nil, false
	}
	names, err := declaredEndpointNames(raw)
	if err != nil || len(names) == 0 {
		return nil, false
	}
	return names, true
}

// advancedAsyncPublicEndpointTypes projects an advanced-async channel's real
// client entry paths (incoming_paths + enabled sync bridge) into public endpoint
// types instead of defaulting every type-8001 channel to "openai".
func advancedAsyncPublicEndpointTypes(channelId int, modelName string) []constant.EndpointType {
	channels := loadEnabledChannelMap([]AbilityWithChannel{{Ability: Ability{ChannelId: channelId, Model: modelName, Enabled: true}}})
	ch, ok := channels[channelId]
	if !ok || ch.Type != constant.ChannelTypeAdvancedAsync || ch.Status != common.ChannelStatusEnabled {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	cfg := ch.GetOtherSettings().AdvancedAsync
	if cfg == nil {
		return []constant.EndpointType{constant.EndpointTypeOpenAIVideo}
	}
	out := make([]constant.EndpointType, 0, 2)
	add := func(t constant.EndpointType) {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	if cfg.ServesClientPath(endpoint.AsyncImageSyncPath) || cfg.IsImageProtocol() {
		add(constant.EndpointTypeImageGeneration)
	}
	for _, p := range cfg.IncomingPaths {
		p = strings.ToLower(strings.TrimSpace(p))
		if strings.Contains(p, "images") && !strings.Contains(p, "edits") {
			add(constant.EndpointTypeImageGeneration)
		} else if strings.Contains(p, "generations/tasks") || strings.Contains(p, "video") {
			add(constant.EndpointTypeOpenAIVideo)
		}
	}
	if len(out) == 0 {
		// Custom task shape with non-standard path: keep openai-video for task
		// retrieval compatibility rather than falsely advertising chat.
		add(constant.EndpointTypeOpenAIVideo)
	}
	return out
}

func (m *Model) ContractCandidates(evidence ContractEndpointEvidence) []ContractCandidate {
	return m.contractCandidates(m.contractEndpoints(evidence), evidence)
}

func (m *Model) contractCandidates(types []string, evidence ContractEndpointEvidence) []ContractCandidate {
	routes := m.declaredContractRoutes()
	var candidates []ContractCandidate
	for _, tpl := range modelregistry.DeriveTemplates(types) {
		// kind=tool (search, watermark removal, etc.) never gets media generation
		// templates inferred. An operator-saved explicit contract is still attached
		// in contractView with source="contract".
		if m.Kind == "tool" && (tpl.Operation == "images.generate" || tpl.Operation == "video.ark.create" || modelregistry.IsConversation(tpl.Operation)) {
			continue
		}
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
		case tpl.Operation == "audio.speech":
			if key == "audio-speech" {
				c.Evidence = "configured"
			}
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

func (m *Model) speechSynthesisModel() bool {
	if m.Kind != "" && m.Kind != "model" {
		return false
	}
	for _, route := range m.declaredContractRoutes() {
		if strings.TrimSpace(route.Path) == "/v1/audio/speech" {
			return true
		}
	}
	outputs := splitCSV(m.OutputModalities)
	return len(outputs) == 1 && outputs[0] == "audio"
}

func (e *ContractEndpointEvidence) addImageRouteEvidence(cands []modelRouteCandidate) {
	if !slices.ContainsFunc(cands, func(c modelRouteCandidate) bool { return c.servesSync || c.servesAsync }) {
		return
	}
	hasImg := slices.ContainsFunc(e.SupportedTypes, func(t constant.EndpointType) bool {
		return t == constant.EndpointTypeImageGeneration
	})
	if !hasImg {
		e.SupportedTypes = append(e.SupportedTypes, constant.EndpointTypeImageGeneration)
		// Route-proven image surface is configured, not merely guessed from names.
		e.ConfiguredRoutes = append(e.ConfiguredRoutes, constant.EndpointTypeImageGeneration)
	}
}
