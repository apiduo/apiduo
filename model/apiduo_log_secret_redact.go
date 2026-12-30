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
		regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{12,20}\b`),
		regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,}`),
		regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{30,40}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
		// Query params (?key= / &token=) AND inline key=value pairs in upstream
		// error messages (e.g. "auth failed: secret_key=xxx; password=yyy").
		// Key prefix allows ? & whitespace quote ( { ; or start of string so
		// model_name= / request_id= style normal fields are untouched.
		regexp.MustCompile(`(?i)((?:[?&\s"'(;,{]|^)(?:api[_-]?key|key|secret[_-]?key|access[_-]?key|access_token|refresh_token|id_token|client_secret|secret|password|passwd|token|auth_token)=)[^\s&"'<>\\;]{6,}`),
		// JSON or JSON-escaped-inside-string at arbitrary escaping depth
		// ("password":"..." / \"password\":\"...\" / \\"secret_key\\":\\"...\\")
		regexp.MustCompile(`(?i)((?:\\+)?"(?:password|passwd|api_key|apiKey|client_secret|access_token|refresh_token|secret_key|secretKey)(?:\\+)?"\s*:\s*(?:\\+)?")([^"\\]{4,})((?:\\+)?")`),
		// Colon-separated strong credential fields in upstream error lines (password: xxx / api_key: xxx),
		// deliberately excluding generic 'token:' which appears in normal prose like "token: invalid".
		regexp.MustCompile(`(?i)((?:[\s"';({]|^)(?:password|passwd|secret_key|client_secret)\s*:\s+)[^\s"',;{}]{6,}`),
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
		`${1}***`,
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
	for _, marker := range []string{"sk-", "ark-", "AKIA", "ASIA", "LTAI", "AIza", "gh", "Bearer", "bearer", "key=", "Key=", "KEY=", "token=", "Token=", "TOKEN=", "secret", "Secret", "SECRET", "password", "passwd", "PASSWORD", "-----BEGIN"} {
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
