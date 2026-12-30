package model

import (
	"strings"
	"testing"
)

// Negative regression tests for log redaction gaps confirmed by Codex + blue team.
func TestRed2RedactFastPathNeverMissesRegexHits(t *testing.T) {
	leaky := []string{
		`{"access_token":"zz_top_9f8e7d6c5b4a3210"}`,
		`{"refresh_token":"zz_ref_9f8e7d6c5b4a3210"}`,
		`{"apiKey":"zz_camel_9f8e7d6c5b4a"}`,
		`{"ApiKey":"zz_camel2_9f8e7d6c5b4a"}`,
		`{"API_KEY":"zz_upper_9f8e7d6c5b4a"}`,
		`{"apikey":"zz_low_9f8e7d6c5b4a3210"}`,
		`{"id_token":"eyJhbGciOiJIUzI1NiJ9.eyJzdWIiOiIxIn0.sig"}`,
		`"access_token": "zz_space_9f8e7d6c5b4a"`,
		`BeArEr zzbearer9f8e7d6c5b4a3210`,
		`BEARER zzbearer9f8e7d6c5b4a3210`,
	}
	for _, s := range leaky {
		out := RedactLogSecrets(s)
		if out == s {
			t.Errorf("LEAK: %s", s)
		}
		if twice := RedactLogSecrets(out); twice != out {
			t.Errorf("NOT IDEMPOTENT: in=%s once=%s twice=%s", s, out, twice)
		}
	}
}

func TestRed2RedactDoesNotManglePlainKeyWord(t *testing.T) {
	// Ordinary prose key=abcdef (not api_key and not ?key= URL query param) must stay intact,
	// while real query param ?key= and api_key= must still be redacted.
	benign := []string{
		"request failed with key=abcdef",
		`{"key": "model_name_value"}`,
		"model gpt-4o token: invalid request",
	}
	for _, s := range benign {
		if got := RedactLogSecrets(s); got != s {
			t.Errorf("FALSE POSITIVE: %s -> %s", s, got)
		}
	}
	mustMask := []string{
		"GET https://generativelanguage.googleapis.com/v1beta/models?key=zzrealgeminikey123456",
		"auth failed api_key=zzrealapikey123456",
	}
	for _, s := range mustMask {
		if got := RedactLogSecrets(s); strings.Contains(got, "zzreal") {
			t.Errorf("MISSED REAL KEY: %s -> %s", s, got)
		}
	}
}

func TestRed2RedactLogOtherSecretsPreservesI18nKeys(t *testing.T) {
	// content_parts uses {"key": "<i18n key>", "params": {...}}; the "key" field name and i18n keys must never be erased.
	raw := `{"content_parts":[{"key":"Billing parameters: {{params}}","params":{"params":"api_key=zzrealkey123456 and model=gpt-4"}}],"api_key":"zzdirectapikey123456","password":"zzpassword12345","note":"call with sk-zzzzzzzzzzzzzzzzzzzz1234"}`
	out := RedactLogOtherSecrets(raw)
	if strings.Contains(out, "zzrealkey") || strings.Contains(out, "zzdirectapikey") || strings.Contains(out, "zzpassword") || strings.Contains(out, "sk-zzzzzz") {
		t.Fatalf("Other leaked credential: %s", out)
	}
	if !strings.Contains(out, "Billing parameters: {{params}}") {
		t.Fatalf("Other mangled i18n key text: %s", out)
	}
	// Non-sensitive Other stays byte-identical (so logEventFieldsEqual comparisons never break)
	plain := `{"content_parts":[{"key":"Action {{action}}","params":{"action":"image_generation"}}],"model_price":0}`
	if got := RedactLogOtherSecrets(plain); got != plain {
		t.Fatalf("benign Other was altered: %s -> %s", plain, got)
	}
	// Idempotent
	if twice := RedactLogOtherSecrets(out); twice != out {
		t.Fatalf("Other redaction not idempotent: %s vs %s", out, twice)
	}
}
