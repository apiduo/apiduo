// Package asyncdriver 是 8001 内置上游驱动的公共部分。
//
// 这一层只做"把客户端的图片引用变成可提交的字节"，以及读它的尺寸。
// 具体的上游报文（ProcessImage 之类）属于各自的驱动包，不在这里。
package asyncdriver

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"image"
	"io"
	"net/http"
	"strconv"
	"strings"
	"sync/atomic"
	"time"

	// 注册标准库解码器；webp 走 x/image，单独调用。
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"

	"golang.org/x/image/webp"

	"github.com/QuantumNous/new-api/service"
)

// ErrSourceUnreachable 表示输入图取不到。调用方应回 400，且不计费。
var ErrSourceUnreachable = errors.New("image source is unreachable")

// ErrSourceTooLarge 表示输入超出渠道声明的尺寸或体积上限。
// 调用方必须在上传前拒绝：上传不收费，但提交任务会。
var ErrSourceTooLarge = errors.New("image source exceeds the channel limits")

// Fetcher 下载一个引用。生产用 SSRFProtectedFetcher，测试可注入。
type Fetcher func(ctx context.Context, url string) ([]byte, error)

// Input 是归一后的输入。
type Input struct {
	Bytes  []byte
	Mime   string
	Width  int
	Height int
}

// LongEdge 返回长边。超分的所有倍数计算都读它。
func (i *Input) LongEdge() int {
	return max(i.Width, i.Height)
}

// ResolveInput 把客户端给的第 0 个引用变成字节与尺寸。
//
// 为什么只取第 0 个：超分是单图工具，多图没有"合成"的语义。取第 0 个而不是
// 拒绝，是因为 OpenAI 的 images 接口允许 image 是数组，拒绝会让同一份代码
// 在超分与生成两条路上行为不同。
//
// maxBytes 为 0 表示不按体积限制（不推荐：MPS 对输入体积有硬上限）。
func ResolveInput(ctx context.Context, ref string, maxBytes int64, fetch Fetcher) (*Input, error) {
	raw, err := readReference(ctx, ref, fetch)
	if err != nil {
		return nil, err
	}
	if maxBytes > 0 && int64(len(raw)) > maxBytes {
		return nil, fmt.Errorf("%w: %d bytes exceeds %d", ErrSourceTooLarge, len(raw), maxBytes)
	}
	width, height, mime, err := probeImage(raw)
	if err != nil {
		return nil, err
	}
	return &Input{Bytes: raw, Mime: mime, Width: width, Height: height}, nil
}

// readReference 支持三种引用形态，与图片协议其余入口一致。
func readReference(ctx context.Context, ref string, fetch Fetcher) ([]byte, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return nil, fmt.Errorf("%w: empty reference", ErrSourceUnreachable)
	}
	switch {
	case strings.HasPrefix(trimmed, "data:"):
		return decodeDataURI(trimmed)
	case strings.HasPrefix(trimmed, "http://"), strings.HasPrefix(trimmed, "https://"):
		if fetch == nil {
			fetch = SSRFProtectedFetcher
		}
		return fetch(ctx, trimmed)
	default:
		// 裸 base64：先做一次语法校验，避免把一段 HTML 当图片解码后报"不是图片"。
		decoded, err := base64.StdEncoding.DecodeString(trimmed)
		if err != nil {
			return nil, fmt.Errorf("%w: reference is neither a URL, a data URI nor base64", ErrSourceUnreachable)
		}
		return decoded, nil
	}
}

func decodeDataURI(uri string) ([]byte, error) {
	comma := strings.IndexByte(uri, ',')
	if comma < 0 {
		return nil, fmt.Errorf("%w: data URI has no payload", ErrSourceUnreachable)
	}
	meta, payload := uri[:comma], uri[comma+1:]
	if !strings.HasSuffix(meta, ";base64") {
		return nil, fmt.Errorf("%w: only base64 data URIs are supported", ErrSourceUnreachable)
	}
	decoded, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		return nil, fmt.Errorf("%w: data URI payload is not valid base64", ErrSourceUnreachable)
	}
	return decoded, nil
}

// SSRFProtectedFetcher 是生产下载器。
//
// 校验放在两处：请求前的 URL 字面校验给出可读错误，拨号时的 IP 校验挡住
// DNS 重绑定与重定向到内网。只做前者是不够的——公网域名可以解析到 169.254。
func SSRFProtectedFetcher(ctx context.Context, url string) ([]byte, error) {
	if err := service.ValidateSSRFProtectedFetchURL(url); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSourceUnreachable, err)
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSourceUnreachable, err)
	}
	client := service.GetSSRFProtectedHTTPClient()
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	response, err := client.Do(request)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSourceUnreachable, err)
	}
	defer response.Body.Close()
	if response.StatusCode/100 != 2 {
		return nil, fmt.Errorf("%w: source answered HTTP %d", ErrSourceUnreachable, response.StatusCode)
	}
	// 先按上限截断再读，避免一个超大响应把内存吃满；超限由上层的 maxBytes
	// 判断报 source_too_large，而不是在这里悄悄截断成半张图。
	const hardLimit = 64 << 20
	raw, err := io.ReadAll(io.LimitReader(response.Body, hardLimit+1))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrSourceUnreachable, err)
	}
	if len(raw) > hardLimit {
		return nil, fmt.Errorf("%w: source exceeds %d bytes", ErrSourceTooLarge, hardLimit)
	}
	return raw, nil
}

// probeImage 读尺寸与 MIME，不解整张图。
//
// DecodeConfig 只读文件头：为两个整数解码一张 20 MB 的图是本末倒置，
// 而且在超分里这张图马上就要被完整读一次（要上传）。
func probeImage(raw []byte) (int, int, string, error) {
	config, format, err := image.DecodeConfig(bytes.NewReader(raw))
	if err == nil {
		if config.Width <= 0 || config.Height <= 0 {
			return 0, 0, "", fmt.Errorf("%w: image has no extent", ErrSourceUnreachable)
		}
		return config.Width, config.Height, mimeForFormat(format), nil
	}
	// webp 不在 image 的注册表里，需要显式走 x/image。
	if webpConfig, webpErr := webp.DecodeConfig(bytes.NewReader(raw)); webpErr == nil {
		if webpConfig.Width > 0 && webpConfig.Height > 0 {
			return webpConfig.Width, webpConfig.Height, "image/webp", nil
		}
	}
	return 0, 0, "", fmt.Errorf("%w: not a supported image: %v", ErrSourceUnreachable, err)
}

func mimeForFormat(format string) string {
	switch format {
	case "jpeg":
		return "image/jpeg"
	case "gif":
		return "image/gif"
	case "webp":
		return "image/webp"
	default:
		return "image/png"
	}
}

// StageFunc 是上传能力：把字节写到指定桶的对象键。
// 由 cos.Client 的 Put 适配而来，bucket/region 来自驱动的 Staging。
type StageFunc func(ctx context.Context, bucket, region, objectKey string, body []byte, contentType string) error

// Stage 把输入上传到 COS，返回对象键。
//
// 对象键**不能**只由内容决定，必须是每次请求唯一的。MPS 的产物会写回输入
// 对象的同一路径（2026-12-01 实测：Output.Path 等于 InputInfo.Object），
// 所以一个被复用的键会带来两个真实故障：
//
//	① 同一张图先请求 2k 再请求 4k：第二个请求读到的输入是已被放大的图，
//	   percent 按错误的分母计算，交付的尺寸对不上。
//	② 两次并发请求写同一个产物路径，谁后完成谁覆盖，客户拿到别人的图。
//
// 因此键里带目标长边与请求随机数：同一次请求内幂等（重试覆盖自己的对象），
// 不同请求之间隔离。
func Stage(ctx context.Context, put StageFunc, target Staging, in *Input, targetEdge int) (string, error) {
	if put == nil {
		return "", errors.New("no object storage configured")
	}
	if in == nil || len(in.Bytes) == 0 {
		return "", errors.New("empty input")
	}
	key := strings.TrimSpace(target.Prefix)
	key = strings.TrimPrefix(key, "/")
	if key != "" && !strings.HasSuffix(key, "/") {
		key += "/"
	}
	key += "in-" + contentHash(in.Bytes) + "-" + strconv.Itoa(targetEdge) +
		"-" + uniqueSuffix() + extensionForMime(in.Mime)
	if err := put(ctx, target.Bucket, target.Region, key, in.Bytes, in.Mime); err != nil {
		return "", err
	}
	return key, nil
}

// uniqueSuffix 给对象键一个每次调用都不同的尾巴。
//
// 用时间戳 + 进程内计数而不是加密随机：这里要的是"不撞"，不是"不可猜"，
// 而 crypto/rand 会在每次请求上多一次系统调用。
func uniqueSuffix() string {
	return strconv.FormatInt(time.Now().UnixNano()%1e9, 36) + strconv.FormatUint(
		atomic.AddUint64(&stageCounter, 1)%1e6, 36)
}

var stageCounter uint64

func contentHash(raw []byte) string {
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:8])
}

func extensionForMime(mime string) string {
	switch mime {
	case "image/jpeg":
		return ".jpg"
	case "image/webp":
		return ".webp"
	case "image/gif":
		return ".gif"
	default:
		return ".png"
	}
}
