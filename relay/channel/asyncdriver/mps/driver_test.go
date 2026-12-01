package mps

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
)

var goldenNow = time.Unix(1733000000, 0)

// TestRegistered 钉住"包被导入即注册"：接线处只 import _ 就能用。
func TestRegistered(t *testing.T) {
	found := false
	for _, name := range asyncdriver.Names() {
		if name == "mps" {
			found = true
		}
	}
	if !found {
		t.Fatal("mps must register itself at init")
	}
}

func newDriver(t *testing.T, raw string) *Driver {
	t.Helper()
	driver, cfg, err := New(json.RawMessage(raw))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	if _, ok := cfg.(*Config); !ok {
		t.Fatalf("factory must return its own config struct, got %T", cfg)
	}
	return driver.(*Driver)
}

// TestNewRejectsIncompleteConfig 钉住"保存期就拦住必然失败的配置".
func TestNewRejectsIncompleteConfig(t *testing.T) {
	for name, raw := range map[string]string{
		"no bucket": `{"region":"ap-singapore"}`,
		"no region": `{"bucket":"b-1"}`,
		"bad max":   `{"bucket":"b-1","region":"ap-singapore","percent_max":20}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, err := New(json.RawMessage(raw)); err == nil {
				t.Fatal("expected a validation error")
			}
		})
	}
}

// TestNewAppliesDefaults 钉住可选字段的默认值。
func TestNewAppliesDefaults(t *testing.T) {
	_, cfg, err := New(json.RawMessage(`{"bucket":"b-1","region":"ap-singapore"}`))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	got := cfg.(*Config)
	if got.SRType != "standard" || got.PercentMax != PercentMax {
		t.Fatalf("unexpected defaults: %+v", got)
	}
	if got.OutputBucket != "b-1" || got.OutputRegion != "ap-singapore" {
		t.Fatalf("output storage must fall back to input: %+v", got)
	}
	if got.ObjectPrefix != "apiduo/sr/" {
		t.Fatalf("object prefix = %q", got.ObjectPrefix)
	}
}

// TestSubmitBuildsSignedProcessImage 钉住提交请求的每个字段。
func TestSubmitBuildsSignedProcessImage(t *testing.T) {
	driver := newDriver(t, `{"bucket":"agi-1","region":"ap-singapore"}`)
	request, err := driver.Submit(context.Background(), asyncdriver.SubmitInput{
		Input:       &asyncdriver.Input{Width: 2048, Height: 1024, Mime: "image/png"},
		ObjectKey:   "apiduo/sr/in-abc.png",
		TargetEdge:  4096,
		Credentials: asyncdriver.Credentials{SecretID: "AKIDx", SecretKey: "skx"},
		Config:      &driver.cfg,
		Now:         func() time.Time { return goldenNow },
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}
	if request.URL != "https://mps.tencentcloudapi.com/" || request.Method != "POST" {
		t.Fatalf("unexpected target: %s %s", request.Method, request.URL)
	}
	if request.Headers["X-TC-Action"] != ActionSubmit {
		t.Fatalf("action = %q", request.Headers["X-TC-Action"])
	}
	if request.Headers["X-TC-Version"] != Version {
		t.Fatalf("version = %q", request.Headers["X-TC-Version"])
	}
	if !strings.HasPrefix(request.Headers["Authorization"], "TC3-HMAC-SHA256 Credential=AKIDx/") {
		t.Fatalf("authorization = %q", request.Headers["Authorization"])
	}
	if request.Headers["X-TC-Timestamp"] != "1733000000" {
		t.Fatalf("timestamp = %q", request.Headers["X-TC-Timestamp"])
	}

	var body struct {
		ImageTask struct {
			EnhanceConfig struct {
				AdvancedSuperResolutionConfig struct {
					Percent float64 `json:"Percent"`
					Type    string  `json:"Type"`
				} `json:"AdvancedSuperResolutionConfig"`
			} `json:"EnhanceConfig"`
		} `json:"ImageTask"`
	}
	if err := json.Unmarshal(request.Body, &body); err != nil {
		t.Fatalf("body is not JSON: %v", err)
	}
	cfg := body.ImageTask.EnhanceConfig.AdvancedSuperResolutionConfig
	if cfg.Percent != 2 {
		t.Fatalf("percent = %v, want 2 (4096/2048)", cfg.Percent)
	}
	if cfg.Type != "standard" {
		t.Fatalf("type = %q", cfg.Type)
	}
}

// TestSubmitRefusesWithoutUpscale 钉住"输入已达标不发任务"。
func TestSubmitRefusesWithoutUpscale(t *testing.T) {
	driver := newDriver(t, `{"bucket":"agi-1","region":"ap-singapore"}`)
	_, err := driver.Submit(context.Background(), asyncdriver.SubmitInput{
		Input:       &asyncdriver.Input{Width: 2048, Height: 2048},
		TargetEdge:  2048,
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
	})
	if !errors.Is(err, ErrNoUpscaleNeeded) {
		t.Fatalf("want ErrNoUpscaleNeeded, got %v", err)
	}
}

// TestSubmitRefusesWithoutCredentials 钉住"没配密钥不发请求"。
//
// 不拦的话，上游收到的是空 Credential 的签名，回的是 AuthFailure，
// 看起来像"key 配错了"，实际是根本没配。
func TestSubmitRefusesWithoutCredentials(t *testing.T) {
	driver := newDriver(t, `{"bucket":"agi-1","region":"ap-singapore"}`)
	_, err := driver.Submit(context.Background(), asyncdriver.SubmitInput{
		Input:       &asyncdriver.Input{Width: 1024, Height: 1024},
		TargetEdge:  4096,
		Credentials: asyncdriver.Credentials{},
	})
	if err == nil || !strings.Contains(err.Error(), "credentials") {
		t.Fatalf("want a credentials error, got %v", err)
	}
}

// TestQueryUsesImageTaskDetail 钉住轮询动作名。
func TestQueryUsesImageTaskDetail(t *testing.T) {
	driver := newDriver(t, `{"bucket":"agi-1","region":"ap-singapore"}`)
	request, err := driver.Query(context.Background(), "2600028131-WorkflowTask-x",
		asyncdriver.Credentials{SecretID: "AKIDx", SecretKey: "skx"})
	if err != nil {
		t.Fatalf("Query: %v", err)
	}
	if request.Headers["X-TC-Action"] != ActionQuery {
		t.Fatalf("action = %q, want %q", request.Headers["X-TC-Action"], ActionQuery)
	}
	if !strings.Contains(string(request.Body), "2600028131-WorkflowTask-x") {
		t.Fatalf("body lost the task id: %s", request.Body)
	}
	// 动作名必须是 DescribeImageTaskDetail：另一个对图片任务只回 Unknown Error。
	if ActionQuery != "DescribeImageTaskDetail" {
		t.Fatalf("query action drifted to %q", ActionQuery)
	}
}

// TestParseResultNormalizes 钉住驱动层的状态词表与纯函数包一致。
func TestParseResultNormalizes(t *testing.T) {
	driver := newDriver(t, `{"bucket":"agi-1","region":"ap-singapore"}`)

	got, err := driver.ParseResult([]byte(`{"Status":"FINISH","Output":{"Path":"/out.png","SignUrl":"https://x/y.png"}}`))
	if err != nil {
		t.Fatalf("ParseResult: %v", err)
	}
	if got.Status != "SUCCESS" || got.ObjectPath != "/out.png" || got.SignURL != "https://x/y.png" {
		t.Fatalf("got %+v", got)
	}

	processing, err := driver.ParseResult([]byte(`{"Status":"PROCESSING"}`))
	if err != nil {
		t.Fatalf("ParseResult: %v", err)
	}
	if processing.Status != "PROCESSING" {
		t.Fatalf("got %s", processing.Status)
	}
}

// TestLimitsDefaultToUpstreamFacts 钉住"上限由驱动给，渠道不必手填"。
//
// 这两个数是上游与产品的事实，不是运营的决策：漏配就应该按默认值生效，
// 而不是变成"不设防"。显式写 0 仍然可以关掉，这是唯一的三态表达。
func TestLimitsDefaultToUpstreamFacts(t *testing.T) {
	var cfg Config
	cfg.Defaults()
	if got := cfg.MaxEdge(); got != DefaultMaxInputEdge {
		t.Fatalf("default edge = %d, want %d", got, DefaultMaxInputEdge)
	}
	if got := cfg.MaxBytes(); got != DefaultMaxInputBytes {
		t.Fatalf("default bytes = %d, want %d", got, DefaultMaxInputBytes)
	}

	zeroEdge, zeroBytes := 0, int64(0)
	cfg.MaxInputEdge, cfg.MaxInputBytes = &zeroEdge, &zeroBytes
	if cfg.MaxEdge() != 0 || cfg.MaxBytes() != 0 {
		t.Fatalf("an explicit 0 must disable the check, got edge=%d bytes=%d", cfg.MaxEdge(), cfg.MaxBytes())
	}

	edge, bytesLimit := 4096, int64(1<<20)
	cfg.MaxInputEdge, cfg.MaxInputBytes = &edge, &bytesLimit
	if cfg.MaxEdge() != 4096 || cfg.MaxBytes() != 1<<20 {
		t.Fatalf("an explicit value must win, got edge=%d bytes=%d", cfg.MaxEdge(), cfg.MaxBytes())
	}
}

// TestValidateRejectsNegativeLimits 钉住负数在保存期就被拦下。
func TestValidateRejectsNegativeLimits(t *testing.T) {
	negative := -1
	cfg := Config{Bucket: "b", Region: "r", MaxInputEdge: &negative}
	cfg.Defaults()
	if err := cfg.Validate(); err == nil {
		t.Fatal("a negative limit must fail validation")
	}
}
