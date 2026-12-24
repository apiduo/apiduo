package types

import (
	"encoding/json"
	"strings"
	"testing"
)

// 可读 detail 不能成为网络诊断的旁路：文本命中或 metadata 含结构化网络字段时，
// 只返回目录固定文案。
func TestClientFacingActionableDropsNetworkDiagnostics(t *testing.T) {
	for _, tc := range []struct {
		name     string
		upstream OpenAIError
	}{
		{
			name: "network text in upstream message",
			upstream: OpenAIError{
				Message: `invalid request: Post "https://secret-host.internal/v1": dial tcp 10.1.2.3:443: i/o timeout`,
				Type:    "invalid_request_error",
				Code:    "invalid_request",
			},
		},
		{
			name: "structured network metadata",
			upstream: OpenAIError{
				Message:  "bad crop ratio",
				Type:     "invalid_request_error",
				Code:     "invalid_request",
				Metadata: json.RawMessage(`{"host":"internal.example","port":"5432"}`),
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := WithOpenAIError(tc.upstream, 400)
			e.SetClientFacingActionable("req_net", "", "")
			got := e.ToOpenAIError()
			for _, leak := range []string{"10.1.2.3", "secret-host.internal", "dial tcp", "internal.example", "bad crop ratio"} {
				if strings.Contains(got.Message, leak) {
					t.Fatalf("diagnostic leaked via actionable detail: %s", got.Message)
				}
			}
			if !strings.Contains(got.Message, "req_net") {
				t.Fatalf("catalog message should carry request id: %s", got.Message)
			}
		})
	}
}
