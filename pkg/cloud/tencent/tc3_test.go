package tencent

import (
	"strings"
	"testing"
	"time"
)

// goldenTimestamp 是所有用例的固定签名时间，避免用例随墙钟漂移。
var goldenTimestamp = time.Unix(1733000000, 0)

// goldenCredentials 与黄金值生成脚本使用同一组输入。
var goldenCredentials = Credentials{SecretID: "AKIDgolden", SecretKey: "secretgolden"}

// TestAuthorizationMatchesReference 对齐 Python 参考实现的输出。
//
// 参考实现是 bfl/bfl2openai/upscale.py 的 _tc3_headers：它已在 2026-11 对
// 真实 MPS 接口跑通（DescribeImageTaskDetail 返回业务错误而不是 AuthFailure），
// 所以它算出的签名比"记忆里的官方向量"更可信。
func TestAuthorizationMatchesReference(t *testing.T) {
	got := goldenCredentials.Authorization(Request{
		Service:   "mps",
		Host:      "mps.tencentcloudapi.com",
		Action:    "DescribeImageTaskDetail",
		Body:      []byte(`{"TaskId":"-1"}`),
		Timestamp: goldenTimestamp,
	})
	want := "TC3-HMAC-SHA256 Credential=AKIDgolden/2024-11-30/mps/tc3_request, " +
		"SignedHeaders=content-type;host;x-tc-action, " +
		"Signature=0f5097fb456cb0d69d6f5388bd2ad4e67d5ec144d73cd609494bfd12c1169ee3"
	if got != want {
		t.Fatalf("authorization mismatch\n got: %s\nwant: %s", got, want)
	}
}

// TestAuthorizationBindsBody 钉住"签名绑定 body"这条不变量。
//
// 网关最容易犯的错是先签名、再改写 body（例如把 model 换成 upstream 名），
// 上游会回 AuthFailure 而不是"body 被改过"，排查成本极高。
func TestAuthorizationBindsBody(t *testing.T) {
	base := Request{
		Service:   "mps",
		Host:      "mps.tencentcloudapi.com",
		Action:    "ProcessImage",
		Body:      []byte(`{"a":1}`),
		Timestamp: goldenTimestamp,
	}
	changed := base
	changed.Body = []byte(`{"a":2}`)

	if got, want := goldenCredentials.Authorization(changed), goldenCredentials.Authorization(base); got == want {
		t.Fatal("changing the body must change the signature")
	}
}

// TestAuthorizationBindsTimestamp 钉住时间参与签名：重放窗口靠它，不是靠头。
func TestAuthorizationBindsTimestamp(t *testing.T) {
	base := Request{
		Service:   "mps",
		Host:      "mps.tencentcloudapi.com",
		Action:    "ProcessImage",
		Body:      []byte(`{"a":1}`),
		Timestamp: goldenTimestamp,
	}
	later := base
	later.Timestamp = goldenTimestamp.Add(time.Second)

	if got, want := goldenCredentials.Authorization(later), goldenCredentials.Authorization(base); got == want {
		t.Fatal("changing the timestamp must change the signature")
	}
}

// TestAuthorizationSignsLowercaseAction 钉住规范头的动作必须小写。
//
// 上游发的是 X-TC-Action: ProcessImage（原样），但规范串里要小写；
// 这两者不一致时腾讯云回的是签名不匹配，不会提示大小写。
func TestAuthorizationSignsLowercaseAction(t *testing.T) {
	request := Request{
		Service:   "mps",
		Host:      "mps.tencentcloudapi.com",
		Action:    "ProcessImage",
		Body:      []byte(`{}`),
		Timestamp: goldenTimestamp,
	}
	lower := request
	lower.Action = "processimage"

	if got, want := goldenCredentials.Authorization(lower), goldenCredentials.Authorization(request); got != want {
		t.Fatal("action case must not change the signature: the canonical form lowercases it")
	}
}

// TestHeadersCarryEveryXTCField 钉住 Headers 不漏字段。
func TestHeadersCarryEveryXTCField(t *testing.T) {
	headers := goldenCredentials.Headers(Request{
		Service:   "mps",
		Host:      "mps.tencentcloudapi.com",
		Action:    "ProcessImage",
		Body:      []byte(`{}`),
		Timestamp: goldenTimestamp,
	}, "2019-06-12", "ap-singapore")

	for _, name := range []string{
		"Authorization", "Content-Type", "X-TC-Action",
		"X-TC-Version", "X-TC-Timestamp", "X-TC-Region",
	} {
		if strings.TrimSpace(headers[name]) == "" {
			t.Errorf("header %s is empty", name)
		}
	}
	if got := headers["X-TC-Timestamp"]; got != "1733000000" {
		t.Errorf("X-TC-Timestamp = %q, want %q", got, "1733000000")
	}
}

// TestHeadersOmitEmptyRegion 钉住"区域为空时不下发空头"。
//
// 部分动作是全局的（不分区），发一个空的 X-TC-Region 会被上游当成非法区域。
func TestHeadersOmitEmptyRegion(t *testing.T) {
	headers := goldenCredentials.Headers(Request{
		Service:   "mps",
		Host:      "mps.tencentcloudapi.com",
		Action:    "DescribeRegions",
		Body:      []byte(`{}`),
		Timestamp: goldenTimestamp,
	}, "2019-06-12", "")

	if _, exists := headers["X-TC-Region"]; exists {
		t.Fatal("an empty region must not be sent")
	}
}
