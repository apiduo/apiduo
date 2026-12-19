package middleware

import (
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"testing"
)

func TestModelContractRouteScopes(t *testing.T) {
	for key, want := range map[string]string{
		"GET /api/apiduo/model-contracts/templates":   "model:read",
		"GET /api/apiduo/model-contracts":             "model:read",
		"POST /api/apiduo/model-contracts/preview":    "model:read",
		"PUT /api/apiduo/model-contracts/:modelId":    "model:write",
		"DELETE /api/apiduo/model-contracts/:modelId": "model:write",
		"GET /api/apiduo/model-authoring/gaps":        "model:read",
		"GET /api/apiduo/model-authoring/guide":       "model:read",
		"POST /api/models/upsert":                     "model:write",
	} {
		rule, ok := AccessTokenRouteRule(key)
		require.True(t, ok, key)
		assert.Equal(t, want, rule.Scope(), key)
	}
}
