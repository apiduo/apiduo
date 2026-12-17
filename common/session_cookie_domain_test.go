package common

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestInitSessionCookieSettingsDomainValidation(t *testing.T) {
	t.Setenv("SESSION_COOKIE_SECURE", "")
	t.Setenv("SESSION_COOKIE_TRUSTED_URL", "")
	t.Setenv("SESSION_COOKIE_DOMAIN", "")
	t.Setenv(ApiduoCodingHostsEnv, "")

	// Domain without secure mode must fail fast instead of being ignored.
	t.Setenv("SESSION_COOKIE_DOMAIN", ".example.com")
	assert.ErrorContains(t, InitSessionCookieSettings(), "SESSION_COOKIE_DOMAIN requires SESSION_COOKIE_SECURE=true")

	for _, invalid := range []string{
		"example",             // single label
		"com",                 // single label public suffix style
		"127.0.0.1",           // IP
		"localhost",           // localhost
		"https://example.com", // scheme
		"example.com:443",     // port
		"example.com/path",    // path
		"*.example.com",       // wildcard
		"exa mple.com",        // whitespace
		"-example.com",        // leading hyphen
		"example-.com",        // trailing hyphen
		"example..com",        // empty label
		".",                   // dot only
	} {
		t.Run("invalid "+invalid, func(t *testing.T) {
			t.Setenv("SESSION_COOKIE_SECURE", "true")
			t.Setenv("SESSION_COOKIE_TRUSTED_URL", "https://main.example.com")
			t.Setenv("SESSION_COOKIE_DOMAIN", invalid)
			assert.Error(t, InitSessionCookieSettings())
		})
	}
}

func TestInitSessionCookieSettingsDomainConstraints(t *testing.T) {
	t.Setenv("SESSION_COOKIE_SECURE", "true")
	t.Setenv("SESSION_COOKIE_DOMAIN", ".Example.COM")
	t.Setenv(ApiduoCodingHostsEnv, "coding.example.com,main.example.com:8443")
	t.Setenv("SESSION_COOKIE_TRUSTED_URL", "https://main.example.com, https://coding.example.com:8443")
	require.NoError(t, InitSessionCookieSettings())
	assert.Equal(t, "example.com", SessionCookieDomain)
	assert.Equal(t, []string{"https://main.example.com", "https://coding.example.com:8443"}, SessionCookieTrustedURLs)
	t.Cleanup(func() {
		SessionCookieDomain = ""
		SessionCookieSecure = false
		SessionCookieTrustedURLs = nil
	})

	// A coding host outside the cookie domain breaks subdomain sharing (and
	// would let an unrelated domain ride the shared cookie).
	t.Setenv("SESSION_COOKIE_DOMAIN", "example.com")
	t.Setenv(ApiduoCodingHostsEnv, "coding.other.com")
	t.Setenv("SESSION_COOKIE_TRUSTED_URL", "https://main.example.com")
	assert.ErrorContains(t, InitSessionCookieSettings(), "outside SESSION_COOKIE_DOMAIN")

	// Suffix-only match must not pass ("evil-example.com" is not under example.com).
	t.Setenv(ApiduoCodingHostsEnv, "evil-example.com")
	assert.ErrorContains(t, InitSessionCookieSettings(), "outside SESSION_COOKIE_DOMAIN")

	// Trusted origin host is also constrained to the cookie domain.
	t.Setenv(ApiduoCodingHostsEnv, "coding.example.com")
	t.Setenv("SESSION_COOKIE_TRUSTED_URL", "https://main.example.com,https://evil.test")
	assert.ErrorContains(t, InitSessionCookieSettings(), "outside SESSION_COOKIE_DOMAIN")

	// Equal to the cookie domain is allowed (bare domain).
	t.Setenv("SESSION_COOKIE_DOMAIN", "example.com")
	t.Setenv(ApiduoCodingHostsEnv, "example.com")
	t.Setenv("SESSION_COOKIE_TRUSTED_URL", "https://example.com")
	require.NoError(t, InitSessionCookieSettings())
	assert.Equal(t, "example.com", SessionCookieDomain)
}
