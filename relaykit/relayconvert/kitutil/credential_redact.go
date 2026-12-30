package kitutil

import "github.com/MoeForge/moego/regexp"

// Token-family credential redaction at the presentation/error boundary.
// Prefix-anchored so ordinary words, model names and request IDs are untouched.

var credentialTokenPatterns = []*regexp.Regexp{
	regexp.MustCompile(`(?i)\bBearer\s+[A-Za-z0-9._~+/=-]{16,}`),
	regexp.MustCompile(`\bsk-(?:proj-)?[A-Za-z0-9_-]{16,}`),
	regexp.MustCompile(`\bark-[A-Za-z0-9_-]{20,}`),
	regexp.MustCompile(`\b(?:AKIA|ASIA)[0-9A-Z]{12,20}\b`),
	regexp.MustCompile(`\bLTAI[A-Za-z0-9]{12,}`),
	regexp.MustCompile(`\bAIza[A-Za-z0-9_-]{30,40}\b`),
	regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{20,}`),
	regexp.MustCompile(`(?i)((?:[?&]key|(?:[?&\s"'(;,{]|^)(?:api[_-]?key|secret[_-]?key|access[_-]?key|access_token|refresh_token|id_token|client_secret|secret|password|passwd|token|auth_token))=)[^\s&"'<>\\;]{6,}`),
	regexp.MustCompile(`(?i)((?:\\+)?"(?:password|passwd|api[_-]?key|apiKey|client_secret|access_token|refresh_token|id_token|auth_token|secret_key|secretKey)(?:\\+)?"\s*:\s*(?:\\+)?")([^"\\]{4,})((?:\\+)?")`),
	regexp.MustCompile(`(?i)((?:[\s"';({]|^)(?:password|passwd|secret_key|client_secret)\s*:\s+)[^\s"',;{}]{6,}`),
}

var credentialTokenReplacements = []string{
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

var credentialPEMRegex = regexp.MustCompile(`(?s)-----BEGIN [A-Z0-9 ]*PRIVATE KEY-----.*?-----END [A-Z0-9 ]*PRIVATE KEY-----`)

// MaskCredentialTokens strips recognizable API keys and credentials from text
// before it is shown to console users or written to logs.
func MaskCredentialTokens(s string) string {
	if s == "" {
		return s
	}
	lower := toLowerASCII(s)
	hasHint := false
	for _, m := range []string{"sk-", "ark-", "akia", "asia", "ltai", "aiza", "gh", "bearer", "key", "pass", "secret", "token", "-----begin"} {
		if containsSubstr(lower, m) {
			hasHint = true
			break
		}
	}
	if !hasHint {
		return s
	}
	s = credentialPEMRegex.ReplaceAllString(s, `[REDACTED_PRIVATE_KEY]`)
	for i, re := range credentialTokenPatterns {
		s = re.ReplaceAllString(s, credentialTokenReplacements[i])
	}
	return s
}

func toLowerASCII(s string) string {
	b := []byte(s)
	changed := false
	for i := range b {
		if b[i] >= 'A' && b[i] <= 'Z' {
			b[i] += 'a' - 'A'
			changed = true
		}
	}
	if !changed {
		return s
	}
	return string(b)
}

func containsSubstr(s, sub string) bool {
	if len(sub) == 0 || len(s) < len(sub) {
		return len(sub) == 0
	}
	for i := 0; i <= len(s)-len(sub); i++ {
		if s[i:i+len(sub)] == sub {
			return true
		}
	}
	return false
}
