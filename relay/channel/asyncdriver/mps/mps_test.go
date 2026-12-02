package mps

import (
	"encoding/json"
	"errors"
	"math"
	"strings"
	"testing"
)

// TestPercent pins the magnification table.
//
// 这些期望值是验收用例的基准：结算、退款、`capped` 判定都读同一个 Percent，
// 它错一位小数，全表都错。
func TestPercent(t *testing.T) {
	cases := []struct {
		name   string
		input  int
		target int
		want   float64
	}{
		{"exact double", 2048, 4096, 2},
		{"non round ratio", 2048, 3000, 1.46484375},
		{"eight times", 1024, 8192, 8},
		{"odd source size", 1500, 4096, 2.7306666666666666},
		{"just above one", 2000, 2001, 1.0005},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := Percent(tc.input, tc.target, PercentMax)
			if err != nil {
				t.Fatalf("unexpected error: %v", err)
			}
			if math.Abs(got-tc.want) > 1e-9 {
				t.Fatalf("Percent(%d, %d) = %v, want %v", tc.input, tc.target, got, tc.want)
			}
		})
	}
}

// TestPercentRefusesOversizedScale 钉住"算不出来就拒绝，不降档".
//
// 降档后用 capped 掩盖，等于客户付了 8x 的钱拿到 4x 的图。
func TestPercentRefusesOversizedScale(t *testing.T) {
	_, err := Percent(1024, 16384, PercentMax)
	if !errors.Is(err, ErrScaleUnsupported) {
		t.Fatalf("want ErrScaleUnsupported, got %v", err)
	}
}

// TestPercentShortCircuits 钉住"输入已达标时零上游调用"的前半段判据。
//
// 函数本身只报告不需要放大，真正的短路在调用方：这条测试固定"不要返回 1.0
// 让调用方去发一个 1x 任务"这个契约。
func TestPercentShortCircuits(t *testing.T) {
	for _, edges := range [][2]int{{2048, 2048}, {3000, 2048}, {4096, 1024}} {
		if _, err := Percent(edges[0], edges[1], PercentMax); !errors.Is(err, ErrNoUpscaleNeeded) {
			t.Fatalf("Percent(%d, %d): want ErrNoUpscaleNeeded, got %v", edges[0], edges[1], err)
		}
	}
}

// TestPercentUsesInputEdgeNotCapability 钉住分母是输入长边。
//
// 用"目标 ÷ 1920（上游能力上限）"算的话，1500×1100 的输入会得到 2.13，
// 实际只需要 2.73——客户拿到 3200 而不是 4096。
func TestPercentUsesInputEdgeNotCapability(t *testing.T) {
	got, err := Percent(1500, 4096, PercentMax)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if math.Abs(got-2.7306666666666666) > 1e-9 {
		t.Fatalf("got %v; a capability-based divisor would give about 2.13", got)
	}
}

// TestParseResultInFlight covers the states that must never be read as failure.
func TestParseResultInFlight(t *testing.T) {
	for _, status := range []string{"", "PROCESSING", "WAITING"} {
		raw, _ := json.Marshal(map[string]any{"Status": status})
		got, err := ParseResult(raw)
		if err != nil {
			t.Fatalf("status %q: %v", status, err)
		}
		if got.Status != StatusProcessing {
			t.Fatalf("status %q: got %s, want PROCESSING", status, got.Status)
		}
	}
}

// TestParseResultFlatSuccess 是 COS 输出模式（本部署实测形状）。
func TestParseResultFlatSuccess(t *testing.T) {
	raw := []byte(`{"Status":"FINISH","ErrMsg":"","Output":{"SignUrl":"https://cos.example/out.png?sign=q","Path":"/apiduo/sr/out.png"}}`)
	got, err := ParseResult(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusSuccess {
		t.Fatalf("got %s, want SUCCESS", got.Status)
	}
	// 两个字段都保留：SignUrl 立刻可用但 1h 失效，Path 才能换长效链接。
	if got.SignURL != "https://cos.example/out.png?sign=q" {
		t.Errorf("SignUrl = %q", got.SignURL)
	}
	if got.ObjectPath != "/apiduo/sr/out.png" {
		t.Errorf("Path = %q", got.ObjectPath)
	}
	if !got.Deliverable() {
		t.Error("a result with an output must report Deliverable")
	}
}

// TestParseResultWrappedEnvelope 用的是 2026-12-01 真实响应（截断版）。
//
// 上游把任务体整体包在 {"Response": {…}} 里。早期按顶层平铺解析，Status 读成
// 空串、落进 in-flight，一个 3 秒完成的任务被看成永不结束——这条用例就是
// 那个 bug 的回归锁，不要用简化成顶层平铺的样本替换它。
func TestParseResultWrappedEnvelope(t *testing.T) {
	raw := []byte(`{"Response":{"RequestId":"f8f98d91","TaskType":"WorkflowTask",` +
		`"Status":"FINISH","InputInfo":{"Type":"COS","CosInputInfo":{"Bucket":"agi-1","Region":"ap-singapore","Object":"/apiduo/sr/in.png"}},` +
		`"ImageProcessTaskResultSet":[{"Status":"SUCCESS","Output":{"Path":"/apiduo/sr/out.png",` +
		`"OutputStorage":{"Type":"COS","CosOutputStorage":{"Bucket":"agi-1","Region":"ap-singapore"}}}}],` +
		`"CreateTime":"2026-11-30T19:52:38Z","FinishTime":"2026-11-30T19:52:41Z"}}`)
	got, err := ParseResult(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusSuccess {
		t.Fatalf("status = %s, want SUCCESS (a wrapped FINISH must not look like PROCESSING)", got.Status)
	}
	if got.ObjectPath != "/apiduo/sr/out.png" {
		t.Fatalf("object path = %q", got.ObjectPath)
	}
}

// TestParseResultWrappedError 钉住错误信封优先于状态判定。
func TestParseResultWrappedError(t *testing.T) {
	raw := []byte(`{"Response":{"Error":{"Code":"AuthFailure.SignatureFailure","Message":"signature mismatch"}}}`)
	got, err := ParseResult(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusFailure {
		t.Fatalf("status = %s, want FAILURE", got.Status)
	}
	if !strings.Contains(got.Reason, "SignatureFailure") {
		t.Fatalf("reason lost the upstream code: %q", got.Reason)
	}
}

// TestParseResultRowSuccess 是 TOS 输出模式（同账号换存储时的形状）。
func TestParseResultRowSuccess(t *testing.T) {
	raw := []byte(`{"Status":"FINISH","ImageProcessTaskResultSet":[{"Status":"SUCCESS","Output":{"SignUrl":"https://cos.example/row.png"}}]}`)
	got, err := ParseResult(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusSuccess || got.SignURL != "https://cos.example/row.png" {
		t.Fatalf("got %+v", got)
	}
}

// TestParseResultPathOnly 钉住"只给对象键也算成功"。
//
// 上游开启私有读时不回 SignUrl，只回 Path；把它判失败等于"私有桶不可用"。
func TestParseResultPathOnly(t *testing.T) {
	got, err := ParseResult([]byte(`{"Status":"FINISH","Output":{"Path":"/apiduo/sr/only.png"}}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusSuccess || got.ObjectPath != "/apiduo/sr/only.png" {
		t.Fatalf("got %+v", got)
	}
}

// TestParseResultFailureKeepsReason 钉住失败原因不被吞掉。
//
// 上游的 ErrMsg 是客户唯一能看到的解释（"fetch main input: … status 429"
// 这类），换成自己的话会让排查从"看日志"变成"猜"。
func TestParseResultFailureKeepsReason(t *testing.T) {
	raw := []byte(`{"Status":"FINISH","ErrMsg":"fetch main input failed: status 429"}`)
	got, err := ParseResult(raw)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusFailure {
		t.Fatalf("got %s, want FAILURE", got.Status)
	}
	if !strings.Contains(got.Reason, "429") {
		t.Fatalf("reason lost the upstream detail: %q", got.Reason)
	}
}

// TestParseResultUnknownStatusIsNotFailure 钉住"不认识的词不等于失败".
//
// 判失败会立刻触发退款；一次词表外的新状态不该让客户的任务被退掉，
// 交给驱动层累计连续失败次数才是正确的降级路径。
func TestParseResultUnknownStatusIsNotFailure(t *testing.T) {
	got, err := ParseResult([]byte(`{"Status":"QUEUED_ON_CLUSTER"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusUnknown {
		t.Fatalf("got %s, want UNKNOWN", got.Status)
	}
}

// TestParseResultFinishedWithoutOutput 钉住"成功但没产物"必须是失败，不是空 URL.
func TestParseResultFinishedWithoutOutput(t *testing.T) {
	got, err := ParseResult([]byte(`{"Status":"FINISH"}`))
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Status != StatusFailure {
		t.Fatalf("got %s, want FAILURE", got.Status)
	}
}

// TestBuildSubmitBodyShape 钉住上游报文的三个嵌套块。
func TestBuildSubmitBodyShape(t *testing.T) {
	raw, err := BuildSubmitBody(SubmitBody{
		Bucket:    "agi-1",
		Region:    "ap-singapore",
		ObjectKey: "/apiduo/sr/in.png",
		SRType:    "standard",
		Percent:   2,
	})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	var body struct {
		InputInfo struct {
			Type         string `json:"Type"`
			CosInputInfo struct {
				Bucket string `json:"Bucket"`
				Region string `json:"Region"`
				Object string `json:"Object"`
			} `json:"CosInputInfo"`
		} `json:"InputInfo"`
		OutputStorage struct {
			Type             string `json:"Type"`
			CosOutputStorage struct {
				Bucket string `json:"Bucket"`
				Region string `json:"Region"`
			} `json:"CosOutputStorage"`
		} `json:"OutputStorage"`
		ImageTask struct {
			EnhanceConfig struct {
				AdvancedSuperResolutionConfig struct {
					Switch  string  `json:"Switch"`
					Type    string  `json:"Type"`
					Mode    string  `json:"Mode"`
					Percent float64 `json:"Percent"`
				} `json:"AdvancedSuperResolutionConfig"`
			} `json:"EnhanceConfig"`
		} `json:"ImageTask"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		t.Fatalf("body is not valid JSON: %v", err)
	}
	if body.InputInfo.Type != "COS" {
		t.Errorf("input type = %q, want COS (URL inputs are refused upstream)", body.InputInfo.Type)
	}
	if body.InputInfo.CosInputInfo.Object != "apiduo/sr/in.png" {
		t.Errorf("object key must lose its leading slash, got %q", body.InputInfo.CosInputInfo.Object)
	}
	// 输出桶留空时必须回落到输入桶：MPS 要求一个显式输出位置。
	if body.OutputStorage.CosOutputStorage.Bucket != "agi-1" ||
		body.OutputStorage.CosOutputStorage.Region != "ap-singapore" {
		t.Errorf("output storage did not fall back to the input bucket: %+v", body.OutputStorage)
	}
	cfg := body.ImageTask.EnhanceConfig.AdvancedSuperResolutionConfig
	if cfg.Switch != "ON" || cfg.Mode != "percent" || cfg.Percent != 2 {
		t.Errorf("unexpected enhance config: %+v", cfg)
	}
}

// TestBuildSubmitBodyRejectsOutOfRange 钉住本地拒绝：超出区间不发上游。
func TestBuildSubmitBodyRejectsOutOfRange(t *testing.T) {
	_, err := BuildSubmitBody(SubmitBody{
		Bucket: "b", Region: "r", ObjectKey: "k", Percent: 12,
	})
	if err == nil {
		t.Fatal("percent above the upstream limit must be rejected before sending")
	}
}

// TestParseSubmit 覆盖成功与上游拒绝两种回包。
func TestParseSubmit(t *testing.T) {
	taskID, err := ParseSubmit([]byte(`{"Response":{"TaskId":"2600028131-WorkflowTask-x"}}`))
	if err != nil || taskID != "2600028131-WorkflowTask-x" {
		t.Fatalf("taskID=%q err=%v", taskID, err)
	}

	_, err = ParseSubmit([]byte(`{"Response":{"Error":{"Code":"InvalidParameter","Message":"bad percent"}}}`))
	if err == nil || !strings.Contains(err.Error(), "InvalidParameter") {
		t.Fatalf("upstream rejection must surface its code, got %v", err)
	}
}
