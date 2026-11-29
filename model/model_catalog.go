package model

import (
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/common"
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
	// Kind is "model" for anything callable through a model name. "tool" is a
	// fixed API sold by name (search, watermark removal); "file" is an upload
	// purpose. Absent renders as model, which is what old rows are.
	Kind string `json:"kind,omitempty"`
	// License is "open" | "closed"; absent means nobody classified the row.
	License string `json:"license,omitempty"`
	// AliasOf names the row this one folds into. The plaza renders the main
	// model only and counts its aliases; search still finds aliases by name.
	AliasOf string `json:"alias_of,omitempty"`

	// Price movement, for the "↓30% since …" badge. Absolute prices stay in
	// /api/pricing; only the delta and its timestamp ride along here.
	PriceChangedAt     int64   `json:"price_changed_at,omitempty"`
	PriceChangePercent float64 `json:"price_change_percent,omitempty"`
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

// GetModelCatalog returns every model a caller can buy right now.
//
// The set comes from abilities, not from the models table. A model that was
// just attached to a channel has no metadata row yet, and using the metadata
// table as the set would hide it until an operator remembered to create one.
// Metadata therefore only enriches: a missing row leaves the descriptive
// fields empty and the frontend degrades to "no description".
func GetModelCatalog() ([]ModelCatalogEntry, error) {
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

	for _, meta := range metas {
		if isInternalAbilityName(meta.ModelName) {
			continue
		}
		entry, ok := entries[meta.ModelName]
		if !ok {
			// Metadata without a live channel is a draft: the caller cannot buy
			// it, so it stays out of the catalog the same way /api/pricing does.
			continue
		}
		if meta.Status != 1 {
			delete(entries, meta.ModelName)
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
		entry.Kind = meta.Kind
		if entry.Kind == "" {
			entry.Kind = "model"
		}
		entry.License = meta.License
		entry.AliasOf = meta.AliasOf
	}

	names := make([]string, 0, len(entries))
	for name := range entries {
		names = append(names, name)
	}
	// A history read failure must not blank the catalog: the badge is an
	// enhancement, the list is the answer.
	if changes, err := GetModelPriceChanges(names); err == nil {
		for name, change := range changes {
			if entry, ok := entries[name]; ok {
				entry.PriceChangedAt = change.ChangedAt
				entry.PriceChangePercent = change.ChangePercent
			}
		}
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

// BackfillModelMeta creates the empty metadata rows the console needs to edit.
//
// A model served by a channel but absent from the models table is invisible in
// the console, so operators cannot fill its description. This inserts the
// missing rows and only the missing ones: existing rows — including soft
// deleted ones, which still hold the unique key — are never touched.
func BackfillModelMeta(names []string) (*ModelBackfillResult, error) {
	result := &ModelBackfillResult{}
	if len(names) == 0 {
		return result, nil
	}

	var existing []string
	if err := DB.Model(&Model{}).Unscoped().Pluck("model_name", &existing).Error; err != nil {
		return nil, err
	}
	known := make(map[string]struct{}, len(existing))
	for _, name := range existing {
		known[name] = struct{}{}
	}

	now := common.GetTimestamp()
	pending := make([]Model, 0, len(names))
	for _, name := range names {
		if _, ok := known[name]; ok {
			result.Skipped++
			continue
		}
		pending = append(pending, Model{
			ModelName:    name,
			Status:       1,
			SyncOfficial: 1,
			CreatedTime:  now,
			UpdatedTime:  now,
		})
	}
	if len(pending) == 0 {
		return result, nil
	}
	if err := DB.CreateInBatches(pending, 50).Error; err != nil {
		return nil, err
	}
	result.Created = len(pending)
	return result, nil
}
