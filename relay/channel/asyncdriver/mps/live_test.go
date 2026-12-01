//go:build apiduo_live

package mps_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"image"
	"image/png"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/pkg/cloud/cos"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver/mps"
)

// TestLiveSuperResolution 跑完整链路：输入落地 → ProcessImage → 轮询 → 产物。
//
// 这是唯一一条能证明"配置写对了"的测试：单测只能证明我们按自己的理解构造了
// 请求，这里证明上游认这个理解。
//
// 环境变量：
//
//	MPS_SECRET_ID / MPS_SECRET_KEY（或 TENCENT_API_KEY=ID|KEY）
//	MPS_OUTPUT_BUCKET / MPS_REGION
//	MPS_LIVE_INPUT_EDGE（可选，默认 1024）
func TestLiveSuperResolution(t *testing.T) {
	secretID, secretKey := credentials()
	bucket := os.Getenv("MPS_OUTPUT_BUCKET")
	region := os.Getenv("MPS_REGION")
	if secretID == "" || secretKey == "" || bucket == "" || region == "" {
		t.Skip("live MPS probe needs credentials and a bucket/region in the environment")
	}

	inputEdge := 1024
	if raw := os.Getenv("MPS_LIVE_INPUT_EDGE"); raw != "" {
		if parsed := atoiOr(raw, 0); parsed > 0 {
			inputEdge = parsed
		}
	}

	// 默认用一张有纹理的真实照片：全透明纯色的合成图没有可增强的内容，
	// 上游会一直停在 PROCESSING（实测 180s 无终态），把超时误判成链路故障。
	imageBytes := realImage(t)
	if imageBytes == nil {
		var buffer bytes.Buffer
		if err := png.Encode(&buffer, image.NewRGBA(image.Rect(0, 0, inputEdge, inputEdge))); err != nil {
			t.Fatalf("encode png: %v", err)
		}
		imageBytes = buffer.Bytes()
	}
	payload, err := json.Marshal(map[string]string{
		"model": "super-resolution",
		"image": "data:image/png;base64," + base64.StdEncoding.EncodeToString(imageBytes),
		"size":  "2k",
	})
	if err != nil {
		t.Fatalf("marshal payload: %v", err)
	}

	store := cos.Client{Credentials: cos.Credentials{SecretID: secretID, SecretKey: secretKey}}
	creds := asyncdriver.Credentials{SecretID: secretID, SecretKey: secretKey}
	configJSON, _ := json.Marshal(map[string]any{
		"bucket":           bucket,
		"region":           region,
		"object_prefix":    "apiduo/sr/live/",
		"max_input_edge":   4096,
		"max_input_bytes":  20 << 20,
		"max_wait_seconds": 180,
	})

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	// 调试模式：只查一个已存在的任务，不提交新的。零成本核对轮询报文。
	if existing := strings.TrimSpace(os.Getenv("MPS_LIVE_TASK_ID")); existing != "" {
		driver, _, err := asyncdriver.New("mps", configJSON)
		if err != nil {
			t.Fatalf("driver: %v", err)
		}
		probe, err := driver.Query(ctx, existing, creds)
		if err != nil {
			t.Fatalf("build query: %v", err)
		}
		t.Logf("query url=%s action=%s", probe.URL, probe.Headers["X-TC-Action"])
		t.Logf("query body=%s", probe.Body)
		raw := post(t, probe)
		t.Logf("query response: %s", trim(raw))
		result, parseErr := driver.ParseResult(raw)
		t.Logf("parsed: %+v (err=%v)", result, parseErr)
		return
	}

	var stagedKey string
	request, _, err := asyncdriver.Prepare(ctx, asyncdriver.PrepareInput{
		Payload: payload,
		Config: asyncdriver.Config{
			Upstream:       "mps",
			UpstreamConfig: configJSON,
		},
		Credentials: creds,
		Put: func(ctx context.Context, putBucket, putRegion, key string, body []byte, contentType string) error {
			stagedKey = key
			return store.Put(ctx, putBucket, putRegion, key, body, contentType)
		},
	})
	if err != nil {
		t.Fatalf("Prepare failed: %v", err)
	}
	t.Logf("staged input at %s (%d bytes body)", stagedKey, len(request.Body))
	defer func() {
		if stagedKey != "" {
			cleanup, done := context.WithTimeout(context.Background(), 30*time.Second)
			defer done()
			_ = store.Delete(cleanup, bucket, region, stagedKey)
		}
	}()

	submitted := post(t, request)
	taskID, err := mps.ParseSubmit(submitted)
	if err != nil {
		t.Fatalf("upstream rejected the task: %v\nreply: %s", err, trim(submitted))
	}
	t.Logf("task submitted: %s", taskID)

	driver, _, err := asyncdriver.New("mps", configJSON)
	if err != nil {
		t.Fatalf("driver: %v", err)
	}

	deadline := time.Now().Add(240 * time.Second)
	for attempt := 0; time.Now().Before(deadline); attempt++ {
		time.Sleep(pollInterval(attempt))
		probe, err := driver.Query(ctx, taskID, creds)
		if err != nil {
			t.Fatalf("build query: %v", err)
		}
		raw := post(t, probe)
		result, err := driver.ParseResult(raw)
		if err != nil {
			t.Fatalf("parse result: %v", err)
		}
		if result.Status != "SUCCESS" && result.Status != "PROCESSING" {
			t.Logf("poll %d raw: %s", attempt, trim(raw))
		}
		switch result.Status {
		case "SUCCESS":
			if result.ObjectPath == "" && result.SignURL == "" {
				t.Fatalf("success without a deliverable: %s", trim(raw))
			}
			t.Logf("finished after %d polls: path=%q signUrl=%v",
				attempt+1, result.ObjectPath, result.SignURL != "")
			if result.ObjectPath != "" {
				// 用 24h 预签名读一次产物，证明"换长效链接"这条路是通的。
				signed := store.PresignedURL(
					cos.Authority(bucket, region),
					cos.Request{Method: "GET", Path: result.ObjectPath, TTL: 24 * time.Hour, Now: time.Now()},
				)
				verifyUpscaled(t, signed, 2048)
			}
			return
		case "FAILURE":
			t.Fatalf("upstream task failed: %s", result.Reason)
		}
	}
	t.Fatalf("task %s did not finish within the budget", taskID)
}

func post(t *testing.T, request *asyncdriver.Request) []byte {
	t.Helper()
	httpRequest, err := http.NewRequest(request.Method, request.URL, bytes.NewReader(request.Body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}
	for name, value := range request.Headers {
		httpRequest.Header.Set(name, value)
	}
	client := &http.Client{Timeout: 60 * time.Second}
	response, err := client.Do(httpRequest)
	if err != nil {
		t.Fatalf("upstream call: %v", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode/100 != 2 {
		t.Fatalf("upstream HTTP %d: %s", response.StatusCode, trim(body))
	}
	return body
}

func verifyReadable(t *testing.T, url string, wantEdge int) {
	t.Helper()
	response, err := (&http.Client{Timeout: 60 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("presigned read: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("presigned read HTTP %d", response.StatusCode)
	}
	size, _ := io.Copy(io.Discard, response.Body)
	if size == 0 {
		t.Fatal("presigned read returned no bytes")
	}
	if contentType := response.Header.Get("Content-Type"); !strings.HasPrefix(contentType, "image/") {
		t.Logf("warning: delivered content type is %q", contentType)
	}
	t.Logf("deliverable readable: %d bytes, %s", size, response.Header.Get("Content-Type"))
}

// verifyUpscaled 读出产物尺寸，证明"真的放大了"，而不只是"有个可下载的链接"。
func verifyUpscaled(t *testing.T, url string, wantEdge int) {
	t.Helper()
	response, err := (&http.Client{Timeout: 60 * time.Second}).Get(url)
	if err != nil {
		t.Fatalf("presigned read: %v", err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("presigned read HTTP %d", response.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(response.Body, 64<<20))
	if err != nil {
		t.Fatalf("read deliverable: %v", err)
	}
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("deliverable is not a decodable image: %v", err)
	}
	longEdge := max(config.Width, config.Height)
	t.Logf("delivered %dx%d %s (%d bytes)", config.Width, config.Height, format, len(raw))
	if abs(longEdge-wantEdge) > 1 {
		t.Fatalf("delivered long edge %d, want %d (±1)", longEdge, wantEdge)
	}
}

func abs(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// realImage 下载一张真实照片，失败时返回 nil 让调用方退回合成图。
func realImage(t *testing.T) []byte {
	t.Helper()
	source := os.Getenv("MPS_LIVE_IMAGE_URL")
	if source == "" {
		source = "https://upload.wikimedia.org/wikipedia/commons/thumb/3/3f/Fronalpstock_big.jpg/1280px-Fronalpstock_big.jpg"
	}
	response, err := (&http.Client{Timeout: 60 * time.Second}).Get(source)
	if err != nil {
		t.Logf("real image unavailable, falling back to a synthetic one: %v", err)
		return nil
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Logf("real image HTTP %d, falling back", response.StatusCode)
		return nil
	}
	body, err := io.ReadAll(io.LimitReader(response.Body, 20<<20))
	if err != nil || len(body) == 0 {
		t.Logf("real image read failed, falling back: %v", err)
		return nil
	}
	t.Logf("using real image %s (%d bytes)", source, len(body))
	return body
}

func credentials() (string, string) {
	id := strings.TrimSpace(os.Getenv("MPS_SECRET_ID"))
	key := strings.TrimSpace(os.Getenv("MPS_SECRET_KEY"))
	if id != "" && key != "" {
		return id, key
	}
	packed := os.Getenv("TENCENT_API_KEY")
	left, right, found := strings.Cut(packed, "|")
	if !found {
		return "", ""
	}
	return strings.TrimSpace(left), strings.TrimSpace(right)
}

func pollInterval(attempt int) time.Duration {
	wait := time.Duration(2+attempt) * time.Second
	if wait > 10*time.Second {
		wait = 10 * time.Second
	}
	return wait
}

func atoiOr(raw string, fallback int) int {
	var value int
	if _, err := fmt.Sscanf(strings.TrimSpace(raw), "%d", &value); err != nil {
		return fallback
	}
	return value
}

func trim(raw []byte) string {
	text := strings.TrimSpace(string(raw))
	if len(text) > 600 {
		return text[:600] + "…"
	}
	return text
}
