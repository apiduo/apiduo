package model

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strconv"
	"time"

	"gorm.io/gorm"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/pkg/modelregistry"
)

// MCPMetadataProfileReader reads mcp_model_profiles without importing mcp (avoids a package cycle).
type MCPMetadataProfileReader func(modelIDs []string) (map[string]MCPProfileSnapshot, error)

type MCPProfileSnapshot struct {
	Enabled        bool   `json:"enabled"`
	Async          bool   `json:"async"`
	Kind           string `json:"kind"`
	MaxRefImages   *int   `json:"max_ref_images,omitempty"`
	MaxPromptChars *int   `json:"max_prompt_chars,omitempty"`
	Parameters     string `json:"parameters"`
}

var mcpProfileReader MCPMetadataProfileReader

func RegisterMCPMetadataProfileReader(fn MCPMetadataProfileReader) {
	mcpProfileReader = fn
}

type MetadataMigrationItem struct {
	ModelID          int            `json:"model_id"`
	ModelName        string         `json:"model_name"`
	Kind             string         `json:"kind"`
	Template         string         `json:"template"`
	ExpectedRevision int64          `json:"expected_revision"`
	CurrentDelta     map[string]any `json:"current_delta"`
	FactsSummary     map[string]any `json:"facts_summary"`
	MCPDeclared      map[string]any `json:"mcp_declared,omitempty"`
	SuggestedDelta   map[string]any `json:"suggested_delta,omitempty"`
	Status           string         `json:"status"` // clean | tighten_available | conflict | mcp_invalid
	Reasons          []string       `json:"reasons,omitempty"`
	RollbackPayload  map[string]any `json:"rollback_payload,omitempty"`
}

type MetadataMigrationPreview struct {
	Total    int                     `json:"total"`
	ByStatus map[string]int          `json:"by_status"`
	Items    []MetadataMigrationItem `json:"items"`
}

type MetadataMigrationApplyItem struct {
	ModelID          int            `json:"model_id"`
	Template         string         `json:"template"`
	Delta            map[string]any `json:"delta"`
	ExpectedRevision int64          `json:"expected_revision"`
	// RestoreAbsent is emitted in rollback_items when the model had NO active explicit
	// contract before Apply. Applying it deletes the contract (tombstones the row) so
	// the model reverts to its original template/facts derivation instead of staying
	// pinned with source="contract" and an empty delta {}.
	RestoreAbsent bool `json:"restore_absent,omitempty"`
}

func PreviewMetadataMigration(filterModels []string) (*MetadataMigrationPreview, error) {
	if DB == nil {
		return nil, errors.New("database not initialized")
	}
	var models []Model
	q := DB.Where("status = ? AND name_rule = ?", 1, NameRuleExact).Order("id")
	if len(filterModels) > 0 {
		// Explicit model list queries both primary and alias metadata rows by name (or numeric id).
		ids := make([]string, 0, len(filterModels))
		for _, n := range filterModels {
			if _, err := strconv.Atoi(n); err == nil {
				ids = append(ids, n)
			}
		}
		if len(ids) > 0 {
			q = q.Where("model_name IN ? OR id IN ?", filterModels, ids)
		} else {
			q = q.Where("model_name IN ?", filterModels)
		}
	} else {
		q = q.Where("(alias_of = ? OR alias_of IS NULL)", "")
	}
	if err := q.Find(&models).Error; err != nil {
		return nil, err
	}
	names := make([]string, 0, len(models))
	for _, m := range models {
		names = append(names, m.ModelName)
	}
	mcpSnapshots := map[string]MCPProfileSnapshot{}
	if mcpProfileReader != nil && len(names) > 0 {
		loaded, err := mcpProfileReader(names)
		if err != nil {
			return nil, err
		}
		if loaded != nil {
			mcpSnapshots = loaded
		}
	}

	out := &MetadataMigrationPreview{ByStatus: map[string]int{}}
	for i := range models {
		m := &models[i]
		if m.Kind == "tool" || isInternalAbilityName(m.ModelName) {
			continue
		}
		item := previewOneModelMigration(m, mcpSnapshots[m.ModelName])
		// Keep explicit requests visible (including clean items with template & facts summary);
		// unfiltered scans skip clean rows so operators see actionable items only.
		if item.Status == "clean" && len(filterModels) == 0 {
			continue
		}
		out.Items = append(out.Items, item)
		out.ByStatus[item.Status]++
	}
	out.Total = len(out.Items)
	return out, nil
}

func previewOneModelMigration(m *Model, mcp MCPProfileSnapshot) MetadataMigrationItem {
	item := MetadataMigrationItem{
		ModelID: m.Id, ModelName: m.ModelName, Kind: m.Kind, CurrentDelta: map[string]any{}, FactsSummary: map[string]any{},
	}
	var row *ModelContract
	if r, err := GetModelContract(m.Id); err == nil {
		row = r
	}
	templateID := ""
	if row != nil {
		templateID = row.Template
		item.ExpectedRevision = row.Revision
		item.CurrentDelta = parseRawObject(row.Delta)
		item.RollbackPayload = map[string]any{
			"model_id": m.Id, "expected_revision": row.Revision, "template": row.Template, "delta": item.CurrentDelta,
		}
	} else {
		evidence := ContractEvidenceFor(m.ModelName)
		for _, c := range m.ContractCandidates(evidence) {
			if c.Publishable {
				templateID = c.TemplateID
				break
			}
		}
		if templateID == "" {
			tpl, _ := modelregistry.DeriveTemplate(m.ContractEndpointTypes(evidence.SupportedTypes))
			templateID = tpl.ID
		}
		if templateID == "" {
			item.Status = "clean"
			return item
		}
		item.RollbackPayload = map[string]any{
			"model_id": m.Id, "template": templateID, "delta": map[string]any{}, "restore_absent": true,
			"note": "Restoring a model with no prior contract uses rollback_items returned by migrate-apply (carries post-apply revision for optimistic-lock tombstoning).",
		}
	}
	item.Template = templateID
	tpl, ok := modelregistry.GetTemplate(templateID)
	if !ok {
		item.Status = "clean"
		return item
	}

	// 1. Plugin + gateway facts (already applied at runtime).
	facts := contractModelFacts(m, tpl.Operation, ContractEvidenceFor(m.ModelName))
	item.FactsSummary = summarizeFactsForPreview(facts)

	// 2. Current effective contract.
	baseDelta := modelregistry.Delta{}
	if raw, err := common.Marshal(item.CurrentDelta); err == nil {
		baseDelta, _ = modelregistry.DecodeDelta(raw)
	}
	eff, _, _ := modelregistry.ResolveForModel(tpl, baseDelta, facts)
	if eff == nil {
		item.Status = "clean"
		return item
	}

	// 3. Compare MCP profile declarations against current effective constraints.
	var mcpParams map[string]map[string]any
	hasMCP := false
	if strings.TrimSpace(mcp.Parameters) != "" {
		_ = common.UnmarshalJsonStr(mcp.Parameters, &mcpParams)
		hasMCP = len(mcpParams) > 0 || mcp.MaxRefImages != nil || mcp.MaxPromptChars != nil
	}
	if mcp.MaxRefImages != nil {
		if mcpParams == nil {
			mcpParams = map[string]map[string]any{}
		}
		mcpParams["image"] = map[string]any{"max_items": *mcp.MaxRefImages}
	}
	if mcp.MaxPromptChars != nil {
		if mcpParams == nil {
			mcpParams = map[string]map[string]any{}
		}
		mcpParams["prompt"] = map[string]any{"max_chars": *mcp.MaxPromptChars}
	}
	item.MCPDeclared = nil
	if hasMCP {
		item.MCPDeclared = map[string]any{}
		for k, v := range mcpParams {
			item.MCPDeclared[k] = v
		}
	}

	suggested := map[string]any{}
	suggestedParams := map[string]any{}
	suggested["params"] = suggestedParams
	var reasons []string
	conflict := false
	mcpInvalid := false

	for name, mcpSpec := range mcpParams {
		ep, exists := eff.Params[name]
		if !exists {
			// Extension parameter not in the template's base param set: migrate it
			// into delta.params as an explicit extension if it is a well-formed
			// scalar parameter, instead of rejecting it as mcp_invalid forever.
			// (Contract Resolve already supports extension params in delta.params.)
			if extPatch, ok := suggestExtensionParamPatch(name, mcpSpec); ok {
				suggestedParams[name] = extPatch
				continue
			}
			mcpInvalid = true
			reasons = append(reasons, fmt.Sprintf("MCP declares %q which is neither in template params nor a valid scalar extension parameter", name))
			continue
		}
		patch := map[string]any{}
		// Enum intersection (type-sensitive).
		if rawEnum, hasEnum := mcpSpec["enum"]; hasEnum {
			if enumList, ok := rawEnum.([]any); ok && len(enumList) > 0 {
				// Check type consistency with parameter type.
				validTyped := true
				for _, v := range enumList {
					if !paramTypeMatches(ep.Type, v) {
						validTyped = false
						break
					}
				}
				if !validTyped {
					mcpInvalid = true
					reasons = append(reasons, fmt.Sprintf("MCP enum for %q contains values not matching %s", name, ep.Type))
					continue
				}
				inter := intersectTypedEnum(ep, enumList)
				if len(inter) == 0 {
					mcpInvalid = true
					reasons = append(reasons, fmt.Sprintf("MCP enum for %q has no overlap with supported values", name))
					continue
				}
				if ep.Enum == nil || len(inter) < len(ep.Enum) {
					patch["enum"] = inter
				}
			}
		}
		// max_items tightening.
		if rawMI, ok := mcpSpec["max_items"].(float64); ok {
			mi := int(rawMI)
			if mi < 1 {
				if name != "image" || mcp.MaxRefImages == nil {
					mcpInvalid = true
					reasons = append(reasons, fmt.Sprintf("MCP max_items for %q <= 0", name))
					continue
				}
			}
			if mi >= 1 && (ep.MaxItems == nil || mi < *ep.MaxItems) {
				patch["max_items"] = mi
			}
		}
		// max_chars tightening.
		if rawMC, ok := mcpSpec["max_chars"].(float64); ok {
			mc := int(rawMC)
			if mc < 1 {
				mcpInvalid = true
				reasons = append(reasons, fmt.Sprintf("MCP max_chars for %q <= 0", name))
				continue
			}
			if ep.MaxChars == nil || mc < *ep.MaxChars {
				patch["max_chars"] = mc
			}
		}
		if len(patch) > 0 {
			// Only suggest fields allowed by Delta.UnmarshalJSON.
			suggestedParams[name] = patch
		}
	}

	if mcpInvalid {
		item.Status = "mcp_invalid"
		item.Reasons = reasons
		item.SuggestedDelta = nil
		return item
	}
	if len(suggestedParams) == 0 {
		item.Status = "clean"
		return item
	}
	// Validate suggested delta against the template before suggesting it.
	merged := deepMergeMaps(item.CurrentDelta, suggested)
	raw, _ := common.Marshal(merged)
	d, issues := modelregistry.DecodeDelta(raw)
	if len(issues) > 0 {
		item.Status = "mcp_invalid"
		item.Reasons = append(reasons, issues[0].Message)
		return item
	}
	if issues := modelregistry.ValidateDelta(tpl, d); len(issues) > 0 {
		item.Status = "conflict"
		item.Reasons = append(reasons, issues[0].Message)
		item.SuggestedDelta = suggested
		return item
	}
	item.SuggestedDelta = suggested
	// If this adds a brand-new constraint not already in current delta, mark tighten_available.
	item.Status = "tighten_available"
	if conflict {
		item.Status = "conflict"
	}
	return item
}

func summarizeFactsForPreview(f modelregistry.ModelFacts) map[string]any {
	out := map[string]any{"provenance": f.Provenance}
	if len(f.AllowedEnums) > 0 {
		out["allowed_enums"] = f.AllowedEnums
	}
	if len(f.MaxItems) > 0 {
		out["max_items"] = f.MaxItems
	}
	if len(f.Max) > 0 {
		out["max"] = f.Max
	}
	if f.AsyncOverride != nil {
		out["async"] = *f.AsyncOverride
	}
	return out
}

func parseRawObject(raw string) map[string]any {
	m := map[string]any{}
	if strings.TrimSpace(raw) == "" {
		return m
	}
	_ = common.UnmarshalJsonStr(raw, &m)
	return m
}

func paramTypeMatches(t string, v any) bool {
	switch t {
	case "string":
		_, ok := v.(string)
		return ok
	case "integer", "number":
		_, ok := v.(float64)
		return ok
	case "boolean":
		_, ok := v.(bool)
		return ok
	}
	return true
}

func intersectTypedEnum(ep modelregistry.EffectiveParam, mcpEnum []any) []any {
	out := make([]any, 0, len(mcpEnum))
	seen := map[string]bool{}
	for _, v := range mcpEnum {
		raw, _ := common.Marshal(v)
		key := string(raw)
		if seen[key] {
			continue
		}
		// Must be accepted by current effective param (which already intersected with facts).
		allowed := true
		if ep.Enum != nil {
			found := false
			for _, base := range ep.Enum {
				br, _ := common.Marshal(base)
				if string(br) == key {
					found = true
					break
				}
			}
			allowed = found
		}
		if allowed {
			seen[key] = true
			out = append(out, v)
		}
	}
	return out
}

func deepMergeMaps(base, patch map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range base {
		out[k] = v
	}
	for k, v := range patch {
		if subPatch, ok := v.(map[string]any); ok {
			if subBase, ok := out[k].(map[string]any); ok {
				out[k] = deepMergeMaps(subBase, subPatch)
				continue
			}
		}
		out[k] = v
	}
	return out
}

// ApplyMetadataMigration validates all expected revisions first; if any item
// conflicts, nothing is written and the full conflict list is returned.
// ApplyMetadataMigration applies a batch of contract overrides atomically.
// Every item is re-validated under optimistic lock INSIDE one transaction; any conflict
// or invalid delta rolls back the entire batch (zero partial writes). Returns
// rollback_items carrying post-commit revisions and previous deltas so callers can export
// a one-click rollback request for ApplyMetadataMigration.
type metadataBatchPreflightError struct{}

func (e *metadataBatchPreflightError) Error() string { return "metadata batch preflight failed" }

// ApplyMetadataMigration applies a batch of contract overrides atomically.
// Every item is re-validated under optimistic lock INSIDE one transaction; any conflict
// or invalid delta rolls back the entire batch (zero partial writes) and returns
// (conflicts|validation) with err==nil so the controller can answer 409/400.
// Infrastructure or database errors are NEVER swallowed — they are returned as err
// so callers answer 5xx instead of a misleading 200 OK {"count":0}.
func ApplyMetadataMigration(items []MetadataMigrationApplyItem) (applied []map[string]any, conflicts []map[string]any, validation []map[string]any, rollbackItems []MetadataMigrationApplyItem, err error) {
	applied = []map[string]any{}
	conflicts = []map[string]any{}
	validation = []map[string]any{}
	rollbackItems = []MetadataMigrationApplyItem{}
	if len(items) == 0 {
		return applied, conflicts, validation, rollbackItems, nil
	}

	txErr := metadataTransaction(func(tx *gorm.DB) error {
		type prepared struct {
			in       MetadataMigrationApplyItem
			raw      string
			rollback MetadataMigrationApplyItem
		}
		preparedItems := make([]prepared, 0, len(items))
		seenModel := map[int]bool{}
		for _, it := range items {
			if it.ModelID <= 0 {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "error": "model_id must be positive"})
				continue
			}
			if seenModel[it.ModelID] {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "error": "duplicate model_id in batch"})
				continue
			}
			seenModel[it.ModelID] = true

			// Verify model existence up front so non-existent model_ids are reported in validation
			// rather than reaching the write phase without a distinguishable reason.
			var modelCount int64
			if cerr := tx.Model(&Model{}).Where("id = ?", it.ModelID).Count(&modelCount).Error; cerr != nil {
				return cerr
			}
			if modelCount == 0 {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "error": "model not found"})
				continue
			}

			cur, gerr := lockedContract(tx, it.ModelID)
			if gerr != nil {
				return gerr
			}
			var current *ModelContract
			currentRev := int64(0)
			if cur.Id != 0 {
				current = &cur
				currentRev = cur.activeRevision()
			}
			if currentRev != it.ExpectedRevision {
				conflicts = append(conflicts, map[string]any{
					"model_id": it.ModelID, "expected_revision": it.ExpectedRevision, "current_revision": currentRev,
				})
				continue
			}
			// Capture pre-batch rollback state. If the model had NO active explicit contract
			// (nil row or tombstone DeletedAt != 0), restore by tombstoning (RestoreAbsent),
			// never by writing delta={} which would create an explicit override row.
			rollbackDelta := map[string]any{}
			rollbackTpl := it.Template
			restoreAbsent := true
			if current != nil && current.Id != 0 && current.activeRevision() != 0 {
				restoreAbsent = false
				rollbackTpl = current.Template
				if current.Delta != "" {
					rollbackDelta = parseRawObject(current.Delta)
				}
			}

			if it.RestoreAbsent {
				preparedItems = append(preparedItems, prepared{
					in:       MetadataMigrationApplyItem{ModelID: it.ModelID, ExpectedRevision: it.ExpectedRevision, RestoreAbsent: true},
					rollback: MetadataMigrationApplyItem{ModelID: it.ModelID, Template: rollbackTpl, Delta: rollbackDelta, RestoreAbsent: restoreAbsent},
				})
				continue
			}
			tplID := it.Template
			if tplID == "" && current != nil {
				tplID = current.Template
			}
			tpl, ok := modelregistry.GetTemplate(tplID)
			if !ok {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "error": "TEMPLATE_NOT_FOUND", "template": tplID})
				continue
			}
			if it.Delta == nil {
				it.Delta = map[string]any{}
			}
			raw, merr := common.Marshal(it.Delta)
			if merr != nil {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "error": merr.Error()})
				continue
			}
			d, issues := modelregistry.DecodeDelta(raw)
			if len(issues) > 0 {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "issues": issues})
				continue
			}
			if issues := modelregistry.ValidateDelta(tpl, d); len(issues) > 0 {
				validation = append(validation, map[string]any{"model_id": it.ModelID, "issues": issues})
				continue
			}
			canon, _ := d.CanonicalJSON()
			preparedItems = append(preparedItems, prepared{
				in:       MetadataMigrationApplyItem{ModelID: it.ModelID, Template: tplID, Delta: it.Delta, ExpectedRevision: it.ExpectedRevision, RestoreAbsent: it.RestoreAbsent},
				raw:      string(canon),
				rollback: MetadataMigrationApplyItem{ModelID: it.ModelID, Template: rollbackTpl, Delta: rollbackDelta, RestoreAbsent: restoreAbsent},
			})
		}
		if len(conflicts) > 0 || len(validation) > 0 {
			return &metadataBatchPreflightError{}
		}

		stagedApplied := make([]map[string]any, 0, len(preparedItems))
		stagedRollback := make([]MetadataMigrationApplyItem, 0, len(preparedItems))
		for i := range preparedItems {
			p := &preparedItems[i]
			if p.in.RestoreAbsent {
				// ExpectedRevision of a RestoreAbsent item is the post-apply revision to tombstone.
				if derr := deleteModelContractTx(tx, p.in.ModelID, p.in.ExpectedRevision); derr != nil {
					var conflictErr *ModelContractConflictError
					if errors.As(derr, &conflictErr) {
						conflicts = append(conflicts, map[string]any{
							"model_id": p.in.ModelID, "expected_revision": p.in.ExpectedRevision, "current_revision": conflictErr.CurrentRevision,
						})
						return &metadataBatchPreflightError{}
					}
					if errors.Is(derr, ErrModelContractModelNotConcrete) || errors.Is(derr, ErrModelContractModelNotFound) {
						validation = append(validation, map[string]any{"model_id": p.in.ModelID, "error": derr.Error()})
						return &metadataBatchPreflightError{}
					}
					return derr
				}
				stagedApplied = append(stagedApplied, map[string]any{
					"model_id": p.in.ModelID, "model_name": "", "template": p.in.Template,
					"previous_revision": p.in.ExpectedRevision, "restored_absent": true,
				})
				stagedRollback = append(stagedRollback, p.rollback)
				continue
			}
			saved, serr := saveModelContractTx(tx, p.in.ModelID, p.in.ExpectedRevision, p.in.Template, p.raw)
			if serr != nil {
				var conflictErr *ModelContractConflictError
				if errors.As(serr, &conflictErr) {
					conflicts = append(conflicts, map[string]any{
						"model_id": p.in.ModelID, "expected_revision": p.in.ExpectedRevision, "current_revision": conflictErr.CurrentRevision,
					})
					return &metadataBatchPreflightError{}
				}
				var invalidErr *ModelContractInvalidError
				if errors.As(serr, &invalidErr) || errors.Is(serr, ErrModelContractModelNotConcrete) || errors.Is(serr, ErrModelContractModelNotFound) {
					validation = append(validation, map[string]any{"model_id": p.in.ModelID, "error": serr.Error()})
					return &metadataBatchPreflightError{}
				}
				// Genuine DB failure: propagate as error, do NOT convert to 400/200.
				return serr
			}
			stagedApplied = append(stagedApplied, map[string]any{
				"model_id": saved.ModelId, "model_name": saved.ModelName, "template": saved.Template,
				"previous_revision": p.in.ExpectedRevision, "revision": saved.Revision,
			})
			p.rollback.ExpectedRevision = saved.Revision
			stagedRollback = append(stagedRollback, p.rollback)
		}
		applied = stagedApplied
		rollbackItems = stagedRollback
		return nil
	})
	if txErr != nil {
		applied = []map[string]any{}
		rollbackItems = []MetadataMigrationApplyItem{}
		var preflight *metadataBatchPreflightError
		if errors.As(txErr, &preflight) {
			return applied, conflicts, validation, rollbackItems, nil
		}
		// DB/infrastructure error: return non-nil err so controller emits 500.
		return applied, conflicts, validation, rollbackItems, txErr
	}
	if len(applied) == 0 {
		return applied, conflicts, validation, rollbackItems, nil
	}
	RefreshPricing()
	sort.Slice(applied, func(i, j int) bool {
		a, _ := applied[i]["model_id"].(int)
		b, _ := applied[j]["model_id"].(int)
		return a < b
	})
	return applied, conflicts, validation, rollbackItems, nil
}

// MetadataHealthItem is one row in the operator metadata-health projection.
type MetadataHealthItem struct {
	ModelID          int              `json:"model_id"`
	ModelName        string           `json:"model_name"`
	Kind             string           `json:"kind"`
	Bucket           string           `json:"bucket"`
	Reasons          []string         `json:"reasons"`
	Operations       []string         `json:"operations"`
	Sources          []string         `json:"sources"`
	TemplateID       string           `json:"template_id,omitempty"`
	ContractRevision int64            `json:"contract_revision,omitempty"`
	Endpoints        string           `json:"endpoints,omitempty"`
	OutputModalities string           `json:"output_modalities,omitempty"`
	Diagnostics      []map[string]any `json:"diagnostics,omitempty"`
}

// MetadataHealthReport summarizes metadata health buckets for operators.
type MetadataHealthReport struct {
	Buckets map[string]int   `json:"buckets"`
	Items   []map[string]any `json:"items"`
	Total   int              `json:"total"`
	Limit   int              `json:"limit"`
	Offset  int              `json:"offset"`
}

// Canonical health buckets per unified metadata plan §3.3:
//   - ready: has publishable contract, applicable core params carry facts or override source, no blocker/warn diagnostics;
//   - needs_facts: template-only contract lacking core size/resolution/duration/max_ref_items facts;
//   - needs_review: Outdated() or warn diagnostic or lifecycle warn/urgent;
//   - misclassified: kind=tool with non-explicit generation/chat contracts, or kind=model with images.generate contract but no image-generation endpoint.
var metadataHealthBuckets = []string{"ready", "needs_facts", "needs_review", "misclassified"}

func IsMetadataHealthBucket(b string) bool {
	return slices.Contains(metadataHealthBuckets, b)
}

// MetadataHealthScan keeps the historical signature for callers/tests that only pass bucket+pagination.
func MetadataHealthScan(filter string, limit, offset int) MetadataHealthReport {
	return MetadataHealthSearch(filter, "", limit, offset)
}

// MetadataHealthSearch returns canonical bucket totals (always unfiltered so the four cards stay consistent)
// plus paginated items for the selected bucket and optional case-insensitive model_name search term.
func MetadataHealthSearch(filter, search string, limit, offset int) MetadataHealthReport {
	if limit < 1 || limit > 200 {
		limit = 50
	}
	if offset < 0 {
		offset = 0
	}
	report := MetadataHealthReport{Buckets: map[string]int{}, Items: []map[string]any{}, Limit: limit, Offset: offset}
	for _, b := range metadataHealthBuckets {
		report.Buckets[b] = 0
	}
	if DB == nil {
		return report
	}
	var models []Model
	if err := DB.Select("id", "model_name", "endpoints", "kind", "capabilities", "input_modalities", "output_modalities", "context_length", "max_output_tokens", "status").
		Where("status = ? AND name_rule = ? AND (alias_of = ? OR alias_of IS NULL)", 1, NameRuleExact, "").Order("id").Find(&models).Error; err != nil {
		return report
	}
	rows, err := ListModelContracts()
	if err != nil {
		// Preserve legacy graceful behavior on partial read failure (empty explicit overrides).
	}
	contracts := make(map[int]*ModelContract, len(rows))
	for i := range rows {
		contracts[rows[i].ModelId] = &rows[i]
	}
	term := strings.ToLower(strings.TrimSpace(search))
	type classified struct {
		item map[string]any
	}
	all := make([]classified, 0, len(models))
	now := time.Now()
	for i := range models {
		m := &models[i]
		if isInternalAbilityName(m.ModelName) {
			continue
		}
		rowPtr := contracts[m.Id]
		bucket := classifyMetadataHealth(m, rowPtr, now)
		report.Buckets[bucket]++
		if filter != "" && filter != "all" && filter != bucket {
			continue
		}
		if term != "" && !strings.Contains(strings.ToLower(m.ModelName), term) {
			continue
		}
		item := MetadataHealthItem{
			ModelID: m.Id, ModelName: m.ModelName, Kind: m.Kind, Bucket: bucket,
			Reasons: []string{}, Operations: []string{}, Sources: []string{},
			Endpoints: m.Endpoints, OutputModalities: m.OutputModalities,
		}
		if rowPtr != nil {
			item.TemplateID = rowPtr.Template
			item.ContractRevision = rowPtr.Revision
		}
		v := m.ContractOperations(rowPtr)
		seenOps := map[string]bool{}
		for _, op := range v.Operations {
			if !seenOps[op.Operation] {
				seenOps[op.Operation] = true
				item.Operations = append(item.Operations, op.Operation)
			}
			src := op.Source
			if src == "" {
				src = "template"
			}
			if !slices.Contains(item.Sources, src) {
				item.Sources = append(item.Sources, src)
			}
		}
		for _, d := range v.Diagnostics {
			if d.Severity == "warn" || d.Severity == "blocker" {
				item.Diagnostics = append(item.Diagnostics, map[string]any{
					"code": d.Code, "severity": d.Severity, "field": d.Field, "operation": d.Operation,
					"message": d.Message, "hint": d.Hint,
				})
			}
		}
		reasons := metadataHealthReasons(m, rowPtr, v, bucket, now)
		rowMap := map[string]any{
			"model_id": item.ModelID, "model_name": item.ModelName, "kind": item.Kind, "bucket": item.Bucket,
			"reasons": reasons, "operations": item.Operations, "sources": item.Sources,
			"endpoints": item.Endpoints, "output_modalities": item.OutputModalities,
		}
		if item.TemplateID != "" {
			rowMap["template_id"] = item.TemplateID
		}
		if item.ContractRevision > 0 {
			rowMap["contract_revision"] = item.ContractRevision
		}
		if len(item.Diagnostics) > 0 {
			rowMap["diagnostics"] = item.Diagnostics
		}
		all = append(all, classified{item: rowMap})
	}
	report.Total = len(all)
	if offset < len(all) {
		end := min(offset+limit, len(all))
		for _, entry := range all[offset:end] {
			report.Items = append(report.Items, entry.item)
		}
	}
	return report
}

func metadataHealthReasons(m *Model, rowPtr *ModelContract, v *ContractView, bucket string, now time.Time) []string {
	reasons := []string{}
	switch bucket {
	case "ready":
		return append(reasons, "contract_ready")
	case "needs_review":
		if rowPtr != nil && rowPtr.Outdated() {
			reasons = append(reasons, "contract_outdated")
		}
		if life := m.lifecycleStatusAt(now); life == "warn" || life == "urgent" {
			reasons = append(reasons, "lifecycle_"+life)
		}
		warnCodes := []string{}
		for _, d := range v.Diagnostics {
			if d.Severity == "warn" || d.Severity == "blocker" {
				if d.Code != "" {
					warnCodes = append(warnCodes, d.Code)
				}
			}
		}
		if len(warnCodes) > 0 {
			reasons = append(reasons, "diagnostic_warning")
			for _, code := range slices.Compact(warnCodes) {
				if len(reasons) < 8 {
					reasons = append(reasons, "diag:"+code)
				}
			}
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "needs_manual_review")
		}
		return reasons
	case "misclassified":
		if m.Kind == "tool" {
			for _, op := range v.Operations {
				if op.Source != "contract" && (op.Operation == "images.generate" || op.Operation == "video.ark.create" || modelregistry.IsConversation(op.Operation)) {
					if !slices.Contains(reasons, "tool_with_generation_contract") {
						reasons = append(reasons, "tool_with_generation_contract")
					}
				}
			}
		}
		if m.Kind != "tool" {
			endpointTypes := m.ContractEndpointTypes(ContractEvidenceFor(m.ModelName).SupportedTypes)
			hasImageEndpoint := slices.Contains(endpointTypes, string(constant.EndpointTypeImageGeneration))
			for _, op := range v.Operations {
				if op.Operation == "images.generate" && op.Evidence == "declared" && !hasImageEndpoint {
					if !slices.Contains(reasons, "image_contract_without_image_endpoint") {
						reasons = append(reasons, "image_contract_without_image_endpoint")
					}
				}
			}
			// Pure text-output master that still publishes an image contract is also mismatched.
			outputs := splitCSV(m.OutputModalities)
			if len(outputs) > 0 && !slices.Contains(outputs, "image") {
				for _, op := range v.Operations {
					if op.Operation == "images.generate" && !slices.Contains(reasons, "non_image_modality_with_image_contract") {
						reasons = append(reasons, "non_image_modality_with_image_contract")
					}
				}
			}
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "kind_or_endpoint_mismatch")
		}
		return reasons
	case "needs_facts":
		if len(v.Operations) == 0 {
			return append(reasons, "no_publishable_contract")
		}
		missingSize := false
		missingRef := false
		missingVideoFact := false
		missingCoreCap := false
		for _, op := range v.Operations {
			switch op.Operation {
			case "images.generate":
				if op.Source == "contract" {
					continue
				}
				size, hasSize := op.Params["size"]
				img, hasImg := op.Params["image"]
				if !(hasSize && (size.Source == "facts" || size.Source == "override")) {
					missingSize = true
				}
				if !((hasImg && (img.Source == "facts" || img.Source == "override")) || (!hasImg && imgUnrestrictedByFacts(v))) {
					missingRef = true
				}
			case "video.ark.create":
				res, hasRes := op.Params["resolution"]
				dur, hasDur := op.Params["duration"]
				if !(hasRes && (res.Source == "facts" || res.Source == "override")) && op.Source != "contract" {
					missingVideoFact = true
				}
				if !(hasDur && (dur.Source == "facts" || dur.Source == "override")) && op.Source != "contract" {
					missingVideoFact = true
				}
			default:
				if op.Source != "contract" && len(splitCSV(m.Capabilities)) == 0 && len(op.Params) == 0 {
					missingCoreCap = true
				}
			}
		}
		if missingSize {
			reasons = append(reasons, "missing_size_facts")
		}
		if missingRef {
			reasons = append(reasons, "missing_reference_limit_facts")
		}
		if missingVideoFact {
			reasons = append(reasons, "missing_resolution_duration_facts")
		}
		if missingCoreCap {
			reasons = append(reasons, "missing_capability_facts")
		}
		if len(reasons) == 0 {
			reasons = append(reasons, "template_only_defaults")
		}
		return reasons
	}
	return reasons
}

func classifyMetadataHealth(m *Model, rowPtr *ModelContract, now time.Time) string {
	v := m.ContractOperations(rowPtr)
	// misclassified checks (highest priority):
	if m.Kind == "tool" {
		for _, op := range v.Operations {
			if op.Source != "contract" && (op.Operation == "images.generate" || op.Operation == "video.ark.create" || modelregistry.IsConversation(op.Operation)) {
				return "misclassified"
			}
		}
	}
	if m.Kind != "tool" {
		endpointTypes := m.ContractEndpointTypes(ContractEvidenceFor(m.ModelName).SupportedTypes)
		hasImageEndpoint := slices.Contains(endpointTypes, string(constant.EndpointTypeImageGeneration))
		for _, op := range v.Operations {
			if op.Operation == "images.generate" && op.Evidence == "declared" && !hasImageEndpoint {
				return "misclassified"
			}
			if op.Operation == "images.generate" {
				outputs := splitCSV(m.OutputModalities)
				if len(outputs) > 0 && !slices.Contains(outputs, "image") {
					return "misclassified"
				}
			}
		}
	}

	if rowPtr != nil && rowPtr.Outdated() {
		return "needs_review"
	}
	if life := m.lifecycleStatusAt(now); life == "warn" || life == "urgent" {
		return "needs_review"
	}
	needsFacts := false
	hasWarn := false
	for _, d := range v.Diagnostics {
		if d.Severity == "warn" || d.Severity == "blocker" {
			hasWarn = true
		}
	}
	if hasWarn {
		return "needs_review"
	}
	for _, op := range v.Operations {
		switch op.Operation {
		case "images.generate":
			if op.Source == "contract" {
				// Explicit operator-saved contract is intentional even if pixel facts absent.
				continue
			}
			size, hasSize := op.Params["size"]
			img, hasImg := op.Params["image"]
			sizeReady := hasSize && (size.Source == "facts" || size.Source == "override")
			refReady := (hasImg && (img.Source == "facts" || img.Source == "override")) || (!hasImg && imgUnrestrictedByFacts(v))
			if !(sizeReady && refReady) {
				needsFacts = true
			}
		case "video.ark.create":
			res, hasRes := op.Params["resolution"]
			dur, hasDur := op.Params["duration"]
			resReady := (hasRes && (res.Source == "facts" || res.Source == "override")) || op.Source == "contract"
			durReady := (hasDur && (dur.Source == "facts" || dur.Source == "override")) || op.Source == "contract"
			if !(resReady && durReady) {
				needsFacts = true
			}
		case "tools.search", "tools.fetch":
			// Core param (query/url) always present on template; ready when contract exists.
			continue
		default:
			// Other chat/embeddings/audio contracts: ready when an explicit contract exists or core capability facts declared.
			if op.Source != "contract" && len(splitCSV(m.Capabilities)) == 0 && len(op.Params) == 0 {
				needsFacts = true
			}
		}
	}
	if len(v.Operations) == 0 {
		// No publishable contract at all: needs facts/backfill to derive one.
		return "needs_facts"
	}
	if needsFacts {
		return "needs_facts"
	}
	return "ready"
}

func imgUnrestrictedByFacts(v *ContractView) bool {
	for _, d := range v.Diagnostics {
		if d.Field == "params.image" {
			return false
		}
	}
	return true
}

func (m *Model) lifecycleStatusAt(now time.Time) string {
	if life, ok := CurrentModelLifecycle(m.ModelName, now); ok {
		return life.State
	}
	return ""
}

// suggestExtensionParamPatch converts a legacy MCP profile declaration for a
// non-template scalar parameter (e.g. watermark, resolution, aspect_ratio) into a
// Delta-compatible patch map. Complex objects/nested options and control fields
// are not auto-imported.
func suggestExtensionParamPatch(name string, spec map[string]any) (map[string]any, bool) {
	if name == "" || len(name) > 32 {
		return nil, false
	}
	for i, r := range name {
		if i == 0 {
			if r < 'a' || r > 'z' {
				return nil, false
			}
			continue
		}
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '_' {
			return nil, false
		}
	}
	switch name {
	case "model", "prompt", "messages", "content", "stream", "response_format":
		return nil, false
	}
	// Only allow well-known safe image extension scalars to be auto-imported
	// by the batch migration tool; arbitrary unknown keys stay manual-review.
	allowedExt := map[string]string{
		"watermark": "boolean", "aspect_ratio": "string", "resolution": "string",
		"style": "string", "background": "string", "output_format": "string",
	}
	typ, ok := allowedExt[name]
	if !ok {
		return nil, false
	}
	patch := map[string]any{"type": typ}
	if rawEnum, hasEnum := spec["enum"]; hasEnum {
		enumList, isList := rawEnum.([]any)
		if !isList || len(enumList) == 0 || len(enumList) > 256 {
			return nil, false
		}
		for _, v := range enumList {
			if !paramTypeMatches(typ, v) {
				return nil, false
			}
		}
		patch["enum"] = enumList
	}
	if note, ok := spec["note"].(string); ok && note != "" {
		patch["note"] = note
	}
	if rawMin, ok := spec["min"].(float64); ok {
		patch["min"] = rawMin
	}
	if rawMax, ok := spec["max"].(float64); ok {
		patch["max"] = rawMax
	}
	return patch, true
}
