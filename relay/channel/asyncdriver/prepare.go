package asyncdriver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var (
	// ErrSizeRequired 表示客户端给的 size 无法折成一个长边。
	ErrSizeRequired = errors.New("size is required and must be a pixel size or a tier")
	// ErrNoUpstream 表示渠道没有声明内置上游。
	ErrNoUpstream = errors.New("channel has no built-in upstream configured")
)

// PassThrough 是一次「不用调上游」的准备结果：输入已经转存进桶，交付物就是它本身。
//
// 两种情况走到这里，都不该报错：
//   - 客户端给的 size 折不出长边（缺省、"16:9"），没说要多清晰就不该替他决定；
//   - 输入长边已经不小于目标（相等或更大），调上游只会得到一样或更差的图。
//
// 交付链接必须由调用方重新签，指向刚转存的那个对象：客户端传进来的 URL 可能
// 随时失效，把别人的链接原样丢回去，一周后就是一条死链。
type PassThrough struct {
	Bucket     string
	Region     string
	ObjectKey  string
	InputEdge  int
	TargetEdge int
	// Width / Height 是交付出去那张图的实际尺寸（直出时就是输入尺寸）。
	Width  int
	Height int
	// Reason 只用于日志与响应，值是下面两个常量之一。
	Reason string
}

const (
	// PassThroughNoTargetEdge 表示 size 折不出长边。
	PassThroughNoTargetEdge = "no_target_edge"
	// PassThroughAlreadyMeetsTarget 表示输入已经不小于目标。
	PassThroughAlreadyMeetsTarget = "already_meets_target"
)

// PrepareInput 是一次完整准备所需的全部外部依赖。
//
// 全部显式传入，没有包级全局：这样才能在没有网络、没有桶的测试里跑通
// 整条准备链路，而不是只测到"解析 JSON"为止。
type PrepareInput struct {
	// Payload 是客户端请求体（JSON）。
	Payload []byte
	// Config 是渠道的 advanced_async 配置。
	Config Config
	// Credentials 是签名密钥。
	Credentials Credentials
	// Fetch 取输入图；nil 时用 SSRF 防护的生产实现。
	Fetch Fetcher
	// Put 上传输入图；nil 表示没配对象存储，需要输入的上游会直接失败。
	Put StageFunc
	// SkipPassThroughStage 为 true 时，直出分支不把输入转存进对象存储：
	// 供编排内部调用使用——外层响应出口会统一做一次载体归一，这里再上传
	// 等于把同一张 4K/8K 图在对象存储之间来回搬运两遍；若 size 本身折不出
	// 长边（如 chat 入口），甚至连下载输入图都可以直接省掉。
	// 直调超分接口必须保持 false，否则客户端外部链接无法换成长期链接。
	SkipPassThroughStage bool
	// Now 注入签名时间。
	Now func() time.Time
}

// Config 是 Prepare 需要的配置视图。
//
// 只依赖这三个字段，而不是 dto.AdvancedAsyncConfig 全量：准备链路不该知道
// 渠道还有哪些字段，否则每加一个渠道选项都要重新审一遍这里。
type Config struct {
	Upstream       string
	UpstreamConfig json.RawMessage
}

// Prepare 把一次客户端请求变成一次可发送的上游提交请求。
//
// 顺序是有意的：先解析请求与倍数（纯计算，失败零成本），再下载、再上传、
// 最后签名提交。任何一步失败都停在上游调用之前——这是"零成本拒绝"的
// 实现位置，也是不变量 I4 的落点。
func Prepare(ctx context.Context, in PrepareInput) (*Request, *PassThrough, error) {
	return PrepareWith(ctx, in, nil)
}

// PrepareWith 用调用方已构造好的驱动执行准备流程。
//
// 适配器在提交时已经 New 过一次（要拿 Staging 做校验），再 New 一次会重复
// 解析同一份 JSON；传入 driver 与 config 让这条热路径只解析一次。
func PrepareWith(ctx context.Context, in PrepareInput, prepared *Prepared) (*Request, *PassThrough, error) {
	upstream := strings.TrimSpace(in.Config.Upstream)
	if upstream == "" {
		return nil, nil, ErrNoUpstream
	}
	var (
		driver Driver
		config any
		err    error
	)
	if prepared != nil && prepared.Driver != nil {
		driver, config = prepared.Driver, prepared.Config
	} else {
		driver, config, err = New(upstream, in.Config.UpstreamConfig)
		if err != nil {
			return nil, nil, err
		}
	}

	submit := SubmitInput{
		Config:      config,
		Credentials: in.Credentials,
		Now:         in.Now,
	}

	staging := driver.Staging()
	var facts *ImageFacts
	if staging.RequiresImage {
		ref, size, err := readImageRequest(in.Payload)
		if err != nil {
			return nil, nil, err
		}
		// size 折不出长边不再算错误：客户端没说要多少清晰度，就没理由拒单。
		target, sizeErr := ParseTargetEdge(size)
		if sizeErr != nil && !errors.Is(sizeErr, ErrSizeRequired) {
			return nil, nil, sizeErr
		}
		// 编排内部且没有目标长边（如 chat / responses 入口、size=none）：
		// 必然直出且不需要在这里转存，直接零网络返回。
		if sizeErr != nil && in.SkipPassThroughStage {
			return nil, &PassThrough{
				TargetEdge: 0,
				Reason:     PassThroughNoTargetEdge,
			}, nil
		}
		input, err := ResolveInput(ctx, ref, staging.MaxBytes, in.Fetch)
		if err != nil {
			return nil, nil, err
		}
		// 长边上限排在上传之前：它挡的是"不值得搬的图"，让它在桶里留个对象
		// 就等于用存储空间换一次 400。
		if staging.MaxEdge > 0 && input.LongEdge() > staging.MaxEdge {
			return nil, nil, fmt.Errorf("%w: %d px exceeds %d", ErrSourceTooLarge, input.LongEdge(), staging.MaxEdge)
		}
		// 对象键里的数字用「目标，没有目标就用原图长边」，别写出 in-<hash>-0-。
		keyEdge := target
		if keyEdge <= 0 {
			keyEdge = input.LongEdge()
		}
		// 直出：没有可推导的目标，或者输入已经不小于目标。两者的上游调用都是
		// 零收益——前者不知道要多清晰，后者再放大只会得到一样或更差的图。
		//
		// 判定必须排在上传之前：直出的那份字节就是交付物，它该落在**输出桶**
		// 而不是输入桶。写在输入桶里，交付物会跟着"输入件当天清"的生命周期规则
		// 一起消失，而客户手里的链接还剩二十多小时。
		passThrough := sizeErr != nil || target <= input.LongEdge()
		if passThrough && in.SkipPassThroughStage {
			reason := PassThroughAlreadyMeetsTarget
			if sizeErr != nil {
				reason = PassThroughNoTargetEdge
			}
			return nil, &PassThrough{
				InputEdge:  input.LongEdge(),
				TargetEdge: target,
				Width:      input.Width,
				Height:     input.Height,
				Reason:     reason,
			}, nil
		}
		submit.Input = input
		submit.TargetEdge = target
		if !passThrough {
			if validator, ok := driver.(ImageInputValidator); ok {
				if err := validator.ValidateInput(submit); err != nil {
					return nil, nil, err
				}
			}
		}
		stageTarget := staging
		if passThrough && strings.TrimSpace(staging.OutputBucket) != "" {
			stageTarget.Bucket = staging.OutputBucket
			stageTarget.Region = staging.OutputRegion
		}
		key, err := Stage(ctx, in.Put, stageTarget, input, keyEdge)
		if err != nil {
			return nil, nil, err
		}
		if passThrough {
			reason := PassThroughAlreadyMeetsTarget
			if sizeErr != nil {
				reason = PassThroughNoTargetEdge
			}
			return nil, &PassThrough{
				Bucket:     stageTarget.Bucket,
				Region:     stageTarget.Region,
				ObjectKey:  key,
				InputEdge:  input.LongEdge(),
				TargetEdge: target,
				Width:      input.Width,
				Height:     input.Height,
				Reason:     reason,
			}, nil
		}
		submit.ObjectKey = key
		facts = &ImageFacts{Width: input.Width, Height: input.Height, TargetEdge: target}
	}

	request, err := driver.Submit(ctx, submit)
	if request != nil {
		request.Image = facts
	}
	return request, nil, err
}

// Prepared 是一次解析的结果，供 PrepareWith 复用。
type Prepared struct {
	Driver Driver
	Config any
}

// PrepareOne 解析并返回驱动，调用方可先拿 Staging 做校验再决定是否提交。
func PrepareOne(upstream string, raw json.RawMessage) (*Prepared, error) {
	driver, config, err := New(strings.TrimSpace(upstream), raw)
	if err != nil {
		return nil, err
	}
	return &Prepared{Driver: driver, Config: config}, nil
}

// SplitCredentials 把渠道 key 拆成一对密钥。
//
// 用 `${secretId}|${secretKey}` 的一行式，而不是两个渠道字段：渠道 key 在
// 管理接口里是掩码显示的，而 settings JSON 会被原样回显——把密钥放进
// settings 等于放进管理 API 的响应体。
func SplitCredentials(apiKey string) (Credentials, bool) {
	id, secret, found := strings.Cut(strings.TrimSpace(apiKey), "|")
	id = strings.TrimSpace(id)
	secret = strings.TrimSpace(secret)
	if !found || id == "" || secret == "" {
		return Credentials{}, false
	}
	return Credentials{SecretID: id, SecretKey: secret}, true
}

// readImageRequest 取 image 的第 0 项与 size。
//
// 只认 JSON body：任务插件的原生路由还支持 multipart，但内置上游走的是
// Images 协议，客户端发的一定是 JSON。多支持一种载体就要多一套测试，
// 而在没有调用方的路径上写代码是负收益。
func readImageRequest(payload []byte) (string, string, error) {
	var body struct {
		Image json.RawMessage `json:"image"`
		Size  string          `json:"size"`
	}
	if err := common.Unmarshal(payload, &body); err != nil {
		return "", "", fmt.Errorf("request body must be a JSON object: %w", err)
	}
	image, err := firstImageReference(body.Image)
	if err != nil {
		return "", "", err
	}
	return image, strings.TrimSpace(body.Size), nil
}

// firstImageReference 接受字符串或数组，数组只取第 0 项。
func firstImageReference(raw json.RawMessage) (string, error) {
	if len(raw) == 0 {
		return "", fmt.Errorf("%w: image is required", ErrSourceUnreachable)
	}
	var single string
	if err := common.Unmarshal(raw, &single); err == nil {
		if strings.TrimSpace(single) == "" {
			return "", fmt.Errorf("%w: image is empty", ErrSourceUnreachable)
		}
		return single, nil
	}
	var many []string
	if err := common.Unmarshal(raw, &many); err != nil {
		return "", fmt.Errorf("%w: image must be a string or an array of strings", ErrSourceUnreachable)
	}
	if len(many) == 0 || strings.TrimSpace(many[0]) == "" {
		return "", fmt.Errorf("%w: image is empty", ErrSourceUnreachable)
	}
	return many[0], nil
}

// ParseTargetEdge 把客户端的 size 折成长边像素。
//
// 接受档位与像素，拒绝比例：比例描述的是"长宽比"，而超分的输出比例永远
// 跟随输入图，收下一个无法兑现的值只会让客户端以为设置生效了。
func ParseTargetEdge(size string) (int, error) {
	trimmed := strings.ToLower(strings.TrimSpace(size))
	if trimmed == "" {
		return 0, ErrSizeRequired
	}
	switch trimmed {
	case "1k":
		return 1024, nil
	case "2k":
		return 2048, nil
	case "4k":
		return 4096, nil
	case "8k":
		return 8192, nil
	}
	// 比例："16:9"、"16x9" 里的 x 会被下面的像素解析当成乘号，必须区分开。
	if strings.Contains(trimmed, ":") {
		return 0, fmt.Errorf("%w: %q is a ratio; the output ratio follows the input image", ErrSizeRequired, size)
	}
	width, height, ok := parsePixelSize(trimmed)
	if !ok {
		return 0, fmt.Errorf("%w: %q is neither a pixel size nor a tier", ErrSizeRequired, size)
	}
	return max(width, height), nil
}

func parsePixelSize(value string) (int, int, bool) {
	left, right, found := strings.Cut(value, "x")
	if !found {
		return 0, 0, false
	}
	width, err := strconv.Atoi(strings.TrimSpace(left))
	if err != nil || width <= 0 {
		return 0, 0, false
	}
	height, err := strconv.Atoi(strings.TrimSpace(right))
	if err != nil || height <= 0 {
		return 0, 0, false
	}
	return width, height, true
}
