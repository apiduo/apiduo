package asyncdriver_test

import (
	"bytes"
	"context"
	"errors"
	"image"
	"image/png"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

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
	request, _, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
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

// TestPreparePassesThroughOnUnusableSize 钉住"size 折不出长边也交付原图"。
//
// 客户端只给 "16:9" 这种含糊值时，网关不知道要多清晰，就不该替它猜像素、也
// 不该拒单：把输入转存一份、签个长期链接还回去，是最不容易错的决定。
func TestPreparePassesThroughOnUnusableSize(t *testing.T) {
	uploaded := ""
	request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"16:9"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 800, 600), nil },
		Put: func(_ context.Context, _ string, _ string, key string, _ []byte, _ string) error {
			uploaded = key
			return nil
		},
	})
	if err != nil {
		t.Fatalf("an unusable size must not fail: %v", err)
	}
	if request != nil {
		t.Fatalf("a pass-through must not build an upstream request, got %+v", request)
	}
	if pass == nil {
		t.Fatal("want a pass-through result")
	}
	if pass.Reason != asyncdriver.PassThroughNoTargetEdge {
		t.Fatalf("want reason %q, got %q", asyncdriver.PassThroughNoTargetEdge, pass.Reason)
	}
	if pass.ObjectKey == "" || pass.ObjectKey != uploaded {
		t.Fatalf("the delivered object must be the uploaded one: key=%q uploaded=%q", pass.ObjectKey, uploaded)
	}
	if pass.InputEdge != 800 {
		t.Fatalf("want the real input long edge 800, got %d", pass.InputEdge)
	}
}

// TestPrepareRefusesScaleBeyondLimit 钉住"倍数超限在提交前拒绝"。
func TestPrepareRefusesScaleBeyondLimit(t *testing.T) {
	_, _, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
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

func TestPrepareUnsupportedScaleDoesNotUpload(t *testing.T) {
	uploads := 0
	request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.invalid/a.png","size":"8k"}`),
		Config: asyncdriver.Config{
			Upstream: "mps", UpstreamConfig: []byte(`{"bucket":"input-1","region":"ap-singapore","percent_max":4}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "fixture-id", SecretKey: "fixture-secret"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1024, 512), nil },
		Put: func(context.Context, string, string, string, []byte, string) error {
			uploads++
			return nil
		},
	})
	require.ErrorContains(t, err, "magnification")
	assert.Nil(t, request)
	assert.Nil(t, pass)
	assert.Zero(t, uploads, "a known unsupported scale must fail before staging")
}

// TestPrepareRequiresUpstream 钉住"没选内置上游时不要走进这条链路"。
func TestPrepareRequiresUpstream(t *testing.T) {
	if _, _, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{}); !errors.Is(err, asyncdriver.ErrNoUpstream) {
		t.Fatalf("want asyncdriver.ErrNoUpstream, got %v", err)
	}
}

// TestPrepareTakesFirstImage 钉住"多图只取第 0 张"。
func TestPrepareTakesFirstImage(t *testing.T) {
	fetched := ""
	_, _, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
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

// TestPreparePassesThroughWhenInputAlreadyMeetsTarget 钉住"够大就直出、不缩小"。
//
// 相等和"原图更大"都走这条路：MPS 没有降采样能力，硬调上游只会得到一张
// 一样大或更小的图，还白花一次钱。交付的是转存后的对象，不是客户给的地址。
func TestPreparePassesThroughWhenInputAlreadyMeetsTarget(t *testing.T) {
	cases := []struct {
		name  string
		size  string
		edge  int
		keyAt int
	}{
		{"equal", "1k", 1024, 1024},
		{"input larger", "1k", 2048, 2048},
		{"no size", "", 1024, 1024},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var staged string
			request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
				Payload: []byte(`{"image":"https://example.com/a.png","size":"` + tc.size + `"}`),
				Config: asyncdriver.Config{
					Upstream:       "mps",
					UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`),
				},
				Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
				Fetch: func(context.Context, string) ([]byte, error) {
					return samplePNG(t, tc.edge, tc.edge), nil
				},
				Put: func(_ context.Context, _ string, _ string, key string, _ []byte, _ string) error {
					staged = key
					return nil
				},
			})
			if err != nil {
				t.Fatalf("pass-through must not fail: %v", err)
			}
			if request != nil {
				t.Fatalf("no upstream request expected, got %+v", request)
			}
			if pass == nil || pass.ObjectKey == "" || pass.ObjectKey != staged {
				t.Fatalf("want the uploaded object delivered, got %+v (staged %q)", pass, staged)
			}
			if pass.InputEdge != tc.edge {
				t.Fatalf("input edge = %d, want %d", pass.InputEdge, tc.edge)
			}
			// 对象键里的数字必须是"目标，没有目标就原图长边"，不能出现 -0-。
			if strings.Contains(pass.ObjectKey, "-0-") {
				t.Fatalf("object key must not carry a zero edge: %s", pass.ObjectKey)
			}
		})
	}
}

// TestPrepareStillSubmitsWhenUpscaleIsPossible 钉住"能放大还是要调上游"，避免
// 修直出时把正常路径一起关掉。
func TestPrepareStillSubmitsWhenUpscaleIsPossible(t *testing.T) {
	request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"2k"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1024, 1024), nil },
		Put:         func(context.Context, string, string, string, []byte, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if pass != nil {
		t.Fatalf("1024→2048 must go upstream, got pass-through %+v", pass)
	}
	if request == nil || !strings.Contains(string(request.Body), `"Percent":2`) {
		t.Fatalf("want percent 2 in the submit body, got %+v", request)
	}
}

// TestPrepareRejectsOversizedEdgeBeforeUpload 钉住"长边超限在上传前拒绝"。
//
// 这条上限守的是成本，不是上游能力：直出路径会把原图整份写进桶，一张
// 两万像素见方的图没有任何客户价值，但会实打实占存储与带宽。
func TestPrepareRejectsOversizedEdgeBeforeUpload(t *testing.T) {
	uploaded := false
	_, _, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"1k"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore","max_input_edge":1200}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1600, 1200), nil },
		Put: func(context.Context, string, string, string, []byte, string) error {
			uploaded = true
			return nil
		},
	})
	if !errors.Is(err, asyncdriver.ErrSourceTooLarge) {
		t.Fatalf("want ErrSourceTooLarge, got %v", err)
	}
	if uploaded {
		t.Fatal("an oversized edge must be rejected before the upload")
	}
}

// TestPrepareAcceptsEdgeAtTheLimit 钉住边界是"超过才拒"，不是"达到就拒"。
func TestPrepareAcceptsEdgeAtTheLimit(t *testing.T) {
	_, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"1k"}`),
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore","max_input_edge":1024}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1024, 768), nil },
		Put:         func(context.Context, string, string, string, []byte, string) error { return nil },
	})
	if err != nil {
		t.Fatalf("edge == limit must pass: %v", err)
	}
	if pass == nil {
		t.Fatal("1024 input at 1k target is a pass-through")
	}
}

// TestImageFactsPixelsFollowTheAspectRatio 钉住像素折算的两种形态：
// 放大按比例缩放面积，直出就是原面积。
func TestImageFactsPixelsFollowTheAspectRatio(t *testing.T) {
	cases := []struct {
		name  string
		facts asyncdriver.ImageFacts
		want  int
	}{
		{"square upscale", asyncdriver.ImageFacts{Width: 1024, Height: 1024, TargetEdge: 2048}, 2048 * 2048},
		{"16:9 upscale", asyncdriver.ImageFacts{Width: 1920, Height: 1080, TargetEdge: 2048}, 2048 * 1152},
		{"pass-through", asyncdriver.ImageFacts{Width: 1920, Height: 1080, TargetEdge: 1024}, 1920 * 1080},
		{"equal edge", asyncdriver.ImageFacts{Width: 2048, Height: 1024, TargetEdge: 2048}, 2048 * 1024},
	}
	for _, tc := range cases {
		if got := tc.facts.Pixels(); got != tc.want {
			t.Fatalf("%s: Pixels() = %d, want %d", tc.name, got, tc.want)
		}
	}
}

func TestImageFactsRatioDeviation(t *testing.T) {
	for _, tc := range []struct {
		name   string
		width  int
		height int
		target string
		warn   bool
	}{
		{"same landscape", 4096, 3277, "5000x4000", false},
		{"same portrait", 3277, 4096, "4000x5000", false},
		{"one pixel rounding", 5001, 4001, "5000x4000", false},
		{"square became landscape", 2816, 1584, "2048x2048", true},
		{"portrait became landscape", 3072, 2304, "2304x3072", true},
		{"no target ratio", 4096, 2304, "8k", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			facts := asyncdriver.ImageFacts{Width: tc.width, Height: tc.height}
			assert.Equal(t, tc.warn, facts.RatioDeviation(tc.target) > 0.05)
		})
	}
}

// TestPassThroughStagesIntoTheOutputBucket 钉住"直出的交付物落在输出桶"。
//
// 拆桶之后输入桶按"搬运件"配生命周期（当天清），交付物要活到 24h 链接过期。
// 直出是我们自己写的那一份，若留在输入桶，它会跟着输入件的规则一起消失。
func TestPassThroughStagesIntoTheOutputBucket(t *testing.T) {
	stagedBucket := ""
	_, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"1k"}`),
		Config: asyncdriver.Config{
			Upstream: "mps",
			UpstreamConfig: []byte(`{"bucket":"input-1","region":"ap-guangzhou",
				"output_bucket":"delivery-1","output_region":"ap-guangzhou"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1024, 1024), nil },
		Put: func(_ context.Context, bucket string, _ string, _ string, _ []byte, _ string) error {
			stagedBucket = bucket
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if pass == nil {
		t.Fatal("1024 at 1k is a pass-through")
	}
	if stagedBucket != "delivery-1" || pass.Bucket != "delivery-1" {
		t.Fatalf("a pass-through must land in the output bucket: staged=%q delivered=%q",
			stagedBucket, pass.Bucket)
	}
}

// TestUpscaleStillStagesIntoTheInputBucket 钉住放大路径不变：输入写给上游读，
// 它必须留在输入桶（MPS 只读同账号同地域的那个桶）。
func TestUpscaleStillStagesIntoTheInputBucket(t *testing.T) {
	stagedBucket := ""
	_, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
		Payload: []byte(`{"image":"https://example.com/a.png","size":"2k"}`),
		Config: asyncdriver.Config{
			Upstream: "mps",
			UpstreamConfig: []byte(`{"bucket":"input-1","region":"ap-guangzhou",
				"output_bucket":"delivery-1","output_region":"ap-guangzhou"}`),
		},
		Credentials: asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
		Fetch:       func(context.Context, string) ([]byte, error) { return samplePNG(t, 1024, 1024), nil },
		Put: func(_ context.Context, bucket string, _ string, _ string, _ []byte, _ string) error {
			stagedBucket = bucket
			return nil
		},
	})
	if err != nil {
		t.Fatalf("Prepare: %v", err)
	}
	if pass != nil {
		t.Fatalf("1024→2k must go upstream, got pass-through %+v", pass)
	}
	if stagedBucket != "input-1" {
		t.Fatalf("an upscale input must stay in the input bucket, got %q", stagedBucket)
	}
}

// TestPrepareSkipPassThroughStageSkipsUploadAndFetchOnNoTarget 钉住编排内部直出的
// 零冗余路径：
//   - size 折不出长边（如 chat 入口 / size=none）：连下载和上传都不做；
//   - 输入已经达标：只下载量尺寸，不上传 COS 桶；
//   - 需要放大时：仍正常上传输入桶并提交任务。
func TestPrepareSkipPassThroughStageSkipsUploadAndFetchOnNoTarget(t *testing.T) {
	t.Run("no target edge skips both fetch and upload", func(t *testing.T) {
		fetched, uploaded := false, false
		request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
			Payload:              []byte(`{"image":"https://example.com/a.png"}`),
			Config:               asyncdriver.Config{Upstream: "mps", UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`)},
			Credentials:          asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
			SkipPassThroughStage: true,
			Fetch: func(context.Context, string) ([]byte, error) {
				fetched = true
				return samplePNG(t, 1024, 1024), nil
			},
			Put: func(context.Context, string, string, string, []byte, string) error {
				uploaded = true
				return nil
			},
		})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if request != nil || pass == nil {
			t.Fatalf("want pass-through without upstream request, got req=%+v pass=%+v", request, pass)
		}
		if pass.Reason != asyncdriver.PassThroughNoTargetEdge {
			t.Fatalf("reason = %q, want %q", pass.Reason, asyncdriver.PassThroughNoTargetEdge)
		}
		if fetched || uploaded {
			t.Fatalf("no-target pass-through must touch neither fetch nor put: fetched=%v uploaded=%v", fetched, uploaded)
		}
	})

	t.Run("already meets target skips upload", func(t *testing.T) {
		uploaded := false
		request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
			Payload:              []byte(`{"image":"https://example.com/a.png","size":"4k"}`),
			Config:               asyncdriver.Config{Upstream: "mps", UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`)},
			Credentials:          asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
			SkipPassThroughStage: true,
			Fetch:                func(context.Context, string) ([]byte, error) { return samplePNG(t, 4096, 4096), nil },
			Put: func(context.Context, string, string, string, []byte, string) error {
				uploaded = true
				return nil
			},
		})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if request != nil || pass == nil {
			t.Fatalf("want pass-through, got req=%+v pass=%+v", request, pass)
		}
		if pass.Reason != asyncdriver.PassThroughAlreadyMeetsTarget || pass.InputEdge != 4096 || pass.ObjectKey != "" {
			t.Fatalf("unexpected pass-through: %+v", pass)
		}
		if uploaded {
			t.Fatal("pass-through with SkipPassThroughStage must not upload to COS")
		}
	})

	t.Run("upscale still uploads and submits", func(t *testing.T) {
		uploaded := false
		request, pass, err := asyncdriver.Prepare(context.Background(), asyncdriver.PrepareInput{
			Payload:              []byte(`{"image":"https://example.com/a.png","size":"8k"}`),
			Config:               asyncdriver.Config{Upstream: "mps", UpstreamConfig: []byte(`{"bucket":"agi-1","region":"ap-singapore"}`)},
			Credentials:          asyncdriver.Credentials{SecretID: "a", SecretKey: "b"},
			SkipPassThroughStage: true,
			Fetch:                func(context.Context, string) ([]byte, error) { return samplePNG(t, 4096, 4096), nil },
			Put: func(context.Context, string, string, string, []byte, string) error {
				uploaded = true
				return nil
			},
		})
		if err != nil {
			t.Fatalf("Prepare: %v", err)
		}
		if pass != nil || request == nil || !uploaded {
			t.Fatalf("upscale must still stage and submit: req=%v pass=%v uploaded=%v", request != nil, pass, uploaded)
		}
	})
}
