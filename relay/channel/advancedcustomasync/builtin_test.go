package advancedcustomasync

import (
	"encoding/json"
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

// TestImageUsageFactsFollowTheTargetEdge 钉住"像素/256"这条计价口径。
//
// 内置超分上游不回报用量，像素就是它的用量：1k→4096、2k→16384、4k→65536、
// 8k→262144 token。直出时没有目标尺寸，按交付出去那张图的长边算。
func TestImageUsageFactsFollowTheTargetEdge(t *testing.T) {
	cases := []struct {
		name   string
		body   string
		pass   *builtinPassThrough
		tokens float64
		edge   int
	}{
		{name: "1k", body: `{"size":"1k"}`, tokens: 4096, edge: 1024},
		{name: "2k", body: `{"size":"2k"}`, tokens: 16384, edge: 2048},
		// 像素写法必须是 WxH（裸数字不是合法 size），长边取 max。
		{name: "4k pixels", body: `{"size":"4096x2304"}`, tokens: 65536, edge: 4096},
		{name: "8k", body: `{"size":"8k"}`, tokens: 262144, edge: 8192},
		{
			name:   "pass-through uses the delivered edge",
			body:   `{"size":"1k"}`,
			pass:   &builtinPassThrough{URL: "u", InputEdge: 2048},
			tokens: 16384,
			edge:   2048,
		},
		{name: "unusable size falls back to 1k", body: `{"size":"16:9"}`, tokens: 4096, edge: 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			adaptor := &Adaptor{
				config:             &kitdto.AdvancedAsyncConfig{Upstream: "mps", Protocol: "images"},
				builtinPassThrough: tc.pass,
			}
			var decoded any
			if err := json.Unmarshal([]byte(tc.body), &decoded); err != nil {
				t.Fatalf("decode body: %v", err)
			}
			tokens, edge, _, ok := adaptor.imageUsageFacts(decoded)
			if !ok {
				t.Fatal("image facts must be published for a built-in upstream")
			}
			if tokens != tc.tokens || edge != tc.edge {
				t.Fatalf("got tokens=%v edge=%d, want tokens=%v edge=%d", tokens, edge, tc.tokens, tc.edge)
			}
		})
	}
}

// TestImageUsageFactsSkipCustomChannels 钉住"自定义报文的渠道不受影响"：
// 它们没有像素口径，发 tokens=0 让按次表达式照常工作。
func TestImageUsageFactsSkipCustomChannels(t *testing.T) {
	adaptor := &Adaptor{config: &kitdto.AdvancedAsyncConfig{Protocol: "images"}}
	var decoded any
	_ = json.Unmarshal([]byte(`{"size":"2k"}`), &decoded)
	if _, _, _, ok := adaptor.imageUsageFacts(decoded); ok {
		t.Fatal("a channel without a built-in upstream must keep tokens at 0")
	}
}

// TestImageUsageFactsUseRealPixels 钉住"按 w*h 算，不按长边平方估"。
//
// 1920×1080 放大到 2k，输出是 2048×1152 = 2 359 296 像素；按长边平方会算成
// 2048² = 4 194 304，虚高 78%。输入尺寸在准备阶段就量过，没理由再估。
func TestImageUsageFactsUseRealPixels(t *testing.T) {
	t.Run("upscale keeps the aspect ratio", func(t *testing.T) {
		adaptor := &Adaptor{
			config:       &kitdto.AdvancedAsyncConfig{Upstream: "mps", Protocol: "images"},
			builtinImage: &asyncdriver.ImageFacts{Width: 1920, Height: 1080, TargetEdge: 2048},
		}
		tokens, edge, passThrough, ok := adaptor.imageUsageFacts(map[string]any{"size": "2k"})
		if !ok || passThrough || edge != 1920 {
			t.Fatalf("ok=%v pass=%v edge=%d", ok, passThrough, edge)
		}
		// 2 359 296 / 256
		if tokens != 9216 {
			t.Fatalf("tokens = %v, want 9216", tokens)
		}
	})

	t.Run("pass-through bills the delivered area", func(t *testing.T) {
		adaptor := &Adaptor{
			config: &kitdto.AdvancedAsyncConfig{Upstream: "mps", Protocol: "images"},
			builtinPassThrough: &builtinPassThrough{
				URL: "u", InputEdge: 1920, Width: 1920, Height: 1080,
			},
		}
		tokens, _, passThrough, ok := adaptor.imageUsageFacts(map[string]any{"size": "1k"})
		if !ok || !passThrough {
			t.Fatalf("ok=%v pass=%v", ok, passThrough)
		}
		// 2 073 600 / 256
		if tokens != 8100 {
			t.Fatalf("tokens = %v, want 8100", tokens)
		}
	})
}
