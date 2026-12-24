package controller

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestStripeLegacyReferenceShapeAndAmount(t *testing.T) {
	sha := strings.Repeat("a1", 20)
	assert.True(t, isLegacyStripeReference("ref_"+sha))
	assert.True(t, isLegacyStripeReference("sub_ref_"+sha))
	assert.False(t, isLegacyStripeReference("stripe_0123456789abcdef"))
	assert.False(t, isLegacyStripeReference("ref_short"))
	assert.False(t, isLegacyStripeReference("ref_"+strings.Repeat("zz", 20)))
	assert.False(t, isLegacyStripeReference(""))

	assert.True(t, stripeAmountMatches(9.99, 999))
	assert.True(t, stripeAmountMatches(50, 5000))
	assert.False(t, stripeAmountMatches(9.99, 100))
	assert.False(t, stripeAmountMatches(0, 0))
}
