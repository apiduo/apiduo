//go:build apiduo_live

package cos

import (
	"context"
	"encoding/xml"
	"fmt"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"
)

// TestLiveListBuckets 列出账号下的桶与地域，回答"该用哪个 region"。
func TestLiveListBuckets(t *testing.T) {
	id := strings.TrimSpace(os.Getenv("MPS_SECRET_ID"))
	key := strings.TrimSpace(os.Getenv("MPS_SECRET_KEY"))
	if id == "" || key == "" {
		t.Skip("needs credentials")
	}
	client := Credentials{SecretID: id, SecretKey: key}
	// GetService 只认带或不带区域前缀的 service 端点，bucket 段必须省略。
	for _, endpoint := range []string{"cos.ap-guangzhou.myqcloud.com", "cos.ap-singapore.myqcloud.com"} {
		auth := client.Authorization(Request{Method: "GET", Path: "/", TTL: time.Hour, Now: time.Now()})
		req, _ := http.NewRequestWithContext(context.Background(), http.MethodGet, "https://"+endpoint+"/", nil)
		req.Header.Set("Authorization", auth)
		resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
		if err != nil {
			t.Logf("%s: %v", endpoint, err)
			continue
		}
		body := make([]byte, 0)
		buf := make([]byte, 8192)
		for {
			n, readErr := resp.Body.Read(buf)
			body = append(body, buf[:n]...)
			if readErr != nil {
				break
			}
		}
		resp.Body.Close()
		t.Logf("%s -> HTTP %d", endpoint, resp.StatusCode)
		if resp.StatusCode == http.StatusOK {
			var list struct {
				Buckets []struct {
					Name   string `xml:"Name"`
					Region string `xml:"Location"`
				} `xml:"Buckets>Bucket"`
			}
			if err := xml.Unmarshal(body, &list); err == nil {
				for _, b := range list.Buckets {
					fmt.Printf("BUCKET %s  region=%s\n", b.Name, b.Region)
				}
			} else {
				t.Logf("xml: %v body=%s", err, truncate(string(body), 300))
			}
		} else {
			t.Logf("body=%s", truncate(string(body), 300))
		}
		if resp.StatusCode == http.StatusOK {
			return
		}
	}
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n]
}
