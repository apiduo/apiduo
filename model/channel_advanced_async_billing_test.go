package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// The per-channel billing mode was retired: it reinterpreted one model price as
// a call price or a second price, so the same model cost different amounts
// depending on which channel served it. A saved config that still carries it
// must be rejected rather than silently read as per-call.
func TestValidateAdvancedAsyncBillingFieldsRejectsRetiredKeys(t *testing.T) {
	cases := []struct {
		name     string
		settings string
		want     string
	}{
		{"mode is retired", `{"advanced_async":{"billing":{"mode":"per_second"}}}`, "mode"},
		{"models is retired", `{"advanced_async":{"billing":{"models":{"video":"per_token"}}}}`, "models"},
		{"both are named", `{"advanced_async":{"billing":{"mode":"per_call","models":{"video":"per_token"}}}}`, "mode and models"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateAdvancedAsyncBillingFields(tc.settings)
			require.Error(t, err)
			assert.Contains(t, err.Error(), tc.want)
			assert.Contains(t, err.Error(), "billing expression")
		})
	}
}

func TestValidateAdvancedAsyncBillingFieldsAcceptsFacts(t *testing.T) {
	cases := map[string]string{
		"empty settings":       "",
		"no billing block":     `{"advanced_async":{"protocol":"ark"}}`,
		"blank mode":           `{"advanced_async":{"billing":{"mode":""}}}`,
		"empty models":         `{"advanced_async":{"billing":{"models":{}}}}`,
		"path and fallbacks":   `{"advanced_async":{"billing":{"duration_path":["duration"],"default_seconds":5,"token_fallback_price":0.5}}}`,
		"factors are retained": `{"advanced_async":{"billing":{"factors":[{"key":"resolution","path":["resolution"],"values":{"720p":2}}]}}}`,
		"unparsable body":      `not-json`,
	}
	for name, settings := range cases {
		t.Run(name, func(t *testing.T) {
			assert.NoError(t, validateAdvancedAsyncBillingFields(settings))
		})
	}
}

// A retired key nested somewhere else must not be mistaken for the billing one.
func TestValidateAdvancedAsyncBillingFieldsIgnoresOtherBlocks(t *testing.T) {
	settings := `{"advanced_async":{"query":{"mode":"GET"},"billing":{"duration_path":["duration"]}}}`
	assert.NoError(t, validateAdvancedAsyncBillingFields(settings))
}
