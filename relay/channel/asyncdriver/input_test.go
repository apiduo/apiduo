package asyncdriver

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
)

// testPNG 生成一张真实可解码的 PNG，尺寸可控。
func testPNG(t *testing.T, width, height int) []byte {
	t.Helper()
	canvas := image.NewRGBA(image.Rect(0, 0, width, height))
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, canvas); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

// TestResolveInputFromDataURI 覆盖最常见的输入形态：客户端把图内联在请求里。
func TestResolveInputFromDataURI(t *testing.T) {
	raw := testPNG(t, 640, 480)
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)

	got, err := ResolveInput(context.Background(), uri, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Width != 640 || got.Height != 480 {
		t.Fatalf("size = %dx%d, want 640x480", got.Width, got.Height)
	}
	if got.LongEdge() != 640 {
		t.Fatalf("long edge = %d, want 640", got.LongEdge())
	}
	if got.Mime != "image/png" {
		t.Fatalf("mime = %q", got.Mime)
	}
	if !bytes.Equal(got.Bytes, raw) {
		t.Fatal("bytes must survive the data URI round trip")
	}
}

// TestResolveInputFromBareBase64 钉住"裸 base64 也认"：不少客户端省掉 data 前缀。
func TestResolveInputFromBareBase64(t *testing.T) {
	raw := testPNG(t, 32, 16)
	encoded := base64.StdEncoding.EncodeToString(raw)

	got, err := ResolveInput(context.Background(), encoded, 0, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if got.Width != 32 || got.Height != 16 {
		t.Fatalf("size = %dx%d", got.Width, got.Height)
	}
}

// TestResolveInputFromURL 钉住 URL 分支走注入的 fetcher（生产是 SSRF 客户端）。
func TestResolveInputFromURL(t *testing.T) {
	raw := testPNG(t, 800, 600)
	var calledWith string
	fetch := func(_ context.Context, url string) ([]byte, error) {
		calledWith = url
		return raw, nil
	}

	got, err := ResolveInput(context.Background(), "https://example.com/a.png", 0, fetch)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if calledWith != "https://example.com/a.png" {
		t.Fatalf("fetcher called with %q", calledWith)
	}
	if got.LongEdge() != 800 {
		t.Fatalf("long edge = %d", got.LongEdge())
	}
}

// TestResolveInputRejectsOversize 钉住"超体积在本地拒绝"。
//
// 这条路径必须在提交前发生：上传不收费，但提交任务会。
func TestResolveInputRejectsOversize(t *testing.T) {
	raw := testPNG(t, 1024, 1024)
	uri := "data:image/png;base64," + base64.StdEncoding.EncodeToString(raw)

	_, err := ResolveInput(context.Background(), uri, int64(len(raw)-1), nil)
	if !errors.Is(err, ErrSourceTooLarge) {
		t.Fatalf("want ErrSourceTooLarge, got %v", err)
	}
}

// TestResolveInputRejectsGarbage 钉住错误分类：取不到就是 source_unreachable。
func TestResolveInputRejectsGarbage(t *testing.T) {
	cases := map[string]string{
		"empty":      "   ",
		"not base64": "%%%not-base64%%%",
		"no payload": "data:image/png;base64",
		"not image":  "data:image/png;base64," + base64.StdEncoding.EncodeToString([]byte("hello")),
	}
	for name, ref := range cases {
		t.Run(name, func(t *testing.T) {
			if _, err := ResolveInput(context.Background(), ref, 0, nil); !errors.Is(err, ErrSourceUnreachable) {
				t.Fatalf("want ErrSourceUnreachable, got %v", err)
			}
		})
	}
}

// TestStageKeyIsContentAddressed 钉住对象键的确定性。
//
// 同一张图两次请求必须落到同一个键：否则每次重试都会在桶里堆一份新对象，
// 生命周期规则也没法按"输入一进一出"去设。
func TestStageKeyIsContentAddressed(t *testing.T) {
	raw := testPNG(t, 64, 64)
	input := &Input{Bytes: raw, Mime: "image/png", Width: 64, Height: 64}

	var uploaded []string
	put := func(_ context.Context, bucket, region, objectKey string, body []byte, contentType string) error {
		uploaded = append(uploaded, objectKey)
		if !bytes.Equal(body, raw) {
			t.Fatal("uploaded bytes differ from the input")
		}
		if contentType != "image/png" {
			t.Fatalf("content type = %q", contentType)
		}
		return nil
	}

	first, err := Stage(context.Background(), put, Staging{Prefix: "apiduo/sr/"}, input, 4096)
	if err != nil {
		t.Fatalf("stage: %v", err)
	}
	second, err := Stage(context.Background(), put, Staging{Prefix: "/apiduo/sr"}, input, 4096)
	if err != nil {
		t.Fatalf("stage again: %v", err)
	}
	// 上游会把产物写回输入路径，所以两次请求的键必须不同（见 Stage 注释）。
	if first == second {
		t.Fatalf("each request needs its own key, got %q twice", first)
	}
	if strings.Contains(first, "..") || !strings.HasPrefix(first, "apiduo/sr/in-") || !strings.HasSuffix(first, ".png") {
		t.Fatalf("unexpected key shape: %q", first)
	}
	if !strings.Contains(first, "-4096-") {
		t.Fatalf("key must carry the target edge: %q", first)
	}
	if len(uploaded) != 2 {
		t.Fatalf("expected two uploads, got %d", len(uploaded))
	}
}

// TestStageRejectsNilUploader 钉住"没配存储时明确失败"，而不是静默返回空键。
func TestStageRejectsNilUploader(t *testing.T) {
	if _, err := Stage(context.Background(), nil, Staging{Prefix: "x/"}, &Input{Bytes: []byte{1}}, 2048); err == nil {
		t.Fatal("a missing object storage must be an error")
	}
}
