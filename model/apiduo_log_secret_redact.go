package model

import "regexp"

// RedactLogSecrets strips credentials embedded in log Content strings before the
// row is persisted to MySQL / PostgreSQL / SQLite / ClickHouse (and to outboxes).
// Unlike display-time masking, redacting at write time protects against direct
// SQL / ClickHouse reads of raw log tables.
//
// Patterns are intentionally prefix-anchored (sk-, AKIA, LTAI, ark-, AIza, gh*_ ,
// Bearer, key/token/password query or JSON fields, PEM blocks) so normal error
// sentences, model names and request IDs are never mangled, and already-masked
// values (e.g. "sk-***") stay idempotent.
var (
	logRedactPEMRegex = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)

	logRedactPatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}`),
		regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{16,}`),
		regexp.MustCompile(`\bark-[A-Za-z0-9_-]{20,}`),
		regexp.MustCompile(`\bAKIA[0-9A-Z]{16}\b`),
		regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,}`),
		regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{35}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
		// Query parameters like ?key=... or &access_token=... or client_secret=...
		regexp.MustCompile(`(?i)([?&](?:api[_-]?key|key|access_token|refresh_token|client_secret|secret|password|token)=)[^\s&"'<>\\]{8,}`),
		// JSON-style credential fields inside stringified upstream error bodies
		regexp.MustCompile(`(?i)("(?:password|passwd|api_key|apiKey|client_secret|access_token|refresh_token|secret_key)"\s*:\s*")([^"\\]{6,})(")`),
	}

	logRedactReplacements = []string{
		`Bearer ***`,
		`sk-***`,
		`ark-***`,
		`AKIA***`,
		`LTAI***`,
		`AIza***`,
		`gh***_***`,
		`${1}***`,
		`${1}***${3}`,
	}
)

func RedactLogSecrets(s string) string {
	if s == "" {
		return s
	}
	// Fast-path: skip regex work on strings that cannot contain any token marker.
	// Every supported token family contains at least one of these substrings.
	if !containsSecretHint(s) {
		return s
	}
	s = logRedactPEMRegex.ReplaceAllString(s, `[REDACTED_PRIVATE_KEY]`)
	for i, re := range logRedactPatterns {
		s = re.ReplaceAllString(s, logRedactReplacements[i])
	}
	return s
}

func containsSecretHint(s string) bool {
	for _, marker := range []string{"sk-", "ark-", "AKIA", "LTAI", "AIza", "gh", "Bearer", "bearer", "key=", "Key=", "token=", "Token=", "secret=", "Secret=", "password", "PASSWORD", "-----BEGIN", "api_key", "apiKey"} {
		if containsASCII(s, marker) {
			return true
		}
	}
	return false
}

func containsASCII(s, sub string) bool {
	n, m := len(s), len(sub)
	if m == 0 {
		return true
	}
	if n < m {
		return false
	}
	for i := 0; i <= n-m; i++ {
		if s[i] == sub[0] && s[i:i+m] == sub {
			return true
		}
	}
	return false
}
