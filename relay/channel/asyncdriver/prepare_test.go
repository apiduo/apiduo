package asyncdriver_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
	// 注册 mps 驱动，让 Prepare 的端到端用例走真实实现而不是桩。
	_ "github.com/QuantumNous/new-api/relay/channel/asyncdriver/mps"
)

func samplePNG(t *testing.T, width, height int) []byte {
	t.Helper()
	var buffer bytes.Buffer
	if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, width, height))); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buffer.Bytes()
}

// TestParseTargetEdge 钉住 size 的三种写法与唯一一种拒绝。
func TestParseTargetEdge(t *testing.T) {
	ok := map[string]int{
		"1k":        1024,
		"2K":        2048,
		"4k":        4096,
		"8k":        8192,
		"4096x2730": 4096,
		"1024x2048": 2048,
		" 2k ":      2048,
	}
	for size, want := range ok {
		got, err := asyncdriver.ParseTargetEdge(size)
		if err != nil {
			t.Fatalf("%q: unexpected error %v", size, err)
		}
		if got != want {
			t.Fatalf("%q: got %d, want %d", size, got, want)
		}
	}
	for _, size := range []string{"", "16:9", "auto", "big", "-1024x768", "1024x"} {
		if _, err := asyncdriver.ParseTargetEdge(size); !errors.Is(err, asyncdriver.ErrSizeRequired) {
			t.Fatalf("%q: want asyncdriver.ErrSizeRequired, got %v", size, err)
		}
	}
}

// TestPrepareEndToEnd 走完整链路：解析 → 解码 → 上传 → 签名。
//
// 这条用例的价值在于它把五个组件串起来验证了一次；每个组件各自的单测
// 都绿、拼起来不工作，是这类流水线最常见的失败模式。
func TestPrepareEndToEnd(t *testing.T) {
	raw := samplePNG(t, 2048, 1024)
	payload := []byte(`{"model":"super-resolution","image":"https://example.com/in.png","size":"4k"}`)

	var uploaded struct {
		key  string
		body []byte
		mime string
	}
	request, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: payload,
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore","object_prefix":"apiduo/sr/"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "AKIDx", SecretKey: "skx"},
		Fetch: func(_ context.Context, url string) ([]byte, error) {
			if url != "https://example.com/in.png" {
				t.Fatalf("unexpected url %q", url)
			}
			return raw, nil
		},
		Put: func(_ context.Context, _, _, key string, body []byte, mime string) error {
			uploaded.key, uploaded.body, uploaded.mime = key, body, mime
			return nil
		},
		Now: func() time.Time { return time.Unix(1733000000, 0) },
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if uploaded.key == "" || !bytes.Equal(uploaded.body, raw) || uploaded.mime != "image/png" {
		t.Fatalf("upload did not receive the input: key=%q mime=%q bytes=%d", uploaded.key, uploaded.mime, len(uploaded.body))
	}
	if request.Method != "POST" || request.Headers["X-TC-Action"] != "ProcessImage" {
		t.Fatalf("unexpected request: %s %s", request.Method, request.Headers["X-TC-Action"])
	}
	if !bytes.Contains(request.Body, []byte(`"Percent":2`)) {
		t.Fatalf("body must carry percent 2 for 2048→4096: %s", request.Body)
	}
}

// TestPrepareStopsBeforeUploadOnBadSize 钉住"非法 size 不上传、不提交"。
//
// 上传虽然不收费，但它是一次真实的写操作：为一个注定 400 的请求往桶里写
// 一个对象，会让生命周期规则与审计都多出一堆垃圾。
func TestPrepareStopsBeforeUploadOnBadSize(t *testing.T) {
	uploaded := false
	_, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"16:9"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 800, 600), nil },
		Put: func(context.Context, string, string, string, []byte, string) error {
			uploaded = true
			return nil
		},
	})
	if !errors.Is(err, asyncdriver.ErrSizeRequired) {
		t.Fatalf("want asyncdriver.ErrSizeRequired, got %v", err)
	}
	if uploaded {
		t.Fatal("an invalid size must not upload anything")
	}
}

// TestPrepareRefusesScaleBeyondLimit 钉住"倍数超限在提交前拒绝"。
func TestPrepareRefusesScaleBeyondLimit(t *testing.T) {
	_, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"8k"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore","percent_max":4}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1024, 1024), nil },
		Put:         func(context.Context, string, string, string, []byte, string) error { return nil },
	})
	if err == nil {
		t.Fatal("8x against a 4x limit must fail before submitting")
	}
}

// TestPrepareRequiresUpstream 钉住"没选内置上游时不要走进这条链路"。
func TestPrepareRequiresUpstream(t *testing.T) {
	if _, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{}); !errors.Is(err, asyncdriver.ErrNoUpstream) {
		t.Fatalf("want asyncdriver.ErrNoUpstream, got %v", err)
	}
}

// TestPrepareTakesFirstImage 钉住"多图只取第 0 张"。
func TestPrepareTakesFirstImage(t *testing.T) {
	fetched := ""
	_, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":["https://example.com/first.png","https://example.com/second.png"],"size":"2k"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch: func(_ context.Context, url string) ([]byte, error) {
			fetched = url
			return samplePNG(t, 512, 512), nil
		},
		Put: func(context.Context, string, string, string, []byte, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if fetched != "https://example.com/first.png" {
		t.Fatalf("fetched %q, want the first image", fetched)
	}
}
