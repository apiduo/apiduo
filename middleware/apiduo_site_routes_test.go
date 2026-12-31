package middleware

import "testing"

func TestSiteMatrixAccessTokenRules(t *testing.T) {
	cases := map[string]string{
		"GET /api/apiduo/admin/site-matrix/guide":          "site:read",
		"GET /api/apiduo/admin/site-matrix/schema":         "site:read",
		"GET /api/apiduo/admin/site-matrix/health":         "site:read",
		"GET /api/apiduo/admin/sites":                      "site:read",
		"GET /api/apiduo/admin/sites/:site_key":            "site:read",
		"POST /api/apiduo/admin/sites/:site_key/preflight": "site:read",
		"POST /api/apiduo/admin/sites":                     "site:write",
		"PUT /api/apiduo/admin/sites/:site_key/draft":      "site:write",
		"POST /api/apiduo/admin/sites/:site_key/publish":   "site:write",
		"POST /api/apiduo/admin/sites/:site_key/rollback":  "site:write",
		"POST /api/apiduo/admin/sites/:site_key/enabled":   "site:write",
		"POST /api/apiduo/admin/sites/:site_key/plans":     "site:write",
	}
	for key, scope := range cases {
		rule, ok := AccessTokenRouteRule(key)
		if !ok || rule.kind != accessTokenRuleScope || rule.scope != scope {
			t.Errorf("route %s: got %+v ok=%v, want scope %s", key, rule, ok, scope)
		}
	}
}
