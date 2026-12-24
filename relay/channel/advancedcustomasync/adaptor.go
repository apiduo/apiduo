package advancedcustomasync

import (
	"bytes"
	// APIDUO:sync-bridge-budget:BEGIN
	"context"
	// APIDUO:sync-bridge-budget:END
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/urlguard"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"

	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
	_ "github.com/QuantumNous/new-api/relay/channel/asyncdriver/mps"
	"github.com/QuantumNous/new-api/service"

	"github.com/MoeForge/moego/ojson"

	"github.com/gin-gonic/gin"
)

const ChannelName = "advanced_custom_async"

// Adaptor drives a vendor task API described entirely by the channel's
// advanced_async configuration. It supports the submit-then-poll shape:
// POST a request, keep the vendor task id, poll a query endpoint until a
// terminal status, then read the result URL out of the reply.
type Adaptor struct {
	info       *relaycommon.RelayInfo
	config     *kitdto.AdvancedAsyncConfig
	submitBody []byte
	// APIDUO:builtin-upstream:BEGIN
	// builtin 是内置上游驱动算出的提交请求；非 nil 时它取代 submit.* 与
	// fields.*（那些描述的是"自定义"这一支）。
	builtin       *asyncdriver.Request
	builtinDriver asyncdriver.Driver
	// builtinPassThrough 非 nil 时这次请求不调上游：输入已转存，交付就是它。
	// 它和 builtin 互斥，两个都为 nil 表示走"自定义"那一支。
	builtinPassThrough *builtinPassThrough
	// builtinImage 是准备阶段量到的输入尺寸与目标长边，计费按 w*h 折算像素。
	builtinImage *asyncdriver.ImageFacts
	// pollKey 是轮询时用的渠道 key，FetchTask 与 ParseTaskResult 是同一次
	// 轮询的两步，用它把产物换成 24h 链接。
	pollKey string
	// APIDUO:builtin-upstream:END
}

var _ channel.TaskAdaptor = (*Adaptor)(nil)

// TaskUsageFactsProvider is what lets a model on this channel price itself
// with a billing expression: the adaptor publishes the facts, the model price
// supplies the formula.
var _ channel.TaskUsageFactsProvider = (*Adaptor)(nil)

func (a *Adaptor) Init(info *relaycommon.RelayInfo) {
	a.info = info
	if info == nil {
		a.config = nil
		return
	}
	a.config = info.ChannelOtherSettings.AdvancedAsync
}

func (a *Adaptor) configOrError() (*kitdto.AdvancedAsyncConfig, error) {
	if a.config == nil || !a.config.IsEnabled() {
		return nil, fmt.Errorf("advanced_async is not configured for this channel")
	}
	if err := a.config.Validate(); err != nil {
		return nil, err
	}
	return a.config, nil
}

// taskConfig reads the async configuration for a persisted task. Polling runs
// without relay info, and one adaptor instance may serve several tasks
// concurrently, so the channel row is read per call instead of cached on the
// adaptor.
func (a *Adaptor) taskConfig(task *model.Task) (*kitdto.AdvancedAsyncConfig, error) {
	if a.config != nil && a.config.IsEnabled() {
		return a.config, nil
	}
	if task == nil {
		return nil, fmt.Errorf("advanced_async is not configured for this channel")
	}
	channel, err := model.CacheGetChannel(task.ChannelId)
	if err != nil {
		return nil, fmt.Errorf("load channel for advanced_async task: %w", err)
	}
	config := channel.GetOtherSettings().AdvancedAsync
	if config == nil || !config.IsEnabled() {
		return nil, fmt.Errorf("advanced_async is not configured for this channel")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	return config, nil
}

// ValidateRequestAndSetAction reads the client request once, keeps the bytes
// for the upstream submit, and restores the body so later handlers can read it.
func (a *Adaptor) ValidateRequestAndSetAction(c *gin.Context, info *relaycommon.RelayInfo) *taskdto.TaskError {
	if _, err := a.configOrError(); err != nil {
		return taskError(err, "advanced_async_invalid", http.StatusBadRequest)
	}

	body, err := readAndRestoreRequestBody(c)
	if err != nil {
		return taskError(err, "invalid_request", http.StatusBadRequest)
	}
	if len(bytes.TrimSpace(body)) == 0 {
		return taskError(fmt.Errorf("request body is required"), "invalid_request", http.StatusBadRequest)
	}
	// 方舟的 callback_url 指向客户端，网关却把上游任务号换成了自己的。
	// 回调送到客户端手里的号查不到任何任务，客户端只会以为回调丢了；
	// 与 doubao 插件一致，直接拒绝，让客户端改用轮询。
	if a.config.NormalizedProtocol() == kitdto.AdvancedAsyncProtocolArk {
		var probe struct {
			CallbackURL *string `json:"callback_url"`
		}
		if err := common.Unmarshal(body, &probe); err == nil && probe.CallbackURL != nil {
			return taskError(
				fmt.Errorf("callback_url is not supported; poll the task instead"),
				"invalid_request", http.StatusBadRequest,
			)
		}
	}
	// 渠道配了模型重定向时，上游请求体里的 model 也要跟着改：这一层原来只改
	// 路由与计价，body 还是客户端那份，上游会拿一个它不认识的模型名把请求拒掉
	// （海螺就是这么拒的：未知 model='hailuo-video-sec'）。没配映射时一个字节不动。
	if info != nil && info.IsModelMapped && strings.TrimSpace(info.UpstreamModelName) != "" {
		if patched, err := ojson.SetBytes(body, "model", info.UpstreamModelName); err == nil {
			body = patched
		}
	}
	a.submitBody = body
	// APIDUO:builtin-upstream:BEGIN
	if a.config != nil && strings.TrimSpace(a.config.Upstream) != "" {
		if taskErr := a.prepareBuiltin(c, body, info); taskErr != nil {
			return taskErr
		}
	}
	// APIDUO:builtin-upstream:END
	if info != nil && info.Action == "" {
		// 协议决定动作，body 形状不能：images 的请求体是 {model,prompt,size}，
		// 没有 content 数组，落进下面的视频推断器必然得到 text_to_video ——
		// 客户端拿到的响应是对的，任务行、按动作的统计和图片制品却全错。
		// 这条分支覆盖入口不写动作头的路径（静态路由就是如此）。
		if a.config != nil && a.config.NormalizedProtocol() == kitdto.AdvancedAsyncProtocolImages {
			info.Action = constant.TaskActionImageGeneration
		} else {
			info.Action = advancedAsyncAction(body)
		}
	}
	return nil
}

// advancedAsyncAction classifies the task from the Ark content parts: an image
// part makes it image-to-video, anything else is text-to-video. A wrong guess
// here mislabels every task log row and every per-action statistic.
func advancedAsyncAction(body []byte) string {
	var payload struct {
		Content []struct {
			Type string `json:"type"`
		} `json:"content"`
	}
	if err := common.Unmarshal(body, &payload); err != nil {
		return constant.TaskActionImageToVideo
	}
	for _, part := range payload.Content {
		switch part.Type {
		case "image_url", "image":
			return constant.TaskActionImageToVideo
		}
	}
	return constant.TaskActionTextToVideo
}

func (a *Adaptor) EstimateBilling(c *gin.Context, info *relaycommon.RelayInfo) map[string]float64 {
	// APIDUO:billing-factors:BEGIN A factor carries a price dimension the model
	// expression cannot read from the client request. Its multiplier joins the
	// same ratio map, so an unmatched or absent value stays at one and never
	// blocks the task. The rest of the price is the expression's job.
	if a.config == nil || len(a.submitBody) == 0 {
		return nil
	}
	factors := a.config.Billing.Factors
	if len(factors) == 0 {
		return nil
	}
	var decoded any
	if err := common.Unmarshal(a.submitBody, &decoded); err != nil {
		return nil
	}
	ratios := make(map[string]float64, len(factors))
	for _, factor := range factors {
		multiplier, _, _ := factor.MultiplierOf(decoded)
		if multiplier != 1 {
			ratios[factor.Key] = multiplier
		}
	}
	if len(ratios) == 0 {
		return nil
	}
	return ratios
	// APIDUO:billing-factors:END
}

// ExtractUsageFacts publishes the dimensions a task billing expression prices.
// It is the channel's only half of the price: the channel knows where the
// request and the vendor reply carry each quantity, and the model price turns
// them into money. The facts keep stable names:
//
//	per call    tier("request", u("count") * 0.10)
//	per second  tier("base", u("seconds") * u("factor") * 0.01)
//	per token   tier("base", u("tokens") * 9.8 / 1000000)
//
// tokens stays zero until the vendor reports a count; the completion poll
// overlays the measured value through TaskInfo.UsageFacts, so settlement
// re-evaluates against real numbers while the reservation used zero.
func (a *Adaptor) ExtractUsageFacts(c *gin.Context, info *relaycommon.RelayInfo) map[string]any {
	facts := map[string]any{
		"count":  float64(1),
		"tokens": float64(0),
	}
	if a.config == nil {
		return facts
	}
	// One decode serves both facts: a submit body can carry an inline image, so
	// parsing it twice per request is real work for no reason.
	decoded := any(map[string]any{})
	if len(a.submitBody) > 0 {
		if err := common.Unmarshal(a.submitBody, &decoded); err != nil {
			decoded = map[string]any{}
		}
	}
	// Seconds: a client-declared duration wins, the channel fallback covers a
	// body without one. Per-call and per-token expressions never read it.
	seconds := a.requestedSecondsIn(decoded)
	if seconds <= 0 {
		seconds = a.config.Billing.DefaultSeconds
	}
	if seconds > 0 {
		facts["seconds"] = seconds
	}
	// Factors share their source with EstimateBilling and are collapsed into a
	// single fixed fact, so an expression does not need to know how many
	// factors a channel declares. An absent or unmatched value resolves to the
	// configured default instead of nil.
	factor := float64(1)
	for _, entry := range a.config.Billing.Factors {
		multiplier, _, _ := entry.MultiplierOf(decoded)
		factor *= multiplier
	}
	facts["factor"] = factor
	// 内置超分上游不回报用量，像素就是它的用量：tokens = 像素 / 256。
	// 计价点在 ValidateRequestAndSetAction 之后，尺寸与"是否直出"都已经知道，
	// 所以这里给的是这张图真实的输出像素，不是按档位猜的。
	if tokens, edge, passThrough, ok := a.imageUsageFacts(decoded); ok {
		facts["tokens"] = tokens
		facts["edge"] = float64(edge)
		facts["pass_through"] = passThrough
	}
	return facts
}

// imageTokensPerPixel 是「像素 → token」的折算分母。取 256 是因为它与图片协议
// 既有的分块口径同量级，运营看数字时不必换算两套单位。
const imageTokensPerPixel = 256

// imageUsageFacts 给内置超分上游算用量。
//
// 长边是已知的（客户端 size，或直出时的输入长边），宽高比未知——按长边平方估，
// 对正方形精确，对 16:9 高估约 78%。宁可高估：这是一次确定性变换，按上限收费
// 比按低估收费更容易解释，也不会出现"做完了倒贴"。
func (a *Adaptor) imageUsageFacts(decoded any) (tokens float64, edge int, passThrough bool, ok bool) {
	if a.config == nil || strings.TrimSpace(a.config.Upstream) == "" {
		return 0, 0, false, false
	}
	if a.builtinPassThrough != nil {
		edge = a.builtinPassThrough.InputEdge
		passThrough = true
		if a.builtinPassThrough.Width > 0 && a.builtinPassThrough.Height > 0 {
			pixels := a.builtinPassThrough.Width * a.builtinPassThrough.Height
			return float64(pixels) / imageTokensPerPixel, edge, passThrough, true
		}
	} else if a.builtinImage != nil && a.builtinImage.Width > 0 && a.builtinImage.Height > 0 {
		// 输入尺寸在准备阶段已经量过，输出保持宽高比、长边顶到目标——像素
		// 就是缩放过后的面积，比按长边平方估准，16:9 那种能差 78%。
		edge = max(a.builtinImage.Width, a.builtinImage.Height)
		return float64(a.builtinImage.Pixels()) / imageTokensPerPixel, edge, false, true
	} else {
		size, _ := kitdto.AdvancedAsyncStringAt(decoded, []string{"size"})
		resolved, err := asyncdriver.ParseTargetEdge(size)
		if err != nil {
			// size 折不出长边时走直出，长度由输入决定；此时没有可靠的长边，
			// 按 1k 记，避免计价点因缺字段拒绝请求。
			resolved = 1024
			passThrough = true
		}
		edge = resolved
	}
	if edge <= 0 {
		return 0, 0, false, false
	}
	return float64(edge*edge) / imageTokensPerPixel, edge, passThrough, true
}

// requestedSecondsIn reads the client-declared duration out of an already
// decoded submit body, which validation has kept verbatim for the upstream
// call.
func (a *Adaptor) requestedSecondsIn(decoded any) float64 {
	if a.config == nil {
		return 0
	}
	path := a.config.Billing.DurationPath
	if len(path) == 0 {
		path = []string{"duration"}
	}
	raw, ok := kitdto.AdvancedAsyncStringAt(decoded, path)
	if !ok {
		return 0
	}
	seconds, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || seconds <= 0 {
		return 0
	}
	return seconds
}

func (a *Adaptor) AdjustBillingOnSubmit(info *relaycommon.RelayInfo, taskData []byte) map[string]float64 {
	return nil
}

// AdjustBillingOnComplete settles a ratio-estimated task that came back
// without token counts at the configured fallback price. Returning zero leaves
// the poller to recalculate from tokens, or keeps the reservation alone when
// the channel sets no fallback price.
func (a *Adaptor) AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int {
	if task == nil {
		return 0
	}
	// Polling builds a fresh adaptor without relay info, so the channel
	// settings have to come off the stored task.
	config, err := a.taskConfig(task)
	if err != nil || config.Billing.TokenFallbackPrice <= 0 {
		return 0
	}
	if taskResult != nil && (taskResult.TotalTokens > 0 || taskResult.CompletionTokens > 0) {
		return 0
	}
	// A model priced per call never reaches this hook: the poller settles it
	// from the reservation before asking the adaptor. An expression-priced task
	// carries its own no-token tier, which saving the price enforces. What is
	// left is the ratio-estimated task whose vendor reported no counts.
	groupRatio := 1.0
	if billing := task.PrivateData.BillingContext; billing != nil && billing.GroupRatio != nil {
		/* APIDUO:model-lifecycle:BEGIN */
		groupRatio = model.TaskBillingContextPriceData(billing).GroupRatioInfo.ModelMultiplier()
		/* APIDUO:model-lifecycle:END */
	}
	quota, _ := common.QuotaFromFloatChecked(config.Billing.TokenFallbackPrice * common.QuotaPerUnit * groupRatio)
	return quota
}

func (a *Adaptor) BuildRequestURL(info *relaycommon.RelayInfo) (string, error) {
	if a.builtin != nil {
		return a.builtin.URL, nil
	}
	config, err := a.configOrError()
	if err != nil {
		return "", err
	}
	upstreamPath := config.Submit.UpstreamPath
	if info != nil {
		upstreamPath = strings.ReplaceAll(upstreamPath, "{model}", info.UpstreamModelName)
	}
	target, err := resolveTargetURL(channelBaseURL(info), upstreamPath)
	if err != nil {
		return "", err
	}
	return applyQueryAuth(target, config.Submit.Auth, apiKey(info))
}

func (a *Adaptor) BuildRequestHeader(c *gin.Context, req *http.Request, info *relaycommon.RelayInfo) error {
	if a.builtin != nil {
		for name, value := range a.builtin.Headers {
			req.Header.Set(name, value)
		}
		return nil
	}
	config, err := a.configOrError()
	if err != nil {
		return err
	}
	if config.Submit.ContentType == kitdto.AdvancedAsyncContentTypeMultipart {
		if contentType := c.GetHeader("Content-Type"); contentType != "" {
			req.Header.Set("Content-Type", contentType)
		}
	} else {
		req.Header.Set("Content-Type", "application/json")
	}
	req.Header.Set("Accept", "application/json")
	applyHeaderAuth(req.Header, config.Submit.Auth, apiKey(info))
	return nil
}

func (a *Adaptor) BuildRequestBody(c *gin.Context, info *relaycommon.RelayInfo) (io.Reader, error) {
	if a.builtinPassThrough != nil {
		// 直出不发请求，但要给下游一个可读的 body：空请求体在后面几层会被
		// 当成"没准备成功"，这里放一条能自解释的记录。
		return bytes.NewReader(a.builtinPassThrough.marker()), nil
	}
	if a.builtin != nil {
		return bytes.NewReader(a.builtin.Body), nil
	}
	if _, err := a.configOrError(); err != nil {
		return nil, err
	}
	if len(a.submitBody) == 0 {
		return nil, fmt.Errorf("advanced_async submit body is empty")
	}
	return bytes.NewReader(a.submitBody), nil
}

func (a *Adaptor) DoRequest(c *gin.Context, info *relaycommon.RelayInfo, requestBody io.Reader) (*http.Response, error) {
	config, err := a.configOrError()
	if err != nil {
		return nil, err
	}
	if a.builtinPassThrough != nil {
		// 不发上游请求，直接合成一个 2xx：真正的负载由 ParseResponse 给出，
		// 它是"即时终态"那条路，任务行照常落库、照常计费。
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{},
			Body:       io.NopCloser(bytes.NewReader(a.builtinPassThrough.marker())),
		}, nil
	}
	method := config.Submit.Method
	if a.builtin != nil {
		method = a.builtin.Method
	}
	if method == "" {
		method = http.MethodPost
	}
	originalMethod := c.Request.Method
	c.Request.Method = method
	defer func() { c.Request.Method = originalMethod }()
	return channel.DoTaskApiRequest(a, c, info, requestBody)
}

// ParseResponse keeps the vendor reply as task data and extracts the id the
// query endpoint needs. A vendor that answers the result inline terminates the
// task immediately instead of leaving it to the poller.
func (a *Adaptor) ParseResponse(c *gin.Context, resp *http.Response, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *taskdto.TaskError) {
	config, err := a.configOrError()
	if err != nil {
		return nil, taskError(err, "advanced_async_invalid", http.StatusBadRequest)
	}
	body, err := io.ReadAll(resp.Body)
	if err != nil {
		return nil, taskError(err, "fail_to_fetch_task", http.StatusBadGateway)
	}
	// APIDUO:builtin-upstream:BEGIN
	if pass := a.builtinPassThrough; pass != nil {
		// 直出：任务在提交这一刻就是终态，进度拉满。Url 是刚签好的长期链接，
		// 不填会让下游回落到 /v1/images/{id} 的代理地址。
		return &channel.TaskSubmitResponse{
			TaskData: body,
			Immediate: &relaycommon.TaskInfo{
				Status:   model.TaskStatusSuccess,
				Progress: "100%",
				Url:      pass.URL,
			},
		}, nil
	}
	if a.builtinDriver != nil {
		taskID, err := a.builtinDriver.ParseSubmit(body)
		if err != nil {
			return nil, taskError(err, "invalid_upstream_response", http.StatusBadGateway)
		}
		return &channel.TaskSubmitResponse{UpstreamTaskID: taskID, TaskData: body}, nil
	}
	// APIDUO:builtin-upstream:END
	var decoded any
	if err := common.Unmarshal(body, &decoded); err != nil {
		return nil, taskError(fmt.Errorf("upstream returned invalid JSON: %w", err), "invalid_upstream_response", http.StatusBadGateway)
	}
	// The task id field is spelled differently per vendor (Ark "id", the async
	// Images wrappers "task_id"), so the channel may declare an ordered list.
	// First non-empty value wins; the order is the operator's priority.
	candidates := config.Fields.TaskIDCandidates()
	taskID := ""
	tried := make([]string, 0, len(candidates))
	for _, path := range candidates {
		tried = append(tried, strings.Join(path, "."))
		if value, ok := kitdto.AdvancedAsyncStringAt(decoded, path); ok && value != "" {
			taskID = value
			break
		}
	}
	if taskID == "" {
		return nil, taskError(fmt.Errorf("upstream response has no task id at %s", strings.Join(tried, " or ")), "invalid_upstream_response", http.StatusBadGateway)
	}
	return &channel.TaskSubmitResponse{
		UpstreamTaskID: taskID,
		TaskData:       body,
	}, nil
}

// FetchTask polls the vendor query endpoint with the configuration's auth.
func (a *Adaptor) FetchTask(baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	// APIDUO:sync-bridge-budget:BEGIN
	// Background keeps the background poller's behavior: a task already
	// submitted and charged must not be abandoned because one query was
	// cancelled. The bridge passes its own budget through the context-aware
	// variant below.
	return a.FetchTaskWithContext(context.Background(), baseURL, key, task, proxy)
	// APIDUO:sync-bridge-budget:END
}

// APIDUO:sync-bridge-budget:BEGIN
// FetchTaskWithContext is the query used by callers that own a deadline: the
// synchronous bridge waits for this task inside a client request, so the
// outbound query must stop when the wait budget expires.
func (a *Adaptor) FetchTaskWithContext(ctx context.Context, baseURL, key string, task *model.Task, proxy string) (*http.Response, error) {
	config, err := a.taskConfig(task)
	if err != nil {
		return nil, err
	}
	taskID := ""
	if task != nil {
		taskID = task.GetUpstreamTaskID()
	}
	if taskID == "" {
		return nil, fmt.Errorf("task has no upstream task id")
	}
	// APIDUO:builtin-upstream:BEGIN
	if strings.TrimSpace(config.Upstream) != "" {
		return a.fetchBuiltinTask(ctx, config, key, taskID, proxy)
	}
	// APIDUO:builtin-upstream:END
	target, err := buildQueryURL(baseURL, config.Query, taskID)
	if err != nil {
		return nil, err
	}
	method := config.Query.Method
	if method == "" {
		method = http.MethodGet
	}
	request, err := http.NewRequestWithContext(ctx, method, target, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Accept", "application/json")
	applyHeaderAuth(request.Header, config.Query.Auth, key)

	client, err := service.GetHttpClientWithProxySettings(proxy, kitdto.ChannelSettings{})
	if err != nil {
		return nil, err
	}
	return client.Do(request)
}

// APIDUO:sync-bridge-budget:END

// ParseTaskResult maps the vendor reply onto the gateway task state machine.
func (a *Adaptor) ParseTaskResult(task *model.Task, resp *http.Response, respBody []byte) (*relaycommon.TaskInfo, error) {
	config, err := a.taskConfig(task)
	if err != nil {
		return nil, err
	}
	// APIDUO:builtin-upstream:BEGIN
	if strings.TrimSpace(config.Upstream) != "" {
		return a.parseBuiltinTaskResult(config, respBody)
	}
	// APIDUO:builtin-upstream:END
	var decoded any
	if err := common.Unmarshal(respBody, &decoded); err != nil {
		return nil, fmt.Errorf("upstream returned invalid JSON: %w", err)
	}
	rawStatus, _ := kitdto.AdvancedAsyncStringAt(decoded, config.Fields.StatusPath)
	status := config.Fields.NormalizeAdvancedAsyncStatus(rawStatus)

	result := &relaycommon.TaskInfo{Status: status}
	// An empty path resolves to the whole reply, so an unset optional field
	// would otherwise surface the raw JSON as the result URL, progress or
	// failure reason.
	if len(config.Fields.ResultURLPath) > 0 {
		if resultURL, ok := kitdto.AdvancedAsyncStringAt(decoded, config.Fields.ResultURLPath); ok {
			result.Url = resultURL
		}
	}
	// 少数上游（OpenAI 异步图像形状的典型实现：受理回 task_id，未完成回
	// {task_id,status}，完成只回 {data,created,usage}）在终态成功时根本不带
	// status 字段。此时结果本身就是终态证据 —— 没有哪家会给还没跑完的任务
	// 发结果 URL。只在 status **缺失**时兜底；写了但不是已知词的状态仍归
	// UNKNOWN，那是配置或上游改了词，猜成成功会把没做完的活儿结了账。
	if strings.TrimSpace(rawStatus) == "" && result.Url != "" {
		result.Status = "SUCCESS"
	}
	// APIDUO:result-url:BEGIN
	// The address is handed to the client, which may render it as a link. An
	// address whose scheme the client would execute is not a result, and one
	// with no host is not an address.
	//
	// A terminal-but-unusable address is a terminal failure, not a transient
	// poll error: retrying asks a vendor that already answered. It fails here,
	// so the client learns the outcome on this poll instead of after the
	// poll-failure budget runs out.
	if result.Url != "" {
		validated, err := urlguard.ValidateTaskResultURL(result.Url)
		if err != nil {
			return &relaycommon.TaskInfo{
				Status: "FAILURE",
				Reason: "upstream returned an unusable result url",
			}, nil
		}
		result.Url = validated
	}
	// APIDUO:result-url:END
	if len(config.Fields.ProgressPath) > 0 {
		if progress, ok := kitdto.AdvancedAsyncStringAt(decoded, config.Fields.ProgressPath); ok {
			result.Progress = progress
		}
	}
	if len(config.Fields.ErrorPath) > 0 {
		if reason, ok := kitdto.AdvancedAsyncStringAt(decoded, config.Fields.ErrorPath); ok {
			result.Reason = reason
		}
	}
	// Token counts let the poller settle a per-token task from the vendor's own
	// numbers; the host recalculates the quota when these are present.
	result.CompletionTokens = advancedAsyncTokensAt(decoded, config.Fields.CompletionTokensPath)
	result.TotalTokens = advancedAsyncTokensAt(decoded, config.Fields.TotalTokensPath)
	// A tiered expression reads the vendor's own count through u("tokens").
	// The poller merges these facts over the frozen submission facts, so a
	// per-token model settles on measured usage instead of the reservation.
	// Merge instead of replace: a future fact added here must not silently
	// drop one another.
	if result.TotalTokens > 0 {
		if result.UsageFacts == nil {
			result.UsageFacts = make(map[string]any, 1)
		}
		result.UsageFacts["tokens"] = float64(result.TotalTokens)
	}
	if status == "FAILURE" && result.Reason == "" {
		result.Reason = "upstream reported failure"
	}
	return result, nil
}

func (a *Adaptor) GetModelList() []string { return nil }

// advancedAsyncTokensAt reads a token count from an unset-safe path. Vendors
// write it as a JSON number or a numeric string, so both decode through the
// same float parse.
func advancedAsyncTokensAt(root any, path []string) int {
	if len(path) == 0 {
		return 0
	}
	raw, ok := kitdto.AdvancedAsyncStringAt(root, path)
	if !ok {
		return 0
	}
	tokens, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil || tokens <= 0 {
		return 0
	}
	return int(tokens)
}

func (a *Adaptor) GetChannelName() string { return ChannelName }

func readAndRestoreRequestBody(c *gin.Context) ([]byte, error) {
	seeker, err := common.GetRequestBody(c)
	if err != nil {
		return nil, err
	}
	reader, ok := seeker.(io.Reader)
	if !ok {
		return nil, fmt.Errorf("request body is not readable")
	}
	if _, err := seeker.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	body, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	if _, err := seeker.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	return body, nil
}

func channelBaseURL(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	return strings.TrimSpace(info.ChannelBaseUrl)
}

func apiKey(info *relaycommon.RelayInfo) string {
	if info == nil {
		return ""
	}
	return info.ApiKey
}

// resolveTargetURL joins a relative vendor path onto the channel base URL, or
// returns a full URL unchanged.
func resolveTargetURL(baseURL string, target string) (*url.URL, error) {
	trimmed := strings.TrimSpace(target)
	if strings.HasPrefix(trimmed, "/") {
		if strings.HasPrefix(trimmed, "//") {
			return nil, fmt.Errorf("advanced_async upstream path must be a full URL or a path starting with /")
		}
		if baseURL == "" {
			return nil, fmt.Errorf("channel base URL is required when advanced_async upstream path is relative")
		}
		base, err := url.Parse(baseURL)
		if err != nil || base.Scheme == "" || base.Host == "" {
			return nil, fmt.Errorf("channel base URL must be a full URL when advanced_async upstream path is relative")
		}
		parsed, err := url.Parse(trimmed)
		if err != nil {
			return nil, err
		}
		base.Path = strings.TrimRight(base.Path, "/") + "/" + strings.TrimLeft(parsed.Path, "/")
		base.RawPath = ""
		base.RawQuery = parsed.RawQuery
		return base, nil
	}
	parsed, err := url.Parse(trimmed)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return nil, fmt.Errorf("advanced_async upstream path must be a full URL or a path starting with /")
	}
	if !strings.EqualFold(parsed.Scheme, "http") && !strings.EqualFold(parsed.Scheme, "https") {
		return nil, fmt.Errorf("advanced_async upstream path must use http or https")
	}
	return parsed, nil
}

func buildQueryURL(baseURL string, query kitdto.AdvancedAsyncQuery, taskID string) (string, error) {
	upstreamPath := strings.ReplaceAll(query.UpstreamPath, "{task_id}", url.PathEscape(taskID))
	target, err := resolveTargetURL(baseURL, upstreamPath)
	if err != nil {
		return "", err
	}
	if query.TaskIDLocation != kitdto.AdvancedAsyncTaskIDPath && !strings.Contains(query.UpstreamPath, "{task_id}") {
		values := target.Query()
		values.Set(query.TaskIDParam, taskID)
		target.RawQuery = values.Encode()
	}
	return applyQueryAuth(target, query.Auth, "")
}

func applyQueryAuth(target *url.URL, auth *kitdto.AdvancedCustomRouteAuth, key string) (string, error) {
	if auth == nil || strings.TrimSpace(auth.Type) != kitdto.AdvancedCustomAuthTypeQuery {
		return target.String(), nil
	}
	values := target.Query()
	values.Set(strings.TrimSpace(auth.Name), applyAuthTemplate(auth.Value, key))
	target.RawQuery = values.Encode()
	return target.String(), nil
}

func applyHeaderAuth(header http.Header, auth *kitdto.AdvancedCustomRouteAuth, key string) {
	if auth == nil {
		header.Set("Authorization", "Bearer "+key)
		return
	}
	switch strings.TrimSpace(auth.Type) {
	case kitdto.AdvancedCustomAuthTypeNone, kitdto.AdvancedCustomAuthTypeQuery:
	case kitdto.AdvancedCustomAuthTypeHeader:
		header.Set(strings.TrimSpace(auth.Name), applyAuthTemplate(auth.Value, key))
	default:
		header.Set("Authorization", "Bearer "+key)
	}
}

func applyAuthTemplate(template string, key string) string {
	return strings.ReplaceAll(template, "{api_key}", key)
}

func taskError(err error, code string, status int) *taskdto.TaskError {
	return &taskdto.TaskError{
		Code:       code,
		Message:    err.Error(),
		StatusCode: status,
		Error:      err,
		LocalError: true,
	}
}
