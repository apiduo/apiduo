package model

import (
	"sort"
	"strings"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
)

// TaskPricePreview is a display-only computed USD baseline for a task billing
// expression. It never participates in quota reservation or settlement.
type TaskPricePreview struct {
	Label string         `json:"label"`
	Facts map[string]any `json:"facts"`
	Cost  float64        `json:"cost"` // USD, computed via billingexpr.RunExprWithRequest
}

// taskUsageBaselineExamples builds baseline {label, facts} vectors for task
// models whose expression declares usage keys (typically type 8001 channels or
// alias models without native plugin examples) and computes task_price_preview.
func taskUsageBaselineExamples(expr string, schema map[string]jsplugin.UsageFieldSchema) ([]jsplugin.UsageExample, []TaskPricePreview) {
	if strings.TrimSpace(expr) == "" {
		return nil, nil
	}
	used := billingexpr.UsedUsageKeys(expr)
	if len(used) == 0 {
		return nil, nil
	}
	// Only fill examples for vectors expressible purely over schema keys (avoid u() unknown keys failing).
	keys := make([]string, 0, len(schema))
	for k := range schema {
		if used[k] {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	if len(keys) == 0 {
		return nil, nil
	}

	var examples []jsplugin.UsageExample
	var previews []TaskPricePreview
	add := func(label string, facts map[string]any) {
		for k := range used {
			if _, ok := facts[k]; !ok {
				// Fill any non-schema used u() key with its schema type or default numeric 1/0.
				if field, ok := schema[k]; ok {
					facts[k] = baselineValueForField(field)
				} else if k == "factor" {
					facts[k] = float64(1)
				} else {
					facts[k] = float64(0)
				}
			}
		}
		// Guard against boolean u() conditions evaluating false on our baseline.
		filled := map[string]any{}
		for k, v := range facts {
			filled[k] = v
		}
		// Run once to verify expression evaluates cleanly.
		if _, _, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: filled}); err != nil {
			return
		}
		examples = append(examples, jsplugin.UsageExample{Label: label, Facts: filled})
		// Compute USD baseline separately with TaskUsageBilling semantics (raw cost = USD).
		cost, _, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: filled})
		if err == nil && cost >= 0 {
			previews = append(previews, TaskPricePreview{Label: label, Facts: filled, Cost: cost})
		}
	}

	// Sample 1: default / baseline vector.
	base := map[string]any{}
	for _, k := range keys {
		base[k] = baselineValueForField(schema[k])
	}
	add("Baseline", base)

	// Sample 2: if numeric seconds / count present, show a multi-second / multi-count variant.
	alt := map[string]any{}
	for k, v := range base {
		alt[k] = v
	}
	if _, ok := schema["seconds"]; ok {
		alt["seconds"] = float64(10)
		if len(previews) == 0 || len(examples) < 2 {
			add("10s", alt)
		}
	} else if _, ok := schema["count"]; ok {
		alt["count"] = float64(2)
		if len(examples) < 2 {
			add("×2", alt)
		}
	}
	return examples, previews
}

func baselineValueForField(field jsplugin.UsageFieldSchema) any {
	if len(field.Enum) > 0 {
		return field.Enum[0]
	}
	if field.Type == "boolean" {
		return true
	}
	return float64(1)
}

// MetadataSnapshotEpoch returns a monotonic-ish timestamp for the current pricing
// snapshot so MCP catalog caching invalidates within 1s when contracts change.
func MetadataSnapshotEpoch() int64 {
	snap := currentPricing()
	if snap == nil {
		return 0
	}
	return snap.builtAt.UnixNano()
}
