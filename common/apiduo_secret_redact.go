package common

import (
	"bytes"
	"encoding/json"
	"strings"

	"github.com/QuantumNous/new-api/relaykit/relayconvert/kitutil"
)

// Credential redaction shared by model logs and public error projections,
// delegating token-family patterns to kitutil.MaskCredentialTokens as single source.

func RedactSecretsText(s string) string {
	return kitutil.MaskCredentialTokens(s)
}

var otherSensitiveKeys = map[string]struct{}{
	"password": {}, "passwd": {}, "secret": {}, "secret_key": {}, "secretkey": {},
	"client_secret": {}, "api_key": {}, "apikey": {}, "api-key": {}, "access_token": {},
	"refresh_token": {}, "id_token": {}, "auth_token": {}, "authorization": {}, "cookie": {},
}

func RedactSecretsJSON(s string) string {
	if s == "" {
		return s
	}
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "{") && !strings.HasPrefix(trimmed, "[") {
		return RedactSecretsText(s)
	}
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var root any
	if err := dec.Decode(&root); err != nil {
		return RedactSecretsText(s)
	}
	if !redactOtherNode(&root) {
		return s
	}
	out, err := json.Marshal(root)
	if err != nil {
		return s
	}
	return string(bytes.TrimSpace(out))
}

func redactOtherNode(node *any) bool {
	switch v := (*node).(type) {
	case map[string]any:
		changed := false
		for k, val := range v {
			_, sensitiveKey := otherSensitiveKeys[strings.ToLower(strings.TrimSpace(k))]
			if sval, ok := val.(string); ok {
				next := sval
				if sensitiveKey && strings.TrimSpace(sval) != "" {
					next = "***"
				} else {
					next = RedactSecretsText(sval)
				}
				if next != sval {
					v[k] = next
					changed = true
				}
				continue
			}
			child := any(val)
			if redactOtherNode(&child) {
				v[k] = child
				changed = true
			}
		}
		return changed
	case []any:
		changed := false
		for i := range v {
			if redactOtherNode(&v[i]) {
				changed = true
			}
		}
		return changed
	}
	return false
}
