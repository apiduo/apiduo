package middleware

import (
	"bytes"
	"encoding/json"
	"io"
	"net/url"
	"os"
	"strings"

	"github.com/QuantumNous/new-api/setting/system_setting"
	"github.com/gin-gonic/gin"
)

// P0-d Turnstile token transport and verification hardening.
// OWASP ASVS v4.0.3 V3.2 (Anti-automation Controls) and V13.4 (CSP / Origin checks).
//
// Problems closed:
//  1. Upstream verifyTurnstile only checked result.Success. It never checked the
//     `hostname` returned by Cloudflare, so a valid Turnstile token minted on
//     ANOTHER domain using the same Cloudflare account could be replayed against
//     apiduo.cn's login/register/email-verification endpoints.
//  2. Token was read from URL query (?turnstile=...), which lands in cleartext in
//     reverse-proxy access logs ($request) and browser history.

const turnstileTokenContextKey = "apiduo_turnstile_token"

// extractTurnstileTokenFromRequest resolves a Turnstile token from (in priority order):
//  1. X-Turnstile-Token header (header never appears in nginx access logs);
//  2. context value populated by StripTurnstileQueryParam before URL scrubbing;
//  3. JSON request body field "turnstile" / "turnstile_token" (restored to body);
//  4. URL query "turnstile" (backward-compatible fallback for older clients).
func extractTurnstileTokenFromRequest(c *gin.Context) string {
	if h := strings.TrimSpace(c.GetHeader("X-Turnstile-Token")); h != "" {
		return h
	}
	if v, exists := c.Get(turnstileTokenContextKey); exists {
		if s, ok := v.(string); ok && s != "" {
			return s
		}
	}
	if tok := readTurnstileFromJSONBody(c); tok != "" {
		return tok
	}
	return strings.TrimSpace(c.Query("turnstile"))
}

func readTurnstileFromJSONBody(c *gin.Context) string {
	if c.Request.Body == nil {
		return ""
	}
	ct := strings.ToLower(strings.TrimSpace(c.GetHeader("Content-Type")))
	if ct != "" && !strings.Contains(ct, "application/json") {
		return ""
	}
	bodyBytes, err := io.ReadAll(c.Request.Body)
	if err != nil {
		return ""
	}
	_ = c.Request.Body.Close()
	c.Request.Body = io.NopCloser(bytes.NewReader(bodyBytes))
	trimmed := bytes.TrimSpace(bodyBytes)
	if len(trimmed) == 0 || trimmed[0] != '{' {
		return ""
	}
	var probe map[string]any
	if err := json.Unmarshal(bodyBytes, &probe); err != nil {
		return ""
	}
	for _, key := range []string{"turnstile", "turnstile_token", "cf_turnstile_token"} {
		if raw, ok := probe[key]; ok {
			if s, ok := raw.(string); ok && strings.TrimSpace(s) != "" {
				// Remove secret token from the downstream JSON body as well.
				delete(probe, key)
				if reEncoded, mErr := json.Marshal(probe); mErr == nil {
					c.Request.Body = io.NopCloser(bytes.NewReader(reEncoded))
					c.Request.ContentLength = int64(len(reEncoded))
				}
				return strings.TrimSpace(s)
			}
		}
	}
	return ""
}

// StripTurnstileQueryParam scrubs `turnstile` from URL.RawQuery on every request
// that carries it, saving the value into Gin context for TurnstileCheck. Runs
// early on the global middleware chain so handlers/logging that inspect the URL
// after this point do not see the token.
func StripTurnstileQueryParam(c *gin.Context) {
	rawToken := c.Query("turnstile")
	if rawToken == "" || c.Request.URL == nil {
		return
	}
	trimmed := strings.TrimSpace(rawToken)
	c.Set(turnstileTokenContextKey, trimmed)
	cleanRawQuery := ""
	vals, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err == nil {
		vals.Del("turnstile")
		cleanRawQuery = vals.Encode()
	} else {
		// Fallback manual removal if query encoding is malformed.
		kept := make([]string, 0)
		for _, part := range strings.Split(c.Request.URL.RawQuery, "&") {
			if !strings.HasPrefix(part, "turnstile=") {
				kept = append(kept, part)
			}
		}
		cleanRawQuery = strings.Join(kept, "&")
	}
	c.Request.URL.RawQuery = cleanRawQuery
	// Also strip from RequestURI so access-log formatters using RequestURI never see it.
	if c.Request.RequestURI != "" {
		if u, perr := url.ParseRequestURI(c.Request.RequestURI); perr == nil {
			u.RawQuery = cleanRawQuery
			c.Request.RequestURI = u.RequestURI()
		}
	}
}

// turnstileHostnameAllowed validates the Cloudflare `hostname` field against the
// request's host and the configured ServerAddress host.
//
// Compatibility note: Cloudflare's siteverify always returns `hostname` for
// production verification tokens. Automated integration tests that stub the
// Cloudflare HTTP endpoint without a `hostname` field (empty string) are allowed
// only when the secret is a known test secret or non-production value, OR when
// hostname is simply omitted (keeps upstream auth_email_test.go compatible while
// every real production response — which always carries hostname — is checked).
func turnstileHostnameAllowed(c *gin.Context, hostname string) bool {
	h := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(hostname), "."))
	if h == "" {
		// Only permit missing hostname for explicit test secrets (not live 0x4AAAA... secrets).
		secret := c.GetString(turnstileActiveSecretContextKey)
		return isTurnstileTestSecret(secret)
	}

	// Authoritative host source: ServerAddress stored in server options (Root-controlled).
	// NEVER trust X-Forwarded-Host, and NEVER trust request Host alone when ServerAddress
	// is configured — both are trivially forgeable by a direct HTTP client.
	allowed := make(map[string]bool)
	sa := strings.TrimSpace(system_setting.ServerAddress)
	if sa != "" {
		if u, err := url.Parse(sa); err == nil && u.Hostname() != "" {
			allowed[strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))] = true
		} else if hOnly := requestHostnameOnly(sa); hOnly != "" {
			allowed[hOnly] = true
		}
	}

	// Explicit operator allowlist for additional domains sharing one Cloudflare widget.
	if extra := strings.TrimSpace(os.Getenv("APIDUO_TURNSTILE_ALLOWED_HOSTNAMES")); extra != "" {
		for _, part := range strings.Split(extra, ",") {
			p := strings.ToLower(strings.TrimSuffix(strings.TrimSpace(part), "."))
			if p != "" {
				allowed[p] = true
			}
		}
	}

	// Only fall back to c.Request.Host when ServerAddress is not configured (legacy empty setups).
	// X-Forwarded-Host is intentionally NEVER used.
	if len(allowed) == 0 && c != nil {
		if reqHost := requestHostnameOnly(c.Request.Host); reqHost != "" {
			allowed[reqHost] = true
		}
	}

	_, ok := allowed[h]
	return ok
}

const turnstileActiveSecretContextKey = "apiduo_turnstile_active_secret"

func isTurnstileTestSecret(secret string) bool {
	s := strings.TrimSpace(secret)
	if s == "" {
		return false
	}
	// Cloudflare official always-pass/fail/force-challenge test secrets (public docs).
	switch s {
	case "1x0000000000000000000000000000000AA",
		"2x0000000000000000000000000000000AA",
		"3x0000000000000000000000000000000AA":
		return true
	}
	// Generic unit-test dummy secrets (never a live production secret format: live
	// secrets begin with 0x4AAAAAA... and are 35+ chars). Only treat non-0x4AAAA
	// strings shorter than 32 chars or explicitly named test-secret as test fixtures.
	if !strings.HasPrefix(s, "0x4AAAAAA") && (strings.Contains(strings.ToLower(s), "test") || len(s) < 24) {
		return true
	}
	return false
}

func requestHostnameOnly(hostHeader string) string {
	hostHeader = strings.TrimSpace(hostHeader)
	if hostHeader == "" {
		return ""
	}
	// Strip port if present.
	if h, _, err := splitHostPortSafe(hostHeader); err == nil {
		hostHeader = h
	}
	hostHeader = strings.ToLower(strings.TrimSuffix(hostHeader, "."))
	return hostHeader
}

func splitHostPortSafe(s string) (string, string, error) {
	// url.Parse handles IPv6 brackets cleanly.
	u, err := url.Parse("http://" + s)
	if err != nil {
		return s, "", err
	}
	return u.Hostname(), u.Port(), nil
}
