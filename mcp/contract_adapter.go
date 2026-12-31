package mcp

import (
	"fmt"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
)

// operationToKind is the single operation -> MCP kind mapping (铁律 §4.4 A.2).
func operationToKind(operation string) string {
	switch operation {
	case "images.generate":
		return "image"
	case "video.ark.create":
		return "video"
	case "audio.speech":
		return "audio"
	case "tools.search":
		return "search"
	case "tools.fetch":
		return "fetch"
	}
	return ""
}

// kindOperations lists contract operations that can back an MCP kind in priority order.
func kindOperations(kind string) []string {
	switch kind {
	case "image":
		return []string{"images.generate"}
	case "video":
		return []string{"video.ark.create"}
	case "audio":
		return []string{"audio.speech"}
	case "search":
		return []string{"tools.search"}
	case "fetch":
		return []string{"tools.fetch"}
	}
	return nil
}

// findPricingSummary finds the model's pricing entry and a matching operation contract.
func findPricingSummary(modelID, kind string) (summary modelregistry.ContractSummary, found bool, cost string, modelDesc string) {
	rows := model.GetPricing()
	for i := range rows {
		if rows[i].ModelName != modelID {
			continue
		}
		modelDesc = rows[i].Description
		cost = humanPriceSummary(&rows[i])
		allowedOps := kindOperations(kind)
		var first *modelregistry.ContractSummary
		for j := range rows[i].OperationContracts {
			c := &rows[i].OperationContracts[j]
			if slices.Contains(allowedOps, c.Operation) {
				if first == nil {
					first = c
				}
				// Prefer facts-verified or explicitly configured contract.
				if c.Verified || c.Source == "contract" {
					return *c, true, cost, modelDesc
				}
			}
		}
		if first != nil {
			return *first, true, cost, modelDesc
		}
	}
	return modelregistry.ContractSummary{}, false, "", ""
}

func humanPriceSummary(row *model.Pricing) string {
	if row == nil {
		return ""
	}
	// Tiered expressions are evaluated by the gateway ahead of ModelPrice:
	// reporting a stale fixed per-call price here makes MCP disagree with the
	// actual deduction (and with the plaza dynamic-price card).
	if row.BillingMode == "tiered_expr" && strings.TrimSpace(row.BillingExpr) != "" {
		for _, pv := range row.TaskPricePreview {
			if pv.Cost > 0 {
				return fmt.Sprintf("按量阶梯计费（参考样例约 $%.4f）", pv.Cost)
			}
		}
		return "按 token/用量阶梯计费（非固定单价）"
	}
	if row.QuotaType == 1 {
		return fmt.Sprintf("$%.4f/次", row.ModelPrice)
	}
	if row.PriceMissing {
		return "按量计费（价格待配置）"
	}
	if row.ModelRatio > 0 {
		return fmt.Sprintf("输入 $%.2f/1M tokens", row.ModelRatio*2)
	}
	return ""
}

// mergeTemplateContractWithProfileParams handles a contract that was inferred
// from routes (Source == "template") rather than explicitly saved by an operator.
// Inferred contracts only describe standard template parameters, so replacing
// the governance profile wholesale silently drops model-specific extensions
// (watermark, resolution, aspect_ratio, ...) and can loosen the profile's tighter
// caps (e.g. n.max 4 -> template 128).
//
// Rules (iron laws #1/#2: single schema, monotonic narrowing only):
//   - Explicit operator contracts (Source == "contract") remain exclusive:
//     the operator's saved contract is the sole parameter source.
//   - For template contracts: keep all template contract params, AND keep any
//     extra profile params the template contract does not mention.
//   - For params present in both: narrow numeric max / max_items / max_chars
//     with min() (never loosen the template or profile), intersect enums, and
//     never widen n above what the profile declared when the profile is tighter.
func mergeTemplateContractWithProfileParams(eff *modelregistry.Effective, profileParams map[string]ParamSpec, profileRefCap *int) {
	if eff == nil {
		return
	}
	for name, ps := range profileParams {
		if name == "model" || name == "prompt" || name == "response_format" {
			continue
		}
		cur, exists := eff.Params[name]
		if !exists {
			ep := effectiveParamFromProfileSpec(name, ps)
			if ep.Type == "" {
				ep.Type = inferLegacyParamType(name, ps)
			}
			if ep.Semantic == "" && name == "watermark" {
				ep.Semantic = ""
			}
			// Never import profile n defaults above async single-image limit.
			if name == "n" && eff.Async {
				one := 1.0
				ep.Max = &one
			}
			if ep.Source == "" {
				ep.Source = "mcp_profile"
			}
			eff.Params[name] = ep
			if ep.Required {
				eff.Required = appendUnique(eff.Required, name)
			}
			continue
		}
		// Tighten shared numeric caps with profile values when tighter.
		if ps.Max != nil {
			cur.Max = minFloatPtr(cur.Max, *ps.Max)
		}
		if ps.Min != nil {
			cur.Min = maxFloatPtr(cur.Min, *ps.Min)
		}
		if ps.MaxItems != nil {
			cur.MaxItems = minIntPtr(cur.MaxItems, *ps.MaxItems)
		}
		if ps.MaxChars != nil {
			cur.MaxChars = minIntPtr(cur.MaxChars, *ps.MaxChars)
		}
		if name == "n" && eff.Async {
			one := 1.0
			cur.Max = &one
		}
		eff.Params[name] = cur
	}
	if profileRefCap != nil && *profileRefCap > 0 {
		if img, ok := eff.Params["image"]; ok {
			img.MaxItems = minIntPtr(img.MaxItems, *profileRefCap)
			eff.Params["image"] = img
		}
	}
}

func effectiveParamFromProfileSpec(name string, ps ParamSpec) modelregistry.EffectiveParam {
	typ := ps.Type
	if typ == "" {
		typ = inferLegacyParamType(name, ps)
	}
	// ValidateParams requires concrete scalar types for extension params.
	if typ == "" {
		typ = "string"
	}
	return modelregistry.EffectiveParam{
		Type: typ, ItemType: ps.ItemType, Enum: ps.Enum, Min: ps.Min, Max: ps.Max,
		MinChars: ps.MinChars, MaxChars: ps.MaxChars, MinItems: ps.MinItems, MaxItems: ps.MaxItems,
		// Never auto-apply legacy profile defaults to undeclared extension params:
		// e.g. profile resolution.default="1.5k" would inject an unexpected
		// parameter into requests that omitted it. Explicit operator contracts
		// declare defaults in contract delta and are not affected here.
		Default: nil, Note: ps.Note, Semantic: ps.Semantic, Required: false,
		Source: "mcp_profile",
	}
}

func minIntPtr(cur *int, limit int) *int {
	if cur == nil || limit < *cur {
		v := limit
		return &v
	}
	return cur
}

func minFloatPtr(cur *float64, limit float64) *float64 {
	if cur == nil || limit < *cur {
		v := limit
		return &v
	}
	return cur
}

func maxFloatPtr(cur *float64, limit float64) *float64 {
	if cur == nil || limit > *cur {
		v := limit
		return &v
	}
	return cur
}

func appendUnique(list []string, item string) []string {
	if slices.Contains(list, item) {
		return list
	}
	return append(list, item)
}

func specsFromMCPMap(raw map[string]any) map[string]ParamSpec {
	out := map[string]ParamSpec{}
	for name, v := range raw {
		b, err := commonMarshal(v)
		if err != nil {
			continue
		}
		var ps ParamSpec
		if err := common.Unmarshal(b, &ps); err == nil {
			out[name] = ps
		}
	}
	return out
}

func commonMarshal(v any) ([]byte, error) { return common.Marshal(v) }

// applyContractToView overlays contract projections onto a governance view.
// Invariants (single source of truth after merge):
//  1. v.Params (card "parameters") and v.ContractSummary.Params are derived from the SAME effective params;
//  2. Governance caps (MaxPromptChars / MaxRefImages) NEVER loosen contract caps — effective cap is min(contract, governance);
//  3. Every contract EffectiveParam field (EnumOpen, Pattern, MinPixels, MaxPixels, UIControl, Source, Example...) is preserved.
func applyContractToView(v *modelView, summary modelregistry.ContractSummary, cost, modelDesc string) {
	// Snapshot original governance profile params/caps before overlay so template
	// contracts do not erase model-specific profile extensions.
	origProfileParams := v.Params
	origProfileRefCap := v.MaxRefImages

	v.HasContract = true
	v.ContractOp = summary.Operation
	v.ContractPath = summary.Path
	v.ContractMethod = summary.Method
	v.ContractModelSelector = summary.ModelSelector
	v.Kind = operationToKind(summary.Operation)
	if v.Kind == "" {
		v.Kind = "image"
	}
	v.Async = summary.Async
	if summary.Method == "GET" {
		v.Async = false
	}

	effParams := make(map[string]modelregistry.EffectiveParam, len(summary.Params))
	for name, ep := range summary.Params {
		effParams[name] = ep
	}
	if summary.Source != "contract" {
		tmp := modelregistry.Effective{Operation: summary.Operation, Async: summary.Async, Params: effParams}
		mergeTemplateContractWithProfileParams(&tmp, origProfileParams, origProfileRefCap)
		effParams = tmp.Params
	}
	v.SemanticParams = map[string]string{}
	for name, ep := range effParams {
		if ep.Semantic != "" {
			v.SemanticParams[ep.Semantic] = name
		}
	}

	// Governance prompt cap tightens max_chars on the semantic prompt param.
	if v.MaxPromptChars != nil && *v.MaxPromptChars > 0 {
		key := "prompt"
		if k, ok := v.SemanticParams["prompt"]; ok && k != "" {
			key = k
		}
		if ep, found := effParams[key]; found {
			if ep.MaxChars == nil || *ep.MaxChars > *v.MaxPromptChars {
				capVal := *v.MaxPromptChars
				ep.MaxChars = &capVal
				effParams[key] = ep
			}
		}
	}

	// Governance ref image cap tightens max_items. A model whose contract omits reference image
	// params does not support them: effective cap is 0 (never keep a stale governance cap implying support).
	refKey := ""
	if k, ok := v.SemanticParams["ref_images"]; ok && k != "" {
		refKey = k
	} else if _, ok := effParams["image"]; ok {
		refKey = "image"
	}
	contractRefCap := (*int)(nil)
	if refKey == "" {
		zero := 0
		contractRefCap = &zero
	} else if ep, ok := effParams[refKey]; ok && ep.MaxItems != nil {
		m := *ep.MaxItems
		contractRefCap = &m
	}
	v.MaxRefImages = minOptionalNonNegative(contractRefCap, v.MaxRefImages)
	if v.MaxRefImages != nil && refKey != "" {
		if ep, found := effParams[refKey]; found {
			if ep.MaxItems == nil || *ep.MaxItems > *v.MaxRefImages {
				m := *v.MaxRefImages
				ep.MaxItems = &m
				effParams[refKey] = ep
			}
		}
	}
	if key, ok := v.SemanticParams["prompt"]; ok {
		if ep, found := effParams[key]; found && ep.MaxChars != nil {
			v.MaxPromptChars = minPositiveIntPtr(ep.MaxChars, v.MaxPromptChars)
		}
	}

	v.Params = make(map[string]ParamSpec, len(effParams))
	mergedSummary := summary
	mergedSummary.Params = effParams
	for name, ep := range effParams {
		v.Params[name] = specFromEffectiveParam(ep)
	}
	v.ContractSummary = &mergedSummary

	if v.SummaryOverride == "" {
		v.Summary = modelDesc
	} else {
		v.Summary = v.SummaryOverride
	}
	// Explicit tiered-expression pricing always wins over stale hand-filled
	// per-call Cost strings (e.g. a leftover "$0.02/次" on a token-tiered model).
	isTieredExpr := cost != "" && strings.Contains(cost, "计费（") || strings.Contains(cost, "按量阶梯计费") || strings.Contains(cost, "按 token/用量阶梯计费")
	if v.CostOverride == "" || isTieredExpr {
		if cost != "" {
			v.Cost = cost
		}
	} else {
		v.Cost = v.CostOverride
	}
}

func specFromEffectiveParam(ep modelregistry.EffectiveParam) ParamSpec {
	ps := ParamSpec{
		Type: ep.Type, ItemType: ep.ItemType, Enum: ep.Enum, Min: ep.Min, Max: ep.Max,
		MinChars: ep.MinChars, MaxChars: ep.MaxChars, MinItems: ep.MinItems, MaxItems: ep.MaxItems,
		Default: ep.Default, Note: ep.Note, Pattern: ep.Pattern, ValueFormat: ep.ValueFormat,
		Semantic: ep.Semantic, Required: ep.Required, UIControl: ep.UIControl, Example: ep.Example,
		EnumOpen: ep.EnumOpen, MinPixels: ep.MinPixels, MaxPixels: ep.MaxPixels,
		MaxAspectRatio: ep.MaxAspectRatio, MinSidePixels: ep.MinSidePixels, MaxSidePixels: ep.MaxSidePixels,
	}
	if len(ep.EnumLabels) > 0 {
		ps.EnumLabels = make(map[string]map[string]string, len(ep.EnumLabels))
		for k, v := range ep.EnumLabels {
			ps.EnumLabels[k] = map[string]string(v)
		}
	}
	if len(ep.Properties) > 0 {
		ps.Properties = make(map[string]ParamSpec, len(ep.Properties))
		for k, sub := range ep.Properties {
			ps.Properties[k] = specFromEffectiveParam(sub)
		}
	}
	return ps
}

// effectiveParamsForView rebuilds modelregistry.Effective for ValidateParams from the
// stored ContractSummary when available, else converts ParamSpec into EffectiveParam.
func effectiveParamsForView(v modelView) modelregistry.Effective {
	if v.ContractSummary != nil {
		eff := modelregistry.Effective{
			Operation: v.ContractSummary.Operation, ModelSelector: v.ContractSummary.ModelSelector,
			Required: slices.Clone(v.ContractSummary.Required), Params: v.ContractSummary.Params,
		}
		// If MCP MaxPromptChars is smaller than contract MaxChars, tighten for MCP global cap safety.
		return eff
	}
	params := map[string]modelregistry.EffectiveParam{}
	var required []string
	semantics := map[string]string{
		"size": "size", "quality": "quality", "n": "n", "resolution": "resolution", "aspect_ratio": "aspect_ratio",
	}
	for name, ps := range v.Params {
		ep := modelregistry.EffectiveParam{
			Type: ps.Type, ItemType: ps.ItemType, Enum: ps.Enum, Min: ps.Min, Max: ps.Max,
			MinChars: ps.MinChars, MaxChars: ps.MaxChars, MinItems: ps.MinItems, MaxItems: ps.MaxItems,
			Default: ps.Default, Note: ps.Note, Pattern: ps.Pattern, ValueFormat: ps.ValueFormat,
			Semantic: ps.Semantic, Required: ps.Required, Source: "override",
			EnumOpen: ps.EnumOpen, MinPixels: ps.MinPixels, MaxPixels: ps.MaxPixels, UIControl: ps.UIControl, Example: ps.Example,
		}
		if ep.Type == "" {
			ep.Type = inferLegacyParamType(name, ps)
		}
		if ep.Semantic == "" {
			ep.Semantic = semantics[name]
		}
		params[name] = ep
		if ep.Required {
			required = append(required, name)
		}
	}
	ms := "body"
	return modelregistry.Effective{Operation: v.ContractOp, ModelSelector: ms, Required: required, Params: params}
}

func inferLegacyParamType(name string, ps ParamSpec) string {
	switch name {
	case "duration", "n", "count", "seed", "steps", "top_n":
		return "integer"
	case "watermark", "audio", "generate_audio", "stream", "return_documents":
		return "boolean"
	}
	if ps.MaxItems != nil || ps.MinItems != nil {
		return "array"
	}
	if len(ps.Enum) > 0 {
		if _, ok := ps.Enum[0].(float64); ok {
			return "number"
		}
	}
	return ""
}

func mapsCopyStringKeys(in map[string]any, keys []string) map[string]any {
	out := map[string]any{}
	for _, k := range keys {
		if v, ok := in[k]; ok {
			out[k] = v
		}
	}
	return out
}

func minOptionalNonNegative(a, b *int) *int {
	if a == nil {
		return b
	}
	if b == nil {
		return a
	}
	if *a <= *b {
		v := *a
		return &v
	}
	v := *b
	return &v
}

func minPositiveIntPtr(a, b *int) *int {
	if a == nil || *a <= 0 {
		return b
	}
	if b == nil || *b <= 0 {
		v := *a
		return &v
	}
	if *a <= *b {
		v := *a
		return &v
	}
	v := *b
	return &v
}
