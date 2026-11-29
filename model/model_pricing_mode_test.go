package model

import (
	"testing"

	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
)

// The pricing sheet writes billing_expr without a second switch, so the
// effective mode must follow the expression; otherwise the sheet reports a
// ratio-priced model while relay charges its formula.
func TestEffectivePricingTreatsSavedExpressionAsTiered(t *testing.T) {
	const expression = `tier("base", u("seconds") * u("factor") * 0.02)`
	values := map[string]map[string]any{
		"ModelRatio":                   {"expr-only-model": 1.0},
		"billing_setting.billing_expr": {"expr-only-model": expression},
	}

	effective := effectiveModelPricing(values, "expr-only-model")
	assert.Equal(t, billing_setting.BillingModeTieredExpr, effective["billing_setting.billing_mode"])
	assert.Equal(t, expression, effective["billing_setting.billing_expr"])

	// An explicit mode still wins, so a stored formula can be kept as reference
	// while the model is charged by ratio again.
	values["billing_setting.billing_mode"] = map[string]any{"expr-only-model": billing_setting.BillingModeRatio}
	assert.Equal(t, billing_setting.BillingModeRatio, effectiveModelPricing(values, "expr-only-model")["billing_setting.billing_mode"])

	// A blank expression is not a statement.
	values["billing_setting.billing_expr"] = map[string]any{"expr-only-model": "  "}
	values["billing_setting.billing_mode"] = map[string]any{}
	assert.NotContains(t, effectiveModelPricing(values, "expr-only-model"), "billing_setting.billing_mode")
}
