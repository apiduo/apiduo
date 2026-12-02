package mps

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/cloud/cos"
	"github.com/QuantumNous/new-api/pkg/cloud/tencent"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
)

// Config 是渠道里 `advanced_async.mps` 这一段。
//
// 八个字段全是"这个账号 / 这个上游特有"的事实。凡是本仓库的常量——动作名、
// 版本、host、状态词表——都不在这里：它们换账号也不变，写进配置只会多一处
// 可以填错的地方。
type Config struct {
	Bucket       string  `json:"bucket"`
	Region       string  `json:"region"`
	OutputBucket string  `json:"output_bucket,omitempty"`
	OutputRegion string  `json:"output_region,omitempty"`
	ObjectPrefix string  `json:"object_prefix,omitempty"`
	SRType       string  `json:"sr_type,omitempty"`
	PercentMax   float64 `json:"percent_max,omitempty"`
	// MaxInputEdge / MaxInputBytes 是**覆盖值**：留空（nil）用下面的驱动默认，
	// 显式写 0 才表示不检查。指针是为了把"没填"和"填了 0"分开——用零值表达
	// 三态，运营就没法关掉默认限制。
	MaxInputEdge  *int   `json:"max_input_edge,omitempty"`
	MaxInputBytes *int64 `json:"max_input_bytes,omitempty"`
}

const (
	// DefaultMaxInputBytes 是上游对单图体积的硬上限（官方「使用限制」：图片处理
	// 单图 ≤ 10 MB）。超过它上游必拒，与其上传完再被拒，不如在这里挡掉。
	DefaultMaxInputBytes int64 = 10 << 20
	// DefaultMaxInputEdge 取我们能卖的最大档（8k = 8192）。它守的是成本而不是
	// 上游能力：再大的输入只会走直出，整份写进桶换一个没人要的文件。
	DefaultMaxInputEdge = 8192
)

// MaxEdge 返回生效的输入长边上限，0 表示不检查。
func (c Config) MaxEdge() int {
	if c.MaxInputEdge == nil {
		return DefaultMaxInputEdge
	}
	return *c.MaxInputEdge
}

// MaxBytes 返回生效的输入体积上限，0 表示不检查。
func (c Config) MaxBytes() int64 {
	if c.MaxInputBytes == nil {
		return DefaultMaxInputBytes
	}
	return *c.MaxInputBytes
}

// Defaults 填充可选字段。集中在一处，避免 Submit 里散落一串 if。
func (c *Config) Defaults() {
	if strings.TrimSpace(c.SRType) == "" {
		c.SRType = "standard"
	}
	if c.PercentMax <= 0 {
		c.PercentMax = PercentMax
	}
	if c.OutputRegion == "" {
		c.OutputRegion = c.Region
	}
	if c.OutputBucket == "" {
		c.OutputBucket = c.Bucket
	}
	if c.ObjectPrefix == "" {
		c.ObjectPrefix = "apiduo/sr/"
	}
}

// Validate 在保存期拦住必然失败的配置。
func (c *Config) Validate() error {
	if strings.TrimSpace(c.Bucket) == "" {
		return fmt.Errorf("mps.bucket is required")
	}
	if strings.TrimSpace(c.Region) == "" {
		return fmt.Errorf("mps.region is required")
	}
	if c.PercentMax < PercentMin || c.PercentMax > PercentMax {
		return fmt.Errorf("mps.percent_max must be within [%.1f, %.1f]", PercentMin, PercentMax)
	}
	if (c.MaxInputEdge != nil && *c.MaxInputEdge < 0) || (c.MaxInputBytes != nil && *c.MaxInputBytes < 0) {
		return fmt.Errorf("mps limits must not be negative")
	}
	return nil
}

// Driver 实现 asyncdriver.Driver。
type Driver struct {
	cfg Config
}

func init() {
	asyncdriver.Register("mps", New)
}

// New 由注册表调用：把原始 JSON 变成驱动与它自己的配置。
func New(raw json.RawMessage) (asyncdriver.Driver, any, error) {
	var cfg Config
	if len(raw) > 0 && string(raw) != "null" {
		if err := common.Unmarshal(raw, &cfg); err != nil {
			return nil, nil, fmt.Errorf("mps config is not valid JSON: %w", err)
		}
	}
	cfg.Defaults()
	if err := cfg.Validate(); err != nil {
		return nil, nil, err
	}
	return &Driver{cfg: cfg}, &cfg, nil
}

func (d *Driver) Name() string { return "mps" }

// Staging 声明 MPS 必须先把图落到 COS。
//
// 这不是可选项：URL 输入会被上游的抓取器拒绝（实测卡在 PROCESSING 无终态），
// 所以 RequiresImage 恒为 true，Prefix 与体积上限来自渠道配置。
func (d *Driver) Staging() asyncdriver.Staging {
	return asyncdriver.Staging{
		RequiresImage: true,
		Prefix:        d.cfg.ObjectPrefix,
		MaxBytes:      d.cfg.MaxBytes(),
		MaxEdge:       d.cfg.MaxEdge(),
		Bucket:        d.cfg.Bucket,
		Region:        d.cfg.Region,
		OutputBucket:  d.cfg.OutputBucket,
		OutputRegion:  d.cfg.OutputRegion,
	}
}

// ValidateInput 在准备层上传之前校验所需倍率，分母仍然是实际输入长边。
func (d *Driver) ValidateInput(in asyncdriver.SubmitInput) error {
	if in.Input == nil {
		return fmt.Errorf("mps submit needs a resolved input")
	}
	cfg := d.cfg
	if specific, ok := in.Config.(*Config); ok && specific != nil {
		cfg = *specific
	}
	_, err := Percent(in.Input.LongEdge(), in.TargetEdge, cfg.PercentMax)
	return err
}

// Submit 构造 ProcessImage 请求。
//
// 这里不重试、不降档：倍数算不出来就直接把错误交上去，由调用方回 400。
func (d *Driver) Submit(_ context.Context, in asyncdriver.SubmitInput) (*asyncdriver.Request, error) {
	if in.Input == nil {
		return nil, fmt.Errorf("mps submit needs a resolved input")
	}
	// 凭据先查：它缺失是运营的配置错误，必须比"输入缺对象键"更早暴露，
	// 否则同一个问题会被包装成客户传错了图。
	if in.Credentials.SecretID == "" || in.Credentials.SecretKey == "" {
		return nil, fmt.Errorf("mps credentials are not configured")
	}
	cfg := d.cfg
	if specific, ok := in.Config.(*Config); ok && specific != nil {
		cfg = *specific
	}

	percent, err := Percent(in.Input.LongEdge(), in.TargetEdge, cfg.PercentMax)
	if err != nil {
		return nil, err
	}
	body, err := BuildSubmitBody(SubmitBody{
		Bucket:       cfg.Bucket,
		Region:       cfg.Region,
		ObjectKey:    in.ObjectKey,
		OutputBucket: cfg.OutputBucket,
		OutputRegion: cfg.OutputRegion,
		SRType:       cfg.SRType,
		Percent:      percent,
	})
	if err != nil {
		return nil, err
	}
	headers, err := d.sign(ActionSubmit, body, in)
	if err != nil {
		return nil, err
	}
	return &asyncdriver.Request{
		URL:     "https://" + Host + "/",
		Method:  "POST",
		Headers: headers,
		Body:    body,
	}, nil
}

// ParseSubmit 复用纯函数包的实现。
func (d *Driver) ParseSubmit(raw []byte) (string, error) {
	return ParseSubmit(raw)
}

// Query 构造 DescribeImageTaskDetail 请求。
//
// 动作名是硬约束：DescribeTaskDetail 对图片任务只回 "Unknown Error!"，
// 换掉它会让每一次轮询都"成功但看不懂"。
func (d *Driver) Query(_ context.Context, taskID string, creds asyncdriver.Credentials) (*asyncdriver.Request, error) {
	body, err := common.Marshal(map[string]string{"TaskId": taskID})
	if err != nil {
		return nil, err
	}
	headers, err := d.sign(ActionQuery, body, asyncdriver.SubmitInput{Credentials: creds})
	if err != nil {
		return nil, err
	}
	return &asyncdriver.Request{
		URL:     "https://" + Host + "/",
		Method:  "POST",
		Headers: headers,
		Body:    body,
	}, nil
}

// ParseResult 复用纯函数包的实现并归一成本包的常量。
func (d *Driver) ParseResult(raw []byte) (asyncdriver.TaskResult, error) {
	result, err := ParseResult(raw)
	if err != nil {
		return asyncdriver.TaskResult{}, err
	}
	return asyncdriver.TaskResult{
		Status:     string(result.Status),
		SignURL:    result.SignURL,
		ObjectPath: result.ObjectPath,
		Reason:     result.Reason,
	}, nil
}

// DeliverableURL 优先用对象键签 24h 链接。
//
// 上游给的 SignUrl 只有 1 小时（bfl 实测：调用方拿到手就快过期了，401 报障），
// 而对象键属于本账号的桶，可以签任意时长。只有拿不到对象键时才退回上游链接。
func (d *Driver) DeliverableURL(_ context.Context, result asyncdriver.TaskResult, creds asyncdriver.Credentials) (string, error) {
	if path := strings.TrimSpace(result.ObjectPath); path != "" {
		store := cos.Client{Credentials: cos.Credentials{SecretID: creds.SecretID, SecretKey: creds.SecretKey}}
		return store.PresignedURL(cos.Authority(d.cfg.OutputBucket, d.cfg.OutputRegion), cos.Request{
			Method: "GET",
			Path:   path,
			TTL:    24 * time.Hour,
			Now:    time.Now(),
		}), nil
	}
	return strings.TrimSpace(result.SignURL), nil
}

// sign 用给定 body 生成 X-TC-* 全套头。
//
// body 必须与随后发送的字节完全一致：TC3 把 payload 哈希写进签名，任何
// 重排或二次序列化都会让上游回 AuthFailure，而错误信息不会指向编码顺序。
func (d *Driver) sign(action string, body []byte, in asyncdriver.SubmitInput) (map[string]string, error) {
	now := time.Now()
	if in.Now != nil {
		now = in.Now()
	}
	creds := tencent.Credentials{SecretID: in.Credentials.SecretID, SecretKey: in.Credentials.SecretKey}
	if creds.SecretID == "" || creds.SecretKey == "" {
		return nil, fmt.Errorf("mps credentials are not configured")
	}
	return creds.Headers(tencent.Request{
		Service:   "mps",
		Host:      Host,
		Action:    action,
		Body:      body,
		Timestamp: now,
	}, Version, d.cfg.Region), nil
}
