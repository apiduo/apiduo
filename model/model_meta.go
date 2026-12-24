/* APIDUO:legacy-unmarked:BEGIN */
package model

import (
	"errors"
	// APIDUO:catalog-fields:BEGIN
	"fmt"
	"github.com/QuantumNous/new-api/pkg/apiduo/lifecycle"
	"time"
	// APIDUO:catalog-fields:END
	"sort"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"

	"gorm.io/gorm"
)

const (
	NameRuleExact = iota
	NameRulePrefix
	NameRuleContains
	NameRuleSuffix
)

type ModelSquareState string

const (
	ModelSquareVisible     ModelSquareState = "visible"
	ModelSquareUnavailable ModelSquareState = "unavailable"
	ModelSquareHidden      ModelSquareState = "hidden"
	ModelSquarePartial     ModelSquareState = "partial"
)

type BoundChannel struct {
	Name string `json:"name"`
	Type int    `json:"type"`
}

type Model struct {
	Id          int    `json:"id"`
	ModelName   string `json:"model_name" gorm:"size:128;not null;uniqueIndex:uk_model_name_delete_at,priority:1"`
	Description string `json:"description,omitempty" gorm:"type:text"`
	Icon        string `json:"icon,omitempty" gorm:"type:varchar(128)"`
	Tags        string `json:"tags,omitempty" gorm:"type:varchar(255)"`
	// APIDUO:catalog-fields:BEGIN
	// 以下六列是模型广场的选型字段：调用方靠它们回答「能不能干」，
	// 运营在后台逐条填。不参与上游同步（MetadataSyncFields），只人工维护。
	ContextLength    int    `json:"context_length,omitempty" gorm:"default:0"`
	MaxOutputTokens  int    `json:"max_output_tokens,omitempty" gorm:"default:0"`
	InputModalities  string `json:"input_modalities,omitempty" gorm:"type:varchar(64)"`
	OutputModalities string `json:"output_modalities,omitempty" gorm:"type:varchar(64)"`
	Capabilities     string `json:"capabilities,omitempty" gorm:"type:varchar(255)"`
	ReleaseDate      string `json:"release_date,omitempty" gorm:"type:varchar(10)"`
	// SunsetDate is the last day the model can be called (YYYY-MM-DD). Empty
	// means on sale; the plaza shows a retirement countdown inside the last
	// 30 days so buyers can move off before the model goes away.
	SunsetDate       string  `json:"sunset_date,omitempty" gorm:"type:varchar(10)"`
	LastUsedAt       int64   `json:"last_used_at,omitempty" gorm:"bigint;default:0"`
	AutoRetirePinned bool    `json:"auto_retire_pinned,omitempty" gorm:"default:false"`
	NewPromoKind     string  `json:"new_promo_kind,omitempty" gorm:"type:varchar(16)"`
	NewPromoFactor   float64 `json:"new_promo_factor,omitempty" gorm:"default:0"`
	NewPromoDays     int     `json:"new_promo_days,omitempty" gorm:"default:0"`
	// Positive values take priority over listing time, lowest first.
	SortOrder int `json:"sort_order,omitempty" gorm:"type:int;default:0"`
	// Kind separates what the plaza sells: a model answers /v1/chat/completions,
	// a tool is a fixed API with its own routing name and per-call price
	// (deepseek-search, textin-watermark), a file entry is an upload purpose.
	// Empty means model — every row that predates this column.
	Kind string `json:"kind,omitempty" gorm:"type:varchar(16);default:'model'"`
	// License is "open" (weights downloadable) or "closed". Empty is unknown,
	// which is the honest answer for the rows nobody has classified yet — the
	// plaza renders no badge rather than guessing.
	License string `json:"license,omitempty" gorm:"type:varchar(16)"`
	// AliasOf 指向主模型名；非空表示本行是同源别名（mj_v7 → mj-v7）。
	// 广场按主模型归并展示，避免同一模型出现多张卡片。
	AliasOf string `json:"alias_of,omitempty" gorm:"type:varchar(128);index"`
	// APIDUO:catalog-fields:END
	VendorID           int            `json:"vendor_id,omitempty" gorm:"index"`
	Endpoints          string         `json:"endpoints,omitempty" gorm:"type:text"`
	SupportedEndpoints []string       `json:"supported_endpoints,omitempty" gorm:"-"`
	Status             int            `json:"status" gorm:"default:1"`
	SyncOfficial       int            `json:"sync_official" gorm:"default:1"`
	CreatedTime        int64          `json:"created_time" gorm:"bigint"`
	UpdatedTime        int64          `json:"updated_time" gorm:"bigint"`
	DeletedAt          gorm.DeletedAt `json:"-" gorm:"index;uniqueIndex:uk_model_name_delete_at,priority:2"`

	BoundChannels []BoundChannel `json:"bound_channels,omitempty" gorm:"-"`
	EnableGroups  []string       `json:"enable_groups,omitempty" gorm:"-"`
	QuotaTypes    []int          `json:"quota_types,omitempty" gorm:"-"`
	NameRule      int            `json:"name_rule" gorm:"default:0"`

	MatchedModels []string `json:"matched_models,omitempty" gorm:"-"`
	MatchedCount  int      `json:"matched_count,omitempty" gorm:"-"`

	HasMetadata            bool             `json:"has_metadata" gorm:"-"`
	ConfiguredChannelCount int              `json:"configured_channel_count" gorm:"-"`
	SquareState            ModelSquareState `json:"square_state" gorm:"-"`
}

// MatchesName applies a metadata rule to a concrete channel model name.
func (mi *Model) MatchesName(name string) bool {
	switch mi.NameRule {
	case NameRulePrefix:
		return strings.HasPrefix(name, mi.ModelName)
	case NameRuleSuffix:
		return strings.HasSuffix(name, mi.ModelName)
	case NameRuleContains:
		return strings.Contains(name, mi.ModelName)
	default:
		return name == mi.ModelName
	}
}

// APIDUO:model-meta-aliases:BEGIN
// resolveModelMetadata preserves catalog precedence: exact, prefix, suffix,
// then contains. Load records by models.id DESC so the newest matching rule wins ties.
func resolveModelMetadata(records []Model, names []string) map[string]*Model {
	resolved := make(map[string]*Model)
	for i := range records {
		if records[i].NameRule == NameRuleExact {
			if _, exists := resolved[records[i].ModelName]; !exists {
				resolved[records[i].ModelName] = &records[i]
			}
		}
	}
	for _, rule := range []int{NameRulePrefix, NameRuleSuffix, NameRuleContains} {
		for i := range records {
			metadata := &records[i]
			if metadata.NameRule != rule {
				continue
			}
			for _, name := range names {
				if _, exists := resolved[name]; !exists && metadata.MatchesName(name) {
					resolved[name] = metadata
				}
			}
		}
	}
	return resolved
}

// APIDUO:model-meta-aliases:END

// FillModelSquareStates applies the same metadata policy as the public catalog
// to live routes, then aggregates concrete models for metadata rule rows.
func FillModelSquareStates(rows []*Model, configured map[string][]int, connections []ModelConnection) error {
	var metadata []Model
	// APIDUO:plaza-square-rule-order:BEGIN
	if err := DB.Order("models.id DESC").Find(&metadata).Error; err != nil {
		return err
	}
	// APIDUO:plaza-square-rule-order:END
	nameSet := make(map[string]struct{}, len(configured))
	for name := range configured {
		nameSet[name] = struct{}{}
	}
	for _, row := range rows {
		if row != nil && row.NameRule == NameRuleExact {
			nameSet[row.ModelName] = struct{}{}
		}
	}
	names := make([]string, 0, len(nameSet))
	for name := range nameSet {
		names = append(names, name)
	}
	resolved := resolveModelMetadata(metadata, names)
	available := make(map[string]bool)
	for _, connection := range connections {
		available[connection.Model] = true
	}
	states := make(map[string]ModelSquareState, len(names))
	for _, name := range names {
		state := ModelSquareUnavailable
		if policy := resolved[name]; policy != nil && policy.Status != 1 {
			state = ModelSquareHidden
		} else if available[name] {
			state = ModelSquareVisible
		}
		states[name] = state
	}
	for _, row := range rows {
		if row == nil {
			continue
		}
		if row.NameRule == NameRuleExact {
			row.SquareState = states[row.ModelName]
			continue
		}
		total, visible, hidden := 0, 0, 0
		for name := range configured {
			if !row.MatchesName(name) {
				continue
			}
			total++
			switch states[name] {
			case ModelSquareVisible:
				visible++
			case ModelSquareHidden:
				hidden++
			}
		}
		row.SquareState = ModelSquareUnavailable
		switch {
		case total == 0:
			if row.Status != 1 {
				row.SquareState = ModelSquareHidden
			}
		case hidden == total:
			row.SquareState = ModelSquareHidden
		case visible == total:
			row.SquareState = ModelSquareVisible
		case visible > 0:
			row.SquareState = ModelSquarePartial
		}
	}
	return nil
}

// GetConfiguredModelChannels includes disabled channels and reads no credentials.
func GetConfiguredModelChannels() (map[string][]int, error) {
	var channels []Channel
	if err := DB.Select("id", "models").Find(&channels).Error; err != nil {
		return nil, err
	}
	configured := make(map[string][]int)
	for _, channel := range channels {
		for _, name := range normalizeLookupValues(channel.GetModels()) {
			configured[name] = append(configured[name], channel.Id)
		}
	}
	return configured, nil
}

// SearchModelsWithChannels augments metadata with concrete configured names.
// Synthetic rows never persist and never affect the public pricing catalog.
func SearchModelsWithChannels(keyword, vendor, status, syncOfficial string, offset, limit int) ([]*Model, int64, error) {
	records, _, err := SearchModels(keyword, vendor, status, syncOfficial, 0, -1)
	if err != nil {
		return nil, 0, err
	}
	_, filterStatus := parseModelStatusFilter(status)
	_, filterSync := parseModelSyncFilter(syncOfficial)
	if !filterStatus && !filterSync && (vendor == "" || vendor == "0") {
		configured, err := GetConfiguredModelChannels()
		if err != nil {
			return nil, 0, err
		}
		var exactNames []string
		if err := DB.Model(&Model{}).Where("name_rule = ?", NameRuleExact).Pluck("model_name", &exactNames).Error; err != nil {
			return nil, 0, err
		}
		for _, name := range exactNames {
			delete(configured, name)
		}
		names := make([]string, 0, len(configured))
		for name := range configured {
			if keyword == "" || strings.Contains(strings.ToLower(name), strings.ToLower(keyword)) {
				names = append(names, name)
			}
		}
		sort.Strings(names)
		for _, name := range names {
			records = append(records, &Model{ModelName: name, NameRule: NameRuleExact})
		}
	}
	total := len(records)
	if offset < 0 {
		offset = 0
	}
	if offset >= total {
		return []*Model{}, int64(total), nil
	}
	end := total
	if limit >= 0 && limit < total-offset {
		end = offset + limit
	}
	return records[offset:end], int64(total), nil
}

// APIDUO:catalog-fields:BEGIN
var allowedModelKinds = map[string]struct{}{
	"model": {}, "tool": {}, "file": {},
}

var allowedModelLicenses = map[string]struct{}{
	"open": {}, "closed": {},
}

var allowedModelCapabilities = map[string]struct{}{
	"function_calling": {}, "streaming": {}, "vision": {}, "json_mode": {},
	"structured_output": {}, "reasoning": {}, "system_prompt": {},
	"web_search": {}, "code_interpreter": {}, "caching": {}, "embeddings": {},
}

var allowedModelModalities = map[string]struct{}{
	"text": {}, "image": {}, "audio": {}, "video": {}, "file": {},
}

// validateCatalogFields rejects capability and modality values outside the
// enumerated sets. Both columns feed the public catalog directly: an unknown
// value renders as a chip with no label, and nobody looks it up until a caller
// asks what it means.
func validateCatalogFields(mi *Model) error {
	if mi.SortOrder < 0 {
		return errors.New("sort_order must be non-negative")
	}
	if mi.SortOrder > 999999 {
		return errors.New("sort_order must not exceed 999999")
	}
	if mi.ContextLength < 0 || mi.MaxOutputTokens < 0 {
		return errors.New("context_length and max_output_tokens must not be negative")
	}
	if err := validateModelEnumCSV("input_modalities", mi.InputModalities, allowedModelModalities); err != nil {
		return err
	}
	if err := validateModelEnumCSV("output_modalities", mi.OutputModalities, allowedModelModalities); err != nil {
		return err
	}
	if err := validateModelEnumCSV("capabilities", mi.Capabilities, allowedModelCapabilities); err != nil {
		return err
	}
	if mi.Kind != "" {
		if _, ok := allowedModelKinds[mi.Kind]; !ok {
			return fmt.Errorf("kind contains unknown value %q", mi.Kind)
		}
	}
	if mi.License != "" {
		if _, ok := allowedModelLicenses[mi.License]; !ok {
			return fmt.Errorf("license contains unknown value %q", mi.License)
		}
	}
	// 免费促销待预算账本落地后再开放。
	switch mi.NewPromoKind {
	case "", "none", "discount":
	default:
		return fmt.Errorf("new_promo_kind contains unknown value %q", mi.NewPromoKind)
	}
	if mi.NewPromoFactor != 0 && !(mi.NewPromoFactor >= lifecycle.MinPromoFactor && mi.NewPromoFactor <= 1) {
		return errors.New("new_promo_factor must be 0 or between 0.01 and 1")
	}
	if mi.NewPromoDays < 0 || mi.NewPromoDays > 366 {
		return errors.New("new_promo_days must be between 0 and 366")
	}
	if mi.ReleaseDate != "" {
		parsed, err := time.Parse("2006-01-02", mi.ReleaseDate)
		if err != nil || parsed.Format("2006-01-02") != mi.ReleaseDate {
			return errors.New("release_date must be a valid date in YYYY-MM-DD format")
		}
	}
	if mi.SunsetDate != "" {
		parsed, err := time.Parse("2006-01-02", mi.SunsetDate)
		if err != nil || parsed.Format("2006-01-02") != mi.SunsetDate {
			return errors.New("sunset_date must be a valid date in YYYY-MM-DD format")
		}
		if mi.ReleaseDate != "" && mi.SunsetDate <= mi.ReleaseDate {
			return errors.New("sunset_date must be after release_date")
		}
	}
	if alias := strings.TrimSpace(mi.AliasOf); alias != "" && alias == mi.ModelName {
		return errors.New("alias_of cannot point to the model itself")
	}
	return nil
}

// validateModelAlias keeps the alias graph one level deep. A chain would make
// "which card owns this model" depend on traversal order, and the plaza only
// renders one level anyway.
func validateModelAlias(tx *gorm.DB, mi *Model) error {
	alias := strings.TrimSpace(mi.AliasOf)
	mi.AliasOf = alias
	if alias == "" {
		return nil
	}
	var references int64
	if err := tx.Model(&Model{}).Where("alias_of = ? AND id <> ?", mi.ModelName, mi.Id).Count(&references).Error; err != nil {
		return err
	}
	if references > 0 {
		return fmt.Errorf("model %q cannot become an alias while alias_of references it", mi.ModelName)
	}
	var target Model
	err := tx.Where("model_name = ?", alias).First(&target).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// The main model may not exist yet; the alias simply does not fold
		// into anything until it does.
		return nil
	}
	if err != nil {
		return err
	}
	if target.AliasOf != "" {
		return fmt.Errorf("alias_of %q is itself an alias of %q", alias, target.AliasOf)
	}
	return nil
}

func validateModelEnumCSV(field, value string, allowed map[string]struct{}) error {
	for _, item := range splitCSV(value) {
		if _, ok := allowed[item]; !ok {
			return fmt.Errorf("%s contains unknown value %q", field, item)
		}
	}
	return nil
}

// APIDUO:catalog-fields:END

func (mi *Model) Insert() error {
	// APIDUO:catalog-fields:BEGIN
	mi.LastUsedAt = 0
	mi.AliasOf = strings.TrimSpace(mi.AliasOf)
	if err := validateCatalogFields(mi); err != nil {
		return err
	}
	if err := ValidateMetadataValues(MetadataValues{Endpoints: mi.Endpoints, Status: mi.Status, NameRule: mi.NameRule, SyncOfficial: mi.SyncOfficial}); err != nil {
		return err
	}
	// APIDUO:catalog-fields:END
	return metadataTransaction(func(tx *gorm.DB) error {
		// APIDUO:plaza-unique-model-name:BEGIN
		if err := mi.validateUniqueName(tx); err != nil {
			return err
		}
		// APIDUO:plaza-unique-model-name:END
		if err := validateModelVendor(tx, mi.VendorID); err != nil {
			return err
		}
		// APIDUO:catalog-fields:BEGIN
		if err := validateModelAlias(tx, mi); err != nil {
			return err
		}
		// APIDUO:catalog-fields:END
		now := common.GetTimestamp()
		mi.CreatedTime, mi.UpdatedTime = now, now
		status, syncOfficial := mi.Status, mi.SyncOfficial
		if err := tx.Create(mi).Error; err != nil {
			return err
		}
		mi.Status, mi.SyncOfficial = status, syncOfficial
		return tx.Model(&Model{}).Where("id = ?", mi.Id).Updates(map[string]any{"status": status, "sync_official": syncOfficial}).Error
	})
}

func IsModelNameDuplicated(id int, name string) (bool, error) {
	if name == "" {
		return false, nil
	}
	// APIDUO:plaza-unique-model-name:BEGIN
	return isModelNameDuplicated(DB, id, name)
}

func isModelNameDuplicated(tx *gorm.DB, id int, name string) (bool, error) {
	var cnt int64
	err := tx.Model(&Model{}).Where("model_name = ? AND id <> ?", name, id).Count(&cnt).Error
	return cnt > 0, err
}

func (mi *Model) validateUniqueName(tx *gorm.DB) error {
	duplicate, err := isModelNameDuplicated(tx, mi.Id, mi.ModelName)
	if err != nil {
		return err
	}
	if duplicate {
		return errors.New("Model name already exists")
	}
	return nil
}

// APIDUO:plaza-unique-model-name:END

// APIDUO:plaza-update-tx:BEGIN
// ModelUpdateOptions controls full-row PUT updates for fields older callers
// may not send. When the request body omitted a field, keep the locked row's
// value instead of letting Go's zero value wipe it.
type ModelUpdateOptions struct {
	PreserveSortOrder  bool
	PreserveSunsetDate bool
}

func (mi *Model) Update() error {
	return mi.UpdateWithOptions(ModelUpdateOptions{})
}

func (mi *Model) UpdateWithOptions(opts ModelUpdateOptions) error {
	return metadataTransaction(func(tx *gorm.DB) error {
		var previous Model
		if err := lockForUpdate(tx).Where("id = ?", mi.Id).First(&previous).Error; err != nil {
			return err
		}
		if opts.PreserveSortOrder {
			mi.SortOrder = previous.SortOrder
		}
		if opts.PreserveSunsetDate {
			mi.SunsetDate = previous.SunsetDate
		}
		/* APIDUO:model-lifecycle:BEGIN */
		mi.LastUsedAt = previous.LastUsedAt
		// Older PUT clients omit these fields. Only PATCH can explicitly clear them.
		mi.AutoRetirePinned = previous.AutoRetirePinned
		mi.NewPromoKind, mi.NewPromoFactor, mi.NewPromoDays = previous.NewPromoKind, previous.NewPromoFactor, previous.NewPromoDays
		/* APIDUO:model-lifecycle:END */
		return updateModelTx(tx, mi, previous.ModelName)
	})
}

func updateModelTx(tx *gorm.DB, mi *Model, previousName string) error {
	if mi.ModelName != previousName {
		if err := mi.validateUniqueName(tx); err != nil {
			return err
		}
	}
	mi.AliasOf = strings.TrimSpace(mi.AliasOf)
	if err := validateCatalogFields(mi); err != nil {
		return err
	}
	if err := ValidateMetadataValues(MetadataValues{Endpoints: mi.Endpoints, Status: mi.Status, NameRule: mi.NameRule, SyncOfficial: mi.SyncOfficial}); err != nil {
		return err
	}
	if err := validateModelVendor(tx, mi.VendorID); err != nil {
		return err
	}
	if err := validateModelAlias(tx, mi); err != nil {
		return err
	}
	if previousName != mi.ModelName && mi.AliasOf != "" {
		var references int64
		if err := tx.Model(&Model{}).Where("alias_of = ? AND id <> ?", previousName, mi.Id).Count(&references).Error; err != nil {
			return err
		}
		if references > 0 {
			return fmt.Errorf("model %q cannot become an alias while alias_of references it", previousName)
		}
	}
	mi.UpdatedTime = common.GetTimestamp()
	updateErr := tx.Model(&Model{}).Where("id = ?", mi.Id).
		Select("model_name", "description", "icon", "tags", "vendor_id", "endpoints", "status", "sync_official", "name_rule", "updated_time", "sort_order",
			/* APIDUO:model-lifecycle:BEGIN */
			"auto_retire_pinned", "new_promo_kind", "new_promo_factor", "new_promo_days",
			/* APIDUO:model-lifecycle:END */
			"context_length", "max_output_tokens", "input_modalities", "output_modalities", "capabilities", "release_date", "sunset_date", "alias_of", "kind", "license").Updates(mi).Error
	if updateErr != nil {
		return updateErr
	}
	if previousName != mi.ModelName {
		if err := tx.Model(&Model{}).Where("alias_of = ? AND id <> ?", previousName, mi.Id).Update("alias_of", mi.ModelName).Error; err != nil {
			return err
		}
	}
	return nil
}

// APIDUO:plaza-update-tx:END

func (mi *Model) Delete() error {
	_, err := DeleteModelMetadata([]int{mi.Id}, false, false)
	return err
}

type ModelDeleteResult struct {
	DeletedCount    int `json:"deleted_count"`
	UpdatedChannels int `json:"updated_channels"`
}

// DeleteModelMetadata optionally removes exact model names from every channel.
// Channel removal requires exact-match metadata records. Pricing removal
// clears the selected names without expanding metadata matching rules.
func DeleteModelMetadata(ids []int, removeFromChannels, removePricing bool) (ModelDeleteResult, error) {
	result := ModelDeleteResult{}
	if len(ids) == 0 || len(ids) > 1000 {
		return result, errors.New("select between 1 and 1000 models")
	}
	selected := make(map[int]struct{}, len(ids))
	for _, id := range ids {
		if id <= 0 {
			return result, errors.New("invalid model ID")
		}
		selected[id] = struct{}{}
	}
	modelIDs := make([]int, 0, len(selected))
	for id := range selected {
		modelIDs = append(modelIDs, id)
	}
	sort.Ints(modelIDs)
	names := make(map[string]struct{}, len(modelIDs))
	deleteRecords := func(tx *gorm.DB) error {
		var records []Model
		if err := lockForUpdate(tx).Where("id IN ?", modelIDs).Order("id").Find(&records).Error; err != nil {
			return err
		}
		if len(records) != len(modelIDs) {
			return errors.New("selected models changed; reload before deleting")
		}
		for _, record := range records {
			if removeFromChannels && record.NameRule != NameRuleExact {
				return errors.New("only exact-match models can be removed from channels")
			}
			names[record.ModelName] = struct{}{}
		}
		// APIDUO:model-meta-aliases:BEGIN
		nameList := make([]string, 0, len(names))
		for name := range names {
			nameList = append(nameList, name)
		}
		// APIDUO:model-meta-aliases:END
		if removeFromChannels {
			var channels []Channel
			// Read only routing fields. Lock channels in a consistent order, then
			// update models and abilities in the same transaction as metadata.
			if err := lockForUpdate(tx).Select("id", "models", "status", "group", "priority", "weight", "tag").Order("id").Find(&channels).Error; err != nil {
				return err
			}
			for _, channel := range channels {
				models := channel.GetModels()
				remaining := make([]string, 0, len(models))
				for _, name := range models {
					if _, remove := names[strings.TrimSpace(name)]; !remove {
						remaining = append(remaining, name)
					}
				}
				if len(remaining) == len(models) {
					continue
				}
				channel.Models = strings.Join(remaining, ",")
				if err := tx.Model(&Channel{}).Where("id = ?", channel.Id).Update("models", channel.Models).Error; err != nil {
					return err
				}
				if err := channel.UpdateAbilities(tx); err != nil {
					return err
				}
				result.UpdatedChannels++
			}
		}
		// APIDUO:model-meta-aliases:BEGIN
		if len(names) > 0 {
			if err := tx.Model(&Model{}).Where("alias_of IN ?", nameList).Update("alias_of", "").Error; err != nil {
				return err
			}
		}
		// APIDUO:model-meta-aliases:END
		if err := tx.Where("id IN ?", modelIDs).Delete(&Model{}).Error; err != nil {
			return err
		}
		result.DeletedCount = len(records)
		return nil
	}
	var err error
	if removePricing {
		// Use the pricing mutation path so both option persistence and runtime
		// publication stay serialized with ordinary pricing saves. All database
		// writes share one transaction; runtime prices publish only after commit.
		metadataMutationMu.Lock()
		defer metadataMutationMu.Unlock()
		err = mutateModelPricingOptions(func(tx *gorm.DB, values map[string]map[string]any) error {
			if err := lockMetadataMutation(tx); err != nil {
				return err
			}
			if err := deleteRecords(tx); err != nil {
				return err
			}
			// APIDUO:plaza-delete-pricing:BEGIN
			for name := range names {
				replaceModelPricing(values, name, PricingValues{})
			}
			// APIDUO:plaza-delete-pricing:END
			return nil
		})
	} else {
		err = metadataTransaction(deleteRecords)
	}
	if err != nil {
		return ModelDeleteResult{}, err
	}
	if removePricing {
		// The other path bumps in metadataTransaction.
		BumpSyncTopic(SyncTopicModels)
	}
	if result.UpdatedChannels > 0 {
		InitChannelCache()
		BumpSyncTopic(SyncTopicChannels)
	}
	RefreshPricing()
	return result, nil
}

func GetVendorModelCounts() (map[int64]int64, error) {
	var stats []struct {
		VendorID int64
		Count    int64
	}
	if err := DB.Model(&Model{}).
		Select("vendor_id as vendor_id, count(*) as count").
		Group("vendor_id").
		Scan(&stats).Error; err != nil {
		return nil, err
	}
	m := make(map[int64]int64, len(stats))
	for _, s := range stats {
		m[s.VendorID] = s.Count
	}
	return m, nil
}

func GetAllModels(offset int, limit int) ([]*Model, error) {
	models, _, err := SearchModels("", "", "", "", offset, limit)
	return models, err
}

// ModelConnection describes an enabled route independently of catalog visibility or price.
type ModelConnection struct {
	AbilityWithChannel
	ChannelName string `json:"channel_name"`
}

func GetModelConnections() ([]ModelConnection, error) {
	var connections []ModelConnection
	err := DB.Table("abilities").
		Select("abilities.*, channels.type as channel_type, channels.name as channel_name").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.enabled = ? AND channels.status = ?", true, common.ChannelStatusEnabled).
		Order("abilities.model, abilities.channel_id").
		Scan(&connections).Error
	return connections, err
}

func normalizeLookupValues(values []string) []string {
	seen := make(map[string]struct{}, len(values))
	normalized := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" {
			continue
		}
		if _, ok := seen[value]; ok {
			continue
		}
		seen[value] = struct{}{}
		normalized = append(normalized, value)
	}
	return normalized
}

func GetPreferredModelOwnerChannelTypes(modelNames []string, groups []string) (map[string]int, error) {
	result := make(map[string]int)
	modelNames = normalizeLookupValues(modelNames)
	if len(modelNames) == 0 {
		return result, nil
	}

	type row struct {
		Model       string
		ChannelType int
	}
	var rows []row

	query := DB.Table("abilities").
		Select("abilities.model as model, channels.type as channel_type").
		Joins("JOIN channels ON abilities.channel_id = channels.id").
		Where("abilities.model IN ? AND abilities.enabled = ? AND channels.status = ?", modelNames, true, common.ChannelStatusEnabled).
		Order("COALESCE(abilities.priority, 0) DESC").
		Order("abilities.weight DESC").
		Order("abilities.channel_id ASC")

	groups = normalizeLookupValues(groups)
	if len(groups) > 0 {
		query = query.Where("abilities."+commonGroupCol+" IN ?", groups)
	}

	if err := query.Scan(&rows).Error; err != nil {
		return nil, err
	}

	for _, r := range rows {
		if _, ok := result[r.Model]; ok {
			continue
		}
		result[r.Model] = r.ChannelType
	}
	return result, nil
}

func SearchModels(keyword string, vendor string, status string, syncOfficial string, offset int, limit int) ([]*Model, int64, error) {
	var models []*Model
	db := DB.Model(&Model{})
	if keyword != "" {
		like := "%" + keyword + "%"
		db = db.Where("model_name LIKE ? OR description LIKE ? OR tags LIKE ?", like, like, like)
	}
	if vendor != "" {
		if vid, err := strconv.Atoi(vendor); err == nil {
			db = db.Where("models.vendor_id = ?", vid)
		} else {
			db = db.Joins("JOIN vendors ON vendors.id = models.vendor_id").Where("vendors.name LIKE ?", "%"+vendor+"%")
		}
	}
	if statusValue, ok := parseModelStatusFilter(status); ok {
		db = db.Where("models.status = ?", statusValue)
	}
	if syncValue, ok := parseModelSyncFilter(syncOfficial); ok {
		db = db.Where("models.sync_official = ?", syncValue)
	}
	var total int64
	if err := db.Count(&total).Error; err != nil {
		return nil, 0, err
	}
	if err := db.Order("models.id DESC").Offset(offset).Limit(limit).Find(&models).Error; err != nil {
		return nil, 0, err
	}
	return models, total, nil
}

// parseModelStatusFilter maps UI/API status values to the models.status column.
// Returns ok=false when no status filter should be applied.
func parseModelStatusFilter(status string) (value int, ok bool) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "", "all":
		return 0, false
	case "enabled", "1":
		return 1, true
	case "disabled", "0":
		return 0, true
	default:
		n, err := strconv.Atoi(status)
		if err != nil {
			return 0, false
		}
		return n, true
	}
}

// parseModelSyncFilter maps UI/API sync values to the models.sync_official column.
// Returns ok=false when no sync filter should be applied.
func parseModelSyncFilter(syncOfficial string) (value int, ok bool) {
	switch strings.ToLower(strings.TrimSpace(syncOfficial)) {
	case "", "all":
		return 0, false
	case "yes", "1":
		return 1, true
	case "no", "0":
		return 0, true
	default:
		n, err := strconv.Atoi(syncOfficial)
		if err != nil {
			return 0, false
		}
		return n, true
	}
}

/* APIDUO:legacy-unmarked:END */
