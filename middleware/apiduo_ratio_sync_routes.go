package middleware

// P0-a ratio-sync credential-egress protection:
// POST /api/ratio_sync/fetch drives outbound requests and can attach database
// channel credentials (OpenRouter Bearer key). Restrict it to browser Root
// sessions (accessTokenSessionRule) so neither scoped PATs (option:write) nor
// legacy PATs can invoke it. Overriding in place (rather than declaring a second
// entry) keeps AccessTokenRouteRuleKeys unique for router coverage tests.
func init() {
	accessTokenRouteRules["POST /api/ratio_sync/fetch"] = accessTokenSessionRule
}
