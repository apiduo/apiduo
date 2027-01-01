package middleware

import "github.com/gin-gonic/gin"

// ApiduoAuthIPRateLimit returns an IP rate limiter using an apiduo-private mark so
// it never shares upstream's "CT" critical bucket with password login.
func ApiduoAuthIPRateLimit(maxRequests int, durationSeconds int64, mark string) gin.HandlerFunc {
	return rateLimitFactory(maxRequests, durationSeconds, mark)
}

// ApiduoAuthUserRateLimit returns a user-ID rate limiter (must be mounted AFTER UserAuth()).
func ApiduoAuthUserRateLimit(maxRequests int, durationSeconds int64, mark string) gin.HandlerFunc {
	return userRateLimitFactory(maxRequests, durationSeconds, mark)
}

// ApiduoAuthStrictJSONGuard enforces Content-Type: application/json for body-bearing requests
// and blocks requests carrying cross-site Origin headers outside the trusted origin set.
// Built as a small closure in controller to avoid import cycles with service, so this file
// only keeps PAT route declarations and limiter wrappers.

func init() {
	type entry struct {
		key  string
		rule accessTokenRouteRule
	}
	entries := []entry{
		{"GET /api/apiduo/auth/site-config", accessTokenAnyRule},
		{"GET /api/apiduo/auth/pow-challenge", accessTokenAnyRule},
		{"GET /api/apiduo/auth/me", accessTokenSessionRule},
		{"POST /api/apiduo/auth/sms/send", accessTokenAnyRule},
		{"POST /api/apiduo/auth/sms/verify", accessTokenAnyRule},
		{"POST /api/apiduo/auth/phone/sms/send", accessTokenSessionRule},
		{"POST /api/apiduo/auth/wechat/pending/sms/send", accessTokenAnyRule},
		{"POST /api/apiduo/auth/device/sms/send", accessTokenAnyRule},
		{"POST /api/apiduo/auth/device/verify", accessTokenAnyRule},
		{"POST /api/apiduo/auth/wechat/start", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/callback", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/sandbox-qr", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/proxy/status", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/proxy/authorize", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/proxy/callback", accessTokenAnyRule},
		{"POST /api/apiduo/auth/wechat/proxy/exchange", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/proxy/land", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/redeem", accessTokenAnyRule},
		{"POST /api/apiduo/auth/wechat/handoff", accessTokenAnyRule},
		{"POST /api/apiduo/auth/wechat/complete-bind-phone", accessTokenAnyRule},
		{"GET /api/apiduo/auth/wechat/pending-bind", accessTokenSessionRule},
		{"POST /api/apiduo/auth/wechat/pending-cancel", accessTokenSessionRule},
		{"POST /api/apiduo/auth/wechat/bind/start", accessTokenSessionRule},
		{"GET /api/apiduo/auth/wechat/bind/redeem", accessTokenAnyRule},
		{"POST /api/apiduo/auth/wechat/bind/confirm", accessTokenSessionRule},
		{"POST /api/apiduo/auth/wechat/unbind", accessTokenSessionRule},
		{"POST /api/apiduo/auth/step-up/sms/send", accessTokenSessionRule},
		{"POST /api/apiduo/auth/step-up/verify", accessTokenSessionRule},
		{"POST /api/apiduo/auth/step-up/passkey-prepare", accessTokenSessionRule},
		{"POST /api/apiduo/auth/step-up/exchange-proof", accessTokenSessionRule},
		{"POST /api/apiduo/auth/phone/bind", accessTokenSessionRule},
		{"POST /api/apiduo/auth/phone/rebind", accessTokenSessionRule},
		{"POST /api/apiduo/auth/phone/unbind", accessTokenSessionRule},
		{"POST /api/apiduo/auth/password/set-initial", accessTokenSessionRule},
		{"GET /api/apiduo/auth/admin/config", accessTokenSessionRule},
		{"PUT /api/apiduo/auth/admin/config", accessTokenSessionRule},
		{"GET /api/apiduo/auth/admin/credentials", accessTokenSessionRule},
		{"PUT /api/apiduo/auth/admin/credentials", accessTokenSessionRule},
		{"POST /api/apiduo/auth/admin/sms/test/prepare", accessTokenSessionRule},
		{"POST /api/apiduo/auth/admin/sms/test", accessTokenSessionRule},
		{"DELETE /api/apiduo/auth/admin/identities/:id", accessTokenSessionRule},
		{"GET /api/apiduo/auth/admin/users/:id/identities", accessTokenSessionRule},
		{"POST /api/apiduo/auth/admin/users/:id/phone/prepare", accessTokenSessionRule},
		{"PUT /api/apiduo/auth/admin/users/:id/phone", accessTokenSessionRule},
		{"GET /api/apiduo/auth/admin/identities/:id/prepare-unbind", accessTokenSessionRule},
		{"POST /api/apiduo/auth/admin/users/by-phone", accessTokenSessionRule},
	}
	for _, e := range entries {
		accessTokenRouteRules[e.key] = e.rule
	}
}
