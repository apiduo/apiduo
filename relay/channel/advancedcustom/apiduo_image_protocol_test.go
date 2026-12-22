package advancedcustom

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"mime"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var protocolTestPNG = []byte("\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR")

// 判别式素材：一张真 PNG 的 data URI。若折叠没读到图，后面的端点/编码断言必然不同。
func protocolTestDataURI() string {
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(protocolTestPNG)
}

func protocolCanonical(t *testing.T, body string) *imageCanonical {
	t.Helper()
	canonical, err := canonicalFromJSON([]byte(body))
	if err != nil {
		t.Fatalf("canonicalFromJSON: %v", err)
	}
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	return canonical
}

func protocolDecode(t *testing.T, plan *imagePlan) map[string]any {
	t.Helper()
	var fields map[string]any
	if err := json.Unmarshal(plan.Body, &fields); err != nil {
		t.Fatalf("plan body is not JSON: %v", err)
	}
	return fields
}

func TestSeedreamImageStaysOnPrimaryEndpoint(t *testing.T) {
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK}

	textOnly := protocolCanonical(t, `{"model":"m","prompt":"一只猫"}`)
	plan, err := planImageRequest(textOnly, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.UpstreamPath != "/v1/images/generations" {
		t.Fatalf("t2i should hit primary, got %s", plan.UpstreamPath)
	}
	if _, exists := protocolDecode(t, plan)["image"]; exists {
		t.Fatal("t2i must not carry an image key")
	}

	withImage := protocolCanonical(t,
		`{"model":"m","prompt":"换背景","image":"`+protocolTestDataURI()+`"}`)
	plan, err = planImageRequest(withImage, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.UpstreamPath != "/v1/images/generations" {
		t.Fatalf("seedream i2i must stay on the SAME endpoint, got %s", plan.UpstreamPath)
	}
	if plan.ContentType != "application/json" {
		t.Fatalf("seedream expects JSON, got %s", plan.ContentType)
	}
	if ref, _ := protocolDecode(t, plan)["image"].(string); !strings.HasPrefix(ref, "data:image/png;base64,") {
		t.Fatalf("image reference was lost: %#v", protocolDecode(t, plan)["image"])
	}
}

func TestImageProtocolPreservesVendorFieldsWithoutRoutingGroup(t *testing.T) {
	const extra = `{"group":"nested","id":9007199254740995}`
	canonical := protocolCanonical(t, `{"model":"m","prompt":"draw","group":"internal","seed":9007199254740993,"extra":`+extra+`}`)
	plan, err := planImageRequest(canonical, &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK})
	require.NoError(t, err)
	var body map[string]common.RawMessage
	require.NoError(t, common.Unmarshal(plan.Body, &body))
	assert.NotContains(t, body, "group")
	assert.Equal(t, "9007199254740993", string(body["seed"]))
	assert.Equal(t, extra, string(body["extra"]))
}

func TestSeedreamDropsMaskAndInlinesBareBase64(t *testing.T) {
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK}
	bare := base64.StdEncoding.EncodeToString(protocolTestPNG)
	canonical := protocolCanonical(t,
		`{"model":"m","prompt":"p","image":"`+bare+`","mask":"`+protocolTestDataURI()+`"}`)

	plan, err := planImageRequest(canonical, cfg)
	if err != nil {
		t.Fatal(err)
	}
	fields := protocolDecode(t, plan)
	if _, exists := fields["mask"]; exists {
		t.Fatal("seedream does not accept mask; forwarding it is a known bug")
	}
	if ref, _ := fields["image"].(string); !strings.HasPrefix(ref, "data:image/png;base64,") {
		t.Fatalf("bare base64 must be inlined as a data URI, got %#v", fields["image"])
	}
}

func TestGPTImage2RoutesByImagePresence(t *testing.T) {
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamOpenAI}

	textOnly := protocolCanonical(t, `{"model":"m","prompt":"p"}`)
	plan, err := planImageRequest(textOnly, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.UpstreamPath != "/v1/images/generations" {
		t.Fatalf("t2i -> primary, got %s", plan.UpstreamPath)
	}

	withImage := protocolCanonical(t,
		`{"model":"m","prompt":"p","image":"`+protocolTestDataURI()+`"}`)
	plan, err = planImageRequest(withImage, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.UpstreamPath != "/v1/images/edits" {
		t.Fatalf("i2i must be derived to edits, got %s", plan.UpstreamPath)
	}
	if !strings.HasPrefix(plan.ContentType, "multipart/form-data") {
		t.Fatalf("gpt-image-2 edits expects multipart, got %s", plan.ContentType)
	}
	body := string(plan.Body)
	if !strings.Contains(body, `name="image"`) || !strings.Contains(body, "image/png") {
		t.Fatalf("uploaded file part is missing from the form:\n%s", body[:min(len(body), 400)])
	}
}

func TestGPTImage2MultiImageUsesArrayField(t *testing.T) {
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamOpenAI}
	ref := protocolTestDataURI()
	canonical := protocolCanonical(t,
		`{"model":"m","prompt":"左红右蓝","image":["`+ref+`","`+ref+`"]}`)

	plan, err := planImageRequest(canonical, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if plan.ImageCount != 2 {
		t.Fatalf("expected 2 images, got %d", plan.ImageCount)
	}
	body := string(plan.Body)
	if strings.Count(body, `name="image[]"`) != 2 {
		t.Fatalf("two references must produce two image[] parts, got %d", strings.Count(body, `name="image[]"`))
	}
}

func TestEditPathDerivationKeepsQueryAndRejectsUnknown(t *testing.T) {
	path, err := deriveEditPath("/api/v3/images/generations?api-version=2024-10-21")
	if err != nil {
		t.Fatal(err)
	}
	if path != "/api/v3/images/edits?api-version=2024-10-21" {
		t.Fatalf("query must be preserved, got %s", path)
	}
	if _, err := deriveEditPath("/custom/generate"); err == nil {
		t.Fatal("unknown layout must be a config error, never a guess")
	}
}

// allowLoopbackForTest 只把回环放进白名单，用来指向 httptest；其余段仍按生产规则拒。
func allowLoopbackForTest(t *testing.T) {
	t.Helper()
	previous := imageRefAllowAddress
	imageRefAllowAddress = func(ip net.IP) error {
		if ip.IsLoopback() {
			return nil
		}
		return previous(ip)
	}
	t.Cleanup(func() { imageRefAllowAddress = previous })
}

// 下载层是 SSRF 的唯一闸门（已无 allow_url_fetch 开关），这些段必须默认拒绝。
func TestImageRefRejectsNonPublicAddresses(t *testing.T) {
	blocked := []string{
		"http://127.0.0.1/a.png",
		"http://10.0.0.1/a.png",
		"http://172.16.0.1/a.png",
		"http://192.168.1.1/a.png",
		"http://169.254.169.254/latest/meta-data/", // 云元数据
		"http://100.64.0.1/a.png",                  // CGNAT
		"http://224.0.0.1/a.png",                   // 多播
		"http://0.0.0.0/a.png",
		"http://localhost/a.png",
		"http://img.localtest.me/a.png", // 解析回 127.0.0.1 的别名
		"file:///etc/passwd",
		"ftp://example.com/a.png",
	}
	for _, raw := range blocked {
		parsed, err := url.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", raw, err)
		}
		if err := validateImageRefURL(context.Background(), parsed); err == nil {
			t.Fatalf("%s must be rejected", raw)
		}
	}
}

func TestImageRefDownloadEnforcesSizeLimit(t *testing.T) {
	allowLoopbackForTest(t)
	previous := imageMaxRefBytes
	imageMaxRefBytes = 64
	t.Cleanup(func() { imageMaxRefBytes = previous })

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(bytes.Repeat([]byte{0x89}, 65))
	}))
	defer server.Close()

	if _, err := fetchImageRef(context.Background(), server.URL+"/big.png"); err == nil {
		t.Fatal("oversized image must be rejected")
	}
}

// Go 默认跟随重定向且不重验 host：公网 URL 302 到内网就能绕过 SSRF 防线。
func TestImageRefDownloadRevalidatesRedirects(t *testing.T) {
	allowLoopbackForTest(t)
	target := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(protocolTestPNG)
	}))
	defer target.Close()

	redirector := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		to := strings.Replace(target.URL, "127.0.0.1", "localhost", 1) + "/a.png"
		http.Redirect(w, r, to, http.StatusFound)
	}))
	defer redirector.Close()

	if _, err := fetchImageRef(context.Background(), redirector.URL+"/a.png"); err == nil {
		t.Fatal("redirect to localhost must be rejected")
	}
}

func TestImageRefsDownloadConcurrentlyAndKeepOrder(t *testing.T) {
	allowLoopbackForTest(t)
	const count = imageRefDownloadWorkers * 2
	var inFlight, peak atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		current := inFlight.Add(1)
		for {
			observed := peak.Load()
			if current <= observed || peak.CompareAndSwap(observed, current) {
				break
			}
		}
		defer inFlight.Add(-1)
		time.Sleep(120 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		// 末尾带索引，用来验证写回顺序而不是完成顺序。
		index := r.URL.Query().Get("i")
		_, _ = w.Write(append(append([]byte{}, protocolTestPNG...), index[0]))
	}))
	defer server.Close()

	refs := make([]string, count)
	for i := range refs {
		// 单字符编码：两位数索引会让 index[0] 与 i 不再一一对应。
		refs[i] = fmt.Sprintf("%s/a.png?i=%c", server.URL, 'A'+i)
	}
	started := time.Now()
	blobs, err := resolveImageRefs(context.Background(), refs)
	elapsed := time.Since(started)
	if err != nil {
		t.Fatal(err)
	}
	if len(blobs) != count {
		t.Fatalf("expected %d blobs, got %d", count, len(blobs))
	}
	for i, blob := range blobs {
		if tail := blob.Data[len(blob.Data)-1]; tail != byte('A'+i) {
			t.Fatalf("blob %d out of order: tail=%q", i, tail)
		}
	}
	// 峰值在飞数才是并发度的直接证据：只看墙钟的话，4 路也能在阈值内跑完。
	if got := peak.Load(); got < int32(imageRefDownloadWorkers) {
		t.Fatalf("expected at least %d concurrent downloads, peak was %d", imageRefDownloadWorkers, got)
	}
	// 8 路 × 120ms，16 张两轮 ≈ 240ms；全串行要 1.92s。
	if elapsed > 700*time.Millisecond {
		t.Fatalf("downloads look serial: %s", elapsed)
	}
}

func TestImageRefsStopOnFirstError(t *testing.T) {
	allowLoopbackForTest(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.Contains(r.URL.Path, "bad") {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		time.Sleep(300 * time.Millisecond)
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(protocolTestPNG)
	}))
	defer server.Close()

	refs := []string{
		server.URL + "/ok1.png",
		server.URL + "/bad.png",
		server.URL + "/ok3.png",
		server.URL + "/ok4.png",
	}
	started := time.Now()
	_, err := resolveImageRefs(context.Background(), refs)
	if err == nil {
		t.Fatal("404 must fail the request")
	}
	if !strings.Contains(err.Error(), "404") {
		t.Fatalf("error should mention 404, got %v", err)
	}
	if elapsed := time.Since(started); elapsed > 500*time.Millisecond {
		t.Fatalf("remaining downloads were not cancelled: %s", elapsed)
	}
}

func TestCanonicalRejectsMalformedRequests(t *testing.T) {
	cases := []struct {
		name string
		body string
	}{
		{"no image and blank prompt", `{"model":"m","prompt":"   "}`},
		{"mask without image", `{"model":"m","prompt":"p","mask":"` + protocolTestDataURI() + `"}`},
		{"non-string image", `{"model":"m","prompt":"p","image":123}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canonical, err := canonicalFromJSON([]byte(tc.body))
			if err != nil {
				return // 解析阶段就拒绝，也算通过
			}
			if err := canonical.normalize(); err == nil {
				t.Fatalf("expected a 400-class rejection for %s", tc.body)
			}
		})
	}
}

// 需求口径：image 数组长度 1 也是图生图；长度 0 或为空是文生图。
// 这条用例要能证伪「把 ["ref"] 压成字符串 / 把 [] 当成有图」两种回归。
func TestImageArrayPresenceRules(t *testing.T) {
	ref := protocolTestDataURI()
	cases := []struct {
		name      string
		imageJSON string
		wantImage bool
		wantShape string
	}{
		{"长度0数组", `[]`, false, "absent"},
		{"全空元素数组", `["", "  "]`, false, "absent"},
		{"null", `null`, false, "absent"},
		{"空字符串", `""`, false, "absent"},
		{"长度1数组", `["` + ref + `"]`, true, "array-1"},
		{"长度2数组", `["` + ref + `","` + ref + `"]`, true, "array-2"},
		{"单字符串", `"` + ref + `"`, true, "string"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canonical := protocolCanonical(t,
				`{"model":"m","prompt":"p","image":`+tc.imageJSON+`}`)
			if got := canonical.hasImage(); got != tc.wantImage {
				t.Fatalf("hasImage = %v, want %v", got, tc.wantImage)
			}
			if tc.wantShape == "absent" {
				if _, exists := canonical.fields["image"]; exists {
					t.Fatal("empty image must be deleted, not forwarded as an empty key")
				}
				return
			}
			switch value := canonical.fields["image"].(type) {
			case string:
				if tc.wantShape != "string" {
					t.Fatalf("shape = string, want %s", tc.wantShape)
				}
			case []string:
				want := 1
				if tc.wantShape == "array-2" {
					want = 2
				}
				if len(value) != want || tc.wantShape == "string" {
					t.Fatalf("shape = array(len=%d), want %s", len(value), tc.wantShape)
				}
			default:
				t.Fatalf("unexpected image shape %T", value)
			}
		})
	}
}

func TestSingleElementArrayRoutesToImageToImage(t *testing.T) {
	ref := protocolTestDataURI()
	canonical := protocolCanonical(t,
		`{"model":"m","prompt":"p","image":["`+ref+`"]}`)

	seedream := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK}
	plan, err := planImageRequest(canonical, seedream)
	if err != nil {
		t.Fatal(err)
	}
	image := protocolDecode(t, plan)["image"]
	if values, ok := image.([]any); !ok || len(values) != 1 {
		t.Fatalf("seedream must keep a 1-element array, got %#v", image)
	}

	gpt := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamOpenAI}
	plan, err = planImageRequest(canonical, gpt)
	if err != nil {
		t.Fatal(err)
	}
	if plan.UpstreamPath != "/v1/images/edits" {
		t.Fatalf("a 1-element array IS image-to-image, expected edits endpoint, got %s", plan.UpstreamPath)
	}
	if plan.ImageCount != 1 {
		t.Fatalf("expected 1 image, got %d", plan.ImageCount)
	}
}

func TestEmptyArrayRoutesToTextToImage(t *testing.T) {
	for _, script := range []string{dto.ImageUpstreamARK, dto.ImageUpstreamOpenAI} {
		canonical := protocolCanonical(t, `{"model":"m","prompt":"p","image":[]}`)
		cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: script}
		plan, err := planImageRequest(canonical, cfg)
		if err != nil {
			t.Fatal(err)
		}
		if plan.UpstreamPath != "/v1/images/generations" {
			t.Fatalf("%s: empty array must go to primary, got %s", script, plan.UpstreamPath)
		}
		fields := protocolDecode(t, plan)
		if _, exists := fields["image"]; exists {
			t.Fatalf("%s: empty array must not reach upstream", script)
		}
	}
}

func TestCanonicalNormalisesN(t *testing.T) {
	canonical := protocolCanonical(t, `{"model":"m","prompt":"p","n":"abc"}`)
	if canonical.fields["n"] != 1 {
		t.Fatalf("invalid n must fall back to 1, got %#v", canonical.fields["n"])
	}
	absent := protocolCanonical(t, `{"model":"m","prompt":"p"}`)
	if _, exists := absent.fields["n"]; exists {
		t.Fatal("absent n must stay absent; defaults belong to the upstream")
	}
}

// 上游一次只产出一张：n 只决定计费张数，任何上游都不按 n 扇出。
func TestImagePlanSendsNToOne(t *testing.T) {
	ref := protocolTestDataURI()
	cases := []struct {
		name     string
		upstream string
		body     string
		form     bool
	}{
		{"ark t2i", dto.ImageUpstreamARK, `{"model":"m","prompt":"p","n":4}`, false},
		{"openai t2i", dto.ImageUpstreamOpenAI, `{"model":"m","prompt":"p","n":4}`, false},
		{"openai i2i", dto.ImageUpstreamOpenAI, `{"model":"m","prompt":"p","n":4,"image":"` + ref + `"}`, true},
		{"gemini t2i", dto.ImageUpstreamGemini, `{"model":"m","prompt":"p","n":4}`, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			canonical := protocolCanonical(t, tc.body)
			plan, err := planImageRequest(canonical, &dto.ImageProtocolConfig{Enabled: true, Upstream: tc.upstream})
			if err != nil {
				t.Fatal(err)
			}
			if tc.form {
				if got := protocolFormField(t, plan, "n"); got != "1" {
					t.Fatalf("upstream n = %q, want 1", got)
				}
			} else if value, exists := protocolDecode(t, plan)["n"]; exists && value != float64(1) {
				// Gemini 连这个字段都不发，等价于抠掉。
				t.Fatalf("upstream n = %#v, want 1 or absent", value)
			}
			// canonical 必须保留客户端原值：计费张数读的是它，不是上游副本。
			if canonical.fields["n"] != 4 {
				t.Fatalf("planning rewrote the client n: %#v", canonical.fields["n"])
			}
		})
	}
}

func protocolGenerationContext(t *testing.T, withImage bool) *gin.Context {
	t.Helper()
	fields := map[string]any{"model": "public-image", "prompt": "draw", "n": 4}
	if withImage {
		fields["image"] = protocolTestDataURI()
	}
	body := mustAdvancedCustomRawMessage(t, fields)
	c := advancedCustomGinContext("/v1/images/generations")
	c.Request.Body = io.NopCloser(bytes.NewReader(body))
	c.Request.ContentLength = int64(len(body))
	return c
}

func TestPrepareImageProtocolMappedModel(t *testing.T) {
	for _, tc := range []struct {
		name      string
		mode      int
		upstream  string
		withImage bool
		wantForm  bool
	}{
		{"generations ark", relayconstant.RelayModeImagesGenerations, dto.ImageUpstreamARK, false, false},
		{"generations openai", relayconstant.RelayModeImagesGenerations, dto.ImageUpstreamOpenAI, false, false},
		{"generations image openai", relayconstant.RelayModeImagesGenerations, dto.ImageUpstreamOpenAI, true, true},
		{"generations image ark", relayconstant.RelayModeImagesGenerations, dto.ImageUpstreamARK, true, false},
		{"edits openai", relayconstant.RelayModeImagesEdits, dto.ImageUpstreamOpenAI, true, true},
		{"edits ark", relayconstant.RelayModeImagesEdits, dto.ImageUpstreamARK, true, false},
		{"chat ark", relayconstant.RelayModeChatCompletions, dto.ImageUpstreamARK, false, false},
		{"chat openai", relayconstant.RelayModeChatCompletions, dto.ImageUpstreamOpenAI, false, false},
		{"chat image openai", relayconstant.RelayModeChatCompletions, dto.ImageUpstreamOpenAI, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := apiduoImageTestInfo()
			info.RelayMode = tc.mode
			info.OriginModelName = "public-image"
			info.UpstreamModelName = "vendor-image"
			info.IsModelMapped = true
			info.ChannelOtherSettings.ImageProtocol.Upstream = tc.upstream

			var c *gin.Context
			wantCount := 4
			switch tc.mode {
			case relayconstant.RelayModeImagesGenerations:
				c = protocolGenerationContext(t, tc.withImage)
			case relayconstant.RelayModeImagesEdits:
				body, contentType := apiduoTestMultipartBody(t,
					[][2]string{{"model", "public-image"}, {"prompt", "draw"}, {"n", "4"}},
					[]apiduoTestPart{{field: "image", filename: "a.png", contentType: "image/png", data: apiduoTestPNG}})
				c, _ = imageGinContext("/v1/images/edits")
				c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/edits", body)
				c.Request.Header.Set("Content-Type", contentType)
			case relayconstant.RelayModeChatCompletions:
				c = advancedCustomGinContext("/v1/chat/completions")
				wantCount = 1
				var content any = "draw"
				if tc.withImage {
					content = []any{
						map[string]any{"type": "text", "text": "draw"},
						map[string]any{"type": "image_url", "image_url": map[string]any{"url": protocolTestDataURI()}},
					}
				}
				info.Request = &dto.GeneralOpenAIRequest{
					Model:    "public-image",
					Messages: []dto.Message{{Role: "user", Content: content}},
				}
			}
			defer common.CleanupBodyStorage(c)

			adaptor := &Adaptor{}
			plan, handled, err := adaptor.prepareImageProtocol(c, info)
			require.NoError(t, err)
			require.True(t, handled)
			require.NotNil(t, plan)
			if tc.wantForm {
				require.True(t, strings.HasPrefix(plan.ContentType, "multipart/form-data"))
				assert.Equal(t, "vendor-image", protocolFormField(t, plan, "model"))
				if tc.mode != relayconstant.RelayModeChatCompletions {
					assert.Equal(t, "1", protocolFormField(t, plan, "n"))
				}
			} else {
				require.Equal(t, "application/json", plan.ContentType)
				fields := protocolDecode(t, plan)
				assert.Equal(t, "vendor-image", fields["model"])
				if tc.mode != relayconstant.RelayModeChatCompletions {
					assert.Equal(t, float64(1), fields["n"])
				}
				if tc.withImage {
					assert.NotEmpty(t, fields["image"])
				}
			}
			assert.Equal(t, "public-image", adaptor.imageClientModel)
			assert.Equal(t, wantCount, adaptor.imageRequestCount)
			assert.Equal(t, "public-image", info.OriginModelName)
			assert.Equal(t, "vendor-image", info.UpstreamModelName)
			assert.True(t, info.IsModelMapped)
			if tc.mode == relayconstant.RelayModeChatCompletions {
				assert.Equal(t, "public-image", info.Request.(*dto.GeneralOpenAIRequest).Model)
			}
		})
	}
}

func TestImagePlanAppliesMappedModelToUpstreamOnly(t *testing.T) {
	const original = `{"model":"public-image","prompt":"draw","n":4}`
	const missing = `{"prompt":"draw","n":4}`
	const numeric = `{"model":42,"prompt":"draw","n":4}`
	for _, tc := range []struct {
		name          string
		upstream      string
		body          string
		upstreamModel string
		isModelMapped bool
		wantModel     string
	}{
		{"same name", dto.ImageUpstreamARK, original, "public-image", true, "public-image"},
		{"trim", dto.ImageUpstreamOpenAI, original, " \tvendor-image\n", true, "vendor-image"},
		{"empty", dto.ImageUpstreamARK, original, "", true, "public-image"},
		{"whitespace", dto.ImageUpstreamOpenAI, original, " \t ", true, "public-image"},
		{"unmapped", dto.ImageUpstreamARK, original, "vendor-image", false, "public-image"},
		{"missing mapped", dto.ImageUpstreamOpenAI, missing, "vendor-image", true, "vendor-image"},
		{"missing unmapped", dto.ImageUpstreamARK, missing, "vendor-image", false, ""},
		{"numeric", dto.ImageUpstreamARK, numeric, "vendor-image", true, "vendor-image"},
		{"seedream", "seedream", original, "vendor-image", true, "vendor-image"},
		{"gpt-image-2", "gpt-image-2", original, "vendor-image", true, "vendor-image"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canonical := protocolCanonical(t, tc.body)
			model := canonical.model()
			rawModel := canonical.fields["model"]
			cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: tc.upstream}
			plan, err := planImageRequestWithModel(context.Background(), canonical, cfg, tc.upstreamModel, tc.isModelMapped)
			require.NoError(t, err)
			fields := protocolDecode(t, plan)
			if tc.wantModel == "" {
				assert.NotContains(t, fields, "model")
			} else {
				assert.Equal(t, tc.wantModel, fields["model"])
			}
			assert.Equal(t, model, canonical.model())
			assert.Equal(t, rawModel, canonical.fields["model"])
			assert.Equal(t, 4, canonical.fields["n"])
		})
	}
}

func TestImagePlanModelMappingDoesNotLeakAcrossAttempts(t *testing.T) {
	canonical := protocolCanonical(t, `{"model":"public-image","prompt":"draw"}`)
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK}
	for _, attempt := range []struct {
		model  string
		mapped bool
	}{
		{"vendor-a", true},
		{"vendor-b", true},
		{"public-image", false},
	} {
		plan, err := planImageRequestWithModel(context.Background(), canonical, cfg, attempt.model, attempt.mapped)
		require.NoError(t, err)
		assert.Equal(t, attempt.model, protocolDecode(t, plan)["model"])
		assert.Equal(t, "public-image", canonical.model())
	}
}

func TestImageProtocolMappedModelMatchesUpstreamURL(t *testing.T) {
	const generations = "/v1/models/vendor-image/images/generations"
	for _, tc := range []struct {
		name     string
		upstream string
		model    string
		editPath string
		wantPath string
	}{
		{"ark", dto.ImageUpstreamARK, "vendor-image", "", generations},
		{"openai", dto.ImageUpstreamOpenAI, "vendor-image", "", generations},
		{"openai edits", dto.ImageUpstreamOpenAI, "vendor-image", "/v1/models/{model}/images/edits", "/v1/models/vendor-image/images/edits"},
		{"gemini", dto.ImageUpstreamGemini, "google/vendor-image", "", "/models/google/vendor-image:generateContent"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			info := advancedCustomRelayInfo(&dto.AdvancedCustomConfig{})
			info.RelayMode = relayconstant.RelayModeImagesGenerations
			info.RequestURLPath = "/v1/images/generations"
			info.OriginModelName = "public-image"
			info.UpstreamModelName = tc.model
			info.IsModelMapped = true
			info.ChannelOtherSettings.PrimaryEndpoint = "/v1/models/{model}/images/generations"
			info.ChannelOtherSettings.ImageProtocol = &dto.ImageProtocolConfig{
				Enabled: true, Upstream: tc.upstream, EditPath: tc.editPath,
			}
			c := protocolGenerationContext(t, tc.editPath != "")
			defer common.CleanupBodyStorage(c)
			adaptor := &Adaptor{}
			plan, handled, err := adaptor.prepareImageProtocol(c, info)
			require.NoError(t, err)
			require.True(t, handled)
			target, err := adaptor.GetRequestURL(info)
			require.NoError(t, err)
			parsed, err := url.Parse(target)
			require.NoError(t, err)
			if tc.upstream == dto.ImageUpstreamGemini {
				assert.Contains(t, target, tc.wantPath)
				assert.NotContains(t, protocolDecode(t, plan), "model")
				return
			}
			assert.Equal(t, tc.wantPath, parsed.Path)
			if tc.editPath != "" {
				assert.Equal(t, tc.model, protocolFormField(t, plan, "model"))
			} else {
				assert.Equal(t, tc.model, protocolDecode(t, plan)["model"])
			}
		})
	}
}

func TestImagePlanKeepsAbsentN(t *testing.T) {
	plan, err := planImageRequest(
		protocolCanonical(t, `{"model":"m","prompt":"p"}`),
		&dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK},
	)
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := protocolDecode(t, plan)["n"]; exists {
		t.Fatal("absent n must stay absent; the default belongs to the upstream")
	}
}

// protocolFormField 读 multipart plan 里的文本字段，缺失返回空串。
func protocolFormField(t *testing.T, plan *imagePlan, key string) string {
	t.Helper()
	_, params, err := mime.ParseMediaType(plan.ContentType)
	if err != nil {
		t.Fatalf("content type %q: %v", plan.ContentType, err)
	}
	reader := multipart.NewReader(bytes.NewReader(plan.Body), params["boundary"])
	for {
		part, err := reader.NextPart()
		if err == io.EOF {
			return ""
		}
		if err != nil {
			t.Fatalf("read form: %v", err)
		}
		if part.FormName() != key {
			continue
		}
		value, err := io.ReadAll(part)
		if err != nil {
			t.Fatalf("read field %q: %v", key, err)
		}
		return string(value)
	}
}

// 口径：只要不是 b64_json 就优先要 url。缺席与非法值都归一到 url ——
// 图像响应的 base64 动辄几 MB，客户端不写这个字段通常只是没想到。
func TestCanonicalDefaultsResponseFormatToURL(t *testing.T) {
	for _, body := range []string{
		`{"model":"m","prompt":"p"}`,                         // 缺席
		`{"model":"m","prompt":"p","response_format":null}`,  // 空值
		`{"model":"m","prompt":"p","response_format":""}`,    // 空串
		`{"model":"m","prompt":"p","response_format":"png"}`, // 非法值
		`{"model":"m","prompt":"p","response_format":"url"}`, // 显式 url
	} {
		canonical := protocolCanonical(t, body)
		if got := canonical.fields["response_format"]; got != "url" {
			t.Errorf("%s: response_format = %#v, want \"url\"", body, got)
		}
	}

	canonical := protocolCanonical(t,
		`{"model":"m","prompt":"p","response_format":"b64_json"}`)
	if got := canonical.fields["response_format"]; got != "b64_json" {
		t.Fatalf("explicit b64_json must survive, got %#v", got)
	}
}

// 契约：chat 入口的载体固定是 url。
//
// chat 的 response_format 是 {type, json_schema}，语义是「输出 JSON 还是自由文本」，
// 与 images 的同名字段只是同名；字符串写法在反序列化阶段就被 dto.ResponseFormat 拒了，
// 根本到不了这里。这条测试钉住的是「即使请求带了它，canonical 仍按默认走 url」，
// 顺带声明一处刻意偏差：要 base64 只能走 /v1/images/generations。
func TestFoldChatNeverTreatsResponseFormatAsCarrier(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model:          "m",
		Messages:       []dto.Message{{Role: "user", Content: "draw a cat"}},
		ResponseFormat: &dto.ResponseFormat{Type: "json_object"},
	}
	canonical, err := canonicalFromChat(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := canonical.normalize(); err != nil {
		t.Fatal(err)
	}
	if got := canonical.fields["response_format"]; got != "url" {
		t.Fatalf("chat response_format leaked into the carrier: %#v", got)
	}
}

func TestFoldChatTakesLastUserTurnAndKeepsSystemImagesOut(t *testing.T) {
	request := &dto.GeneralOpenAIRequest{
		Model: "m",
		Messages: []dto.Message{
			{Role: "system", Content: []any{
				map[string]any{"type": "text", "text": "画风：写实"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": "https://example.com/style.png"}},
			}},
			{Role: "user", Content: "第一版"},
			{Role: "assistant", Content: "好的"},
			{Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "把背景换成纯黑"},
				map[string]any{"type": "image_url", "image_url": map[string]any{"url": protocolTestDataURI()}},
			}},
		},
	}

	canonical, err := canonicalFromChat(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := canonical.normalize(); err != nil {
		t.Fatal(err)
	}
	if prompt := canonical.fields["prompt"]; prompt != "画风：写实\n\n把背景换成纯黑" {
		t.Fatalf("system prefix + last user text, got %#v", prompt)
	}
	refs := canonical.imageRefs()
	if len(refs) != 1 || !strings.HasPrefix(refs[0], "data:image/png;base64,") {
		t.Fatalf("only the last user image should survive, got %#v", refs)
	}
}

func TestFoldChatRejectsNoUserAndUnknownRole(t *testing.T) {
	if _, err := canonicalFromChat(&dto.GeneralOpenAIRequest{
		Model: "m", Messages: []dto.Message{{Role: "system", Content: "x"}},
	}); err == nil {
		t.Fatal("no user turn must be rejected")
	}
	if _, err := canonicalFromChat(&dto.GeneralOpenAIRequest{
		Model: "m", Messages: []dto.Message{{Role: "usre", Content: "x"}},
	}); err == nil {
		t.Fatal("a misspelled user role must not silently degrade into history")
	}
}

// 口径：chat 回包与文本模型同构 —— message.content 是字符串，图片写成
// markdown。流式与非流式共用同一份 chatImageMarkdown，否则同一个入口在
// stream 两边给两种形状，客户端得写两套解析。
func TestWrapChatCompletionUsesMarkdownContent(t *testing.T) {
	response := &imageResponse{
		Created: 1730000000,
		Data: []imageResponseItem{
			{URL: "https://cdn.example.com/a.png"},
			{B64JSON: base64.StdEncoding.EncodeToString(protocolTestPNG)},
		},
		Extras: map[string]any{"usage": map[string]any{"total_tokens": 7}},
	}
	wrapped, err := wrapChatCompletion(response, "client-model")
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(wrapped, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope["object"] != "chat.completion" || envelope["model"] != "client-model" {
		t.Fatalf("wrong envelope: %#v", envelope)
	}
	content, ok := envelope["choices"].([]any)[0].(map[string]any)["message"].(map[string]any)["content"].(string)
	if !ok {
		t.Fatalf("content must be a string like a text model, got %#v", envelope["choices"])
	}
	if !strings.Contains(content, "![image](https://cdn.example.com/a.png)") {
		t.Fatalf("url image missing from markdown: %q", content)
	}
	if !strings.Contains(content, "![image](data:image/png;base64,") {
		t.Fatalf("b64_json must become a data URI, got %q", content)
	}
	if usage, ok := envelope["usage"].(map[string]any); !ok || usage["total_tokens"] != float64(7) {
		t.Fatalf("upstream usage lost: %#v", envelope["usage"])
	}
}

func TestWrapChatCompletionStreamIsSSE(t *testing.T) {
	response := &imageResponse{
		Created: 1730000000,
		Data: []imageResponseItem{{
			URL: "https://cdn.example.com/a.png",
			// size 是 images 形状的字段，item 带它时也不能被抬到 chunk 顶层。
			Extras: map[string]any{"size": "1024x1024"},
		}},
		Extras: map[string]any{},
	}
	payload, err := wrapChatCompletionStream(response, "client-model")
	if err != nil {
		t.Fatal(err)
	}
	frames := strings.Split(strings.TrimSpace(string(payload)), "\n\n")
	if len(frames) != 3 || frames[2] != "data: [DONE]" {
		t.Fatalf("expected content chunk + finish chunk + [DONE], got %#v", frames)
	}
	var first map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(frames[0], "data: ")), &first); err != nil {
		t.Fatal(err)
	}
	if first["object"] != "chat.completion.chunk" {
		t.Fatalf("wrong chunk object: %#v", first["object"])
	}
	if _, exists := first["size"]; exists {
		t.Fatalf("images-only size must not surface on a chat chunk: %#v", first["size"])
	}
	delta := first["choices"].([]any)[0].(map[string]any)["delta"].(map[string]any)
	if delta["content"] != "![image](https://cdn.example.com/a.png)" {
		t.Fatalf("stream delta should carry the same markdown, got %#v", delta["content"])
	}
	var last map[string]any
	if err := json.Unmarshal([]byte(strings.TrimPrefix(frames[1], "data: ")), &last); err != nil {
		t.Fatal(err)
	}
	if last["choices"].([]any)[0].(map[string]any)["finish_reason"] != "stop" {
		t.Fatal("the final chunk must carry finish_reason=stop")
	}
}

// 需求口径：入口只保证回包形状完整，不替上游判定业务成败。
// 上游 200 + 空 data[] 时 chat 仍要给出 content 字段（哪怕是空数组）。
func TestEmptyImageDataKeepsChatContentShape(t *testing.T) {
	response := &imageResponse{Created: 1, Extras: map[string]any{}}
	wrapped, err := wrapChatCompletion(response, "client-model")
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(wrapped, &envelope); err != nil {
		t.Fatal(err)
	}
	choices, ok := envelope["choices"].([]any)
	if !ok || len(choices) != 1 {
		t.Fatalf("choices missing: %#v", envelope["choices"])
	}
	message := choices[0].(map[string]any)["message"].(map[string]any)
	content, exists := message["content"]
	if !exists {
		t.Fatal("content key must exist even when upstream returned no images")
	}
	// 与文本模型同构：没有图就是空字符串，不是一个空数组。
	if text, ok := content.(string); !ok || text != "" {
		t.Fatalf("content should be an empty string, got %#v", content)
	}
}

// 产物像素不进回包：decode 不注解，encode 不出现 size 键。
// 上游自己的 size 字段同样丢弃（§5.1）。真实宽高只用于网关内部校验。
func TestDecodeImageResponseDropsDeliveredSize(t *testing.T) {
	blob := testPNGImage(t, 1295, 1214)
	raw, err := json.Marshal(map[string]any{
		"created": 1730000000,
		"data": []any{map[string]any{
			"b64_json": base64.StdEncoding.EncodeToString(blob),
			"size":     "1024x1024",
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := decodeImageResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, exists := decoded.Data[0].Extras["size"]; exists {
		t.Fatalf("decoded item must not carry a size: %v", got)
	}

	body, err := encodeImageResponse(decoded, nil)
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(body, &envelope); err != nil {
		t.Fatal(err)
	}
	entry := envelope["data"].([]any)[0].(map[string]any)
	if got, exists := entry["size"]; exists {
		t.Fatalf("envelope must not carry a size: %v", got)
	}

	// URL 引用没有字节可读：不填，不猜。
	urlOnly, err := decodeImageResponse([]byte(`{"created":1,"data":[{"url":"https://cdn.example.com/a.png"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, exists := urlOnly.Data[0].Extras["size"]; exists {
		t.Fatalf("url-only item must not carry a size: %#v", urlOnly.Data[0].Extras)
	}
}

// size 的三种写法在 canonical 层收敛成 WxH：下游只有一种形状要处理。
// WxH 原样保留，不因为「接近官方表」被改成表值（1295x1214 必须保持）。
func TestNormalizeSizeFoldsToPixels(t *testing.T) {
	cases := []struct {
		size      string
		aspect    string
		imageSize string
		want      string
	}{
		{size: "1024x1024", want: "1024x1024"},
		{size: "2048x2048", want: "2048x2048"},
		{size: "1295x1214", want: "1295x1214"},
		{size: "1:1", want: "1024x1024"},
		{size: "16:9", want: "1376x768"},
		{size: "9 / 16", want: "768x1376"},
		// x 分隔的小数值是比例，不是 16×9 像素（duck 会 400）。
		{size: "16x9", want: "1376x768"},
		{size: "9x16", want: "768x1376"},
		{size: "1x1", want: "1024x1024"},
		{size: "1K", want: "1024x1024"},
		{size: "2K", want: "2048x2048"},
		{size: "4k", want: "4096x4096"},
		// 显式比例覆盖像素的比例维，档位沿用该像素所在的档。
		{size: "2048x2048", aspect: "16:9", want: "2752x1536"},
		{size: "3840x2160", aspect: "1:1", want: "4096x4096"},
		// image_size 别名只在 size 没表态档位时补位。
		{size: "1:1", imageSize: "2K", want: "2048x2048"},
		{size: "4K", imageSize: "1K", want: "4096x4096"},
		{size: "", aspect: "16:9", want: "1376x768"},
		{size: "", imageSize: "2K", want: "2048x2048"},
		// auto / 全缺：不臆造尺寸。
		{size: "auto", want: "auto"},
		{size: "", want: ""},
	}
	for _, tc := range cases {
		canonical := newImageCanonical()
		canonical.fields["prompt"] = "a cat"
		if tc.size != "" {
			canonical.fields["size"] = tc.size
		}
		if tc.aspect != "" {
			canonical.fields["aspect_ratio"] = tc.aspect
		}
		if tc.imageSize != "" {
			canonical.fields["image_size"] = tc.imageSize
		}
		if err := canonical.normalize(); err != nil {
			t.Fatalf("%q + %q + %q: %v", tc.size, tc.aspect, tc.imageSize, err)
		}
		got, _ := canonical.fields["size"].(string)
		if got != tc.want {
			t.Fatalf("%q + %q + %q -> %q, want %q", tc.size, tc.aspect, tc.imageSize, got, tc.want)
		}
	}
}

func TestNormalizeSizeRejectsUnusable(t *testing.T) {
	cases := []struct {
		size      string
		aspect    string
		imageSize string
	}{
		{size: "999"},
		{size: "abc"},
		{size: "0x1024"},
		{size: "8192x8192"},
		{size: "1024x1024", aspect: "wide"},
		{size: "", aspect: "1:1", imageSize: "8K"},
	}
	for _, tc := range cases {
		canonical := newImageCanonical()
		canonical.fields["prompt"] = "a cat"
		if tc.size != "" {
			canonical.fields["size"] = tc.size
		}
		if tc.aspect != "" {
			canonical.fields["aspect_ratio"] = tc.aspect
		}
		if tc.imageSize != "" {
			canonical.fields["image_size"] = tc.imageSize
		}
		if err := canonical.normalize(); err == nil {
			t.Fatalf("%q + %q must be rejected", tc.size, tc.aspect)
		}
	}
}

// 类型错误必须 400：写成数字会被静默忽略，客户端以为尺寸生效了。
// null 与缺席等价，不算错误。
func TestNormalizeSizeRejectsNonStringFields(t *testing.T) {
	cases := []map[string]any{
		{"size": 1024},
		{"size": true},
		{"aspect_ratio": 16},
		{"image_size": 2048},
	}
	for _, fields := range cases {
		canonical := newImageCanonical()
		canonical.fields["prompt"] = "a cat"
		for key, value := range fields {
			canonical.fields[key] = value
		}
		if err := canonical.normalize(); err == nil {
			t.Fatalf("%#v must be rejected", fields)
		}
	}

	canonical := newImageCanonical()
	canonical.fields["prompt"] = "a cat"
	canonical.fields["size"] = nil
	if err := canonical.normalize(); err != nil {
		t.Fatalf("null size must be treated as absent: %v", err)
	}
}

// 空字符串 size 不能残留：原样透传会让 ark 形状的上游收到 size:""。
func TestNormalizeSizeDropsEmptyString(t *testing.T) {
	canonical := newImageCanonical()
	canonical.fields["prompt"] = "a cat"
	canonical.fields["size"] = "  "
	if err := canonical.normalize(); err != nil {
		t.Fatalf("normalize: %v", err)
	}
	if _, exists := canonical.fields["size"]; exists {
		t.Fatalf("empty size must be dropped, got %#v", canonical.fields["size"])
	}

	plan, err := planImageRequest(canonical, &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if _, exists := decodeGeminiPlanBody(t, plan.Body)["size"]; exists {
		t.Fatal("size must not reach the upstream when the client sent an empty string")
	}
}

// 归一化之后，ark 形状的上游收到的是像素：duck 对 1:1 会静默给 3:2。
func TestPlanARKReceivesPixelSizeForRatioInput(t *testing.T) {
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamARK}
	for _, tc := range []struct{ in, want string }{
		{"1:1", "1024x1024"},
		{"4K", "4096x4096"},
		{"16:9", "1376x768"},
	} {
		canonical := newImageCanonical()
		canonical.fields["prompt"] = "a cat"
		canonical.fields["size"] = tc.in
		if err := canonical.normalize(); err != nil {
			t.Fatalf("%q: normalize: %v", tc.in, err)
		}
		plan, err := planImageRequest(canonical, cfg)
		if err != nil {
			t.Fatalf("%q: plan: %v", tc.in, err)
		}
		body := decodeGeminiPlanBody(t, plan.Body)
		if body["size"] != tc.want {
			t.Fatalf("%q -> size %v, want %s", tc.in, body["size"], tc.want)
		}
		for _, key := range []string{"aspect_ratio", "image_size"} {
			if _, exists := body[key]; exists {
				t.Fatalf("%q: %s must not reach an ark-shaped upstream", tc.in, key)
			}
		}
	}
}

func TestDecodeImageResponseRejectsEmptyData(t *testing.T) {
	if _, err := decodeImageResponse([]byte(`{"created":1,"data":[]}`)); err != nil {
		t.Fatal("decode should succeed; an empty data array is a valid response envelope")
	}
	if _, err := decodeImageResponse([]byte(`{"created":1}`)); err == nil {
		t.Fatal("missing data array must be an error")
	}
}

func min(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// chat 折叠只认 OpenAI 标准字段，只产出 model/prompt/image，
// n / size / temperature / tools 等一律不往下传。
func TestCanonicalFromChatIgnoresNonStandardFields(t *testing.T) {
	n := 4
	request := &dto.GeneralOpenAIRequest{
		Model:       "m",
		N:           &n,
		Size:        "2048x2048",
		Temperature: floatPtr(0.7),
		Messages: []dto.Message{
			{Role: "user", Content: "一只猫"},
		},
	}
	canonical, err := canonicalFromChat(request)
	if err != nil {
		t.Fatal(err)
	}
	if err := canonical.normalize(); err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"n", "size", "temperature", "tools", "stream"} {
		if _, exists := canonical.fields[key]; exists {
			t.Fatalf("non-standard chat field %q must not reach the image request", key)
		}
	}
	if canonical.fields["prompt"] != "一只猫" || canonical.hasImage() {
		t.Fatalf("prompt must drive text-to-image, got %#v", canonical.fields)
	}
}

func floatPtr(v float64) *float64 { return &v }

// 只认 OpenAI chat 标准图片 part：type=image_url + image_url.url。
// detail 等其它字段忽略；非标准写法不得被误判成垫图。
func TestChatOnlyRecognisesStandardImageURLPart(t *testing.T) {
	ref := protocolTestDataURI()
	standard := &dto.GeneralOpenAIRequest{Model: "m", Messages: []dto.Message{{
		Role: "user", Content: []any{map[string]any{
			"type":      "image_url",
			"image_url": map[string]any{"url": ref, "detail": "high"},
		}},
	}}}
	canonical, err := canonicalFromChat(standard)
	if err != nil {
		t.Fatal(err)
	}
	if err := canonical.normalize(); err != nil {
		t.Fatal(err)
	}
	if !canonical.hasImage() || canonical.imageRefs()[0] != ref {
		t.Fatalf("standard image_url part must be recognised: %#v", canonical.fields)
	}

	nonStandard := []any{
		map[string]any{"type": "input_image", "image_url": map[string]any{"url": ref}},
		map[string]any{"type": "image", "image_url": map[string]any{"url": ref}},
		map[string]any{"type": "image_url", "image_url": ref},
		map[string]any{"type": "image_url", "url": ref},
		map[string]any{"type": "image_url", "image_url": map[string]any{"detail": "high"}},
	}
	for index, part := range nonStandard {
		request := &dto.GeneralOpenAIRequest{Model: "m", Messages: []dto.Message{{
			Role: "user", Content: []any{
				map[string]any{"type": "text", "text": "p"},
				part,
			},
		}}}
		canonical, err := canonicalFromChat(request)
		if err != nil {
			t.Fatalf("case %d: %v", index, err)
		}
		if err := canonical.normalize(); err != nil {
			t.Fatalf("case %d: %v", index, err)
		}
		if canonical.hasImage() {
			t.Fatalf("case %d must NOT be treated as an image: %#v", index, part)
		}
	}
}

// response_format 决定上游返回 url 还是 b64_json。走 /v1/images/edits 的
// multipart 路径也必须把它带过去，否则客户端要 url 却收到默认的大 b64_json。
func TestGPTImage2FormKeepsResponseFormat(t *testing.T) {
	cfg := &dto.ImageProtocolConfig{Enabled: true, Upstream: dto.ImageUpstreamOpenAI}

	for _, tc := range []struct {
		name string
		body string
		want string
	}{
		{"url", `{"model":"m","prompt":"p","image":"` + protocolTestDataURI() + `","response_format":"url","size":"1024x1024"}`, "url"},
		{"b64_json", `{"model":"m","prompt":"p","image":"` + protocolTestDataURI() + `","response_format":"b64_json"}`, "b64_json"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			canonical := protocolCanonical(t, tc.body)
			plan, err := planImageRequest(canonical, cfg)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.HasPrefix(plan.ContentType, "multipart/form-data") {
				t.Fatalf("expected multipart, got %s", plan.ContentType)
			}
			_, params, err := mime.ParseMediaType(plan.ContentType)
			if err != nil || params["boundary"] == "" {
				t.Fatalf("bad content type %q: %v", plan.ContentType, err)
			}
			reader := multipart.NewReader(bytes.NewReader(plan.Body), params["boundary"])
			fields := make(map[string]string)
			for {
				part, err := reader.NextPart()
				if err == io.EOF {
					break
				}
				if err != nil {
					t.Fatal(err)
				}
				if part.FileName() != "" {
					continue // 文件 part
				}
				data, err := io.ReadAll(part)
				if err != nil {
					t.Fatal(err)
				}
				fields[part.FormName()] = string(data)
			}
			if fields["response_format"] != tc.want {
				t.Fatalf("form response_format = %q, want %q; fields=%#v",
					fields["response_format"], tc.want, fields)
			}
			if fields["prompt"] != "p" {
				t.Fatalf("prompt missing from form: %#v", fields)
			}
		})
	}

	// 非法值在 canonical 归一化时变成 url，form 里必须是 url 而不是原值。
	canonical := protocolCanonical(t,
		`{"model":"m","prompt":"p","image":"`+protocolTestDataURI()+`","response_format":"png"}`)
	plan, err := planImageRequest(canonical, cfg)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(plan.Body), `name="response_format"`) {
		t.Fatal("response_format must reach the form; the default is url now")
	}
	if strings.Contains(string(plan.Body), "\r\n\r\npng\r\n") {
		t.Fatal("the illegal value must not reach the upstream verbatim")
	}
}

// 存储没配（测试环境的常态）时，base64 必须原样留着 —— 这正是
// 「缺配置就透传上游」的那条退路。
func TestAlignImageCarriersLeavesBase64WhenStoreDisabled(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(protocolTestPNG)
	response := &imageResponse{Created: 1, Data: []imageResponseItem{{B64JSON: b64}}}

	changed := alignImageCarriers(context.Background(), 0, response, true)

	if changed {
		t.Fatal("nothing may change while no artifact storage is configured")
	}
	if response.Data[0].B64JSON != b64 {
		t.Error("base64 must survive untouched")
	}
	if response.Data[0].URL != "" {
		t.Errorf("url must stay empty, got %q", response.Data[0].URL)
	}
}

// 客户端明确要 b64 时，即便存储可用也不该动它。
func TestAlignImageCarriersKeepsB64WhenClientAskedForIt(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(protocolTestPNG)
	response := &imageResponse{Created: 1, Data: []imageResponseItem{{B64JSON: b64}}}

	if alignImageCarriers(context.Background(), 0, response, false) {
		t.Fatal("nothing to do: upstream already answered with base64")
	}
	if response.Data[0].B64JSON != b64 {
		t.Error("base64 must survive untouched")
	}
}

// 反向：客户端要 b64 而上游给链接时，取不回来就保留链接 —— 不能因为一次
// 下载失败就让整个响应失败。
func TestAlignImageCarriersKeepsURLWhenFetchFails(t *testing.T) {
	// 私网地址会被下载器直接拒绝，正好用来走失败分支。
	url := "http://127.0.0.1:9/nope.png"
	response := &imageResponse{Created: 1, Data: []imageResponseItem{{URL: url}}}

	if alignImageCarriers(context.Background(), 0, response, false) {
		t.Fatal("a rejected fetch must leave the item untouched")
	}
	if response.Data[0].URL != url || response.Data[0].B64JSON != "" {
		t.Errorf("item changed: %#v", response.Data[0])
	}
}

func TestEncodeImageResponseRoundTripsExtras(t *testing.T) {
	response := &imageResponse{
		Created: 1730000000,
		Data: []imageResponseItem{{
			URL:    "https://cdn.example.com/a.png",
			Extras: map[string]any{"revised_prompt": "rp", "size": "1024x1024"},
		}},
		Extras: map[string]any{"usage": map[string]any{"total_tokens": 7}},
	}
	encoded, err := encodeImageResponse(response, nil)
	if err != nil {
		t.Fatal(err)
	}
	var envelope map[string]any
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope["created"] != float64(1730000000) {
		t.Errorf("created lost: %#v", envelope["created"])
	}
	if _, ok := envelope["usage"]; !ok {
		t.Error("usage is the billing input and must survive")
	}
	entry := envelope["data"].([]any)[0].(map[string]any)
	if entry["url"] != "https://cdn.example.com/a.png" || entry["revised_prompt"] != "rp" {
		t.Errorf("item fields lost: %#v", entry)
	}
	if _, exists := entry["b64_json"]; exists {
		t.Error("b64_json must not appear once it was replaced by a url")
	}
}

// 上游只报张数时，回包要补上本次结算的 token，否则「响应说 generated_images、
// 账单按 196 token 收」会让人以为计费口径不一致。
func TestEncodeImageResponseFillsEstimatedTokens(t *testing.T) {
	response := &imageResponse{
		Created: 1,
		Data:    []imageResponseItem{{URL: "https://cdn.example.com/a.png"}},
		Extras:  map[string]any{"usage": map[string]any{"generated_images": 1}},
	}
	usage := &dto.Usage{
		PromptTokens:           9,
		CompletionTokens:       196,
		TotalTokens:            205,
		PromptTokensDetails:    dto.InputTokenDetails{TextTokens: 9},
		CompletionTokenDetails: dto.OutputTokenDetails{ImageTokens: 196},
	}

	encoded, err := encodeImageResponse(response, usage)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Usage map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Usage["generated_images"] != float64(1) {
		t.Errorf("upstream generated_images lost: %#v", envelope.Usage)
	}
	if envelope.Usage["input_tokens"] != float64(9) || envelope.Usage["output_tokens"] != float64(196) {
		t.Errorf("token fields missing: %#v", envelope.Usage)
	}
	if envelope.Usage["total_tokens"] != float64(205) {
		t.Errorf("total = %#v", envelope.Usage["total_tokens"])
	}
	details, _ := envelope.Usage["output_tokens_details"].(map[string]any)
	if details["image_tokens"] != float64(196) {
		t.Errorf("img_o missing: %#v", envelope.Usage)
	}
}

// Gemini 上游的 usageMetadata 被折进 imageResponse.Usage，Extras 里没有 usage
// 对象。回包不能因此写成空对象，必须落成标准 token 字段。
func TestEncodeImageResponseFillsTokensWithoutEnvelopeUsage(t *testing.T) {
	response := &imageResponse{
		Created: 1,
		Data:    []imageResponseItem{{URL: "https://cdn.example.com/a.png"}},
	}
	usage := &dto.Usage{
		PromptTokens:           13,
		CompletionTokens:       1602,
		TotalTokens:            1615,
		CompletionTokenDetails: dto.OutputTokenDetails{ImageTokens: 1120},
	}

	encoded, err := encodeImageResponse(response, usage)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Usage map[string]any `json:"usage"`
	}
	if err := json.Unmarshal(encoded, &envelope); err != nil {
		t.Fatal(err)
	}
	if envelope.Usage["input_tokens"] != float64(13) || envelope.Usage["output_tokens"] != float64(1602) {
		t.Errorf("token fields missing: %#v", envelope.Usage)
	}
	if len(envelope.Usage) == 0 {
		t.Error("usage must not be an empty object")
	}
	in, _ := envelope.Usage["input_tokens_details"].(map[string]any)
	if in["text_tokens"] != float64(13) || in["image_tokens"] != float64(0) {
		t.Errorf("input details = %#v, want the whole prompt on text", in)
	}
	out, _ := envelope.Usage["output_tokens_details"].(map[string]any)
	if out["image_tokens"] != float64(1120) || out["text_tokens"] != float64(482) {
		t.Errorf("output details = %#v, want 1120 image + 482 text/thoughts", out)
	}
}

func TestImageRefRetriesOnceOnConnectionDrop(t *testing.T) {
	allowLoopbackForTest(t)
	var hits atomic.Int32
	// 声明 1024 字节却只写 8 字节：客户端读 body 时拿到 unexpected EOF。
	// 用「半个响应」而不是掐连接，是为了避开 net/http 对幂等 GET 的内部重试，
	// 让 hits 只反映我们自己的重试次数。
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		if hits.Add(1) == 1 {
			w.Header().Set("Content-Length", "1024")
			_, _ = w.Write(protocolTestPNG)
			return
		}
		_, _ = w.Write(protocolTestPNG)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer server.Close()

	blob, err := fetchImageRef(context.Background(), server.URL+"/a.png")
	if err != nil {
		t.Fatalf("a dropped connection must be retried once: %v", err)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("expected 2 attempts, got %d", got)
	}
	if !bytes.Equal(blob.Data, protocolTestPNG) {
		t.Fatalf("payload mismatch: %q", blob.Data)
	}
}

func TestImageRefStatusErrorsAreNotRetried(t *testing.T) {
	allowLoopbackForTest(t)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()

	if _, err := fetchImageRef(context.Background(), server.URL+"/a.png"); err == nil {
		t.Fatal("404 must fail")
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("4xx must not be retried, got %d attempts", got)
	}
}

// 2026-11-25 线上事故的回归闸：端到端预算必须大于首字节判据，整批预算不能
// 小于单张预算，否则「慢但能下」的多图请求会再次整批 400。
func TestImageRefTimeoutBudgetsStayOrdered(t *testing.T) {
	if imageURLFetchTimeout <= imageURLHeaderTimeout {
		t.Fatalf("end-to-end %s must exceed header budget %s", imageURLFetchTimeout, imageURLHeaderTimeout)
	}
	if imageRefBatchTimeout < imageURLFetchTimeout {
		t.Fatalf("batch budget %s must cover a single image %s", imageRefBatchTimeout, imageURLFetchTimeout)
	}
}

func TestImageRefStopsAfterMaxAttempts(t *testing.T) {
	allowLoopbackForTest(t)
	var hits atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Content-Type", "image/png")
		w.Header().Set("Content-Length", "1024")
		_, _ = w.Write(protocolTestPNG)
	}))
	server.Config.ErrorLog = log.New(io.Discard, "", 0)
	defer server.Close()

	if _, err := fetchImageRef(context.Background(), server.URL+"/a.png"); err == nil {
		t.Fatal("persistent drops must fail")
	}
	if got := hits.Load(); got != int32(imageRefFetchAttempts) {
		t.Fatalf("expected %d attempts, got %d", imageRefFetchAttempts, got)
	}
}

// 502 分流的判据在错误类型上：网关侧（网络 / 5xx / 408 / 429）才允许客户端重试，
// 目标明确 4xx 说明是 URL 本身不行，仍归 400。
func TestImageReferenceFetchErrorClassification(t *testing.T) {
	allowLoopbackForTest(t)
	cases := []struct {
		name        string
		status      int
		gatewaySide bool
	}{
		{"service unavailable is gateway side", http.StatusServiceUnavailable, true},
		{"bad gateway is gateway side", http.StatusBadGateway, true},
		{"rate limited is gateway side", http.StatusTooManyRequests, true},
		{"request timeout is gateway side", http.StatusRequestTimeout, true},
		{"not found is client side", http.StatusNotFound, false},
		{"forbidden is client side", http.StatusForbidden, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tc.status)
			}))
			defer server.Close()

			_, err := downloadImageRef(context.Background(), imageRefHTTPClient, server.URL+"/a.png")
			if err == nil {
				t.Fatal("expected failure")
			}
			var fetchErr *imageReferenceFetchError
			if got := errors.As(err, &fetchErr); got != tc.gatewaySide {
				t.Fatalf("gateway-side=%v, want %v (err=%v)", got, tc.gatewaySide, err)
			}
		})
	}

	// 端口直接关掉：连接失败必须算网关侧。
	dead := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	target := dead.URL + "/a.png"
	dead.Close()

	_, err := downloadImageRef(context.Background(), imageRefHTTPClient, target)
	if err == nil {
		t.Fatal("closed port must fail")
	}
	var fetchErr *imageReferenceFetchError
	if !errors.As(err, &fetchErr) {
		t.Fatalf("connection failure must be gateway-side: %v", err)
	}
}

// 下载失败要让客户端看到 502 且保留重试；不能和「请求写错了」共用 400。
func TestDoImageProtocolRequestMapsFetchFailureToBadGateway(t *testing.T) {
	allowLoopbackForTest(t)
	gin.SetMode(gin.TestMode)

	upstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusServiceUnavailable)
	}))
	defer upstream.Close()

	info := apiduoImageTestInfo()
	info.RelayMode = relayconstant.RelayModeImagesGenerations

	body := fmt.Sprintf(`{"model":"m","prompt":"p","image":"%s/a.png"}`, upstream.URL)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations", strings.NewReader(body))
	c.Request.Header.Set("Content-Type", "application/json")

	adaptor := &Adaptor{}
	_, handled, err := adaptor.doImageProtocolRequest(c, info)
	if !handled {
		t.Fatal("generations request must be handled by the image protocol")
	}
	var apiErr *types.NewAPIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("must be an API error, got %T: %v", err, err)
	}
	if apiErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("download failure must be 502, got %d (%v)", apiErr.StatusCode, err)
	}
	if types.IsSkipRetryError(apiErr) {
		t.Fatal("gateway-side failure must stay retryable")
	}
}

// 上游改写器把 base64 换成了地址（历史配置留下的形态）：align 只归位，
// 不再下载回来重存一遍。
func TestAlignImageCarriersMovesRemoteReferenceIntoURL(t *testing.T) {
	const link = "https://oss.example.com/cdn/apiduo/response/2026/11/25/abc123.png"
	response := &imageResponse{Created: 1, Data: []imageResponseItem{{B64JSON: link}}}

	changed := alignImageCarriers(context.Background(), 0, response, true)

	if !changed {
		t.Fatal("a misplaced link must be moved, otherwise the client gets a url inside b64_json")
	}
	if response.Data[0].URL != link {
		t.Errorf("url = %q, want %q", response.Data[0].URL, link)
	}
	if response.Data[0].B64JSON != "" {
		t.Errorf("b64_json must be cleared, got %q", response.Data[0].B64JSON)
	}
}

// 同一个错位形态进 chat 的 markdown 拼装：按链接用，不能 502。
func TestReferenceForItemAcceptsRemoteReference(t *testing.T) {
	const link = "https://oss.example.com/cdn/apiduo/response/2026/11/25/abc123.png"
	item := imageResponseItem{B64JSON: link}

	reference, err := item.referenceForItem()

	if err != nil {
		t.Fatalf("a misplaced link must not fail the whole response: %v", err)
	}
	if reference != link {
		t.Errorf("reference = %q, want %q", reference, link)
	}
}

// 反向的守护：真正的 base64 仍然要编成 data URI，不能被误判成链接。
func TestReferenceForItemStillEncodesBase64(t *testing.T) {
	b64 := base64.StdEncoding.EncodeToString(protocolTestPNG)
	item := imageResponseItem{B64JSON: b64}

	reference, err := item.referenceForItem()

	if err != nil {
		t.Fatalf("base64 item must be accepted: %v", err)
	}
	if !strings.HasPrefix(reference, "data:image/") || !strings.Contains(reference, ";base64,") {
		t.Errorf("reference must be a data URI, got %q", reference[:40])
	}
}

// 没有配存储时，上游给的链接必须原样留着：既不该下载，也不该改写成空。
func TestAlignImageCarriersLeavesRemoteURLWhenStoreDisabled(t *testing.T) {
	const link = "https://upstream.example.com/files/abc.jpg"
	response := &imageResponse{Created: 1, Data: []imageResponseItem{{URL: link}}}

	changed := alignImageCarriers(context.Background(), 0, response, true)

	if changed {
		t.Fatal("nothing may change while no artifact storage is configured")
	}
	if response.Data[0].URL != link || response.Data[0].B64JSON != "" {
		t.Errorf("item changed: %#v", response.Data[0])
	}
}
