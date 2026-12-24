package controller

import (
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
)

func TestProjectTokenModelNames(t *testing.T) {
	gin.SetMode(gin.TestMode)
	newCtx := func(mapping map[string]string, passthrough bool) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		if mapping != nil {
			c.Set("token_model_mapping", mapping)
		}
		c.Set("token_model_mapping_passthrough", passthrough)
		return c
	}
	names := []string{"alpha", "beta", "gamma"}

	// 严格模式：只列目标可见的别名。
	c := newCtx(map[string]string{"my-alpha": "alpha", "missing": "nope"}, false)
	got, aliasTarget := projectTokenModelNames(c, names)
	assert.Equal(t, []string{"my-alpha"}, got)
	assert.Equal(t, map[string]string{"my-alpha": "alpha"}, aliasTarget)
	assert.True(t, tokenModelMappingStrict(c))

	// 透传：别名在前、其余目录名随后，作为别名键的目录名不重复出现。
	c = newCtx(map[string]string{"beta": "alpha", "my-alpha": "alpha"}, true)
	got, _ = projectTokenModelNames(c, names)
	assert.Equal(t, []string{"beta", "my-alpha", "alpha", "gamma"}, got)
	assert.False(t, tokenModelMappingStrict(c))

	// 无映射保持原列表。
	c = newCtx(nil, false)
	got, aliasTarget = projectTokenModelNames(c, names)
	assert.Equal(t, names, got)
	assert.Nil(t, aliasTarget)
	assert.False(t, tokenModelMappingStrict(c))
}
