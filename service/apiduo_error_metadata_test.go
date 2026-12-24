package service

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// Retry-After 只能追加进 metadata，不能整块覆盖上游错误自带的（可能含网络字段的）metadata。
func TestRelayErrorHandlerMergesRetryAfterIntoExistingMetadata(t *testing.T) {
	body := `{"error":{"message":"Too many requests","type":"rate_limit_error","code":"rate_limit_exceeded","metadata":{"host":"internal.example","port":443}}}`
	resp := &http.Response{
		StatusCode: http.StatusTooManyRequests,
		Header:     http.Header{"Retry-After": []string{"7"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
	err := RelayErrorHandler(context.Background(), resp, false)
	require.NotNil(t, err)
	var metadata map[string]any
	require.NoError(t, json.Unmarshal(err.Metadata, &metadata))
	assert.Equal(t, "7", metadata["retry_after"])
	assert.Equal(t, "internal.example", metadata["host"])
}
