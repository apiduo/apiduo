// Package mps models Tencent Cloud MPS image super-resolution.
//
// 这里只放**纯函数**：倍数计算与响应解析。请求的发送、凭证读取、任务轮询
// 的计时都在驱动层，不放这里——那部分一旦混进来，本包就无法在没有网络、
// 没有密钥的情况下测试。
package mps

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

const (
	// ActionSubmit 与 ActionQuery 是 2026-12-01 实测确认的两个动作。
	//
	// 轮询必须用 DescribeImageTaskDetail：DescribeTaskDetail 对图片任务只回
	// "Unknown Error!"，而错误信息不会指向"你调错了动作"。
	ActionSubmit = "ProcessImage"
	ActionQuery  = "DescribeImageTaskDetail"
	// Version 是 MPS 的 API 版本，进 X-TC-Version。
	Version = "2019-06-12"
	// Host 是 MPS 的固定入口。它不是渠道 Base URL 的派生值：这条渠道的
	// 上游母语就是它，改 base URL 只会让请求发去一个不存在的网关。
	Host = "mps.tencentcloudapi.com"

	// PercentMin 与 PercentMax 是上游声明的放大倍数区间，超出即拒绝。
	PercentMin = 1.0
	PercentMax = 10.0
)

var (
	// ErrNoUpscaleNeeded 表示输入已经达到或超过目标，不应发起上游任务。
	ErrNoUpscaleNeeded = errors.New("input already meets the target edge")
	// ErrScaleUnsupported 表示所需倍数超过上游上限。
	ErrScaleUnsupported = errors.New("required magnification exceeds the upstream limit")
)

// Percent 返回把 inputEdge 放大到 targetEdge 所需的倍数。
//
// 倍数只能由「目标长边 ÷ 输入长边」得出，不能用「目标 ÷ 上下游声明的能力
// 上限」：后者是能力边界，不是这张图的尺寸，遇到 1500×1100 这种非标准输入
// 会算错，而客户传的绝大多数正是这类。
//
// 不做小数位截断：3 位舍入会把倍率抬高最多 0.05%，在 4096 这类长边上就是
// 1–2 像素的误差（5000/4096=1.220703 → 1.221 → 4096×1.221=5001）。
// 同样的输入必然得到同样的 float，确定性不需要靠截断来保证。
func Percent(inputEdge, targetEdge int, maxMagnify float64) (float64, error) {
	if inputEdge <= 0 || targetEdge <= 0 {
		return 0, fmt.Errorf("image edges must be positive, got input=%d target=%d", inputEdge, targetEdge)
	}
	if maxMagnify <= 0 {
		maxMagnify = PercentMax
	}
	if targetEdge <= inputEdge {
		return 0, ErrNoUpscaleNeeded
	}
	required := float64(targetEdge) / float64(inputEdge)
	if required > maxMagnify {
		return 0, fmt.Errorf("%w: %.3fx exceeds %.1fx", ErrScaleUnsupported, required, maxMagnify)
	}
	return required, nil
}

// Status 是网关侧归一后的任务状态。
type Status string

const (
	StatusProcessing Status = "PROCESSING"
	StatusSuccess    Status = "SUCCESS"
	StatusFailure    Status = "FAILURE"
	StatusUnknown    Status = "UNKNOWN"
)

// Result 是一次轮询的归一结果。
type Result struct {
	Status Status
	// SignURL 是上游给出的临时链接，约 1 小时失效。不要直接交给客户端。
	SignURL string
	// ObjectPath 是输出桶里的对象键。签名层优先用它换 24h 链接：
	// 从 SignURL 里再解析出 path 多一步解析，且上游换签名参数时会失效。
	ObjectPath string
	// Reason 是失败原因，直接来自上游 ErrMsg。
	Reason string
}

// Deliverable 报告是否已经拿到产物。
func (r Result) Deliverable() bool {
	return r.SignURL != "" || r.ObjectPath != ""
}

// inFlightStatuses 是"还在跑"的状态词表。
//
// 空串按在跑处理：MPS 在任务刚创建、尚未进入流水线的那一两个轮询里会回
// 空状态。把它当失败会让每张图的前几秒被误判为失败并触发退款。
var inFlightStatuses = map[string]bool{"": true, "PROCESSING": true, "WAITING": true}

// ParseResult 解析 DescribeImageTaskDetail 的响应体。
//
// 上游有两种形状，实测（2026-12-01）与 bfl 的记录一致：
//
//	平铺（COS 输出）：{"Status":"FINISH","ErrMsg":"","Output":{"SignUrl":"…"}}
//	列表（TOS 输出）：{"Status":"FINISH","ImageProcessTaskResultSet":[{"Status":"SUCCESS","Output":{"SignUrl":"…"}}]}
//
// 两种都要认：同一账号换输出存储时形状会变，而这不是网关能选择的。
func ParseResult(raw []byte) (Result, error) {
	// 真实响应把任务体整体包在 {"Response": {…}} 里（2026-12-01 实测）：
	//
	//	{"Response":{"RequestId":"…","Status":"FINISH","ImageProcessTaskResultSet":[…]}}
	//
	// 早期按"顶层平铺"解析，于是 Status 永远读成空串，落进 in-flight 分支，
	// 一个 3 秒完成的任务被看成了永不结束。两种形状都要认：内嵌 detail 结构
	// 同时承担"顶层平铺"的解析（Go 的匿名字段提升），有 Response 时以它为准。
	type taskDetail struct {
		Status  string `json:"Status"`
		ErrMsg  string `json:"ErrMsg"`
		Message string `json:"Message"`
		Error   *struct {
			Code    string `json:"Code"`
			Message string `json:"Message"`
		} `json:"Error"`
		Output *struct {
			SignURL string `json:"SignUrl"`
			Path    string `json:"Path"`
		} `json:"Output"`
		// 拼写以实测为准：Result 不是 Info。两种都收，防止上游回退旧拼写。
		Rows []struct {
			Status string `json:"Status"`
			Output struct {
				SignURL string `json:"SignUrl"`
				Path    string `json:"Path"`
			} `json:"Output"`
		} `json:"ImageProcessTaskResultSet"`
		RowsLegacy []struct {
			Status string `json:"Status"`
			Output struct {
				SignURL string `json:"SignUrl"`
				Path    string `json:"Path"`
			} `json:"Output"`
		} `json:"ImageProcessTaskInfoSet"`
	}

	var envelope struct {
		Response   *taskDetail `json:"Response"`
		taskDetail             // 顶层平铺的兼容路径
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return Result{}, fmt.Errorf("mps result is not JSON: %w", err)
	}
	body := envelope.taskDetail
	if envelope.Response != nil {
		body = *envelope.Response
	}

	// 先看错误信封：错误响应没有 Status，落进 in-flight 就会被当成"还在跑"。
	if body.Error != nil {
		return Result{
			Status: StatusFailure,
			Reason: strings.TrimSpace(body.Error.Code + " " + body.Error.Message),
		}, nil
	}

	status := strings.TrimSpace(body.Status)
	if inFlightStatuses[status] {
		return Result{Status: StatusProcessing}, nil
	}
	if status != "FINISH" {
		// 未在词表里的状态按未知处理：驱动层会把它计入连续失败次数，
		// 而不是立刻判失败——一次不认识的词不该让客户的任务被退款。
		return Result{Status: StatusUnknown, Reason: "unrecognized status: " + status}, nil
	}

	// FINISH 之后失败有两个信号：顶层 ErrMsg/Message，或行级非 SUCCESS。
	if reason := strings.TrimSpace(body.ErrMsg + " " + body.Message); reason != "" {
		return Result{Status: StatusFailure, Reason: reason}, nil
	}
	rows := body.Rows
	if len(rows) == 0 {
		rows = body.RowsLegacy
	}
	for _, row := range rows {
		rowStatus := strings.TrimSpace(row.Status)
		if rowStatus == "" || rowStatus == "SUCCESS" {
			if got := deliverable(row.Output.SignURL, row.Output.Path); got.Status == StatusSuccess {
				return got, nil
			}
			continue
		}
		return Result{Status: StatusFailure, Reason: "task row " + rowStatus}, nil
	}
	if body.Output != nil {
		if got := deliverable(body.Output.SignURL, body.Output.Path); got.Status == StatusSuccess {
			return got, nil
		}
	}
	return Result{Status: StatusFailure, Reason: "finished without a deliverable"}, nil
}

// deliverable 把一对 (SignUrl, Path) 折成成功结果；两者都空时返回非成功。
//
// 两个字段同时存在时都保留：SignURL 可以立刻用（但 1h 失效），ObjectPath
// 才能换成长效链接。只留一个会让调用方少一条正确路径。
func deliverable(signURL, path string) Result {
	signURL = strings.TrimSpace(signURL)
	path = strings.TrimSpace(path)
	if signURL == "" && path == "" {
		return Result{}
	}
	return Result{Status: StatusSuccess, SignURL: signURL, ObjectPath: path}
}

// SubmitBody 构造 ProcessImage 的请求体。
//
// 入参全部来自渠道配置与一次输入探测，没有客户端可控的字符串：客户端只能
// 通过 size 影响 percent，而 percent 已经过 Percent 的区间校验。
type SubmitBody struct {
	Bucket       string
	Region       string
	ObjectKey    string
	OutputBucket string
	OutputRegion string
	SRType       string
	Percent      float64
}

// BuildSubmitBody 返回序列化后的请求体。
//
// 返回字节而不是结构体，是因为 TC3 签名的输入必须是**最终发出的那串字节**：
// 让调用方自己 marshal 一次、这里 marshal 一次，会得到两个不同的串。
func BuildSubmitBody(in SubmitBody) ([]byte, error) {
	if strings.TrimSpace(in.Bucket) == "" || strings.TrimSpace(in.Region) == "" {
		return nil, errors.New("mps input bucket and region are required")
	}
	if strings.TrimSpace(in.ObjectKey) == "" {
		return nil, errors.New("mps input object key is required")
	}
	outputBucket := strings.TrimSpace(in.OutputBucket)
	if outputBucket == "" {
		outputBucket = in.Bucket
	}
	outputRegion := strings.TrimSpace(in.OutputRegion)
	if outputRegion == "" {
		outputRegion = in.Region
	}
	srType := strings.TrimSpace(in.SRType)
	if srType == "" {
		srType = "standard"
	}
	percent := in.Percent
	if percent < PercentMin || percent > PercentMax {
		return nil, fmt.Errorf("mps percent %.3f is outside [%.1f, %.1f]", percent, PercentMin, PercentMax)
	}

	body := map[string]any{
		"InputInfo": map[string]any{
			"Type": "COS",
			"CosInputInfo": map[string]any{
				"Bucket": in.Bucket,
				"Region": in.Region,
				"Object": strings.TrimPrefix(in.ObjectKey, "/"),
			},
		},
		"OutputStorage": map[string]any{
			"Type": "COS",
			"CosOutputStorage": map[string]any{
				"Bucket": outputBucket,
				"Region": outputRegion,
			},
		},
		"ImageTask": map[string]any{
			"EnhanceConfig": map[string]any{
				"AdvancedSuperResolutionConfig": map[string]any{
					"Switch":  "ON",
					"Type":    srType,
					"Mode":    "percent",
					"Percent": percent,
				},
			},
		},
	}
	return json.Marshal(body)
}

// ParseSubmit 从 ProcessImage 的响应里取任务号。
func ParseSubmit(raw []byte) (string, error) {
	var body struct {
		Response struct {
			TaskID string `json:"TaskId"`
			Error  *struct {
				Code    string `json:"Code"`
				Message string `json:"Message"`
			} `json:"Error"`
		} `json:"Response"`
	}
	if err := json.Unmarshal(raw, &body); err != nil {
		return "", fmt.Errorf("mps submit reply is not JSON: %w", err)
	}
	if body.Response.Error != nil {
		return "", fmt.Errorf("mps rejected the task: %s %s",
			body.Response.Error.Code, body.Response.Error.Message)
	}
	taskID := strings.TrimSpace(body.Response.TaskID)
	if taskID == "" {
		return "", errors.New("mps submit reply has no TaskId")
	}
	return taskID, nil
}
