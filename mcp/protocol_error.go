package mcp

import (
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/model"
)

// toolError 是返回给 agent 的结构化错误。
//
// 只有 message 是给人看的；其余三个字段是给 agent 决策的：
// retryable 决定要不要再发一次，retry_action 决定换什么打法，
// code 让客户端不必解析中文。纯文本错误迫使 agent 去猜，而猜错的代价是计费。
type toolError struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Retryable    bool   `json:"retryable"`
	RetryAction  string `json:"retry_action,omitempty"`
	RetryAfterMS int    `json:"retry_after_ms,omitempty"`
	Hint         string `json:"hint,omitempty"`
}

// 本地校验的错误码。取值稳定，客户端可以按码分支，不要跟着文案改。
const (
	CodePromptRequired   = "PROMPT_REQUIRED"
	CodePromptTooLong    = "PROMPT_TOO_LONG"
	CodeModelNotFound    = "MODEL_NOT_FOUND"
	CodeKindMismatch     = "KIND_MISMATCH"
	CodeParamNotDeclared = "PARAM_NOT_DECLARED"
	CodeParamOutOfRange  = "PARAM_OUT_OF_RANGE"
	// CodeParamInvalid：类型/shape 不对（不是取值越界）。与 INTERNAL_ERROR 必须分开：
	// 后者意味着「服务端有问题，可以重试」，前者重试多少次都一样。
	CodeParamInvalid         = "PARAM_INVALID"
	CodeRefImagesExceed      = "REFERENCE_IMAGES_EXCEEDED"
	CodeRefImagesUnsupported = "REFERENCE_IMAGES_UNSUPPORTED"
	// task.get 专用：句柄本身不可解（伪造、换过 api_key、跨副本密钥不一致）。
	// 与「任务在上游失败」（CodeTaskFailed）必须分开 —— 前者要重新生成，
	// 后者只是这次生成没成功，两者的下一步动作不同。
	CodeTaskIDInvalid = "TASK_ID_INVALID"
	CodeTaskIDExpired = "TASK_ID_EXPIRED"
	CodeTaskFailed    = "TASK_FAILED"
	CodeRateLimited   = "RATE_LIMITED"
	// 幂等相关：一个是「同键首次还没跑完」，一个是「首次成功但结果太大没缓存」。
	CodeRequestInFlight = "REQUEST_IN_FLIGHT"
	// CodeIdempotencyKeyReused：同一个键配了另一组参数。不能重放（结果对不上），
	// 也不能重试（换参数同样对不上），只能换键。
	CodeIdempotencyKeyReused = "IDEMPOTENCY_KEY_REUSED"
	CodeReplayUnavailable    = "REPLAY_UNAVAILABLE"
	CodeUpstreamError        = "UPSTREAM_ERROR"
	// CodeUpstreamTimeout：同步生成超时。上游往往仍在继续并最终计费，
	// 所以不能标可重试 —— 重试很可能就是第二次扣费。
	CodeUpstreamTimeout = "UPSTREAM_TIMEOUT"
	// CodeAudioStorageUnavailable：音频已生成（可能已计费），但没有可用的
	// 公开存储，给不出可播放地址。不能标可重试 —— 重试就是再合成一次。
	CodeAudioStorageUnavailable = "AUDIO_STORAGE_UNAVAILABLE"
	CodeInternal                = "INTERNAL_ERROR"
)

// paramError 是「本地能判定、不需要问上游」的错误。
//
// 与普通 fmt.Errorf 的区别只有一处：它带 code。没有 code 的错误在分类时
// 一律落到 INTERNAL_ERROR，agent 会把它当成服务端故障去重试。
type paramError struct {
	Code string
	Msg  string
}

func (e *paramError) Error() string { return e.Msg }

func userParamErrorf(code, format string, args ...any) error {
	return &paramError{Code: code, Msg: fmt.Sprintf(format, args...)}
}

// classifyToolError 把任意错误翻译成 agent 能照做的结构。
//
// 顺序：本地码 → 上游规则表 → 兜底。上游规则来自 mcp_error_rules，
// 之所以不在代码里写死：401/402/429 的处置会随部署与渠道变，运营需要能改。
func classifyToolError(modelId string, err error) *toolError {
	if err == nil {
		return nil
	}
	var pe *paramError
	if errors.As(err, &pe) {
		return &toolError{Code: pe.Code, Message: pe.Msg, Retryable: false, RetryAction: "none"}
	}
	// 这三个是 pickView 的判定结果，不是参数取值问题：给独立码，
	// agent 才能区分「模型名写错」和「参数超范围」，而不是统一当参数错误。
	var km *errKindMismatch
	if errors.As(err, &km) {
		return &toolError{Code: CodeKindMismatch, Message: km.Error(), Retryable: false, RetryAction: "none"}
	}
	var na *errModelNotAvailable
	if errors.As(err, &na) {
		return &toolError{Code: CodeModelNotFound, Message: na.Error(), Retryable: false, RetryAction: "call_models_list"}
	}
	var nk errNoModelOfKind
	if errors.As(err, &nk) {
		return &toolError{Code: CodeModelNotFound, Message: nk.Error(), Retryable: false, RetryAction: "call_models_list"}
	}
	var ue *upError
	if errors.As(err, &ue) {
		if rule := matchErrorRule(modelId, ue.Status, ue.Msg); rule != nil {
			return &toolError{
				Code:         upstreamCode(ue),
				Message:      ue.Error(),
				Retryable:    rule.Retryable,
				RetryAction:  rule.RetryAction,
				RetryAfterMS: rule.RetryAfterMs,
				Hint:         rule.Hint,
			}
		}
		return &toolError{
			Code:        upstreamCode(ue),
			Message:     ue.Error(),
			Retryable:   false,
			RetryAction: "none",
			Hint:        "未匹配到重试规则，按不可重试处理",
		}
	}
	// 超时要单列：这类失败最常见的结果不是「没生成」，而是「已经生成并计费，
	// 只是响应没等到」。标可重试 = 诱导调用方再付一次钱。
	var ut *errUpstreamTimeout
	if errors.As(err, &ut) {
		return &toolError{
			Code:        CodeUpstreamTimeout,
			Message:     ut.Error(),
			Retryable:   false,
			RetryAction: "check_console",
			Hint:        "同步生成已超时。上游通常仍在继续，可能已生成并计费；先到控制台任务页/账单确认，不要直接重试，否则可能重复扣费",
		}
	}
	return &toolError{
		Code:        CodeInternal,
		Message:     err.Error(),
		Retryable:   false,
		RetryAction: "none",
	}
}

// upstreamCode 让客户端能按 HTTP 语义分支，而不用匹配 message 文本。
func upstreamCode(ue *upError) string {
	if ue == nil {
		return CodeUpstreamError
	}
	if ue.Code != "" {
		return "UPSTREAM_" + strings.ToUpper(sanitizeCode(ue.Code))
	}
	return "UPSTREAM_" + strconv.Itoa(ue.Status)
}

func sanitizeCode(code string) string {
	var b strings.Builder
	for _, r := range code {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return strings.Trim(b.String(), "_")
}

// matchErrorRule 在规则表里找第一条命中的规则。
//
// 模型级优先于全局：模型级规则存在的唯一意义就是覆盖全局，先到先得会让它失效。
// 规则表读不到不是错误 —— 分类退化为「不可重试」，这比让工具调用失败安全。
func matchErrorRule(modelId string, status int, msg string) *ErrorRule {
	if model.DB == nil {
		return nil
	}
	rules, err := ListErrorRules(modelId)
	if err != nil {
		return nil
	}
	var matched *ErrorRule
	for i := range rules {
		rule := &rules[i]
		if !rule.Enabled || !ruleMatches(*rule, status, msg) {
			continue
		}
		if matched == nil || (rule.Scope == "model" && matched.Scope != "model") {
			matched = rule
		}
	}
	return matched
}

func ruleMatches(rule ErrorRule, status int, msg string) bool {
	match := strings.TrimSpace(rule.Match)
	if match == "" {
		return false
	}
	if match == "5xx" {
		return status >= 500 && status <= 599
	}
	if code, err := strconv.Atoi(match); err == nil {
		return status == code
	}
	// 业务码形态（如 task:FAILED）走子串匹配；上游文案大小写不稳定，统一折叠。
	return strings.Contains(strings.ToUpper(msg), strings.ToUpper(match))
}
