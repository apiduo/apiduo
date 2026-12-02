package advancedcustom

import (
	"context"
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// ImageStepCall 是一次增强步骤的调用描述。
//
// 它刻意只有「输入引用 + 目标 + 提示词」三件事：倍数、档位、上游是谁都属于
// 被执行模型自己的实现细节，编排层不持有（见 docs/apiduo/image-enhance-pipeline.md）。
type ImageStepCall struct {
	Model string
	// Group 是选路分组；空表示跟随调用方的分组。
	Group string
	// Reference 是上一步的产物引用（URL 或 data URI），作为这一步的 image。
	Reference string
	// Size 是目标尺寸；空表示这一步不改尺寸（size=none 的步骤）。
	Size string
	// Prompt 为空表示不传。
	Prompt string
}

// ImageStepConfigError 表示编排步骤的模型在当前分组里选不到渠道。
//
// 这是运营配置错误，不是上游故障：选路失败时 GetRandomSatisfiedChannel 返回
// (nil, nil)，执行器若照常取 key 就会解引用 panic（2026-12-02 线上事故）。
// 调用方据此回 500 + get_channel_failed 并跳过重试 —— 否则客户每重试一次，
// 平台都要白付一次已经成功的基座生图。
type ImageStepConfigError struct {
	Model string
	Group string
}

func (e *ImageStepConfigError) Error() string {
	return fmt.Sprintf(
		"image enhance step %q: no available channel in group %q; add the model to that group or point the step at a model the group can route",
		e.Model, e.Group,
	)
}

// ImageStepRunner 执行一次增强步骤，返回这一步产物的引用。
//
// 由 relay 包在初始化时注入：adaptor 位于 relay 的下游，直接 import relay 会成环。
// 注入的实现在调用被测模型时必须跳过编排展开 —— 否则链条会自我复制。
type ImageStepRunner func(ctx context.Context, info *relaycommon.RelayInfo, call ImageStepCall) (string, error)

var imageStepRunner ImageStepRunner

// SetImageStepRunner 由 relay 包调用；测试里用假实现替换。
func SetImageStepRunner(runner ImageStepRunner) {
	imageStepRunner = runner
}

// enhanceConfigOf 取本渠道的编排配置；任何一层缺失都返回 nil。
func enhanceConfigOf(info *relaycommon.RelayInfo) *dto.ImageEnhanceConfig {
	// ChannelMeta 是嵌入的指针：没经过 InitChannelMeta 的路径上它是 nil，
	// 直接读提升字段会 panic。这里只是配置读取，不该有这种副作用。
	if info == nil || info.ChannelMeta == nil || info.ChannelOtherSettings.ImageProtocol == nil {
		return nil
	}
	cfg := info.ChannelOtherSettings.ImageProtocol.Enhance
	if cfg == nil || !cfg.Enabled || len(cfg.Steps) == 0 {
		return nil
	}
	return cfg
}

// runImageEnhance 在基础生图产物之上依次执行编排步骤，并把 decoded 收敛成最终一张图。
//
	// 顺序：编排先于载体归一执行 —— 中间产物不需要提前落自家存储，只有最终
	// 交付给客户端的那一张才在 runImageEnhanceForEntry 收尾时做唯一一次
	// alignImageCarriers。
	//
	// 任何一步失败都整链失败：不拿上一步的图冒充结果。失败按普通渠道错误上抛，
	// 由现有的重试与封禁机制处理。
	// 返回的 bool 表示「产物被替换过」（任一步产出了新引用）。
	//
	// targetSize 是 canonical 归一后的目标尺寸（调用方从 adaptor 带进来）：
	// Gemini 的尺寸在 imageConfig 里、chat / responses 没有尺寸字段，只有从
	// canonical 读才能让五个入口口径一致。
func runImageEnhance(
	ctx context.Context,
	info *relaycommon.RelayInfo,
	decoded *imageResponse,
	targetSize string,
) (bool, error) {
	cfg := enhanceConfigOf(info)
	if cfg == nil || decoded == nil || len(decoded.Data) == 0 {
		return false, nil
	}
	if imageStepRunner == nil {
		// 配了却没装执行器：**必须显式失败**。静默退化成单步会让运营以为
		// 编排生效了，而客户拿到的是没有增强的图 —— 那是「收钱不办事」。
		return false, errors.New("image enhance is configured but no step runner is installed")
	}
	reference := strings.TrimSpace(decoded.Data[0].URL)
	if reference == "" && decoded.Data[0].B64JSON != "" {
		dataURI, err := decoded.Data[0].referenceForItem()
		if err != nil {
			return false, err
		}
		reference = dataURI
	}
	if reference == "" {
		return false, nil
	}
	initialReference := reference

	chainCtx, cancel := context.WithTimeout(ctx, time.Duration(cfg.EffectiveTimeout())*time.Second)
	defer cancel()
	logger.LogInfo(ctx, common.LogText(
		"image enhance start model=%s steps=%d budget=%ds",
		info.OriginModelName, len(cfg.Steps), cfg.EffectiveTimeout(),
	))
	started := time.Now()
	for _, step := range cfg.Steps {
		call := ImageStepCall{
			Model:     strings.TrimSpace(step.Model),
			Group:     strings.TrimSpace(step.Group),
			Reference: reference,
			Prompt:    stepPrompt(step, info),
		}
		if dto.NormalizeEnhanceSize(step.Size) == dto.EnhanceSizeTarget {
			call.Size = requestedSize(targetSize, info)
		}
		stepStarted := time.Now()
		next, err := imageStepRunner(chainCtx, info, call)
		if err != nil {
			return false, err
		}
		if strings.TrimSpace(next) == "" {
			return false, &emptyEnhanceResultError{model: call.Model}
		}
		logger.LogInfo(ctx, common.LogText(
			"image enhance step model=%s target=%q done in %dms",
			call.Model, call.Size, time.Since(stepStarted).Milliseconds(),
		))
		reference = next
	}
	logger.LogInfo(ctx, common.LogText(
		"image enhance done model=%s steps=%d in %dms",
		info.OriginModelName, len(cfg.Steps), time.Since(started).Milliseconds(),
	))

	// 整条链每一步都原样透传时，不要把 B64JSON 改写成 data URI 塞进 URL 字段
	// （data URI 进 URL 会破坏 images/gemini 的载体契约）；保留第 0 项原始形态，
	// 仍收敛成单图。
	if reference == initialReference {
		decoded.Data = decoded.Data[:1]
		return false, nil
	}
	// 整个链路只交付一张图：客户端拿到的是最后一步的产物。
	if strings.HasPrefix(reference, "data:") {
		if _, payload, ok := strings.Cut(reference, ";base64,"); ok {
			decoded.Data = []imageResponseItem{{B64JSON: payload}}
			return true, nil
		}
	}
	decoded.Data = []imageResponseItem{{URL: reference}}
	return true, nil
}

type emptyEnhanceResultError struct {
	model string
}

func (e *emptyEnhanceResultError) Error() string {
	return "enhance step returned no image: " + e.model
}

// stepPrompt 按声明的来源取这一步的提示词。
//
// 缺省 none 不是偷懒：prompt 是指令不是数据，把客户的「一只橘猫」传给去水印
// 那一步，上游会把它当成「画一只橘猫」。沿用必须是显式的。
func stepPrompt(step dto.ImageEnhanceStep, info *relaycommon.RelayInfo) string {
	switch dto.NormalizeEnhancePrompt(step.Prompt) {
	case dto.EnhancePromptClient:
		if req, ok := info.Request.(*dto.ImageRequest); ok {
			return req.Prompt
		}
	case dto.EnhancePromptFixed:
		return strings.TrimSpace(step.PromptValue)
	}
	return ""
}

// requestedSize 返回派发给下一步的 size（按 max_output 截断后）。
//
// raw 优先来自 canonical；为空时退回 images 入口的请求体（历史路径与直接
// 构造 RelayInfo 的调用方）。必须是**合法 size 形态**：canonical 只认 WxH /
// 比例 / 档位 / auto，裸数字会被 400 拒掉（实测）。所以 WxH 按原比例重算
// 另一条边，其余形态原样透传 —— 比例和档位没有绝对像素可截断，猜一个数
// 比不截更糟。
func requestedSize(raw string, info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		if req, ok := info.Request.(*dto.ImageRequest); ok {
			raw = strings.TrimSpace(req.Size)
		}
	}
	width, height, ok := parsePixelSize(raw)
	if !ok {
		return raw
	}
	long, short := max(width, height), min(width, height)
	limit := 0
	if cfg := enhanceConfigOf(info); cfg != nil {
		limit = cfg.MaxOutput
	}
	if limit > 0 && long > limit {
		scaled := int(math.Round(float64(short) * float64(limit) / float64(long)))
		short = max(scaled, 1)
		long = limit
	}
	if width >= height {
		return fmt.Sprintf("%dx%d", long, short)
	}
	return fmt.Sprintf("%dx%d", short, long)
}

// sizeLongEdge 从 "2048x1536" / "2k" 里取长边；认不出来返回 0。
func sizeLongEdge(raw string) int {
	value := strings.ToLower(strings.TrimSpace(raw))
	if value == "" {
		return 0
	}
	if side, ok := strings.CutSuffix(value, "k"); ok {
		if n, err := strconv.Atoi(strings.TrimSpace(side)); err == nil && n > 0 {
			return n * 1024
		}
		return 0
	}
	width, height, ok := strings.Cut(value, "x")
	if !ok {
		return 0
	}
	w, errW := strconv.Atoi(strings.TrimSpace(width))
	h, errH := strconv.Atoi(strings.TrimSpace(height))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return 0
	}
	return max(w, h)
}

// DecodeImageReferences 把一次图片上游回包解成产物引用（url 或 data URI）。
//
// 供编排的内部调用使用：那条路径只要产物，不要客户端写回、不要计费、不要载体
// 归一 —— 载体归一发生在编排的外层（finishImageNativeResponse）。
func DecodeImageReferences(raw []byte, upstream string) ([]string, error) {
	decoded, err := decodeImageForUpstream(raw, upstream, time.Now().Unix())
	if err != nil {
		return nil, err
	}
	refs := make([]string, 0, len(decoded.Data))
	for _, item := range decoded.Data {
		ref, refErr := item.referenceForItem()
		if refErr != nil || ref == "" {
			continue
		}
		refs = append(refs, ref)
	}
	if len(refs) == 0 {
		return nil, errors.New("upstream returned no image")
	}
	return refs, nil
}
