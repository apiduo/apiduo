package cos

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

var (
	goldenCredentials = Credentials{SecretID: "AKIDgolden", SecretKey: "secretgolden"}
	goldenNow         = time.Unix(1733000000, 0)
	goldenTTL         = 24 * time.Hour
)

// TestAuthorizationMatchesReference 对齐 Python 参考实现的输出。
//
// 参考实现是 bfl/bfl2openai/upscale.py 的 cos_ci_signed_url：它签出的 GET
// 地址在 2026-10 起被用于真实 CI 超分读取，签名有效。这比"按文档重写一遍
// 再自我验证"更可信。
func TestAuthorizationMatchesReference(t *testing.T) {
	got := goldenCredentials.Authorization(Request{
		Method: "GET",
		Path:   "/apiduo/sr/test.png",
		Query:  url.Values{"ci-process": {"AISuperResolution"}, "magnify": {"2"}},
		TTL:    goldenTTL,
		Now:    goldenNow,
	})
	want := "q-sign-algorithm=sha1&q-ak=AKIDgolden" +
		"&q-sign-time=1733000000;1733086400&q-key-time=1733000000;1733086400" +
		"&q-header-list=&q-url-param-list=ci-process;magnify" +
		"&q-signature=dc3d921fcf512d2bfd528cd3eabcded60b6c8c9d"
	if got != want {
		t.Fatalf("authorization mismatch\n got: %s\nwant: %s", got, want)
	}
}

// TestAuthorizationWithoutQuery 钉住"无参数也能签"：上传用的就是这一支。
func TestAuthorizationWithoutQuery(t *testing.T) {
	auth := goldenCredentials.Authorization(Request{
		Method: "PUT",
		Path:   "/apiduo/sr/in.png",
		TTL:    time.Minute,
		Now:    goldenNow,
	})
	if !strings.Contains(auth, "&q-url-param-list=&") {
		t.Fatalf("a request without query must sign an empty parameter list: %s", auth)
	}
	if !strings.Contains(auth, "&q-signature=") {
		t.Fatalf("missing signature: %s", auth)
	}
}

// TestAuthorizationBindsMethod 钉住方法参与签名。
//
// PUT 与 GET 同路径共用同一签名会让"只读凭证"变成"可写凭证"：COS 校验
// 方法，这是它防止签名被跨方法复用的唯一手段。
func TestAuthorizationBindsMethod(t *testing.T) {
	base := Request{Path: "/a.png", TTL: time.Hour, Now: goldenNow}
	put, get := base, base
	put.Method, get.Method = "PUT", "GET"
	if goldenCredentials.Authorization(put) == goldenCredentials.Authorization(get) {
		t.Fatal("method must change the signature")
	}
}

// TestAuthorizationBindsTTL 钉住有效期参与签名：延长有效期必须重签。
func TestAuthorizationBindsTTL(t *testing.T) {
	base := Request{Method: "GET", Path: "/a.png", Now: goldenNow, TTL: time.Hour}
	longer := base
	longer.TTL = 24 * time.Hour
	if goldenCredentials.Authorization(base) == goldenCredentials.Authorization(longer) {
		t.Fatal("ttl must change the signature")
	}
}

// TestAuthorizationBindsPath 钉住路径参与签名：换对象即换签名。
func TestAuthorizationBindsPath(t *testing.T) {
	base := Request{Method: "GET", Path: "/a.png", TTL: time.Hour, Now: goldenNow}
	other := base
	other.Path = "/b.png"
	if goldenCredentials.Authorization(base) == goldenCredentials.Authorization(other) {
		t.Fatal("path must change the signature")
	}
}

// TestPresignedURLKeepsSignatureVerbatim 钉住拼接方式。
//
// 签名串里的分号与等号是协议的一部分：再编码一次（%3B）会让 COS 读不到
// q-sign-time，回的是 SignatureDoesNotMatch 而不是参数错误。
func TestPresignedURLKeepsSignatureVerbatim(t *testing.T) {
	authority := "agi-1436636638.cos.ap-singapore.myqcloud.com"
	signed := goldenCredentials.PresignedURL(authority, Request{
		Method: "GET",
		Path:   "/apiduo/sr/out.png",
		TTL:    goldenTTL,
		Now:    goldenNow,
	})
	for _, want := range []string{
		"https://" + authority + "/apiduo/sr/out.png?",
		"q-sign-time=1733000000;1733086400",
		"q-url-param-list=&",
	} {
		if !strings.Contains(signed, want) {
			t.Errorf("signed url missing %q\nurl: %s", want, signed)
		}
	}
	if strings.Contains(signed, "%3B") {
		t.Errorf("the signature separators must stay literal: %s", signed)
	}
}

// TestPresignedURLTakesBareObjectKey 钉住"裸对象键也能签出可用链接"。
//
// Stage 产出的对象键不带前导斜杠；直接拼 URL 会得到 "<host>apiduo/..."，
// 少一个斜杠就是 404，而签名签的又是另一个串。这里同时断言 URL 形状与
// "带不带斜杠签出同一串"——两者不一致时，线上表现为 403 而不是 404。
func TestPresignedURLTakesBareObjectKey(t *testing.T) {
	creds := Credentials{SecretID: "ak", SecretKey: "sk"}
	now := time.Unix(1700000000, 0)
	withSlash := creds.PresignedURL("chaofen-1.cos.ap-guangzhou.myqcloud.com",
		Request{Method: "GET", Path: "/apiduo/sr/a.png", TTL: time.Hour, Now: now})
	bare := creds.PresignedURL("chaofen-1.cos.ap-guangzhou.myqcloud.com",
		Request{Method: "GET", Path: "apiduo/sr/a.png", TTL: time.Hour, Now: now})

	if withSlash != bare {
		t.Fatalf("a bare key must sign identically:\n%s\n%s", withSlash, bare)
	}
	if !strings.Contains(withSlash, ".myqcloud.com/apiduo/sr/a.png?") {
		t.Fatalf("host and path must be joined by a slash: %s", withSlash)
	}
}
