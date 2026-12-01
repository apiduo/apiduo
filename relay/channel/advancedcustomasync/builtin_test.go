package advancedcustomasync

import (
	"io"
	"testing"

	"github.com/QuantumNous/new-api/model"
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

// TestPassThroughDeliversWithoutUpstreamCall 钉住"直出不发请求、直接给终态"。
//
// 直出的价值在于"零上游调用还照常走任务与计费"：这里断言 DoRequest 返回的是
// 合成响应（真的发出去就说明还在打 MPS），并且 ParseResponse 把它翻译成
// 即时成功 + 交付链接——少了这一条，任务会一直停在 SUBMITTED 等轮询。
func TestPassThroughDeliversWithoutUpstreamCall(t *testing.T) {
	const url = "https://cos.example.com/apiduo/sr/in-abc-1024-x.png?q-signature=1"
	adaptor := &Adaptor{
		config:             &kitdto.AdvancedAsyncConfig{Upstream: "mps", Protocol: "images"},
		builtinPassThrough: &builtinPassThrough{URL: url, Reason: "already_meets_target"},
	}

	body, err := adaptor.BuildRequestBody(nil, nil)
	if err != nil {
		t.Fatalf("BuildRequestBody: %v", err)
	}
	resp, err := adaptor.DoRequest(nil, nil, body)
	if err != nil {
		t.Fatalf("DoRequest: %v", err)
	}
	if resp == nil || resp.StatusCode != 200 {
		t.Fatalf("want a synthetic 200, got %+v", resp)
	}

	parsed, taskErr := adaptor.ParseResponse(nil, resp, nil)
	if taskErr != nil {
		t.Fatalf("ParseResponse: %v", taskErr)
	}
	if parsed.Immediate == nil {
		t.Fatal("a pass-through must terminate the task immediately")
	}
	if parsed.Immediate.Status != model.TaskStatusSuccess || parsed.Immediate.Progress != "100%" {
		t.Fatalf("immediate = %+v, want SUCCESS/100%%", parsed.Immediate)
	}
	if parsed.Immediate.Url != url {
		t.Fatalf("delivered url = %q, want the signed one", parsed.Immediate.Url)
	}
	if parsed.UpstreamTaskID != "" {
		t.Fatalf("a pass-through has no upstream task id, got %q", parsed.UpstreamTaskID)
	}
}
