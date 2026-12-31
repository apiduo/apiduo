package model

import (
	// APIDUO:plaza-snapshot-imports:BEGIN
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
	"maps"
	"sync/atomic"
	// APIDUO:plaza-snapshot-imports:END
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
)

type PricingPluginVariant struct {
	PluginKey            string                               `json:"plugin_key"`
	PluginName           string                               `json:"plugin_name"`
	Icon                 string                               `json:"icon,omitempty"`
	BillingExpr          string                               `json:"billing_expr"`
	BillingMode          string                               `json:"billing_mode"`
	BillingUsageSchema   map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema"`
	BillingUsageExamples []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
}

type Pricing struct {
	BillingPluginVariants  []PricingPluginVariant               `json:"billing_plugin_variants,omitempty"`
	ModelName              string                               `json:"model_name"`
	Description            string                               `json:"description,omitempty"`
	Icon                   string                               `json:"icon,omitempty"`
	Tags                   string                               `json:"tags,omitempty"`
	VendorID               int                                  `json:"vendor_id,omitempty"`
	QuotaType              int                                  `json:"quota_type"`
	ModelRatio             float64                              `json:"model_ratio"`
	ModelPrice             float64                              `json:"model_price"`
	OwnerBy                string                               `json:"owner_by"`
	CompletionRatio        float64                              `json:"completion_ratio"`
	CacheRatio             *float64                             `json:"cache_ratio,omitempty"`
	CreateCacheRatio       *float64                             `json:"create_cache_ratio,omitempty"`
	ImageRatio             *float64                             `json:"image_ratio,omitempty"`
	AudioRatio             *float64                             `json:"audio_ratio,omitempty"`
	AudioCompletionRatio   *float64                             `json:"audio_completion_ratio,omitempty"`
	EnableGroup            []string                             `json:"enable_groups"`
	SupportedEndpointTypes []constant.EndpointType              `json:"supported_endpoint_types"`
	BillingMode            string                               `json:"billing_mode,omitempty"`
	BillingExpr            string                               `json:"billing_expr,omitempty"`
	BillingUsageSchema     map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema,omitempty"`
	BillingUsageExamples   []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
	PricingVersion         string                               `json:"pricing_version,omitempty"`
	// OrdinaryPricing reports that requests outside the plugin variants still
	// pay the model-level price: chat requests to a plugin relaying the model,
	// or requests to ordinary channels.
	OrdinaryPricing bool `json:"ordinary_pricing,omitempty"`
	// APIDUO:plaza-price-missing-field:BEGIN
	PriceMissing       bool                            `json:"price_missing,omitempty"`
	OperationContracts []modelregistry.ContractSummary `json:"operation_contracts,omitempty"`
	TaskPricePreview   []TaskPricePreview              `json:"task_price_preview,omitempty"`
	// SortOrder / ListedAt let the plaza apply its default ordering before the
	// catalog request settles (or when the catalog endpoint is unavailable).
	SortOrder int   `json:"sort_order,omitempty"`
	ListedAt  int64 `json:"listed_at,omitempty"`
	// AliasOf mirrors the catalog field so aliases fold the same way before the
	// catalog arrives and when that request fails.
	AliasOf string `json:"alias_of,omitempty"`
	// APIDUO:plaza-price-missing-field:END
	// APIDUO:model-lifecycle:BEGIN
	Lifecycle *ModelLifecycleView `json:"lifecycle,omitempty"`
	Promo     *lifecycle.Promo    `json:"promo,omitempty"`
	Price     *ModelPriceView     `json:"price,omitempty"`
	// APIDUO:model-lifecycle:END
}

type PricingVendor struct {
	ID          int    `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Icon        string `json:"icon,omitempty"`
}

// APIDUO:plaza-pricing-snapshot:BEGIN
// Published slices and maps are shared read-only, including their nested values.
type pricingSnapshot struct {
	lifecycle lifecycleSnapshot
	entries   []Pricing
	contracts map[string]ContractEndpointEvidence
	vendors   []PricingVendor
	endpoints map[string]common.EndpointInfo
	builtAt   time.Time
}

func (s *pricingSnapshot) fresh() bool {
	return s != nil && len(s.entries) > 0 && time.Since(s.builtAt) <= time.Minute
}

var (
	pricingCache               atomic.Pointer[pricingSnapshot]
	pricingRebuildBackoffUntil atomic.Int64
	updatePricingLock          sync.Mutex
	// APIDUO:plaza-pricing-snapshot:END

	// 缓存映射：模型名 -> 启用分组 / 计费类型
	modelEnableGroups     = make(map[string][]string)
	modelQuotaTypeMap     = make(map[string]int)
	modelEnableGroupsLock = sync.RWMutex{}
)

var (
	modelSupportEndpointTypes = make(map[string][]constant.EndpointType)
	modelSupportEndpointsLock = sync.RWMutex{}
)

// APIDUO:plaza-pricing-read:BEGIN
func currentPricing() *pricingSnapshot {
	if snapshot := pricingCache.Load(); snapshot.fresh() || (snapshot != nil && time.Now().UnixNano() < pricingRebuildBackoffUntil.Load()) {
		return snapshot
	}
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()
	if snapshot := pricingCache.Load(); snapshot.fresh() || (snapshot != nil && time.Now().UnixNano() < pricingRebuildBackoffUntil.Load()) {
		return snapshot
	}
	if DB == nil {
		return &pricingSnapshot{}
	}
	modelSupportEndpointsLock.Lock()
	defer modelSupportEndpointsLock.Unlock()
	updatePricing()
	if snapshot := pricingCache.Load(); snapshot != nil {
		return snapshot
	}
	return &pricingSnapshot{}
}

func GetPricing() []Pricing {
	return currentPricing().entries
}

func InvalidatePricingCache() {
	updatePricingLock.Lock()
	defer updatePricingLock.Unlock()

	if old := pricingCache.Load(); old != nil {
		stale := *old
		stale.builtAt = time.Time{}
		pricingCache.Store(&stale)
	}
	// APIDUO:catalog-cache:BEGIN
	invalidateModelCatalogCache()
	// APIDUO:catalog-cache:END
}

// GetVendors 返回当前定价接口使用到的供应商信息
func GetVendors() []PricingVendor {
	return currentPricing().vendors
}

// APIDUO:plaza-pricing-read:END

func GetModelSupportEndpointTypes(model string) []constant.EndpointType {
	if model == "" {
		return make([]constant.EndpointType, 0)
	}
	modelSupportEndpointsLock.RLock()
	defer modelSupportEndpointsLock.RUnlock()
	if endpoints, ok := modelSupportEndpointTypes[model]; ok {
		return endpoints
	}
	return make([]constant.EndpointType, 0)
}

func getPricingEndpointTypesForAbility(ability AbilityWithChannel, advancedCustomConfigs map[int]*dto.AdvancedCustomConfig) []constant.EndpointType {
	if !pricingUsesRelayRoutes(ability.ChannelType) {
		return common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
	}
	if config := advancedCustomConfigs[ability.ChannelId]; config != nil {
		endpoints := config.SupportedEndpointTypesForModel(ability.Model)
		// A task plugin channel also serves the task models of its plugin,
		// which its relay routes may leave out.
		if len(endpoints) > 0 || ability.ChannelType == constant.ChannelTypeAdvancedCustom {
			return endpoints
		}
	}
	return common.GetEndpointTypesByChannelType(ability.ChannelType, ability.Model)
}

// pricingUsesRelayRoutes reports a channel type whose endpoints come from its
// relay routes: Advanced Custom settings, or a task plugin's meta.relay.
func pricingUsesRelayRoutes(channelType int) bool {
	return channelType == constant.ChannelTypeAdvancedCustom || channelType == constant.ChannelTypeTaskPlugin
}

// loadPricingAdvancedCustomConfigs runs inside updatePricing while
// updatePricingLock is held, and nests channelSyncLock.RLock. This defines the
// global lock order updatePricingLock -> channelSyncLock: any code path holding
// channelSyncLock must release it before touching the pricing cache (see
// InitChannelCache / CacheUpdateChannel), otherwise it deadlocks.
// The returned configs are pointers shared with the channel cache; they are
// replaced wholesale on update and never mutated in place, so reading them after
// RUnlock is safe.
func loadPricingAdvancedCustomConfigs(enableAbilities []AbilityWithChannel) map[int]*dto.AdvancedCustomConfig {
	channelIDs := make([]int, 0)
	seen := make(map[int]struct{})
	for _, ability := range enableAbilities {
		if !pricingUsesRelayRoutes(ability.ChannelType) {
			continue
		}
		if _, exists := seen[ability.ChannelId]; exists {
			continue
		}
		seen[ability.ChannelId] = struct{}{}
		channelIDs = append(channelIDs, ability.ChannelId)
	}
	if len(channelIDs) == 0 {
		return nil
	}

	configs := make(map[int]*dto.AdvancedCustomConfig, len(channelIDs))
	if common.MemoryCacheEnabled {
		channelSyncLock.RLock()
		defer channelSyncLock.RUnlock()
		for _, channelID := range channelIDs {
			if config := channel2advancedCustomConfig[channelID]; config != nil {
				configs[channelID] = config
			} else if channel := channelsIDM[channelID]; channel != nil {
				if config := channelRelayConfig(channel); config != nil {
					configs[channelID] = config
				}
			}
		}
		return configs
	}

	for _, channelID := range channelIDs {
		channel, err := CacheGetChannel(channelID)
		if err != nil {
			common.SysLog(common.LogText("load advanced custom channel settings error: channel_id=%d, error=%v", channelID, err))
			continue
		}
		if config := channelRelayConfig(channel); config != nil {
			configs[channelID] = config
			continue
		}
		if channel.Type != constant.ChannelTypeAdvancedCustom {
			continue
		}
		if config := channel.GetOtherSettings().AdvancedCustom; config != nil {
			configs[channelID] = config
		}
	}
	return configs
}

func appendPricingEndpoint(endpoints []string, endpoint string) []string {
	if endpoint == "" || common.StringsContains(endpoints, endpoint) {
		return endpoints
	}
	return append(endpoints, endpoint)
}

func updatePricing() {
	//modelRatios := common.GetModelRatios()
	enableAbilities, err := GetAllEnableAbilityWithChannels()
	if err != nil {
		common.SysLog(common.LogText("GetAllEnableAbilityWithChannels error: %v", err))
		return
	}
	// 预加载模型元数据与供应商一次，避免循环查询
	var allMeta []Model
	// APIDUO:plaza-pricing-rule-order:BEGIN
	if err := DB.Order("models.id DESC").Find(&allMeta).Error; err != nil {
		common.SysLog(common.LogText("load pricing metadata error: %v", err))
		return
	}
	// APIDUO:plaza-pricing-rule-order:END
	names := make([]string, 0, len(enableAbilities))
	for _, ability := range enableAbilities {
		names = append(names, ability.Model)
	}
	metaMap := resolveModelMetadata(allMeta, names)
	/* APIDUO:model-lifecycle:BEGIN */
	lifeSnap, ok := buildLifecycleSnapshot(metaMap, time.Now())
	if !ok {
		pricingRebuildBackoffUntil.Store(time.Now().Add(15 * time.Second).UnixNano())
		return
	}
	/* APIDUO:model-lifecycle:END */

	// 预加载供应商
	var vendors []Vendor
	// APIDUO:plaza-pricing-vendors:BEGIN
	if err := DB.Find(&vendors).Error; err != nil {
		common.SysLog(common.LogText("load pricing vendors error: %v", err))
		return
	}
	vendorMap := make(map[int]*Vendor)
	for i := range vendors {
		vendorMap[vendors[i].Id] = &vendors[i]
	}

	// 初始化默认供应商映射
	initDefaultVendorMapping(metaMap, vendorMap, enableAbilities)

	// 构建对前端友好的供应商列表
	vendorsList := make([]PricingVendor, 0, len(vendorMap))
	// APIDUO:plaza-pricing-vendors:END
	for _, v := range vendorMap {
		vendorsList = append(vendorsList, PricingVendor{
			ID:          v.Id,
			Name:        v.Name,
			Description: v.Description,
			Icon:        v.Icon,
		})
	}

	modelGroupsMap := make(map[string]*types.Set[string])
	pluginGeneration := jsplugin.DefaultRegistry.Generation()
	// Models an ordinary channel serves: neither a task plugin channel nor a
	// legacy channel type that one of the model's plugins claims.
	ordinaryChannelModels := make(map[string]bool)

	for _, ability := range enableAbilities {
		groups, ok := modelGroupsMap[ability.Model]
		if !ok {
			groups = types.NewSet[string]()
			modelGroupsMap[ability.Model] = groups
		}
		groups.Add(ability.Group)
		if ability.ChannelType == constant.ChannelTypeTaskPlugin || ordinaryChannelModels[ability.Model] {
			continue
		}
		claimed := slices.ContainsFunc(pluginGeneration.PluginsByModel(ability.Model), func(plugin *jsplugin.LoadedPlugin) bool {
			return slices.Contains(plugin.Meta.ChannelTypes, ability.ChannelType)
		})
		if !claimed {
			ordinaryChannelModels[ability.Model] = true
		}
	}

	//这里使用切片而不是Set，因为一个模型可能支持多个端点类型，并且第一个端点是优先使用端点
	modelSupportEndpointsStr := make(map[string][]string)
	advancedCustomConfigs := loadPricingAdvancedCustomConfigs(enableAbilities)

	// 先根据已有能力填充原生端点
	for _, ability := range enableAbilities {
		endpoints := modelSupportEndpointsStr[ability.Model]
		channelTypes := getPricingEndpointTypesForAbility(ability, advancedCustomConfigs)
		for _, channelType := range channelTypes {
			if !common.StringsContains(endpoints, string(channelType)) {
				endpoints = append(endpoints, string(channelType))
			}
		}
		modelSupportEndpointsStr[ability.Model] = endpoints
	}

	// APIDUO:plaza-pricing-endpoints:BEGIN
	// Custom paths take precedence over defaults. The first model by name owns a shared key.
	supportedEndpointMap := make(map[string]common.EndpointInfo)
	for _, modelName := range slices.Sorted(maps.Keys(metaMap)) {
		raw := strings.TrimSpace(metaMap[modelName].Endpoints)
		if raw == "" {
			continue
		}
		if strings.HasPrefix(raw, "[") {
			// Legacy arrays declare protocols only, so they require a known default path.
			names, err := declaredEndpointNames(raw)
			if err != nil {
				continue
			}
			for _, name := range names {
				if _, ok := common.GetDefaultEndpointInfo(constant.EndpointType(name)); ok {
					modelSupportEndpointsStr[modelName] = appendPricingEndpoint(modelSupportEndpointsStr[modelName], name)
				}
			}
			continue
		}
		custom := customEndpointRoutes(raw)
		for _, key := range slices.Sorted(maps.Keys(custom)) {
			ep := custom[key]
			modelSupportEndpointsStr[modelName] = appendPricingEndpoint(modelSupportEndpointsStr[modelName], key)
			if first, exists := supportedEndpointMap[key]; exists && first != ep {
				common.SysLog(common.LogText("ignoring conflicting endpoint %q for model %q: keeping %s %q, rejected %s %q",
					key, modelName, first.Method, first.Path, ep.Method, ep.Path))
				continue
			}
			supportedEndpointMap[key] = ep
		}
	}

	modelSupportEndpointTypes = make(map[string][]constant.EndpointType)
	for model, endpoints := range modelSupportEndpointsStr {
		supportedEndpoints := make([]constant.EndpointType, 0)
		for _, endpointStr := range endpoints {
			endpointType := constant.EndpointType(endpointStr)
			supportedEndpoints = append(supportedEndpoints, endpointType)
		}
		modelSupportEndpointTypes[model] = supportedEndpoints
	}

	// 仅为未被自定义配置覆盖的端点补齐默认路径。
	for _, endpoints := range modelSupportEndpointTypes {
		for _, et := range endpoints {
			if info, ok := common.GetDefaultEndpointInfo(et); ok {
				if _, exists := supportedEndpointMap[string(et)]; !exists {
					supportedEndpointMap[string(et)] = info
				}
			}
		}
	}

	pricingMap := make([]Pricing, 0, len(modelGroupsMap))
	// APIDUO:plaza-pricing-endpoints:END
	for model, groups := range modelGroupsMap {
		// APIDUO:plaza-pricing-skip-internal:BEGIN
		// "@..." abilities are routing metadata, not sellable models. The
		// catalog drops them too, so the pricing fallback must not revive them.
		if isInternalAbilityName(model) {
			continue
		}
		// APIDUO:plaza-pricing-skip-internal:END
		pricing := Pricing{
			ModelName:              model,
			EnableGroup:            groups.Items(),
			SupportedEndpointTypes: modelSupportEndpointTypes[model],
		}

		// 补充模型元数据（描述、标签、供应商、状态）
		if meta, ok := metaMap[model]; ok {
			// 若模型被禁用(status!=1)，则直接跳过，不返回给前端
			if meta.Status != 1 {
				continue
			}
			pricing.Description = meta.Description
			pricing.Icon = meta.Icon
			pricing.Tags = meta.Tags
			pricing.VendorID = meta.VendorID
		}
		modelPrice, findPrice := ratio_setting.GetModelPrice(model, false)
		if findPrice {
			pricing.ModelPrice = modelPrice
			pricing.QuotaType = 1
		} else {
			// APIDUO:plaza-price-missing-ratio:BEGIN
			modelRatio, ratioFound, _ := ratio_setting.GetModelRatio(model)
			pricing.ModelRatio = modelRatio
			pricing.PriceMissing = !ratioFound
			// APIDUO:plaza-price-missing-ratio:END
			pricing.CompletionRatio = ratio_setting.GetCompletionRatio(model)
			pricing.QuotaType = 0
		}
		if cacheRatio, ok := ratio_setting.GetCacheRatio(model); ok {
			pricing.CacheRatio = &cacheRatio
		}
		if createCacheRatio, ok := ratio_setting.GetCreateCacheRatio(model); ok {
			pricing.CreateCacheRatio = &createCacheRatio
		}
		if imageRatio, ok := ratio_setting.GetImageRatio(model); ok {
			pricing.ImageRatio = &imageRatio
		}
		if ratio_setting.ContainsAudioRatio(model) {
			audioRatio := ratio_setting.GetAudioRatio(model)
			pricing.AudioRatio = &audioRatio
		}
		if ratio_setting.ContainsAudioCompletionRatio(model) {
			audioCompletionRatio := ratio_setting.GetAudioCompletionRatio(model)
			pricing.AudioCompletionRatio = &audioCompletionRatio
		}
		if billingMode := billing_setting.GetBillingMode(model); billingMode == "tiered_expr" {
			if expr, ok := billing_setting.GetBillingExpr(model); ok && strings.TrimSpace(expr) != "" {
				pricing.BillingMode = billingMode
				pricing.BillingExpr = expr
			}
		} else if target, resolved := ResolveTaskModelAlias(pluginGeneration, model); resolved && target.Declared != "" {
			if tailMode := billing_setting.GetBillingMode(target.Declared); tailMode == "tiered_expr" {
				if expr, ok := billing_setting.GetBillingExpr(target.Declared); ok && strings.TrimSpace(expr) != "" {
					pricing.BillingMode = tailMode
					pricing.BillingExpr = expr
				}
			}
		}
		usageModel := model
		plugin, ok := pluginGeneration.GetByModel(model)
		if !ok {
			if target, resolved := ResolveTaskModelAlias(pluginGeneration, model); resolved {
				plugin, ok = pluginGeneration.Get(target.PluginKey)
				usageModel = target.Declared
			}
		}
		if ok && plugin != nil {
			usageSchema, usageExamples := plugin.Meta.UsageForModel(usageModel)
			pricing.BillingUsageSchema = jsplugin.CloneUsageSchema(usageSchema)
			pricing.BillingUsageExamples = jsplugin.CloneUsageExamples(usageExamples)
		}
		// APIDUO:task-usage-facts:BEGIN
		// A type 8001 channel prices its tasks from the built-in usage facts and
		// has no plugin to declare them. Without the table, every consumer of
		// /api/pricing can only print the raw expression.
		if len(pricing.BillingUsageSchema) == 0 &&
			pricing.BillingMode == billing_setting.BillingModeTieredExpr &&
			len(billingexpr.UsedUsageKeys(pricing.BillingExpr)) > 0 {
			pricing.BillingUsageSchema = billing_setting.AdvancedAsyncUsageSchema()
		}
		if pricing.BillingMode == billing_setting.BillingModeTieredExpr {
			examples, previews := taskUsageBaselineExamples(pricing.BillingExpr, pricing.BillingUsageSchema)
			if len(pricing.BillingUsageExamples) == 0 && len(examples) > 0 {
				pricing.BillingUsageExamples = examples
			}
			pricing.TaskPricePreview = previews
		}
		// APIDUO:task-usage-facts:END
		providers := pluginGeneration.PluginsByModel(model)
		hasProviderOverride, relayed := false, false
		for _, provider := range providers {
			if _, configured := billing_setting.GetPluginBillingExpr(provider.Meta.Key, model); configured {
				hasProviderOverride = true
			}
			relayed = relayed || provider.Meta.RelaysModel(model)
		}
		// The model-level price may be only a chat price: a provider also
		// relays the model, or the expression reads chat request quantities.
		// List the providers so those whose tasks it cannot price show as
		// unconfigured.
		tieredModel := pricing.BillingMode == billing_setting.BillingModeTieredExpr
		if hasProviderOverride || relayed || tieredModel && (len(providers) >= 2 || billingexpr.UsesChatQuantities(pricing.BillingExpr)) {
			_, defaultPrice := ratio_setting.GetDefaultModelPriceMap()[model]
			perCall := pricing.QuotaType == 1 || defaultPrice
			for _, provider := range providers {
				schema, examples := provider.Meta.UsageForModel(model)
				if schema == nil {
					schema = map[string]jsplugin.UsageFieldSchema{}
				}
				expression, overridden, hasExpression := billing_setting.ResolveTaskBillingExpr(provider.Meta.Key, model, "")
				relaysModel := provider.Meta.RelaysModel(model)
				mode := billing_setting.BillingModeRatio
				// Inherited ratio pricing prices the provider's tasks per call
				// only; with just a token ratio its tasks have no price.
				if hasExpression || billing_setting.GetBillingMode(model) == billing_setting.BillingModeTieredExpr || relaysModel && !perCall {
					mode = billing_setting.BillingModeTieredExpr
				}
				if mode == billing_setting.BillingModeTieredExpr && (!billing_setting.TaskExprCompatible(expression, schema) || !billing_setting.TaskPriceExpr(expression, overridden, relaysModel)) {
					expression = ""
				}
				pricing.BillingPluginVariants = append(pricing.BillingPluginVariants, PricingPluginVariant{
					PluginKey: provider.Meta.Key, PluginName: provider.Meta.Name, Icon: provider.Meta.Icon,
					BillingExpr: expression, BillingMode: mode,
					BillingUsageSchema: jsplugin.CloneUsageSchema(schema), BillingUsageExamples: jsplugin.CloneUsageExamples(examples),
				})
			}
			// An expression reading u() prices tasks only; ordinary requests
			// reject it.
			pricing.OrdinaryPricing = (relayed || ordinaryChannelModels[model]) && !(tieredModel && billingexpr.UsedVars(pricing.BillingExpr)["u"])
		}
		// APIDUO:plaza-price-missing-resolved:BEGIN
		// An expression-only model (or one priced by a provider override) has a
		// real price even though no legacy ratio entry exists. Clearing the flag
		// here keeps "missing" reserved for models with no price source at all.
		if pricing.PriceMissing {
			if pricing.BillingMode == billing_setting.BillingModeTieredExpr && strings.TrimSpace(pricing.BillingExpr) != "" {
				pricing.PriceMissing = false
			} else {
				for _, variant := range pricing.BillingPluginVariants {
					if strings.TrimSpace(variant.BillingExpr) != "" {
						pricing.PriceMissing = false
						break
					}
				}
			}
		}
		// APIDUO:plaza-price-missing-resolved:END
		pricingMap = append(pricingMap, pricing)
	}

	// 防止大更新后数据不通用
	if len(pricingMap) > 0 {
		pricingMap[0].PricingVersion = "5a90f2b86c08bd983a9a2e6d66c255f4eaef9c4bc934386d2b6ae84ef0ff1f1f"
	}

	// 刷新缓存映射，供高并发快速查询
	modelEnableGroupsLock.Lock()
	modelEnableGroups = make(map[string][]string)
	modelQuotaTypeMap = make(map[string]int)
	for _, p := range pricingMap {
		modelEnableGroups[p.ModelName] = p.EnableGroup
		modelQuotaTypeMap[p.ModelName] = p.QuotaType
	}
	modelEnableGroupsLock.Unlock()

	// APIDUO:plaza-pricing-publish:BEGIN
	for i := range pricingMap {
		if meta, ok := metaMap[pricingMap[i].ModelName]; ok {
			pricingMap[i].SortOrder = meta.SortOrder
			pricingMap[i].ListedAt = meta.CreatedTime
			pricingMap[i].AliasOf = meta.AliasOf
		}
	}
	contracts := buildContractEvidence(enableAbilities, advancedCustomConfigs)
	attachModelContracts(pricingMap, metaMap, contracts)
	pricingCache.Store(&pricingSnapshot{lifecycle: lifeSnap, entries: pricingMap, contracts: contracts, vendors: vendorsList, endpoints: supportedEndpointMap, builtAt: time.Now()})
	pricingRebuildBackoffUntil.Store(0)
}

// GetSupportedEndpointMap 返回全局端点到路径的映射
func GetSupportedEndpointMap() map[string]common.EndpointInfo {
	return currentPricing().endpoints
}

// APIDUO:plaza-pricing-publish:END
