package common

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestDecodeJsonStrict(t *testing.T) {
	var req struct {
		Name string `json:"name"`
	}
	require.NoError(t, DecodeJsonStrict(strings.NewReader(`{"name":"demo"}`+" \n\t"), &req))
	assert.Equal(t, "demo", req.Name)
	for _, body := range []string{`{"name":"demo","extra":true}`, `{}{}`, `{} null`, `{} trailing`, ""} {
		assert.Error(t, DecodeJsonStrict(strings.NewReader(body), &req), body)
	}
}
