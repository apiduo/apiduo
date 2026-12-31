package model

import (
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/modelalias"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"github.com/QuantumNous/new-api/pluginkit"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// modelRouteCandidate summarizes how one enabled channel group can serve a public
// model. It never carries channel base URLs, credentials or internal IDs outside
// the model package.
type modelRouteCandidate struct {
	channelId   int
	channelType int
	group       string
	upstream    string
	servesSync  bool
	servesAsync bool
}

// buildModelRouteCandidates derives per-group execution modes directly from the
// enabled ability + channel map already loaded by updatePricing (no extra queries).
func buildModelRouteCandidates(abilities []AbilityWithChannel, configs map[int]*dto.AdvancedCustomConfig, channelsByID map[int]*Channel) map[string][]modelRouteCandidate {
	type key struct {
		model     string
		channelID int
		group     string
	}
	type agg struct {
		channelType int
		mapping     string
		relayRoutes bool
	}
	accs := make(map[key]*agg)
	groupsByModel := make(map[string]map[string]struct{})

	for _, ab := range abilities {
		if ab.Model == "" || !ab.Enabled {
			continue
		}
		ch := channelsByID[ab.ChannelId]
		k := key{model: ab.Model, channelID: ab.ChannelId, group: ab.Group}
		if a := accs[k]; a == nil {
			accs[k] = &agg{channelType: ab.ChannelType}
		}
		if ch != nil {
			accs[k].mapping = ch.GetModelMapping()
		}
		if pricingUsesRelayRoutes(ab.ChannelType) {
			accs[k].relayRoutes = true
		}
	}

	// Re-evaluate route matching using per-model settings loaded from channelsByID.
	out := make(map[string][]modelRouteCandidate, len(abilities))
	keys := make([]key, 0, len(accs))
	for k := range accs {
		keys = append(keys, k)
	}
	slices.SortFunc(keys, func(x, y key) int {
		if x.model != y.model {
			return strings.Compare(x.model, y.model)
		}
		if x.channelID != y.channelID {
			return x.channelID - y.channelID
		}
		return strings.Compare(x.group, y.group)
	})
	for _, k := range keys {
		a := accs[k]
		ch := channelsByID[k.channelID]
		if ch == nil || ch.Status != common.ChannelStatusEnabled {
			continue
		}
		cfg := configs[k.channelID]
		if cfg == nil && a.relayRoutes {
			cfg = ch.GetOtherSettings().AdvancedCustom
		}
		upstream := k.model
		if mapped, _, err := modelalias.ApplyModelMapping(a.mapping, k.model); err == nil && strings.TrimSpace(mapped) != "" {
			upstream = mapped
		}
		syncOK, asyncOK := candidateServesModes(ch, cfg, k.model, upstream)
		c := modelRouteCandidate{
			channelId: ch.Id, channelType: ch.Type, group: k.group, upstream: upstream,
			servesSync: syncOK, servesAsync: asyncOK,
		}
		out[k.model] = append(out[k.model], c)
		groupsByModel[k.model] = groupsByModel[k.model]
	}
	for m := range groupsByModel {
		delete(groupsByModel, m)
	}
	return out
}

// candidateServesModes reports whether the channel has real image-generation
// and async-task routes for this model — never assuming all chat channels serve images.
func candidateServesModes(ch *Channel, cfg *dto.AdvancedCustomConfig, modelName, upstreamName string) (syncOK, asyncOK bool) {
	other := ch.GetOtherSettings()
	if ch.Type == constant.ChannelTypeAdvancedAsync {
		asyncCfg := other.AdvancedAsync
		if asyncCfg.IsImageProtocol() {
			for _, p := range asyncCfg.IncomingPaths {
				p = strings.TrimSpace(p)
				if strings.Contains(p, "images") && p != "/v1/images/edits" {
					asyncOK = true
				}
			}
			if asyncCfg.SyncBridgeServes("/v1/images/generations") {
				syncOK = true
			}
		}
		if asyncCfg.NormalizedProtocol() == dto.AdvancedAsyncProtocolArk {
			// Ark task shape is shared by video (/contents/generations/tasks) and
			// image submit endpoints. Protocol name alone must never promote a
			// pure video async channel into an async-image provider: require an
			// explicit image incoming path (non-edits) just like the images shape.
			for _, p := range asyncCfg.IncomingPaths {
				p = strings.TrimSpace(p)
				if strings.Contains(strings.ToLower(p), "image") && p != "/v1/images/edits" {
					asyncOK = true
					break
				}
			}
		}
		return syncOK, asyncOK
	}
	if other.ImageProtocol.ServesPath("/v1/images/generations") {
		syncOK = true
	}
	if cfg != nil {
		_, matched := cfg.MatchPathForModel("/v1/images/generations", modelName)
		if matched {
			syncOK = true
		}
	}
	if ch.Type == constant.ChannelTypeTaskPlugin {
		if p, ok := jsplugin.DefaultRegistry.Generation().GetByModel(modelName); ok && p != nil {
			if _, found := p.Meta.RelayRoute("/v1/images/generations", modelName); found {
				syncOK = true
			}
		}
		// Also check mapped upstream for plugin relay routes.
		if !syncOK {
			if mapped, _, err := modelalias.ApplyModelMapping(ch.GetModelMapping(), modelName); err == nil && mapped != modelName {
				if p, ok := jsplugin.DefaultRegistry.Generation().GetByModel(mapped); ok && p != nil {
					if _, found := p.Meta.RelayRoute("/v1/images/generations", mapped); found {
						syncOK = true
					}
				}
			}
		}
	}
	// Channels (type 45 VolcEngine, OpenAI, etc.) adapt /v1/images/generations when either
	// the public name or the mapped upstream model is a known image model or plugin-claimed image model.
	if common.IsImageGenerationModel(modelName) || common.IsImageGenerationModel(upstreamName) || pluginClaimsImageProtocol(upstreamName) {
		syncOK = true
	}
	if ch.Type != constant.ChannelTypeTaskPlugin && ch.Type != constant.ChannelTypeAdvancedAsync && syncOK {
		// Sync-capable image channels can be bridged asynchronously or own an async variant;
		// async=true on template defaults to false unless explicitly set, so report async
		// availability conservatively (only channels with an explicit async route).
		if ch.Type == constant.ChannelTypeVolcEngine || ch.Type == constant.ChannelTypeOpenAI {
			// Check if image model also has /async path claimed by channels; conservative false here.
		}
	}
	return syncOK, asyncOK
}

func contractModelFacts(m *Model, operation string, evidence ContractEndpointEvidence) modelregistry.ModelFacts {
	return contractModelFactsForGroups(m, operation, evidence, nil)
}

func contractModelFactsForGroups(m *Model, operation string, evidence ContractEndpointEvidence, allowedGroups []string) modelregistry.ModelFacts {
	facts := modelregistry.ModelFacts{
		Kind: m.Kind, Capabilities: splitCSV(m.Capabilities), InputModalities: splitCSV(m.InputModalities),
		OutputModalities: splitCSV(m.OutputModalities), ContextLength: m.ContextLength, MaxOutputTokens: m.MaxOutputTokens,
	}
	support := map[string]modelregistry.Availability{}
	// The Codex adaptor removes these two fields. Mixed supplies remain conditional.
	if operation == "responses.create" && evidence.codexResponses && !evidence.otherResponses {
		support["temperature"] = modelregistry.AvailabilityUnsupported
		support["max_output_tokens"] = modelregistry.AvailabilityUnsupported
	}
	if modelregistry.IsConversation(operation) {
		if slices.Contains(facts.Capabilities, "streaming") {
			support["stream"] = modelregistry.AvailabilitySupported
		}
		if slices.Contains(facts.Capabilities, "function_calling") {
			support["tools"] = modelregistry.AvailabilitySupported
		}
		if slices.Contains(facts.Capabilities, "json_mode") || slices.Contains(facts.Capabilities, "structured_output") {
			support["response_format"] = modelregistry.AvailabilitySupported
		}
	}
	if len(support) > 0 {
		facts.ParameterSupport = support
	}

	candidates := evidence.candidates
	if allowedGroups == nil {
		allowedGroups = evidence.allowedGroups
	}
	if allowedGroups != nil {
		set := make(map[string]struct{}, len(allowedGroups))
		for _, g := range allowedGroups {
			set[g] = struct{}{}
		}
		filtered := make([]modelRouteCandidate, 0, len(candidates))
		for _, c := range candidates {
			if _, ok := set[c.group]; ok || c.group == "all" {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}
	if len(candidates) > 0 {
		applyChannelExecutionFacts(&facts, operation, candidates)
		applyPluginExecutionFacts(&facts, m, operation, candidates)
	}
	return facts
}

func applyChannelExecutionFacts(facts *modelregistry.ModelFacts, operation string, candidates []modelRouteCandidate) {
	if operation != "images.generate" {
		return
	}
	// A sync bridge (type 8001) only serves sync when no non-bridge sync channel
	// exists for the model (mirroring pruneSyncBridgeFallback on the distributor).
	hasNonBridgeSync := false
	for _, c := range candidates {
		if c.servesSync && c.channelType != constant.ChannelTypeAdvancedAsync {
			hasNonBridgeSync = true
			break
		}
	}
	hasEffectiveSync := false
	hasAsync := false
	for _, c := range candidates {
		if c.servesAsync {
			hasAsync = true
		}
		if c.servesSync {
			if c.channelType != constant.ChannelTypeAdvancedAsync || !hasNonBridgeSync {
				hasEffectiveSync = true
			}
		}
	}
	switch {
	case hasAsync && !hasEffectiveSync:
		force := true
		facts.AsyncOverride = &force
	case hasEffectiveSync && !hasAsync:
		force := false
		facts.AsyncOverride = &force
	}
}

type resolvedPluginModel struct {
	pluginKey string
	declared  string
	plugin    *jsplugin.LoadedPlugin
	ok        bool
}

func resolvePluginModel(g *jsplugin.RoutingGeneration, m *Model, upstreamName string) resolvedPluginModel {
	if plugin, ok := g.GetByModel(upstreamName); ok {
		canonical := upstreamName
		if c, found := g.CanonicalModel(upstreamName); found {
			canonical = c
		}
		return resolvedPluginModel{plugin.Meta.Key, canonical, plugin, true}
	}
	if target, ok := ResolveTaskModelAlias(g, upstreamName); ok && target.Declared != "" {
		if plugin, ok := g.Get(target.PluginKey); ok {
			return resolvedPluginModel{plugin.Meta.Key, target.Declared, plugin, true}
		}
	}
	if upstreamName == m.ModelName && m.AliasOf != "" {
		return resolvePluginModel(g, m, m.AliasOf)
	}
	return resolvedPluginModel{}
}

func applyPluginExecutionFacts(facts *modelregistry.ModelFacts, m *Model, operation string, candidates []modelRouteCandidate) {
	if operation != "images.generate" && operation != "video.ark.create" {
		return
	}
	g := jsplugin.DefaultRegistry.Generation()

	// Deduplicate candidate channels by channelId; each channel resolves its mapped upstream model.
	seenChannel := map[int]bool{}
	totalChannels := 0
	var profiles []ModelCapabilityProfile
	var videoSchemas []map[string]pluginkit.UsageFieldSchema
	imageMatched := 0
	videoProfileMatched := 0
	videoSchemaMatched := 0

	for _, c := range candidates {
		if seenChannel[c.channelId] {
			continue
		}
		seenChannel[c.channelId] = true
		totalChannels++
		r := resolvePluginModel(g, m, c.upstream)
		if !r.ok || r.plugin == nil {
			continue
		}
		if prof, found := builtinPluginProfileForModel(r.pluginKey, r.declared); found {
			if isImageProfile(prof) {
				profiles = append(profiles, prof)
				imageMatched++
			} else {
				profiles = append(profiles, prof)
				videoProfileMatched++
			}
		}
		if schema, _ := r.plugin.Meta.UsageForModel(r.declared); len(schema) > 0 {
			videoSchemas = append(videoSchemas, schema)
			videoSchemaMatched++
		}
	}
	if totalChannels == 0 {
		return
	}

	// Only tighten when every distinct candidate channel resolved to the same kind
	// of profile. Heterogeneous channels must never be forced into one narrow enum
	// that half the channels reject.
	switch operation {
	case "images.generate":
		if imageMatched == totalChannels {
			if len(profiles) > 1 && imageProfilesDiffer(profiles) {
				facts.ChannelVariance = true
				facts.Diagnostics = append(facts.Diagnostics, modelregistry.Diagnostic{
					Code:    "CAPABILITY_VARIES_BY_CHANNEL",
					Field:   "params.size",
					Message: "Candidate channels advertise different size/reference-image capabilities; exposed values are the intersection.",
					Hint:    "Use a specific group to pin a channel family.",
				})
			}
			mergeImageProfilesIntoFacts(facts, profiles)
		} else if imageMatched > 0 {
			// Mixed image/non-image channels: reference images only work on image channels.
			if facts.Conditional == nil {
				facts.Conditional = map[string]bool{}
			}
			facts.Conditional["image"] = true
			facts.ChannelVariance = true
			facts.Diagnostics = append(facts.Diagnostics, modelregistry.Diagnostic{
				Code:    "CAPABILITY_VARIES_BY_CHANNEL",
				Field:   "params.image",
				Message: "Reference images depend on which channel serves the request.",
				Hint:    "Pin a group supporting reference images.",
			})
		}
	case "video.ark.create":
		if videoSchemaMatched == totalChannels {
			if len(videoSchemas) > 1 && videoResolutionSetsDiffer(videoSchemas) {
				facts.ChannelVariance = true
				facts.Diagnostics = append(facts.Diagnostics, modelregistry.Diagnostic{
					Code:    "CAPABILITY_VARIES_BY_CHANNEL",
					Field:   "params.resolution",
					Message: "Candidate channels support different resolution sets; exposed enum is the intersection.",
					Hint:    "Use a specific group for higher resolutions.",
				})
			}
			mergeVideoResolutionIntoFacts(facts, videoSchemas)
		}
		if videoProfileMatched == totalChannels {
			mergeVideoDurationIntoFacts(facts, profiles)
		}
	}
}

func imageProfilesDiffer(profiles []ModelCapabilityProfile) bool {
	for _, p := range profiles[1:] {
		if (p.MaxRefImages == nil) != (profiles[0].MaxRefImages == nil) ||
			(p.MaxRefImages != nil && *p.MaxRefImages != *profiles[0].MaxRefImages) ||
			!slices.Equal(p.SizeTiers, profiles[0].SizeTiers) ||
			p.MaxPixels != profiles[0].MaxPixels || p.MinPixels != profiles[0].MinPixels ||
			p.MaxSidePixels != profiles[0].MaxSidePixels || p.MinSidePixels != profiles[0].MinSidePixels ||
			p.AspectRatioLimit != profiles[0].AspectRatioLimit ||
			!slices.Equal(p.UnsupportedFields, profiles[0].UnsupportedFields) {
			return true
		}
	}
	return false
}

func mergeImageProfilesIntoFacts(facts *modelregistry.ModelFacts, profiles []ModelCapabilityProfile) {
	if len(profiles) == 0 {
		return
	}
	var maxRef *int
	for i, p := range profiles {
		if p.MaxRefImages != nil && (i == 0 || maxRef == nil || *p.MaxRefImages < *maxRef) {
			v := *p.MaxRefImages
			maxRef = &v
		}
	}
	var minRef *int
	allRequireRefs := true
	for _, p := range profiles {
		if p.MinRefImages == nil || *p.MinRefImages < 1 {
			allRequireRefs = false
			break
		}
		if minRef == nil || *p.MinRefImages > *minRef {
			v := *p.MinRefImages
			minRef = &v
		}
	}
	if !allRequireRefs {
		minRef = nil
	}

	var nMax *int
	for i, p := range profiles {
		if p.NMax != nil && (i == 0 || nMax == nil || *p.NMax < *nMax) {
			v := *p.NMax
			nMax = &v
		}
	}

	// Gather pixel constraints across all profiles: a pixel size is valid only if it satisfies EVERY candidate's bounds.
	hasAnyPixelConstraint := false
	minArea, maxArea := int64(0), int64(0)
	minSide, maxSide := int64(0), int64(0)
	maxAspect := float64(0)
	var tierSets [][]string

	for _, p := range profiles {
		for _, field := range p.UnsupportedFields {
			if facts.ParameterSupport == nil {
				facts.ParameterSupport = map[string]modelregistry.Availability{}
			}
			facts.ParameterSupport[field] = modelregistry.AvailabilityUnsupported
		}
		if len(p.SizeTiers) > 0 {
			tierSets = append(tierSets, p.SizeTiers)
		}
		supportsSize := p.SizeFormat != "" && !slices.Contains(p.UnsupportedFields, "size")
		hasPixels := supportsSize
		if !hasPixels {
			continue
		}
		hasAnyPixelConstraint = true
		if p.MinPixels > minArea {
			minArea = p.MinPixels
		}
		if p.MaxPixels > 0 && (maxArea == 0 || p.MaxPixels < maxArea) {
			maxArea = p.MaxPixels
		}
		if p.MinSidePixels > minSide {
			minSide = p.MinSidePixels
		}
		if p.MaxSidePixels > 0 && (maxSide == 0 || p.MaxSidePixels < maxSide) {
			maxSide = p.MaxSidePixels
		}
		if p.AspectRatioLimit > 0 && (maxAspect == 0 || p.AspectRatioLimit < maxAspect) {
			maxAspect = p.AspectRatioLimit
		}
	}

	if facts.MaxItems == nil {
		facts.MaxItems = map[string]int{}
	}
	if maxRef != nil {
		if *maxRef == 0 {
			if facts.ParameterSupport == nil {
				facts.ParameterSupport = map[string]modelregistry.Availability{}
			}
			facts.ParameterSupport["image"] = modelregistry.AvailabilityUnsupported
		} else {
			facts.MaxItems["image"] = *maxRef
		}
	}
	if minRef != nil && maxRef != nil && *minRef <= *maxRef {
		if facts.MinItems == nil {
			facts.MinItems = map[string]int{}
		}
		facts.MinItems["image"] = *minRef
		if facts.ParameterNotes == nil {
			facts.ParameterNotes = map[string]string{}
		}
		facts.ParameterNotes["image"] = "This model requires reference images for editing (at least " + itoaSmall(*minRef) + ")."
	}
	if nMax != nil {
		if facts.Max == nil {
			facts.Max = map[string]float64{}
		}
		facts.Max["n"] = float64(*nMax)
	}
	if hasAnyPixelConstraint {
		if facts.PixelBounds == nil {
			facts.PixelBounds = map[string][2]int64{}
		}
		facts.PixelBounds["size"] = [2]int64{minArea, maxArea}
		if minSide > 0 || maxSide > 0 {
			if facts.SideBounds == nil {
				facts.SideBounds = map[string][2]int64{}
			}
			facts.SideBounds["size"] = [2]int64{minSide, maxSide}
		}
		if maxAspect > 0 {
			if facts.AspectRatioLimits == nil {
				facts.AspectRatioLimits = map[string]float64{}
			}
			facts.AspectRatioLimits["size"] = maxAspect
		}
		if facts.Patterns == nil {
			facts.Patterns = map[string]string{}
		}
		facts.Patterns["size"] = `^[1-9]\d{2,4}x[1-9]\d{2,4}$`
		if len(tierSets) > 0 {
			if facts.EnumOpen == nil {
				facts.EnumOpen = map[string]bool{}
			}
			facts.EnumOpen["size"] = true
		}
		if facts.ValueFormats == nil {
			facts.ValueFormats = map[string]string{}
		}
		if len(tierSets) > 0 {
			facts.ValueFormats["size"] = "pixels_or_tier"
		} else {
			facts.ValueFormats["size"] = "pixels"
		}
	}
	tiers := intersectStringSets(tierSets)
	if len(tiers) > 0 {
		if facts.AllowedEnums == nil {
			facts.AllowedEnums = map[string][]any{}
		}
		items := make([]any, 0, len(tiers))
		labels := map[string]modelregistry.LocalizedText{}
		for _, t := range tiers {
			items = append(items, t)
			if lbl, ok := doubaoPresetLabels[t]; ok {
				labels[t] = lbl
			}
		}
		facts.AllowedEnums["size"] = items
		if len(labels) > 0 {
			if facts.EnumLabels == nil {
				facts.EnumLabels = map[string]map[string]modelregistry.LocalizedText{}
			}
			facts.EnumLabels["size"] = labels
		}
		if facts.ParameterExamples == nil {
			facts.ParameterExamples = map[string]any{}
		}
		facts.ParameterExamples["size"] = tiers[0]
		if slices.Contains(tiers, "4K") {
			if facts.ParameterNotes == nil {
				facts.ParameterNotes = map[string]string{}
			}
			facts.ParameterNotes["size"] = "Some tiers (e.g. 4K) may only apply to text-to-image without reference images."
		}
	} else if hasAnyPixelConstraint {
		if facts.ParameterExamples == nil {
			facts.ParameterExamples = map[string]any{}
		}
		facts.ParameterExamples["size"] = "1024x1024"
	}
	if !slices.Contains(facts.Provenance, "plugin_facts") {
		facts.Provenance = append(facts.Provenance, "plugin_facts")
	}
}

func itoaSmall(n int) string {
	if n <= 0 {
		return "0"
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	return string(buf[i:])
}

func videoResolutionSetsDiffer(schemas []map[string]pluginkit.UsageFieldSchema) bool {
	first := schemas[0]["resolution"].Enum
	for _, s := range schemas[1:] {
		if !slices.Equal(s["resolution"].Enum, first) {
			return true
		}
	}
	return false
}

func mergeVideoResolutionIntoFacts(facts *modelregistry.ModelFacts, schemas []map[string]pluginkit.UsageFieldSchema) {
	var resSets [][]any
	labels := map[string]modelregistry.LocalizedText{}
	for _, schema := range schemas {
		field, ok := schema["resolution"]
		if !ok || len(field.Enum) == 0 {
			continue
		}
		items := make([]any, 0, len(field.Enum))
		for _, s := range field.Enum {
			items = append(items, s)
			if lbl, ok := field.EnumLabels[s]; ok {
				labels[s] = modelregistry.LocalizedText(lbl)
			} else {
				labels[s] = modelregistry.LocalizedText{"en": s, "zh": s}
			}
		}
		resSets = append(resSets, items)
	}
	if inter := intersectAnyEnums(resSets); len(inter) > 0 {
		if facts.AllowedEnums == nil {
			facts.AllowedEnums = map[string][]any{}
		}
		facts.AllowedEnums["resolution"] = inter
		if facts.EnumLabels == nil {
			facts.EnumLabels = map[string]map[string]modelregistry.LocalizedText{}
		}
		facts.EnumLabels["resolution"] = labels
		if facts.ParameterExamples == nil {
			facts.ParameterExamples = map[string]any{}
		}
		facts.ParameterExamples["resolution"] = inter[0]
		if !slices.Contains(facts.Provenance, "plugin_facts") {
			facts.Provenance = append(facts.Provenance, "plugin_facts")
		}
	}
}

func mergeVideoDurationIntoFacts(facts *modelregistry.ModelFacts, profiles []ModelCapabilityProfile) {
	var minD, maxD float64
	var durSets [][]int
	for _, p := range profiles {
		if p.DurationMin != nil && (minD == 0 || float64(*p.DurationMin) > minD) {
			minD = float64(*p.DurationMin)
		}
		if p.DurationMax != nil && (maxD == 0 || float64(*p.DurationMax) < maxD) {
			maxD = float64(*p.DurationMax)
		}
		if len(p.Durations) > 0 {
			durSets = append(durSets, p.Durations)
		}
	}
	if minD > 0 {
		if facts.Min == nil {
			facts.Min = map[string]float64{}
		}
		facts.Min["duration"] = minD
	}
	if maxD > 0 {
		if facts.Max == nil {
			facts.Max = map[string]float64{}
		}
		facts.Max["duration"] = maxD
	}
	if dInter := intersectIntEnums(durSets); len(dInter) > 0 {
		if facts.AllowedEnums == nil {
			facts.AllowedEnums = map[string][]any{}
		}
		items := make([]any, 0, len(dInter))
		for _, d := range dInter {
			items = append(items, d)
		}
		facts.AllowedEnums["duration"] = items
	}
	if minD > 0 || maxD > 0 || len(durSets) > 0 {
		if !slices.Contains(facts.Provenance, "plugin_facts") {
			facts.Provenance = append(facts.Provenance, "plugin_facts")
		}
	}
}

func intersectStringSets(sets [][]string) []string {
	if len(sets) == 0 {
		return nil
	}
	out := make([]string, 0, len(sets[0]))
	for _, s := range sets[0] {
		all := true
		for _, other := range sets[1:] {
			if !slices.Contains(other, s) {
				all = false
				break
			}
		}
		if all {
			out = append(out, s)
		}
	}
	return out
}

func intersectAnyEnums(sets [][]any) []any {
	if len(sets) == 0 {
		return nil
	}
	var out []any
	for _, v := range sets[0] {
		all := true
		for _, other := range sets[1:] {
			if !slices.ContainsFunc(other, func(o any) bool { return o == v }) {
				all = false
				break
			}
		}
		if all {
			out = append(out, v)
		}
	}
	return out
}

func intersectIntEnums(sets [][]int) []int {
	if len(sets) == 0 {
		return nil
	}
	var out []int
	for _, v := range sets[0] {
		all := true
		for _, other := range sets[1:] {
			if !slices.Contains(other, v) {
				all = false
				break
			}
		}
		if all {
			out = append(out, v)
		}
	}
	return out
}

func isImageProfile(p ModelCapabilityProfile) bool {
	return p.MaxRefImages != nil || p.SizeFormat != "" || len(p.SizeTiers) > 0
}

func pluginClaimsImageProtocol(modelName string) bool {
	if strings.TrimSpace(modelName) == "" {
		return false
	}
	g := jsplugin.DefaultRegistry.Generation()
	plugin, ok := g.GetByModel(modelName)
	if !ok || plugin == nil {
		return false
	}
	// Does plugin declare a relay route serving openai_image or an image protocol?
	for _, claim := range plugin.Meta.Protocols {
		if claim.Name == "openai_image" {
			if len(claim.Models) == 0 {
				return true
			}
			if slices.Contains(claim.Models, modelName) {
				return true
			}
		}
	}
	for _, route := range plugin.Meta.Relay {
		if strings.Contains(route.IncomingPath, "/images/generations") {
			return true
		}
	}
	return false
}
