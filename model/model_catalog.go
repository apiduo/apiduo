package model

import (
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"gorm.io/gorm"
)

// ModelCatalogEntry is one row of the public model catalog.
//
// Field names and shapes deliberately match the web console's PricingModel so
// the catalog can be merged onto a priced model without a translation layer:
// the client joins on model_name and every extra field lands where the UI
// already reads it.
//
// It carries no channel identity, quota type or sync flag. Those answer
// operator questions, and a bound channel name would leak which upstream a
// model is bought from.
type ModelCatalogEntry struct {
	ModelName              string   `json:"model_name"`
	Description            string   `json:"description,omitempty"`
	Icon                   string   `json:"icon,omitempty"`
	Tags                   string   `json:"tags,omitempty"`
	VendorID               int      `json:"vendor_id,omitempty"`
	VendorName             string   `json:"vendor_name,omitempty"`
	Status                 int      `json:"status"`
	EnableGroups           []string `json:"enable_groups"`
	SupportedEndpointTypes []string `json:"supported_endpoint_types"`

	ContextLength    int      `json:"context_length,omitempty"`
	MaxOutputTokens  int      `json:"max_output_tokens,omitempty"`
	InputModalities  []string `json:"input_modalities,omitempty"`
	OutputModalities []string `json:"output_modalities,omitempty"`
	Capabilities     []string `json:"capabilities,omitempty"`
	ReleaseDate      string   `json:"release_date,omitempty"`
	SunsetDate       string   `json:"sunset_date,omitempty"`
	// The plaza ordering fields are always emitted: an explicit 0 means the
	// operator cleared the custom order, while an old backend omits the key.
	SortOrder int   `json:"sort_order"`
	ListedAt  int64 `json:"listed_at"`
	// Kind is "model" for anything callable through a model name. "tool" is a
	// fixed API sold by name (search, watermark removal); "file" is an upload
	// purpose. Absent renders as model, which is what old rows are.
	Kind string `json:"kind,omitempty"`
	// License is "open" | "closed"; absent means nobody classified the row.
	License string `json:"license,omitempty"`
	// AliasOf names the row this one folds into. The plaza renders the main
	// model only and counts its aliases; search still finds aliases by name.
	AliasOf   string              `json:"alias_of,omitempty"`
	Lifecycle *ModelLifecycleView `json:"lifecycle,omitempty"`
	Promo     *lifecycle.Promo    `json:"promo,omitempty"`
	Price     *ModelPriceView     `json:"price,omitempty"`
}

// splitCSV turns the comma-separated columns the metadata table stores into
// the arrays the console reads. Empty input yields nil, so the field stays
// absent from JSON instead of becoming an empty array the UI must special-case.
func splitCSV(values string) []string {
	if strings.TrimSpace(values) == "" {
		return nil
	}
	parts := make([]string, 0, strings.Count(values, ",")+1)
	for _, value := range strings.Split(values, ",") {
		if trimmed := strings.TrimSpace(value); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return parts
}

// The catalog is derived from the same tables the pricing snapshot reads
// (abilities, channels, models, vendors), and rebuilding it costs a full
// abilities join plus full models and vendors scans. The rendered rows are
// therefore cached: every path that invalidates or refreshes the pricing
// snapshot drops this cache as well, and the one-minute cap mirrors
// GetPricing so a write that bypassed those paths still converges.
const modelCatalogCacheTTL = time.Minute

var (
	modelCatalogBuildLock sync.Mutex
	modelCatalogLock      sync.Mutex
	modelCatalogCache     []ModelCatalogEntry
	modelCatalogBuiltAt   time.Time
	modelCatalogEpoch     uint64
)

// GetModelCatalog returns every model a caller can buy right now.
//
// The set comes from abilities, not from the models table. A model that was
// just attached to a channel has no metadata row yet, and using the metadata
// table as the set would hide it until an operator remembered to create one.
// Metadata therefore only enriches: a missing row leaves the descriptive
// fields empty and the frontend degrades to "no description".
//
// Rows are copied for viewer-specific fields. Nested slices remain read-only.
func GetModelCatalog() ([]ModelCatalogEntry, error) {
	rows, err := modelCatalogSnapshot()
	if err != nil {
		return nil, err
	}
	now := time.Now()
	visible := make([]ModelCatalogEntry, 0, len(rows))
	for _, row := range rows {
		if !IsModelHiddenFromPlaza(row.ModelName, now) {
			visible = append(visible, row)
		}
	}
	return visible, nil
}

func modelCatalogSnapshot() ([]ModelCatalogEntry, error) {
	if cached, ok := cachedModelCatalog(); ok {
		return cached, nil
	}
	modelCatalogBuildLock.Lock()
	defer modelCatalogBuildLock.Unlock()
	if cached, ok := cachedModelCatalog(); ok {
		return cached, nil
	}
	epoch := currentModelCatalogEpoch()
	catalog, err := buildModelCatalog()
	if err != nil {
		return nil, err
	}
	storeModelCatalog(catalog, epoch)
	return catalog, nil
}

func cachedModelCatalog() ([]ModelCatalogEntry, bool) {
	modelCatalogLock.Lock()
	defer modelCatalogLock.Unlock()
	if modelCatalogCache == nil || time.Since(modelCatalogBuiltAt) > modelCatalogCacheTTL {
		return nil, false
	}
	return modelCatalogCache, true
}

func currentModelCatalogEpoch() uint64 {
	modelCatalogLock.Lock()
	defer modelCatalogLock.Unlock()
	return modelCatalogEpoch
}

// storeModelCatalog skips the write when an invalidation landed while the
// caller was building, so a pre-change snapshot never overwrites a fresher one.
func storeModelCatalog(entries []ModelCatalogEntry, epoch uint64) {
	modelCatalogLock.Lock()
	defer modelCatalogLock.Unlock()
	if epoch != modelCatalogEpoch {
		return
	}
	modelCatalogCache = entries
	modelCatalogBuiltAt = time.Now()
}

// invalidateModelCatalogCache drops the cached catalog. It is only called from
// InvalidatePricingCache and RefreshPricing: channels, abilities, model
// metadata, vendors and pricing options all reach one of them on write.
func invalidateModelCatalogCache() {
	modelCatalogLock.Lock()
	modelCatalogCache = nil
	modelCatalogEpoch++
	modelCatalogLock.Unlock()
}

func buildModelCatalog() ([]ModelCatalogEntry, error) {
	// Endpoint inference reads the pricing snapshot, which the pricing query
	// lazily builds. Ask for it first so the first catalog request of a process
	// does not answer with an empty endpoint list.
	GetPricing()

	connections, err := GetModelConnections()
	if err != nil {
		return nil, err
	}
	metas, _, err := SearchModels("", "", "", "", 0, -1)
	if err != nil {
		return nil, err
	}
	vendors, err := GetAllVendors(0, -1)
	if err != nil {
		return nil, err
	}
	vendorNames := make(map[int]string, len(vendors))
	for _, vendor := range vendors {
		vendorNames[vendor.Id] = vendor.Name
	}

	entries := make(map[string]*ModelCatalogEntry, len(connections))
	groups := make(map[string]map[string]struct{}, len(connections))
	for _, connection := range connections {
		// `@…` names are apiduo's channel-list namespace (`@files/upload/<purpose>`,
		// `@tools/...`), not callable model ids. They live in abilities because
		// routing needs them, but a caller cannot send them to /v1/chat/completions.
		if isInternalAbilityName(connection.Model) {
			continue
		}
		if _, ok := entries[connection.Model]; !ok {
			entries[connection.Model] = &ModelCatalogEntry{
				ModelName:              connection.Model,
				Status:                 1,
				EnableGroups:           []string{},
				SupportedEndpointTypes: []string{},
			}
			groups[connection.Model] = make(map[string]struct{})
		}
		groups[connection.Model][connection.Group] = struct{}{}
	}

	for name, entry := range entries {
		for group := range groups[name] {
			entry.EnableGroups = append(entry.EnableGroups, group)
		}
		sort.Strings(entry.EnableGroups)
		for _, endpointType := range GetModelSupportEndpointTypes(name) {
			entry.SupportedEndpointTypes = append(entry.SupportedEndpointTypes, string(endpointType))
		}
		sort.Strings(entry.SupportedEndpointTypes)
	}

	metadata := make([]Model, 0, len(metas))
	for _, meta := range metas {
		if meta != nil && !isInternalAbilityName(meta.ModelName) {
			metadata = append(metadata, *meta)
		}
	}
	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	resolved := resolveModelMetadata(metadata, names)
	for name, entry := range entries {
		meta := resolved[name]
		if meta == nil {
			continue
		}
		if meta.Status != 1 {
			delete(entries, name)
			continue
		}
		entry.Description = meta.Description
		entry.Icon = meta.Icon
		entry.Tags = meta.Tags
		entry.VendorID = meta.VendorID
		entry.VendorName = vendorNames[meta.VendorID]
		entry.ContextLength = meta.ContextLength
		entry.MaxOutputTokens = meta.MaxOutputTokens
		entry.InputModalities = splitCSV(meta.InputModalities)
		entry.OutputModalities = splitCSV(meta.OutputModalities)
		entry.Capabilities = splitCSV(meta.Capabilities)
		entry.ReleaseDate = meta.ReleaseDate
		entry.SunsetDate = meta.SunsetDate
		entry.SortOrder = meta.SortOrder
		entry.ListedAt = meta.CreatedTime
		entry.Kind = meta.Kind
		if entry.Kind == "" {
			entry.Kind = "model"
		}
		entry.License = meta.License
		entry.AliasOf = meta.AliasOf
	}

	catalog := make([]ModelCatalogEntry, 0, len(entries))
	for _, entry := range entries {
		catalog = append(catalog, *entry)
	}
	sort.Slice(catalog, func(i, j int) bool { return catalog[i].ModelName < catalog[j].ModelName })
	return catalog, nil
}

// ListSellableModelNames returns the distinct model names abilities currently
// serve. It is the input of BackfillModelMeta: the metadata table should start
// from what is actually for sale, not from what an adaptor advertises.
// isInternalAbilityName reports names that carry routing metadata rather than a
// model id. The plaza must not list them: a caller copying "@files/upload/batch"
// into a request gets a 400, and the row is not a model to compare prices on.
func isInternalAbilityName(name string) bool {
	return strings.HasPrefix(strings.TrimSpace(name), "@")
}

func ListSellableModelNames() ([]string, error) {
	connections, err := GetModelConnections()
	if err != nil {
		return nil, err
	}
	seen := make(map[string]struct{}, len(connections))
	names := make([]string, 0, len(connections))
	for _, connection := range connections {
		if isInternalAbilityName(connection.Model) {
			continue
		}
		if _, ok := seen[connection.Model]; ok {
			continue
		}
		seen[connection.Model] = struct{}{}
		names = append(names, connection.Model)
	}
	sort.Strings(names)
	return names, nil
}

type ModelBackfillResult struct {
	Created int `json:"created"`
	Skipped int `json:"skipped"`
}

// BackfillModelMeta preserves active name rules and reserves soft-deleted names.
func BackfillModelMeta(names []string) (*ModelBackfillResult, error) {
	result := &ModelBackfillResult{}
	if len(names) == 0 {
		return result, nil
	}
	err := metadataTransaction(func(tx *gorm.DB) error {
		var records []Model
		if err := tx.Unscoped().Select("model_name", "name_rule", "deleted_at").Order("models.id DESC").Find(&records).Error; err != nil {
			return err
		}
		known := make(map[string]bool, len(records))
		active := records[:0]
		for _, record := range records {
			known[record.ModelName] = true
			if !record.DeletedAt.Valid {
				active = append(active, record)
			}
		}
		resolved := resolveModelMetadata(active, names)
		now := common.GetTimestamp()
		pending := make([]Model, 0, len(names))
		for _, name := range names {
			if known[name] || resolved[name] != nil {
				result.Skipped++
				continue
			}
			known[name] = true
			pending = append(pending, Model{
				ModelName: name, Status: 1, SyncOfficial: 1, CreatedTime: now, UpdatedTime: now,
			})
		}
		result.Created = len(pending)
		if result.Created == 0 {
			return nil
		}
		return tx.CreateInBatches(pending, 50).Error
	})
	if err != nil {
		return nil, err
	}
	if result.Created > 0 {
		RefreshPricing()
	}
	return result, nil
}
