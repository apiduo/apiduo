package asyncdriver

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"sync"
	"time"
)

// Driver 是一个异步上游的驱动。
//
// 每个上游一个实现，装在 asyncdriver/<name> 子包里，在自己包的 init 里
// 调用 Register。父包不认识任何具体上游——这是"接新上游只加一个文件"的
// 前提，也是它不违反"判据里不出现厂商名"的原因：厂商名只出现在它自己的
// 文件里，公共路径只认接口。
type Driver interface {
	// Name 是注册名，与渠道配置里的 upstream 字段一致。
	Name() string

	// Submit 构造提交请求。
	//
	// cfg 是渠道配置解析后的结构（由 Factory 产出），实现方自行断言；
	// in.Input 已经落到对象存储，驱动不需要再关心字节怎么来的。
	Submit(ctx context.Context, in SubmitInput) (*Request, error)

	// ParseSubmit 从提交响应里取任务号。
	ParseSubmit(raw []byte) (string, error)

	// Query 构造轮询请求。
	//
	// 凭据按次传入而不是存在驱动里：同一个驱动实例服务所有绑定它的渠道，
	// 而每个渠道可能用不同的账号。把密钥挂在驱动上会让"改了 A 渠道的 key、
	// B 渠道跟着变"。
	Query(ctx context.Context, taskID string, creds Credentials) (*Request, error)

	// Staging 描述这个上游要不要输入图、落到哪个前缀、限多大。
	Staging() Staging

	// DeliverableURL 把轮询结果换成可直接交给客户端的链接。
	//
	// 由驱动实现而不是由调用方拼：桶名、地域、签名算法都是驱动自己的事实，
	// 上层拼 URL 就必须知道每一家的输出存储长什么样。
	DeliverableURL(ctx context.Context, result TaskResult, creds Credentials) (string, error)

	// ParseResult 解析轮询响应。
	ParseResult(raw []byte) (TaskResult, error)
}

// ImageInputValidator 可选地在输入已解析、尚未上传时校验驱动自身的参数边界。
// 各驱动自行声明能力；公共准备链路不按供应商名推断倍率等限制。
type ImageInputValidator interface {
	ValidateInput(in SubmitInput) error
}

// SubmitInput 是一次提交的全部输入。
type SubmitInput struct {
	// Input 是已落地的输入：字节、MIME、原始尺寸。
	Input *Input
	// ObjectKey 是 Stage 后的对象键，驱动把它填进上游的输入字段。
	ObjectKey string
	// TargetEdge 是客户端要的长边。
	TargetEdge int
	// Config 是驱动自己的配置结构。
	Config any
	// Credentials 是签名用的密钥对。
	Credentials Credentials
	// Now 由调用方注入，测试才能钉住签名时间。
	Now func() time.Time
}

// Request 是一次上游请求。
type Request struct {
	URL     string
	Method  string
	Headers map[string]string
	Body    []byte
	// Image 是这次请求解析出的输入尺寸与目标长边。调用方用它折算计费用的像素，
	// 别再从 size 反推：宽高比只有原图知道。
	Image *ImageFacts
}

// ImageFacts 是一次图片请求的尺寸事实。
type ImageFacts struct {
	Width      int
	Height     int
	TargetEdge int
}

// RatioDeviation 返回实际图片相对显式 WxH 目标的比例偏差；没有目标比例时为 0。
// 使用比例的相对误差而非宽高绝对差，正常的整数像素舍入不会触发大幅偏差告警。
func (f ImageFacts) RatioDeviation(size string) float64 {
	width, height, ok := parsePixelSize(strings.ToLower(strings.TrimSpace(size)))
	if !ok || f.Width <= 0 || f.Height <= 0 {
		return 0
	}
	actual := float64(f.Width) / float64(f.Height)
	target := float64(width) / float64(height)
	return math.Abs(actual/target - 1)
}

// Pixels 返回这次会产出的像素数。
//
// 放大：输出保持输入宽高比，长边顶到 TargetEdge，所以按比例缩放面积。
// 直出（TargetEdge <= 长边）：原样交付，面积就是输入面积。
func (f ImageFacts) Pixels() int {
	longEdge := max(f.Width, f.Height)
	if longEdge <= 0 || f.TargetEdge <= 0 || f.TargetEdge <= longEdge {
		return f.Width * f.Height
	}
	scale := float64(f.TargetEdge) / float64(longEdge)
	return int(math.Round(float64(f.Width) * float64(f.Height) * scale * scale))
}

// TaskResult 是轮询结果的归一形态。
type TaskResult struct {
	// Status 是 PROCESSING / SUCCESS / FAILURE / UNKNOWN。
	Status string
	// SignURL 是上游给的临时链接。
	SignURL string
	// ObjectPath 是输出桶里的对象键，优先用它换长效链接。
	ObjectPath string
	// Reason 在 FAILURE 时给客户看。
	Reason string
}

// Credentials 是签名密钥。与 pkg/cloud/tencent 的 Credentials 同形，
// 但父包不 import 具体云厂商，所以这里再声明一次并由驱动转换。
type Credentials struct {
	SecretID  string
	SecretKey string
}

// Staging 描述输入落地的参数。
//
// 由驱动给出而不是由调用方猜：前缀与体积上限都是上游/账号的事实，写在
// 驱动里才不会出现"渠道填了前缀、驱动却按默认值写"的分歧。
type Staging struct {
	// RequiresImage 为 false 时整条落地链路跳过（纯文本提交的上游）。
	RequiresImage bool
	// Prefix 是对象键前缀，可以不带尾部斜杠。
	Prefix string
	// MaxBytes 是允许的最大输入体积，0 表示不限制。
	MaxBytes int64
	// MaxEdge 是允许的最大输入长边（像素），0 表示不限制。
	// 它守的不是"上游能不能算"，而是"我们愿不愿意为这张图付带宽与存储"：
	// 直出路径会把原图整份写进桶，一张 2 万像素见方的图没有任何客户价值。
	MaxEdge int
	// Bucket 与 Region 是落地的目标对象存储。由驱动给出，因为"输入写进哪个
	// 桶"是上游的事实：MPS 只能读同账号同地域的 COS，换桶就换不到。
	Bucket string
	Region string
	// OutputBucket 与 OutputRegion 是交付物的落点。
	//
	// 直出（不调上游）时交付物的来源就是我们自己写的那份，它应该和上游产物
	// 落在同一个桶里：拆桶之后，交付物归交付桶管，输入件归输入桶管，两套
	// 生命周期规则才不会互相误伤。
	OutputBucket string
	OutputRegion string
}

// Factory 把渠道配置的原始 JSON 变成驱动与它自己的配置结构。
type Factory func(raw json.RawMessage) (Driver, any, error)

var (
	registryMu sync.RWMutex
	registry   = map[string]Factory{}
)

// Register 由各驱动的 init 调用。重复注册直接 panic：那是编程错误，
// 在启动期暴露比在请求期随机选中一个实现安全。
func Register(name string, factory Factory) {
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, exists := registry[name]; exists {
		panic("asyncdriver: duplicate driver registration for " + name)
	}
	registry[name] = factory
}

// New 按名字构造驱动，并返回它解析后的配置。
func New(name string, raw json.RawMessage) (Driver, any, error) {
	registryMu.RLock()
	factory, ok := registry[name]
	registryMu.RUnlock()
	if !ok {
		return nil, nil, fmt.Errorf("asyncdriver: unknown upstream %q", name)
	}
	return factory(raw)
}

// Names 返回已注册的驱动名，供校验与错误信息使用。
func Names() []string {
	registryMu.RLock()
	defer registryMu.RUnlock()
	names := make([]string, 0, len(registry))
	for name := range registry {
		names = append(names, name)
	}
	return names
}
