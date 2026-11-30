//go:build apiduo_live

package cos

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"testing"
	"time"
)

// TestLivePutGetDelete 验证真实 COS 的写路径。
//
// 这是唯一一项无法用单测替代的验证：PUT 的签名形状与 GET 同构，但"同构"
// 是推理，不是事实。曾经有签名只差 header 列表顺序、只有 PUT 才失败的情况。
//
// 凭据从环境读，桶与区域也从环境读，缺任何一个就 skip，不做任何猜测：
//
//	MPS_SECRET_ID / MPS_SECRET_KEY（或 TENCENT_API_KEY=ID|KEY）
//	IMAGE_PROBE_BUCKET / IMAGE_PROBE_REGION（或 MPS_OUTPUT_BUCKET / MPS_REGION）
func TestLivePutGetDelete(t *testing.T) {
	secretID := os.Getenv("MPS_SECRET_ID")
	secretKey := os.Getenv("MPS_SECRET_KEY")
	if secretID == "" || secretKey == "" {
		if packed := os.Getenv("TENCENT_API_KEY"); packed != "" {
			for index, part := range bytes.Split([]byte(packed), []byte("|")) {
				if index == 0 {
					secretID = string(part)
				} else if index == 1 {
					secretKey = string(part)
				}
			}
		}
	}
	bucket := firstNonEmpty(os.Getenv("IMAGE_PROBE_BUCKET"), os.Getenv("MPS_OUTPUT_BUCKET"))
	region := firstNonEmpty(os.Getenv("IMAGE_PROBE_REGION"), os.Getenv("MPS_REGION"))
	if secretID == "" || secretKey == "" || bucket == "" || region == "" {
		t.Skip("live COS probe needs credentials and bucket/region in the environment")
	}

	client := Client{Credentials: Credentials{SecretID: secretID, SecretKey: secretKey}}
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()

	// 1x1 PNG。字节精确可预测，读回来比对才有意义。
	payload := []byte{
		0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82,
	}
	key := fmt.Sprintf("apiduo/sr/probe-%d.png", time.Now().UnixNano())

	if err := client.Put(ctx, bucket, region, key, payload, "image/png"); err != nil {
		t.Fatalf("Put failed: %v", err)
	}
	t.Logf("uploaded %s (%d bytes)", key, len(payload))

	t.Cleanup(func() {
		cleanupCtx, cleanupCancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cleanupCancel()
		if err := client.Delete(cleanupCtx, bucket, region, key); err != nil {
			t.Logf("cleanup failed, remove %s by hand: %v", key, err)
		}
	})

	got, err := client.Get(ctx, bucket, region, key)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if !bytes.Equal(got, payload) {
		t.Fatalf("readback mismatch: wrote %d bytes, read %d", len(payload), len(got))
	}
	t.Logf("readback verified: %d bytes identical", len(got))
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}
