package model

import (
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
)

// PatchableModelFields lists the catalog columns an operator (or an agent
// driving the admin API) may change through a partial update.
//
// It is deliberately narrower than the table: model_name is the routing key and
// id is the identity, so renaming goes through the full update where the
// duplicate check runs. Everything else that the plaza renders is patchable.
var PatchableModelFields = map[string]string{
	"description":       "string",
	"icon":              "string",
	"tags":              "csv",
	"vendor_id":         "int",
	"endpoints":         "object",
	"status":            "int",
	"sync_official":     "int",
	"name_rule":         "int",
	"context_length":    "int",
	"max_output_tokens": "int",
	"input_modalities":  "csv",
	"output_modalities": "csv",
	"capabilities":      "csv",
	"release_date":      "string",
	"sunset_date":       "string",
	"sort_order":        "int",
	"alias_of":          "string",
	"kind":              "string",
	"license":           "string",

	"auto_retire_pinned": "bool",
	"new_promo_kind":     "string",
	"new_promo_factor":   "float",
	"new_promo_days":     "int",
}

// PatchFieldNames returns the patchable fields sorted, for the schema endpoint
// and for error messages. Sorted so an agent sees a stable list.
func PatchFieldNames() []string {
	names := make([]string, 0, len(PatchableModelFields))
	for name := range PatchableModelFields {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// Patch merges against the locked row, even when the caller holds an old snapshot.
func (mi *Model) Patch(patch map[string]any) error {
	return mi.patch(nil, patch, false)
}

func (mi *Model) PatchNamed(expectedName string, patch map[string]any) error {
	return mi.patch(&expectedName, patch, false)
}

var (
	ErrPatchDryRun      = errors.New("patch dry run")
	ErrModelNameChanged = errors.New("model name changed; look up the model again")
)

func (mi *Model) ValidatePatch(patch map[string]any) error {
	return mi.patch(nil, patch, true)
}

func (mi *Model) ValidatePatchNamed(expectedName string, patch map[string]any) error {
	return mi.patch(&expectedName, patch, true)
}

func (mi *Model) patch(expectedName *string, patch map[string]any, dryRun bool) error {
	err := metadataTransaction(func(tx *gorm.DB) error {
		var current Model
		if err := lockForUpdate(tx).Where("id = ?", mi.Id).First(&current).Error; err != nil {
			return err
		}
		if expectedName != nil && current.ModelName != *expectedName {
			return ErrModelNameChanged
		}
		*mi = current
		if err := mi.ApplyPatch(patch); err != nil {
			return err
		}
		if err := updateModelTx(tx, mi, current.ModelName); err != nil {
			return err
		}
		if dryRun {
			return ErrPatchDryRun
		}
		return nil
	})
	if dryRun && errors.Is(err, ErrPatchDryRun) {
		return nil
	}
	return err
}

func UpsertModelMetaByName(name string, patch map[string]any, createIfMissing bool) (*Model, string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return nil, "", errors.New("Model name cannot be empty")
	}
	if utf8.RuneCountInString(name) > 128 {
		return nil, "", errors.New("Model name must not exceed 128 characters")
	}

	var m *Model
	var action string
	err := metadataTransaction(func(tx *gorm.DB) error {
		current, err := getModelByName(lockForUpdate(tx), name)
		switch {
		case err == nil:
			m, action = current, "updated"
		case createIfMissing && errors.Is(err, ErrModelContractModelNotFound):
			m, action = &Model{ModelName: name}, "created"
		default:
			return err
		}
		if err := m.ApplyPatch(patch); err != nil {
			return err
		}
		if current != nil {
			return updateModelTx(tx, m, name)
		}
		return insertModelMetaTx(tx, m)
	})
	if err != nil {
		return nil, "", err
	}
	return m, action, nil
}

// Match Model.Insert without re-entering metadataTransaction while holding its lock.
func insertModelMetaTx(tx *gorm.DB, m *Model) error {
	m.AliasOf = strings.TrimSpace(m.AliasOf)
	if err := validateCatalogFields(m); err != nil {
		return err
	}
	if err := ValidateMetadataValues(MetadataValues{Endpoints: m.Endpoints, Status: m.Status, NameRule: m.NameRule, SyncOfficial: m.SyncOfficial}); err != nil {
		return err
	}
	if err := m.validateUniqueName(tx); err != nil {
		return err
	}
	if err := validateModelVendor(tx, m.VendorID); err != nil {
		return err
	}
	if err := validateModelAlias(tx, m); err != nil {
		return err
	}
	now := common.GetTimestamp()
	m.CreatedTime, m.UpdatedTime = now, now
	status, syncOfficial := m.Status, m.SyncOfficial
	if err := tx.Create(m).Error; err != nil {
		return err
	}
	m.Status, m.SyncOfficial = status, syncOfficial
	return tx.Model(&Model{}).Where("id = ?", m.Id).Updates(map[string]any{"status": status, "sync_official": syncOfficial}).Error
}

// ApplyPatch merges a partial update into the row in memory.
func (mi *Model) ApplyPatch(patch map[string]any) error {
	if len(patch) == 0 {
		return fmt.Errorf("patch is empty")
	}
	for key, value := range patch {
		kind, ok := PatchableModelFields[key]
		if !ok {
			return fmt.Errorf("field %q is not patchable (patchable: %s)", key, strings.Join(PatchFieldNames(), ", "))
		}
		switch kind {
		case "int":
			n, err := patchInt(value)
			if err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
			switch key {
			case "vendor_id":
				mi.VendorID = n
			case "status":
				mi.Status = n
			case "sync_official":
				mi.SyncOfficial = n
			case "name_rule":
				mi.NameRule = n
			case "context_length":
				mi.ContextLength = n
			case "max_output_tokens":
				mi.MaxOutputTokens = n
			case "new_promo_days":
				mi.NewPromoDays = n
			case "sort_order":
				mi.SortOrder = n
			}
		case "bool":
			pinned, ok := value.(bool)
			if !ok {
				return fmt.Errorf("field %q: expected a boolean, got %T", key, value)
			}
			mi.AutoRetirePinned = pinned
		case "float":
			switch v := value.(type) {
			case float64:
				mi.NewPromoFactor = v
			case int:
				mi.NewPromoFactor = float64(v)
			default:
				return fmt.Errorf("field %q: expected a number, got %T", key, value)
			}
		case "object":
			raw, ok := value.(string)
			if !ok {
				encoded, err := common.Marshal(value)
				if err != nil {
					return fmt.Errorf("invalid endpoints: %w", err)
				}
				raw = string(encoded)
			}
			raw = strings.TrimSpace(raw)
			// ValidateModelEndpoints also accepts legacy arrays for PUT and sync.
			if strings.HasPrefix(raw, "[") {
				return fmt.Errorf("invalid endpoints: PATCH requires a JSON object, not an array")
			}
			mi.Endpoints = raw
		case "csv":
			csv, err := patchCSV(value)
			if err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
			switch key {
			case "tags":
				mi.Tags = csv
			case "input_modalities":
				mi.InputModalities = csv
			case "output_modalities":
				mi.OutputModalities = csv
			case "capabilities":
				mi.Capabilities = csv
			}
		default:
			s, err := patchString(value)
			if err != nil {
				return fmt.Errorf("field %q: %w", key, err)
			}
			switch key {
			case "description":
				mi.Description = s
			case "icon":
				mi.Icon = s
			case "release_date":
				mi.ReleaseDate = s
			case "new_promo_kind":
				mi.NewPromoKind = s
			case "sunset_date":
				mi.SunsetDate = s
			case "alias_of":
				mi.AliasOf = s
			case "kind":
				mi.Kind = s
			case "license":
				mi.License = s
			}
		}
	}
	return nil
}

func patchInt(value any) (int, error) {
	switch v := value.(type) {
	case float64:
		if v != float64(int(v)) {
			return 0, fmt.Errorf("expected an integer, got %v", v)
		}
		return int(v), nil
	case int:
		return v, nil
	default:
		return 0, fmt.Errorf("expected an integer, got %T", value)
	}
}

func patchString(value any) (string, error) {
	if value == nil {
		return "", nil
	}
	s, ok := value.(string)
	if !ok {
		return "", fmt.Errorf("expected a string, got %T", value)
	}
	return strings.TrimSpace(s), nil
}

// patchCSV accepts both shapes the console and a script naturally produce: an
// array of values, or the comma-separated string the column stores.
func patchCSV(value any) (string, error) {
	switch v := value.(type) {
	case nil:
		return "", nil
	case string:
		return strings.Join(splitTrimmed(v), ","), nil
	case []any:
		parts := make([]string, 0, len(v))
		for _, item := range v {
			s, ok := item.(string)
			if !ok {
				return "", fmt.Errorf("expected an array of strings, got %T inside", item)
			}
			if s = strings.TrimSpace(s); s != "" {
				parts = append(parts, s)
			}
		}
		return strings.Join(parts, ","), nil
	default:
		return "", fmt.Errorf("expected a string or an array of strings, got %T", value)
	}
}

func splitTrimmed(value string) []string {
	parts := make([]string, 0, strings.Count(value, ",")+1)
	for _, part := range strings.Split(value, ",") {
		if trimmed := strings.TrimSpace(part); trimmed != "" {
			parts = append(parts, trimmed)
		}
	}
	return parts
}
