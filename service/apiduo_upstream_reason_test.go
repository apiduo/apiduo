package service

import (
	"strings"
	"testing"
)

// 上游把整页 HTML 错误塞进任务失败原因时，客户端不该收到一整个网页；
// 但上游自己的 JSON message 要原样保留，那才是可行动的信息。
func TestSanitizeUpstreamReason(t *testing.T) {
	cases := []struct {
		name       string
		text       string
		statusCode int
		want       string
	}{
		{
			name:       "html page becomes one sentence",
			text:       "<html>\r\n<head><title>502 Bad Gateway</title></head>\r\n<body>alb</body></html>",
			statusCode: 502,
			want:       "upstream returned an HTML error page (HTTP 502)",
		},
		{
			// 🔴 2026-12-11 channel 618 的真实形态：整段是一条**可读的 JSON
			// message**，只是引用了上游 WAF 页的开头。旧实现的 Contains("<html")
			// 把它整句替换成 "HTML error page (HTTP 200)"，真正的 403 被吞掉。
			name:       "json message quoting mark up keeps its real status",
			text:       "上游返回非 JSON（HTTP 403）：<HTML><HEAD><TITLE>Access Denied</TITLE>",
			statusCode: 200,
			want:       "上游返回非 JSON（HTTP 403）：<HTML><HEAD><TITLE>Access Denied</TITLE>",
		},
		{
			// 整页 HTML 前面有空白时，TrimSpace 之后仍以标签起头 ⇒ 仍按页面处理。
			name:       "leading whitespace before a markup document still collapses",
			text:       "\n\n<!DOCTYPE html><html><body>502</body></html>",
			statusCode: 502,
			want:       "upstream returned an HTML error page (HTTP 502)",
		},
		{
			// 结构化错误体必须原样保留：上层的 presenter 要从中读 code。
			name: "json envelope is left verbatim",
			text: `{"error":{"code":"upstream_error","message":"content rejected"}}`,
			want: `{"error":{"code":"upstream_error","message":"content rejected"}}`,
		},
		{
			name: "whitespace collapses",
			text: "line one\r\n\tline two",
			want: "line one line two",
		},
		{
			name: "long text is truncated",
			text: strings.Repeat("x", 400),
			want: strings.Repeat("x", 300) + "…",
		},
		{
			name: "empty stays empty",
			text: "   ",
			want: "",
		},
	}
	for _, testCase := range cases {
		t.Run(testCase.name, func(t *testing.T) {
			if got := SanitizeUpstreamReason(testCase.text, testCase.statusCode); got != testCase.want {
				t.Fatalf("SanitizeUpstreamReason = %q, want %q", got, testCase.want)
			}
		})
	}
}
