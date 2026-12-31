package router

import (
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/middleware"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestApiduoAuthRoutesDeclaredWithCorrectPATRules(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	expectedSession := map[string]bool{}
	expectedAny := map[string]bool{}
	seenAuthRoutes := 0

	for _, rt := range engine.Routes() {
		if !strings.HasPrefix(rt.Path, "/api/apiduo/auth/") {
			continue
		}
		seenAuthRoutes++
		key := rt.Method + " " + rt.Path
		rule, ok := middleware.AccessTokenRouteRule(key)
		require.True(t, ok, "route %s must have PAT rule declared", key)
		switch rule.Kind() {
		case "session":
			expectedSession[key] = true
		case "any":
			expectedAny[key] = true
		default:
			t.Fatalf("unexpected PAT rule kind %q for %s", rule.Kind(), key)
		}
	}
	assert.GreaterOrEqual(t, seenAuthRoutes, 31, "all apiduo auth routes must be unconditionally registered")
	assert.Contains(t, expectedSession, "POST /api/apiduo/auth/phone/rebind")
	assert.Contains(t, expectedSession, "POST /api/apiduo/auth/password/set-initial")
	assert.Contains(t, expectedAny, "POST /api/apiduo/auth/sms/send")
	assert.Contains(t, expectedAny, "GET /api/apiduo/auth/wechat/callback")
}

func TestApiduoAdminIdentityRoutesRequireSessionPATRule(t *testing.T) {
	engine := newAccessTokenScopeTestEngine(t)
	seen := 0
	for _, rt := range engine.Routes() {
		if strings.HasPrefix(rt.Path, "/api/apiduo/auth/admin/") {
			seen++
			key := rt.Method + " " + rt.Path
			rule, ok := middleware.AccessTokenRouteRule(key)
			require.True(t, ok, key)
			assert.Equal(t, "session", rule.Kind(), key)
		}
	}
	assert.GreaterOrEqual(t, seen, 5)
}
