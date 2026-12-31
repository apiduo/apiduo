package model

import (
	"crypto/sha256"
	"encoding/hex"
	"slices"
	"sort"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
)

const UnifiedCatalogSchemaVersion = modelregistry.SchemaVersion

// UnifiedCatalogItem is the merged master + pricing + contract projection for one model.
// All fields are deep copies: shared pricing snapshots are never mutated.
type UnifiedCatalogItem struct {
	ModelName              string                          `json:"model_name"`
	Description            string                          `json:"description,omitempty"`
	VendorID               int                             `json:"vendor_id,omitempty"`
	Vendor                 string                          `json:"vendor,omitempty"`
	VendorIcon             string                          `json:"vendor_icon,omitempty"`
	Icon                   string                          `json:"icon,omitempty"`
	Kind                   string                          `json:"kind"`
	Tags                   []string                        `json:"tags,omitempty"`
	InputModalities        []string                        `json:"input_modalities,omitempty"`
	OutputModalities       []string                        `json:"output_modalities,omitempty"`
	Lifecycle              *ModelLifecycleView             `json:"lifecycle,omitempty"`
	EnableGroups           []string                        `json:"enable_groups,omitempty"`
	SupportedEndpointTypes []constant.EndpointType         `json:"supported_endpoint_types,omitempty"`
	Pricing                UnifiedPricingView              `json:"pricing"`
	Operations             []modelregistry.ContractSummary `json:"operations"`
}

type UnifiedPricingView struct {
	QuotaType            int                                  `json:"quota_type"`
	ModelPrice           float64                              `json:"model_price,omitempty"`
	ModelRatio           float64                              `json:"model_ratio,omitempty"`
	CompletionRatio      float64                              `json:"completion_ratio,omitempty"`
	PriceMissing         bool                                 `json:"price_missing,omitempty"`
	BillingMode          string                               `json:"billing_mode,omitempty"`
	BillingExpr          string                               `json:"billing_expr,omitempty"`
	BillingUsageSchema   map[string]jsplugin.UsageFieldSchema `json:"billing_usage_schema,omitempty"`
	BillingUsageExamples []jsplugin.UsageExample              `json:"billing_usage_examples,omitempty"`
	TaskPricePreview     []TaskPricePreview                   `json:"task_price_preview,omitempty"`
	TaskUsageBilling     bool                                 `json:"task_usage_billing,omitempty"`
	Price                *ModelPriceView                      `json:"price,omitempty"`
}

// UnifiedOperationSummary is the lightweight operations summary for ?fields=summary.
type UnifiedOperationSummary struct {
	Operation    string `json:"operation"`
	Method       string `json:"method"`
	Path         string `json:"path"`
	Async        bool   `json:"async"`
	Verified     bool   `json:"verified"`
	Source       string `json:"source"`
	Evidence     string `json:"evidence,omitempty"`
	EndpointType string `json:"endpoint_type,omitempty"`
}

type UnifiedCatalogSummaryItem struct {
	ModelName   string                    `json:"model_name"`
	Vendor      string                    `json:"vendor,omitempty"`
	Icon        string                    `json:"icon,omitempty"`
	Kind        string                    `json:"kind"`
	Tags        []string                  `json:"tags,omitempty"`
	Description string                    `json:"description,omitempty"`
	Lifecycle   *ModelLifecycleView       `json:"lifecycle,omitempty"`
	Pricing     UnifiedPricingView        `json:"pricing"`
	Operations  []UnifiedOperationSummary `json:"operations"`
}

// BuildUnifiedModelCatalog merges GetPricing and GetModelCatalog (or precomputed
// metadata) without mutating shared slices.
func BuildUnifiedModelCatalog(usableGroups map[string]string) []UnifiedCatalogItem {
	pricingRows := GetPricing()
	// Prefetch all model metadata rows and saved contracts in at most 3 SQL queries
	// (never N+1 per model when a Bearer sk- viewer triggers group-specific recomputation).
	var metaModels []Model
	if DB != nil {
		DB.Select("id", "model_name", "endpoints", "kind", "capabilities", "input_modalities", "output_modalities",
			"context_length", "max_output_tokens", "status", "name_rule", "alias_of").Where("model_name IN ?", pricingModelNames(pricingRows)).Find(&metaModels)
	}
	modelByName := make(map[string]*Model, len(metaModels))
	modelIdToName := make(map[int]string, len(metaModels))
	for i := range metaModels {
		m := &metaModels[i]
		modelByName[m.ModelName] = m
		modelIdToName[m.Id] = m.ModelName
	}
	contractsByModelId := make(map[int]*ModelContract)
	contractByModelName := make(map[string]*ModelContract)
	if DB != nil {
		if rows, err := ListModelContracts(); err == nil {
			for i := range rows {
				r := &rows[i]
				contractsByModelId[r.ModelId] = r
				if r.ModelName != "" {
					contractByModelName[r.ModelName] = r
				} else if name, ok := modelIdToName[r.ModelId]; ok {
					contractByModelName[name] = r
				}
			}
		}
	}
	catalogRows, _ := GetModelCatalog()
	metaByName := make(map[string]ModelCatalogEntry, len(catalogRows))
	for _, c := range catalogRows {
		metaByName[c.ModelName] = c
	}
	vendors := GetVendors()
	vendorNameByID := make(map[int]string, len(vendors))
	vendorIconByID := make(map[int]string, len(vendors))
	for _, v := range vendors {
		vendorNameByID[v.ID] = v.Name
		vendorIconByID[v.ID] = v.Icon
	}

	now := time.Now()
	visiblePricing := make([]*Pricing, 0, len(pricingRows))
	visibleNames := make([]string, 0, len(pricingRows))
	for i := range pricingRows {
		p := &pricingRows[i]
		if isInternalAbilityName(p.ModelName) || IsModelHiddenFromPlaza(p.ModelName, now) {
			continue
		}
		groups := filterGroupsForViewer(p.EnableGroup, usableGroups)
		if len(groups) == 0 && usableGroups != nil {
			continue
		}
		visiblePricing = append(visiblePricing, p)
		visibleNames = append(visibleNames, p.ModelName)
	}
	viewerGroups := make([]string, 0, len(usableGroups))
	for g := range usableGroups {
		viewerGroups = append(viewerGroups, g)
	}
	slices.Sort(viewerGroups)
	publicViews := PublicLifecycleViews(now, viewerGroups, visibleNames)

	out := make([]UnifiedCatalogItem, 0, len(visiblePricing))
	for _, p := range visiblePricing {
		groups := filterGroupsForViewer(p.EnableGroup, usableGroups)
		meta := metaByName[p.ModelName]
		vendorName := vendorNameByID[p.VendorID]
		if meta.VendorName != "" {
			vendorName = meta.VendorName
		}
		icon := p.Icon
		vendorIcon := vendorIconByID[p.VendorID]
		if icon == "" {
			icon = pluginOrVendorIconForModel(p.ModelName, vendorIcon)
		}
		kind := meta.Kind
		if kind == "" {
			kind = "model"
		}
		tags := splitCSV(p.Tags)
		if len(tags) == 0 {
			tags = splitCSV(meta.Tags)
		}
		inputMods := meta.InputModalities
		outputMods := meta.OutputModalities

		operations := deepCopySummaries(p.OperationContracts)
		if usableGroups != nil {
			operations = recomputeContractsForGroupsWithPrefetched(p.ModelName, groups, p.SupportedEndpointTypes, modelByName, contractsByModelId, contractByModelName)
		}

		taskUsageBilling := false
		for _, c := range operations {
			if c.TaskUsageBilling {
				taskUsageBilling = true
				break
			}
		}
		life := p.Lifecycle
		pubView, hasPubView := publicViews[p.ModelName]
		if hasPubView {
			life = pubView.Lifecycle
		} else if life == nil {
			life = meta.Lifecycle
		}
		var priceView *ModelPriceView
		if hasPubView {
			priceView = pubView.Price
		}
		pv := UnifiedPricingView{
			QuotaType: p.QuotaType, ModelPrice: p.ModelPrice, ModelRatio: p.ModelRatio,
			CompletionRatio: p.CompletionRatio, PriceMissing: p.PriceMissing,
			BillingMode: p.BillingMode, BillingExpr: p.BillingExpr,
			BillingUsageSchema:   cloneUsageSchemaMap(p.BillingUsageSchema),
			BillingUsageExamples: cloneUsageExamples(p.BillingUsageExamples),
			TaskPricePreview:     clonePricePreviews(p.TaskPricePreview),
			TaskUsageBilling:     taskUsageBilling,
			Price:                priceView,
		}
		desc := p.Description
		if desc == "" {
			desc = meta.Description
		}
		item := UnifiedCatalogItem{
			ModelName: p.ModelName, Description: desc, VendorID: p.VendorID, Vendor: vendorName, VendorIcon: vendorIcon,
			Icon: icon, Kind: kind, Tags: tags, InputModalities: inputMods, OutputModalities: outputMods,
			Lifecycle: life, EnableGroups: groups,
			SupportedEndpointTypes: append([]constant.EndpointType(nil), p.SupportedEndpointTypes...),
			Pricing:                pv, Operations: operations,
		}
		out = append(out, item)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].ModelName < out[j].ModelName })
	return out
}

func pricingModelNames(rows []Pricing) []string {
	names := make([]string, 0, len(rows))
	seen := make(map[string]struct{}, len(rows))
	for i := range rows {
		if _, ok := seen[rows[i].ModelName]; !ok {
			seen[rows[i].ModelName] = struct{}{}
			names = append(names, rows[i].ModelName)
		}
	}
	return names
}

func recomputeContractsForGroupsWithPrefetched(modelName string, groups []string, supportedTypes []constant.EndpointType,
	modelByName map[string]*Model, byModelId map[int]*ModelContract, byModelName map[string]*ModelContract) []modelregistry.ContractSummary {
	m := modelByName[modelName]
	if m == nil || m.NameRule != NameRuleExact {
		// Models without a concrete metadata row (or non-exact name_rule like regex patterns) derive from ability endpoint types only;
		// non-exact regex models must NEVER bind another concrete model's contract blindly.
		m = &Model{ModelName: modelName, Status: 1, NameRule: NameRuleExact}
	}
	var row *ModelContract
	if m.Id != 0 {
		row = byModelId[m.Id]
	}
	if row == nil && m.AliasOf != "" {
		row = byModelName[m.AliasOf]
	}
	evidence := ContractEvidenceFor(modelName)
	evidence.allowedGroups = groups
	if len(evidence.SupportedTypes) == 0 && len(supportedTypes) > 0 {
		evidence.SupportedTypes = supportedTypes
	}
	view := m.contractView(evidence, row, "")
	if view.Operations == nil {
		return []modelregistry.ContractSummary{}
	}
	return view.Operations
}

func pluginOrVendorIconForModel(modelName, vendorIcon string) string {
	g := jsplugin.DefaultRegistry.Generation()
	if g != nil {
		if p, ok := g.GetByModel(modelName); ok && p.Meta.Icon != "" {
			return p.Meta.Icon
		}
		if target, ok := ResolveTaskModelAlias(g, modelName); ok && target.PluginKey != "" {
			if p, found := g.Get(target.PluginKey); found && p.Meta.Icon != "" {
				return p.Meta.Icon
			}
		}
	}
	return vendorIcon
}

func filterGroupsForViewer(groups []string, usable map[string]string) []string {
	if usable == nil {
		return append([]string(nil), groups...)
	}
	if len(usable) == 0 {
		return []string{}
	}
	out := make([]string, 0, len(groups))
	for _, g := range groups {
		if _, ok := usable[g]; ok || g == "all" {
			out = append(out, g)
		}
	}
	sort.Strings(out)
	return out
}

func deepCopySummaries(in []modelregistry.ContractSummary) []modelregistry.ContractSummary {
	if in == nil {
		return []modelregistry.ContractSummary{}
	}
	raw, err := common.Marshal(in)
	if err != nil {
		return []modelregistry.ContractSummary{}
	}
	var out []modelregistry.ContractSummary
	if err := common.Unmarshal(raw, &out); err != nil {
		return []modelregistry.ContractSummary{}
	}
	if out == nil {
		out = []modelregistry.ContractSummary{}
	}
	return out
}

func cloneUsageSchemaMap(in map[string]jsplugin.UsageFieldSchema) map[string]jsplugin.UsageFieldSchema {
	if in == nil {
		return nil
	}
	return jsplugin.CloneUsageSchema(in)
}

func cloneUsageExamples(in []jsplugin.UsageExample) []jsplugin.UsageExample {
	if in == nil {
		return nil
	}
	return jsplugin.CloneUsageExamples(in)
}

func clonePricePreviews(in []TaskPricePreview) []TaskPricePreview {
	if in == nil {
		return nil
	}
	out := make([]TaskPricePreview, len(in))
	copy(out, in)
	return out
}

// CatalogRevision computes a stable 16-hex-char SHA-256 digest of the serialized
// catalog items (and optional viewer dimension).
func CatalogRevision(items any, viewerKey string) string {
	raw, _ := common.Marshal(items)
	h := sha256.New()
	h.Write([]byte(viewerKey))
	h.Write([]byte{0})
	h.Write(raw)
	return hex.EncodeToString(h.Sum(nil))[:16]
}

// ToSummaryItems projects full catalog items to lightweight summary cards.
func ToSummaryItems(items []UnifiedCatalogItem) []UnifiedCatalogSummaryItem {
	out := make([]UnifiedCatalogSummaryItem, 0, len(items))
	for _, it := range items {
		ops := make([]UnifiedOperationSummary, 0, len(it.Operations))
		for _, c := range it.Operations {
			ops = append(ops, UnifiedOperationSummary{
				Operation: c.Operation, Method: c.Method, Path: c.Path,
				Async: c.Async, Verified: c.Verified, Source: c.Source, Evidence: c.Evidence, EndpointType: c.EndpointType,
			})
		}
		pv := it.Pricing
		// Keep summary payload compact: drop expression body, keep schema & preview.
		pv.BillingExpr = ""
		out = append(out, UnifiedCatalogSummaryItem{
			ModelName: it.ModelName, Vendor: it.Vendor, Icon: it.Icon, Kind: it.Kind, Tags: it.Tags,
			Description: it.Description, Lifecycle: it.Lifecycle, Pricing: pv, Operations: ops,
		})
	}
	return out
}
