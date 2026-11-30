package cos

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// Client 对 COS 做一个最小实现：PUT 上传、GET 下载、DELETE 清理、HEAD 探测。
//
// 只覆盖超分链路需要的四个动作。不做分片、不做断点续传、不做重试：
// 分片是给大文件用的，超分输入上限 20 MB；重试要放在业务层，因为这里的
// 每次调用都可能已经被上游计费（上传不收费，但重试会让"失败原因"变成
// 最后一次尝试的原因，掩盖第一次）。
type Client struct {
	Credentials
	// HTTP 留空时用带 60s 超时的默认客户端。上传 20 MB 在慢链路上可能超过
	// 30s，所以不要用默认的零超时。
	HTTP *http.Client
	// TTL 是预签名有效期，留空用 24h。
	TTL time.Duration
	// Now 由调用方注入，测试才能钉住签名时间。
	Now func() time.Time
}

// Authority 返回 COS 的 host。bucket 必须带 appid 后缀（<name>-<appid>）。
func Authority(bucket, region string) string {
	return strings.TrimSpace(bucket) + ".cos." + strings.TrimSpace(region) + ".myqcloud.com"
}

func (c Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return &http.Client{Timeout: 60 * time.Second}
}

func (c Client) ttl() time.Duration {
	if c.TTL > 0 {
		return c.TTL
	}
	return 24 * time.Hour
}

func (c Client) now() time.Time {
	if c.Now != nil {
		return c.Now()
	}
	return time.Now()
}

// Put 上传一个对象。
//
// contentType 参与发送但不参与签名（q-header-list 为空）：COS 允许未签名的头，
// 而让它参与签名会让"改文件类型"变成"签名失效"，运营排查时看见的是
// SignatureDoesNotMatch，与真正的原因无关。
func (c Client) Put(ctx context.Context, bucket, region, objectKey string, body []byte, contentType string) error {
	authority := Authority(bucket, region)
	path := normalizeKey(objectKey)
	auth := c.Authorization(Request{
		Method: "PUT",
		Path:   path,
		TTL:    c.ttl(),
		Now:    c.now(),
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodPut,
		"https://"+authority+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	if contentType != "" {
		request.Header.Set("Content-Type", contentType)
	}
	request.Header.Set("Authorization", auth)
	request.ContentLength = int64(len(body))

	response, err := c.httpClient().Do(request)
	if err != nil {
		return fmt.Errorf("cos put %s: %w", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return fmt.Errorf("cos put %s: HTTP %d: %s", path, response.StatusCode, strings.TrimSpace(string(detail)))
	}
	return nil
}

// Get 读取一个对象。用于真机自检，也用于把上游产物取回本地转存。
func (c Client) Get(ctx context.Context, bucket, region, objectKey string) ([]byte, error) {
	authority := Authority(bucket, region)
	path := normalizeKey(objectKey)
	target := c.PresignedURL(authority, Request{
		Method: "GET",
		Path:   path,
		TTL:    c.ttl(),
		Now:    c.now(),
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, target, nil)
	if err != nil {
		return nil, err
	}
	response, err := c.httpClient().Do(request)
	if err != nil {
		return nil, fmt.Errorf("cos get %s: %w", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return nil, fmt.Errorf("cos get %s: HTTP %d: %s", path, response.StatusCode, strings.TrimSpace(string(detail)))
	}
	return io.ReadAll(io.LimitReader(response.Body, 64<<20))
}

// Delete 删除一个对象。清理临时输入用；失败不影响主流程，调用方决定要不要报错。
func (c Client) Delete(ctx context.Context, bucket, region, objectKey string) error {
	authority := Authority(bucket, region)
	path := normalizeKey(objectKey)
	auth := c.Authorization(Request{
		Method: "DELETE",
		Path:   path,
		TTL:    c.ttl(),
		Now:    c.now(),
	})
	request, err := http.NewRequestWithContext(ctx, http.MethodDelete, "https://"+authority+path, nil)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", auth)
	response, err := c.httpClient().Do(request)
	if err != nil {
		return fmt.Errorf("cos delete %s: %w", path, err)
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 && response.StatusCode != http.StatusNotFound {
		detail, _ := io.ReadAll(io.LimitReader(response.Body, 512))
		return fmt.Errorf("cos delete %s: HTTP %d: %s", path, response.StatusCode, strings.TrimSpace(string(detail)))
	}
	return nil
}

// normalizeKey 保证对象键以单个 / 开头，且不含协议与 host。
//
// 上游的 Output.Path 可能带前导斜杠也可能不带；两种都出现在真实回包里。
func normalizeKey(objectKey string) string {
	key := strings.TrimSpace(objectKey)
	if key == "" {
		return "/"
	}
	if parsed, err := url.Parse(key); err == nil && parsed.Host != "" {
		key = parsed.Path
	}
	return "/" + strings.TrimPrefix(key, "/")
}
