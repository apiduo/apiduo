package model

import (
	"errors"
	"fmt"
	"sort"
	"strings"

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
	"alias_of":          "string",
	"kind":              "string",
	"license":           "string",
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
	return mi.patch(patch, false)
}

var ErrPatchDryRun = errors.New("patch dry run")

func (mi *Model) ValidatePatch(patch map[string]any) error {
	err := mi.patch(patch, true)
	if errors.Is(err, ErrPatchDryRun) {
		return nil
	}
	return err
}

func (mi *Model) patch(patch map[string]any, dryRun bool) error {
	return metadataTransaction(func(tx *gorm.DB) error {
		var current Model
		if err := lockForUpdate(tx).Where("id = ?", mi.Id).First(&current).Error; err != nil {
			return err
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
