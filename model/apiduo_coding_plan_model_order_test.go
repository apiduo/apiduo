package model

import (
	"fmt"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestNormalizeCodingPlanModelOrder(t *testing.T) {
	got, err := NormalizeCodingPlanModelOrder([]string{" Qwen4-Max ", "", "qwen4-max", "kimi-k3.2-flash"})
	require.NoError(t, err)
	assert.Equal(t, []string{"qwen4-max", "kimi-k3.2-flash"}, got, "去空白、转小写、去重并保持顺序")

	got, err = NormalizeCodingPlanModelOrder(nil)
	require.NoError(t, err)
	assert.NotNil(t, got)
	assert.Empty(t, got, "允许清空")

	_, err = NormalizeCodingPlanModelOrder([]string{"qwen*"})
	assert.ErrorContains(t, err, `Model name cannot contain "*" or spaces`)
	_, err = NormalizeCodingPlanModelOrder([]string{"a b"})
	assert.ErrorContains(t, err, `Model name cannot contain "*" or spaces`)
	_, err = NormalizeCodingPlanModelOrder([]string{strings.Repeat("a", 129)})
	assert.ErrorContains(t, err, "Model name must be 128 characters or fewer")

	many := make([]string, 0, 201)
	for i := 0; i < 201; i++ {
		many = append(many, fmt.Sprintf("model-%d", i))
	}
	_, err = NormalizeCodingPlanModelOrder(many)
	assert.ErrorContains(t, err, "At most 200 models can be ordered")
}
