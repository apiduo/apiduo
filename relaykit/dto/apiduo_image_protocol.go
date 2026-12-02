package dto

import (
	"fmt"
	"strings"
)

/*
 * apiduo 图像协议配置：渠道级，一份描述「这个上游的图像端点布局」。
 *
 * 为什么不是新增 converter：converter 是「一条入站路由一种协议转换」，表达不了
 * 「同一个 /v1/images/generations 入口，按请求体里有没有 image 走不同上游端点」。
 * 端点布局是上游的事实，应该由脚本按 canonical 决定，见 openai-image-adapter §3.4.1。
 *
 * 配置面只有主端点；从端点由脚本推导，推不出来时才用 EditPath 覆盖。
 */

const (
	// 名字描述**协议形状**，不绑型号：方舟换一代模型布局不变，OpenAI
	// 的 dall-e / gpt-image-* 也都是同一套 generations + edits。
	// 存储值就是协议名，不保留历史值（旧配置需迁移，见渠道编辑页）。
	ImageUpstreamARK    = "ark"
	ImageUpstreamOpenAI = "openai"
	// ImageUpstreamGemini 是 Google 的 generateContent 形状：模型与动词都在
	// 路径里，图片走 parts[].inlineData。它不读主端点——主端点前缀是 /v1，
	// Gemini 的版本前缀是 /v1beta，两者不是同一维度。
	ImageUpstreamGemini = "gemini"

	// DefaultImagePrimaryPath 渠道没有声明图片主端点时的兜底落点。
	DefaultImagePrimaryPath = "/v1/images/generations"
)

type ImageProtocolConfig struct {
	// Enabled 默认 false。没配置时整条图像协议层完全不介入，行为与上游一字不差。
	Enabled bool `json:"enabled,omitempty"`
	// Upstream: ark（单端点，image 字段 str|list<str>）/ openai（双端点）
	Upstream string `json:"upstream,omitempty"`
	// channelPrimary 是请求期从渠道主端点解析出来的唯一落点，不落库。
	//
	// 以前这里还有一个持久化的 `primary_path`：它和 settings.primary_endpoint
	// 各存一份，谁生效取决于读取顺序，于是出现「界面按 A 显示、请求按 B 发」。
	// 现在只认渠道主端点，这个字段留空即回落到 DefaultImagePrimaryPath。
	channelPrimary string `json:"-"`

	// EditPath 从端点覆盖开关。空值由脚本按末段替换推导。
	EditPath string `json:"edit_path,omitempty"`
	// Enhance 让这条渠道在基础生图之上追加有序的模型调用（超分、去水印……）。
	// 关闭或为空时整段不介入，行为与不带这个字段一字不差。
	Enhance *ImageEnhanceConfig `json:"enhance,omitempty"`
	// 注意：没有 allow_url_fetch 开关。上游只收 multipart 文件时，
	// http(s) 垫图必然要下载成字节，关掉等于这个功能不可用；
	// 防 SSRF 不是靠「关掉下载」，而是下载层强制校验（协议白名单、
	// 逐跳重定向校验、连接前解析 IP、大小上限、并发上限）。
}

const (
	// DefaultEnhanceTimeoutSeconds 是整条链的默认预算。生图 3–10s、超分 20–60s，
	// 留一倍余量；上游更慢就显式调大，不要靠猜。
	DefaultEnhanceTimeoutSeconds = 90
	// MaxEnhanceSteps 是基础生图之外还能追加几步。超过两步是工作流，不是增强。
	MaxEnhanceSteps = 2
	// MinEnhanceMaxOutput 是 max_output 的最小合法值。更小的值等于锁死这条渠道。
	MinEnhanceMaxOutput = 256
	// 每一步的尺寸来源。网关不在本地缩放，所以只有这两种。
	EnhanceSizeTarget = "target" // 派发客户端的目标长边
	EnhanceSizeNone   = "none"   // 不改尺寸（去水印这类）
	// 每一步的提示词来源。
	EnhancePromptNone   = "none"   // 不传（超分）
	EnhancePromptClient = "client" // 客户端原文
	EnhancePromptFixed  = "fixed"  // 固定文本，见 PromptValue
)

// ImageEnhanceStep 是编排里的一次模型调用。
//
// Model 是网关里已注册的模型名，可能挂在本渠道，也可能在别的渠道 —— 编排配在
// 渠道上，但执行走正常的模型选路，所以链条能跨渠道。
type ImageEnhanceStep struct {
	Model string `json:"model"`
	// Group 是这一步选路用的分组；空表示继承调用方的分组。
	//
	// 为什么需要它：编排是渠道的内部实现，客户请求的是基座模型，不该被迫让
	// 内部模型也暴露到他的分组里。渠道在 vip、超分渠道只在 default 时，
	// 这一步写 group=default 就能跑通，不必把超分渠道加进 vip。
	Group string `json:"group,omitempty"`
	// Size 见 EnhanceSize*；空值等同 target。
	Size string `json:"size,omitempty"`
	// Prompt 见 EnhancePrompt*；空值等同 none。
	//
	// 不要默认 client：prompt 是指令不是数据，把客户的「一只橘猫」传给去水印那一步，
	// 上游会把它理解成「画一只橘猫」。只有显式声明才沿用。
	Prompt string `json:"prompt,omitempty"`
	// PromptValue 只在 Prompt == fixed 时使用。
	PromptValue string `json:"prompt_value,omitempty"`
}

// ImageEnhanceConfig 是渠道级的编排配置。
type ImageEnhanceConfig struct {
	Enabled bool `json:"enabled,omitempty"`
	// MaxOutput 是这条渠道对外承接的输出上限（长边）：请求超过就截断到它执行，
	// 不报错。0 表示不限。
	//
	// 它是**政策**不是能力声明 —— 后者不可知（等于基座产物 × 能力倍数，两个因子
	// 都要跑完才知道），所以只能表达「我不接这么大的活」。
	MaxOutput int `json:"max_output,omitempty"`
	// MaxOutputPixels 是显式的面积准入政策（W*H）。长边政策生效后仍超过它，
	// 在基座生成前拒绝，不静默降档。0 表示不声明；不是任何供应商的能力常量。
	MaxOutputPixels int64 `json:"max_output_pixels,omitempty"`
	// BaseMaxSize 是基座这一步自己能出的长边上限（像素）。0 表示不声明。
	//
	// 它不参与定价，也不参与倍率计算：倍率永远是「步骤要交付的 size ÷ 基座
	// 实际出图的 size」。它只回答一个问题 —— 客户端要 8K、基座只出得了 4K 时，
	// 发给基座的 size 该截到多少。没有它，8K 请求要么在入站被 4K 档拒掉，
	// 要么原样发给基座再被上游 400。
	BaseMaxSize int `json:"base_max_size,omitempty"`
	// TimeoutSeconds 是整条链的预算；0 用 DefaultEnhanceTimeoutSeconds。
	TimeoutSeconds int                `json:"timeout_seconds,omitempty"`
	Steps          []ImageEnhanceStep `json:"steps,omitempty"`
}

// NormalizeEnhanceSize 收敛存储值：空串按 target 处理是大写敏感的，
// 所以统一转小写并 trim。
func NormalizeEnhanceSize(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "", EnhanceSizeTarget:
		return EnhanceSizeTarget
	case EnhanceSizeNone:
		return EnhanceSizeNone
	default:
		return value
	}
}

// NormalizeEnhancePrompt 收敛存储值；空串等同 none。
func NormalizeEnhancePrompt(raw string) string {
	value := strings.ToLower(strings.TrimSpace(raw))
	switch value {
	case "", EnhancePromptNone:
		return EnhancePromptNone
	case EnhancePromptClient, EnhancePromptFixed:
		return value
	default:
		return value
	}
}

// EffectiveTimeout 返回整条链的预算秒数。
func (e *ImageEnhanceConfig) EffectiveTimeout() int {
	if e == nil || e.TimeoutSeconds <= 0 {
		return DefaultEnhanceTimeoutSeconds
	}
	return e.TimeoutSeconds
}

// Validate 在保存期拦住配了但跑不通的编排。
//
// 模型是否存在、是否真有 images 渠道要查库，这里不做 —— 纯配置校验只守住
// 与库无关的部分，避免这个包出现业务依赖。
func (e *ImageEnhanceConfig) Validate() error {
	if e == nil || !e.Enabled {
		return nil
	}
	if e.MaxOutput != 0 && e.MaxOutput < MinEnhanceMaxOutput {
		return fmt.Errorf(
			"image_protocol.enhance.max_output must be 0 (unlimited) or >= %d, got %d",
			MinEnhanceMaxOutput, e.MaxOutput,
		)
	}
	if e.MaxOutputPixels < 0 {
		return fmt.Errorf("image_protocol.enhance.max_output_pixels must be non-negative, got %d", e.MaxOutputPixels)
	}
	if e.TimeoutSeconds != 0 && (e.TimeoutSeconds < 10 || e.TimeoutSeconds > 600) {
		return fmt.Errorf(
			"image_protocol.enhance.timeout_seconds must be 0 (default) or between 10 and 600, got %d",
			e.TimeoutSeconds,
		)
	}
	if e.BaseMaxSize != 0 && e.BaseMaxSize < MinEnhanceMaxOutput {
		return fmt.Errorf(
			"image_protocol.enhance.base_max_size must be 0 (unset) or >= %d, got %d",
			MinEnhanceMaxOutput, e.BaseMaxSize,
		)
	}
	if e.BaseMaxSize > 0 && e.MaxOutput > 0 && e.BaseMaxSize > e.MaxOutput {
		return fmt.Errorf(
			"image_protocol.enhance.base_max_size (%d) must not exceed max_output (%d): the base is the smaller side of the gap the steps are meant to close",
			e.BaseMaxSize, e.MaxOutput,
		)
	}
	if len(e.Steps) > MaxEnhanceSteps {
		return fmt.Errorf(
			"image_protocol.enhance.steps allows at most %d steps, got %d",
			MaxEnhanceSteps, len(e.Steps),
		)
	}
	for i, step := range e.Steps {
		if strings.TrimSpace(step.Model) == "" {
			return fmt.Errorf("image_protocol.enhance.steps[%d].model is required", i)
		}
		if size := NormalizeEnhanceSize(step.Size); size != EnhanceSizeTarget && size != EnhanceSizeNone {
			return fmt.Errorf(
				"image_protocol.enhance.steps[%d].size must be %q or %q, got %q",
				i, EnhanceSizeTarget, EnhanceSizeNone, step.Size,
			)
		}
		prompt := NormalizeEnhancePrompt(step.Prompt)
		switch prompt {
		case EnhancePromptNone, EnhancePromptClient:
		case EnhancePromptFixed:
			// 显式声明固定文本却是空的，等于什么都没传，但配置写起来像是传了。
			if strings.TrimSpace(step.PromptValue) == "" {
				return fmt.Errorf(
					"image_protocol.enhance.steps[%d].prompt_value is required when prompt is %q",
					i, EnhancePromptFixed,
				)
			}
		default:
			return fmt.Errorf(
				"image_protocol.enhance.steps[%d].prompt must be one of %q/%q/%q, got %q",
				i, EnhancePromptNone, EnhancePromptClient, EnhancePromptFixed, step.Prompt,
			)
		}
	}
	return nil
}

// NormalizeImageUpstream 把历史型号名收敛成协议名。
//
// 0.0.70 及更早的版本把存储值写成型号（seedream / gpt-image-2），改成协议名
// （ark / openai）时没有随附数据迁移：老渠道 settings 里仍是旧字符串，而校验
// 只认新值 —— 直接发版会让这些渠道的每次图片请求都 400，且报错发生在请求期，
// 运维看不出是配置问题。在读取侧收敛后，老配置不用动、不用等迁移脚本，
// 下次在编辑页保存时自然写成新值。
func NormalizeImageUpstream(raw string) string {
	// 大小写不敏感：有人在 settings JSON 里手填过 ARK，不该因此被拒。
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "seedream", ImageUpstreamARK:
		return ImageUpstreamARK
	case "gpt-image-2", ImageUpstreamOpenAI:
		return ImageUpstreamOpenAI
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

func (c *ImageProtocolConfig) Validate() error {
	if c == nil || !c.Enabled {
		return nil
	}
	switch NormalizeImageUpstream(c.Upstream) {
	case ImageUpstreamARK, ImageUpstreamOpenAI, ImageUpstreamGemini:
	default:
		return fmt.Errorf(
			"image_protocol.upstream must be %q, %q or %q, got %q",
			ImageUpstreamARK,
			ImageUpstreamOpenAI,
			ImageUpstreamGemini,
			c.Upstream,
		)
	}
	for name, value := range map[string]string{
		"edit_path": c.EditPath,
	} {
		trimmed := NormalizePrimaryEndpoint(value)
		if trimmed == "" {
			continue
		}
		// 与 primary_endpoint 同一套形状规则：保存期就拦住「//host」这种
		// 协议相对地址，别让它到请求时才在 URL 构建处炸掉。
		if err := ValidateAbsolutePath(trimmed); err != nil {
			return fmt.Errorf("image_protocol.%s %s: %q", name, err, value)
		}
	}
	return c.Enhance.Validate()
}

// ServesPath 说明图片协议自己接管的入站入口。
//
// 五个入口全部默认接管，不依赖 advanced_routes 里的转发声明：这些路径的语义在
// 协议层已经定死（折叠成 canonical 再按上游脚本发出）。渠道选择器如果把
// 「没写路由」当成「不支持」，客户端会在协议本来能处理的情况下拿到一个无法解释的 503。
//
// 判据是渠道定位，不是请求内容：开了图片协议的渠道就是图片渠道，它接管的五个入口
// 全部按出图处理。同一条渠道不能既做文本又做图片——混挂要拆渠道。
func (c *ImageProtocolConfig) ServesPath(path string) bool {
	if c == nil || !c.Enabled {
		return false
	}
	path = strings.TrimSuffix(strings.TrimSpace(path), "/")
	switch path {
	case "/v1/images/generations", "/v1/images/edits",
		"/v1/chat/completions", "/v1/responses":
		return true
	}
	// Gemini 原生入口把模型与动词都放在路径里，按形状匹配：
	// /v1beta/models/{model}:generateContent 与 :streamGenerateContent。
	// 不能按前缀一刀切：/v1beta/models 是模型列表，不属于出图入口。
	if rest, ok := strings.CutPrefix(path, "/v1beta/models/"); ok {
		return strings.HasSuffix(rest, ":generateContent") ||
			strings.HasSuffix(rest, ":streamGenerateContent")
	}
	return false
}

// WithChannelPrimary 让渠道主端点成为图片协议的唯一契约。
//
// 主端点是「收敛契约」：上游几个端点都收口到它，所以只要它本身是一个图片路径，
// 就以它为准——即便 image_protocol.primary_path 里还留着历史写入的值。
// 两个字段并存时若各说各话，界面照 primary_endpoint 显示、请求按 primary_path 发，
// 用户改完看不出没生效。
//
// 渠道主端点为空、或不是图片路径（比如 /v1/chat/completions）时退回 primary_path：
// 把聊天路径当图片端点只会把图发错地方，这种情况沿用显式配置，比猜更安全。
//
// 返回副本，存储里的 image_protocol 不会被改写。
func (c *ImageProtocolConfig) WithChannelPrimary(primary string) *ImageProtocolConfig {
	if c == nil || !c.Enabled {
		return c
	}
	center := NormalizePrimaryEndpoint(primary)
	if center == "" || !strings.Contains(center, "/images/") {
		return c
	}
	if c.channelPrimary == center {
		return c
	}
	next := *c
	next.channelPrimary = center
	return &next
}

func (c *ImageProtocolConfig) Primary() string {
	if c == nil || strings.TrimSpace(c.channelPrimary) == "" {
		return DefaultImagePrimaryPath
	}
	return strings.TrimSpace(c.channelPrimary)
}
