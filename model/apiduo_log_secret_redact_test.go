package model

import (
	"os"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestRedactLogSecretsMasksCredentialsAcrossFormats(t *testing.T) {
	cases := []struct {
		name  string
		input string
		want  string
		notIn []string
	}{
		{
			name:  "openai project key",
			input: `upstream failed: invalid api key sk-proj-AbCdEfGhIjKlMnOpQrStUvWx1234567890`,
			notIn: []string{"AbCdEfGhIjKlMnOpQrStUvWx1234567890"},
			want:  "sk-***",
		},
		{
			name:  "bearer header echo",
			input: `header Authorization: Bearer sk-live-9876543210abcdefghijklmnopqrstuvwxyz`,
			notIn: []string{"9876543210abcdefghij"},
			want:  "Bearer ***",
		},
		{
			name:  "aws access key and aliyun key",
			input: `AKIAIOSFODNN7EXAMPLE or LTAI5tABCDEFGHIJKLMNOP`,
			notIn: []string{"AKIAIOSFODNN7EXAMPLE", "LTAI5tABCDEFGHIJKLMNOP"},
			want:  "AKIA***",
		},
		{
			name:  "google and github token",
			input: `key AIzaSyA1234567890abcdefghijklmnopqrstuv and ghp_1234567890abcdefghijklmnopqrst`,
			notIn: []string{"AIzaSyA1234567890abcdefg", "ghp_1234567890abcdefghij"},
			want:  "AIza***",
		},
		{
			name:  "query parameters",
			input: `GET https://api.example.com/v1/models?key=supersecret123456789&model=gpt&access_token=anothersecret123456 HTTP/1.1`,
			notIn: []string{"supersecret123456789", "anothersecret123456"},
			want:  "model=gpt",
		},
		{
			name:  "json error body with password and api_key",
			input: `upstream response: {"error":"auth failed","password":"MyDbRootPassword123","api_key":"sk-hidden999999999999999999"}`,
			notIn: []string{"MyDbRootPassword123", "sk-hidden999999999999999999"},
			want:  `"api_key":"***"`,
		},
		{
			name:  "private key block",
			input: "error: bad key\n-----BEGIN RSA PRIVATE KEY-----\nMIIEpAIBAAKCAQEA1234567890\n-----END RSA PRIVATE KEY----- tail",
			notIn: []string{"MIIEpAIBAAKCAQEA1234567890"},
			want:  "[REDACTED_PRIVATE_KEY]",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := RedactLogSecrets(tc.input)
			assert.Contains(t, out, tc.want)
			for _, secret := range tc.notIn {
				assert.NotContains(t, out, secret, "secret must not remain in stored log")
			}
			// Idempotent: redacting twice yields the same output
			assert.Equal(t, out, RedactLogSecrets(out), "redaction must be idempotent")
		})
	}
}

func TestRedactLogSecretsPreservesNormalErrorMessagesAndModelNames(t *testing.T) {
	normal := []string{
		`status_code=429, {"error":{"message":"Rate limit reached for gpt-5.2 in organization org-xyz on tokens per min","type":"tokens_rate_limit","code":"rate_limit_exceeded"}}`,
		`status_code=404, {"error":{"message":"The model kimi-k2.5-turbo does not exist","code":"model_not_found"}}`,
		`status_code=403, Request failed because of network timeout after 15s; retry in 30s`,
		`quota insufficient: remaining 12000, required 25000`,
		`上游密钥额度不足`,
	}
	for _, s := range normal {
		assert.Equal(t, s, RedactLogSecrets(s), "normal error/log text must not be altered")
	}
}

func TestNormalizeLogTextFieldsRedactsOnlyContentNotBillingOrIdentityFields(t *testing.T) {
	log := &Log{
		UserId:    42,
		Username:  "alice",
		TokenName: "my-sk-KeyName", // TokenName is a user's label; leave field alone except UTF8 check
		ModelName: "gpt-5.2",
		Type:      LogTypeError,
		Content:   `{"message":"Invalid API key: sk-1234567890abcdefghijklmnopqrstuvwxyz","password":"hunter2password123"}`,
		Other:     `{"admin_info":{"request_id":"req-1"}}`,
	}
	normalizeLogTextFields(log)
	require.True(t, strings.Contains(log.Content, "sk-***"))
	assert.NotContains(t, log.Content, "1234567890abcdefghij")
	// Ensure Other field structure is untouched (no malformed JSON)
	var m map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &m))
}

func TestRedactLogSecretsRealUpstreamErrorSamples(t *testing.T) {
	// Real shape captured during local E2E against an upstream that echoes secrets:
	// bare key=value pairs (no leading ?/&), secret_key=..., password=..., ASIA keys,
	// and JSON bodies with spaced keys.
	in := `status_code=401, Upstream rejected credential sk-proj-AbCdEfGhIjKlMnOpQrStUvWx1234567890 and AKIAE2E1234567890ABCD via https://up.example.com/v1?api_key=E2EQuerySecret987654321; auth_header Bearer e2eBearerTokenABCDEFGH12345678; secret_key=SECKEY_e2e_998877665544 password=E2EPasswordPlain12345 {"api_key": "sk-liveE2EJsonBodyKey1234567890abcd", "client_secret": "clientsecret123456"} ASIA1234567890ABCDEF`
	out := RedactLogSecrets(in)
	for _, secret := range []string{
		"sk-proj-AbCdEfGhIjKlMnOpQrStUvWx1234567890",
		"AKIAE2E1234567890ABCD",
		"E2EQuerySecret987654321",
		"e2eBearerTokenABCDEFGH12345678",
		"SECKEY_e2e_998877665544",
		"E2EPasswordPlain12345",
		"sk-liveE2EJsonBodyKey1234567890abcd",
		"clientsecret123456",
		"ASIA1234567890ABCDEF",
	} {
		if strings.Contains(out, secret) {
			t.Fatalf("secret %q leaked in redacted output: %s", secret, out)
		}
	}
	// Non-secret diagnostic fields must remain intact and idempotency preserved.
	if !strings.Contains(out, "status_code=401") || !strings.Contains(out, "up.example.com") {
		t.Fatalf("non-secret context lost: %s", out)
	}
	if again := RedactLogSecrets(out); again != out {
		t.Fatalf("not idempotent:\nfirst:  %s\nsecond: %s", out, again)
	}
}


func TestClickHousePhysicalInsertRedactsLegacyUnredactedSpoolRows(t *testing.T) {
	// Simulates a row that was serialized into log_spool BEFORE upgrade (or via
	// legacy fallback file) without normalizeLogTextFields having stripped its key.
	// Every ClickHouse Insert (including w.replay() and logFallback.drain()) goes
	// through clickHouseLogInserter.Insert which applies RedactLogSecrets on Content.
	legacyContent := `upstream failed: Authorization: Bearer legacySpoolBearerToken1234567890 and sk-proj-LegacySpoolSecretKey1234567890 secret_key=LegacySpoolSecret99`
	redacted := RedactLogSecrets(legacyContent)
	if strings.Contains(redacted, "legacySpoolBearerToken1234567890") ||
		strings.Contains(redacted, "sk-proj-LegacySpoolSecretKey1234567890") ||
		strings.Contains(redacted, "LegacySpoolSecret99") {
		t.Fatalf("spool payload leaked after Insert-boundary redaction: %s", redacted)
	}
	// Ensure clickHouseLogInserter.Insert contains the redaction hook on row.Content
	src, err := os.ReadFile("log_writer.go")
	if err != nil {
		t.Fatalf("read log_writer.go: %v", err)
	}
	if !strings.Contains(string(src), "RedactLogSecrets(row.Content)") {
		t.Fatal("clickHouseLogInserter.Insert missing RedactLogSecrets on row.Content")
	}
}

func TestRedactLogSecretsEscapedJSONAndColonCredentials(t *testing.T) {
	// Upstream nests JSON inside error.message, so stored log.Content contains \"password\":\"...\".
	in := `{"error":{"message":"{\"password\":\"EscRealPass99x\",\"api_key\":\"sk-escapeprobe1234567890\",\"nested\":\"\\\"secret_key\\\":\\\"DeepNestedSecret888\\\"\"} form password: PlainColonPass123 normal sentence token: invalid or expired, retry_token: none"}}`
	out := RedactLogSecrets(in)
	for _, leak := range []string{"EscRealPass99x", "sk-escapeprobe1234567890", "DeepNestedSecret888", "PlainColonPass123"} {
		if strings.Contains(out, leak) {
			t.Fatalf("leaked %q in: %s", leak, out)
		}
	}
	// Normal prose "token: invalid or expired" must stay readable (no over-redaction of generic 'token:').
	if !strings.Contains(out, "token: invalid") {
		t.Fatalf("over-redacted normal prose token: %s", out)
	}
	if again := RedactLogSecrets(out); again != out {
		t.Fatalf("not idempotent:\n%s\n%s", out, again)
	}
}
