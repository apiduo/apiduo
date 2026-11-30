package advancedcustomasync

import (
	"io"
	"testing"

	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
)

// TestBuiltinOverridesCustomWireFormat 钉住内置模式优先于 submit/query 配置。
//
// 渠道里可以同时留着旧的 submit.upstream_path（切回自定义时用），内置模式
// 必须无视它们：否则一次配置切换会留下"一半走驱动、一半走旧地址"的混合态。
func TestBuiltinOverridesCustomWireFormat(t *testing.T) {
	adaptor := &Adaptor{
		config: &kitdto.AdvancedAsyncConfig{
			Upstream: "mps",
			Submit:   kitdto.AdvancedAsyncSubmit{UpstreamPath: "https://legacy.example/submit", Method: "PUT"},
			Query:    kitdto.AdvancedAsyncQuery{UpstreamPath: "https://legacy.example/query", Method: "GET"},
		},
		builtin: &asyncdriver.Request{
			URL:     "https://mps.tencentcloudapi.com/",
			Method:  "POST",
			Headers: map[string]string{"X-TC-Action": "ProcessImage"},
			Body:    []byte(`{"InputInfo":{}}`),
		},
	}

	target, err := adaptor.BuildRequestURL(nil)
	if err != nil {
		t.Fatalf("BuildRequestURL: %v", err)
	}
	if target != "https://mps.tencentcloudapi.com/" {
		t.Fatalf("url = %q, want the driver address", target)
	}

	reader, err := adaptor.BuildRequestBody(nil, nil)
	if err != nil {
		t.Fatalf("BuildRequestBody: %v", err)
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("read body: %v", err)
	}
	if string(body) != `{"InputInfo":{}}` {
		t.Fatalf("body = %s, want the driver body", body)
	}
}

// TestCustomModeStillUsesConfiguredPath 钉住没配 upstream 时行为不变。
func TestCustomModeStillUsesConfiguredPath(t *testing.T) {
	adaptor := &Adaptor{
		config: &kitdto.AdvancedAsyncConfig{
			Submit: kitdto.AdvancedAsyncSubmit{UpstreamPath: "https://legacy.example/submit"},
			Query:  kitdto.AdvancedAsyncQuery{UpstreamPath: "https://legacy.example/query"},
			Fields: kitdto.AdvancedAsyncFields{
				TaskIDPath: []string{"id"},
				StatusPath: []string{"status"},
			},
		},
	}
	target, err := adaptor.BuildRequestURL(nil)
	if err != nil {
		t.Fatalf("BuildRequestURL: %v", err)
	}
	if target != "https://legacy.example/submit" {
		t.Fatalf("url = %q, want the configured path", target)
	}
}
