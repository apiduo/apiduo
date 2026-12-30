package common

import (
	"errors"
	"strings"
	"testing"
)

func TestPublicErrorRedactsUpstreamEchoedKeys(t *testing.T) {
	const rawKey = "sk-realupstreamkey1234567890abcdef"
	cases := []error{
		errors.New("bad response status code 401, message: Incorrect API key provided: " + rawKey + ", body: {\"error\": {\"message\": \"Incorrect API key provided: " + rawKey + "\"}}"),
		NewMessage("upstream rejected request: " + rawKey, nil),
	}
	for _, tc := range cases {
		got := PublicError(tc).Error()
		if strings.Contains(got, rawKey) {
			t.Fatalf("PublicError leaked upstream key: %s", got)
		}
	}
	normal := errors.New("channel disabled by administrator")
	if PublicError(normal) != normal {
		t.Fatalf("normal non-sensitive error should stay intact")
	}
}
