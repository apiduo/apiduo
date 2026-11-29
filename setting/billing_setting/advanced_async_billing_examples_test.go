package billing_setting_test

import (
	"testing"

	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The three price shapes a type-8001 channel can charge, written the way the
// docs show them. This pins that each one compiles against the built-in fact
// table and evaluates to the amount an operator would compute by hand.
func TestAdvancedAsyncBillingExamplesForThreeModes(t *testing.T) {
	schema := billing_setting.AdvancedAsyncUsageSchema()
	cases := []struct {
		name    string
		expr    string
		facts   map[string]any
		want    float64
		matched string
	}{
		{
			name:    "per call",
			expr:    `tier("request", u("count") * 0.10)`,
			facts:   map[string]any{"count": 1.0, "tokens": 0.0, "factor": 1.0},
			want:    0.10,
			matched: "request",
		},
		{
			name:    "per second with a resolution factor",
			expr:    `tier("base", u("seconds") * u("factor") * 0.02)`,
			facts:   map[string]any{"count": 1.0, "tokens": 0.0, "seconds": 5.0, "factor": 2.0},
			want:    0.20,
			matched: "base",
		},
		{
			name:    "per token, falling back to a call price without usage",
			expr:    `u("tokens") > 0 ? tier("token", u("tokens") * 0.98 / 1000000) : tier("call", u("count") * 0.10)`,
			facts:   map[string]any{"count": 1.0, "tokens": 120000.0, "factor": 1.0},
			want:    0.1176,
			matched: "token",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			require.NoError(t, billing_setting.SmokeTestTaskExpr(tc.expr, schema))
			assert.True(t, billing_setting.TaskExprCompatible(tc.expr, schema))

			cost, trace, err := billingexpr.RunExprWithRequest(tc.expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: tc.facts})
			require.NoError(t, err)
			assert.InDelta(t, tc.want, cost, 1e-9)
			assert.Equal(t, tc.matched, trace.MatchedTier)
		})
	}
}

// Without the vendor's token count the token branch must still produce the
// call price; saving enforces this (TaskTokenPriceNeedsFallback), so the shape
// checked here is the one that passes both gates.
func TestAdvancedAsyncTokenPriceFallsBackWithoutUsage(t *testing.T) {
	expr := `u("tokens") > 0 ? tier("token", u("tokens") * 0.98 / 1000000) : tier("call", u("count") * 0.10)`
	require.NoError(t, billing_setting.TaskTokenPriceNeedsFallback(expr))

	cost, trace, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: map[string]any{
		"count": 1.0, "tokens": 0.0, "factor": 1.0,
	}})
	require.NoError(t, err)
	assert.InDelta(t, 0.10, cost, 1e-9)
	assert.Equal(t, "call", trace.MatchedTier)
}

// Adding two tiers is accepted and the amounts are summed, but the traced tier
// reports only the last one, so the settlement audit cannot tell which branch
// priced the task. The docs therefore show a ternary; this test records the
// behaviour so nobody adopts the sum by mistake.
func TestAdvancedAsyncPriceAddingTwoTiersLosesTheTierLabel(t *testing.T) {
	expr := `tier("tokens", u("tokens") * 0.98 / 1000000) + tier("base", 0.10)`
	cost, trace, err := billingexpr.RunExprWithRequest(expr, billingexpr.TokenParams{}, billingexpr.RequestInput{Usage: map[string]any{
		"count": 1.0, "tokens": 120000.0, "factor": 1.0,
	}})
	require.NoError(t, err)
	assert.InDelta(t, 0.2176, cost, 1e-9)
	assert.Equal(t, "base", trace.MatchedTier, "only the last tier is named in the audit")
}
