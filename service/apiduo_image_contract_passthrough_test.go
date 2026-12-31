package service

import (
	"encoding/json"
	"testing"

	"github.com/QuantumNous/new-api/common"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestContractPassthroughImageMarshalsWhitelistedExtraOnly(t *testing.T) {
	req := dto.ImageRequest{
		Model: "m", Prompt: "cat", Size: "1024x1024",
		Extra: map[string]json.RawMessage{
			"aspect_ratio": []byte(`"16:9"`),
			"watermark":    []byte(`false`),
			"hack_key":     []byte(`"should-not-pass"`),
		},
	}
	w := contractPassthroughImage{request: req, passthru: map[string]any{"aspect_ratio": "16:9", "watermark": false}}
	b, err := w.MarshalJSON()
	require.NoError(t, err)

	var m map[string]any
	require.NoError(t, common.Unmarshal(b, &m))
	assert.Equal(t, "m", m["model"])
	assert.Equal(t, "1024x1024", m["size"])
	assert.Equal(t, "16:9", m["aspect_ratio"])
	assert.Equal(t, false, m["watermark"])
	_, leaked := m["hack_key"]
	assert.False(t, leaked, "non-passthru keys must never leak onto wire")
}

func TestRegisteredHookReturnsNilWhenNoMatchingExtra(t *testing.T) {
	// Hook registered in init(): model name nonexistent in pricing snapshot -> no passthrough -> nil.
	req := dto.ImageRequest{
		Model: "nonexistent-model-xyz", Prompt: "cat",
		Extra: map[string]json.RawMessage{"aspect_ratio": []byte(`"16:9"`)},
	}
	out := relaycommon.ApplyImageContractPassthrough(nil, nil, req)
	assert.Nil(t, out)
}
