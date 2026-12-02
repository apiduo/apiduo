package relay

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/cloud/cos"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustom"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
)

// imageStepPollInterval 是编排轮询任务渠道的间隔。与同步桥的默认值一致：
// 同一个上游，客户端看到的节奏不该因为走了编排而变。
const imageStepPollInterval = 2 * time.Second

// runTaskChannelImageStep 让任务渠道（8001 内置上游）作为编排的一步。
//
// 它复用 asyncdriver 的提交、轮询与结果解析，但**不建任务行、不预扣、不结算**：
// 编排的定价已经包含这一步（docs/apiduo/image-enhance-pipeline.md §6.1）。
// 走 controller 的同步桥会二次计费，还会在客户的任务列表里多出一条他没提交的
// 任务，所以这里直接驱动协议层。
func runTaskChannelImageStep(
	ctx context.Context,
	channel *model.Channel,
	key string,
	call advancedcustom.ImageStepCall,
) (string, error) {
	config := channel.GetOtherSettings().AdvancedAsync
	if config == nil || strings.TrimSpace(config.Upstream) == "" {
		return "", fmt.Errorf(
			"image enhance step %q: channel #%d is a task channel without a built-in upstream driver",
			call.Model, channel.Id,
		)
	}
	creds, ok := asyncdriver.SplitCredentials(key)
	if !ok {
		return "", fmt.Errorf(
			"image enhance step %q: channel #%d needs a key of the form secretId|secretKey",
			call.Model, channel.Id,
		)
	}
	prepared, err := asyncdriver.PrepareOne(config.Upstream, config.UpstreamConfig)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", call.Model, err)
	}

	// 任务渠道的报文只有输入图与目标尺寸：提示词是同步生成模型的参数，
	// 超分这类工具型上游不读它（dto.ImageEnhanceStep 的 Prompt 也默认 none）。
	payload, err := common.Marshal(struct {
		Image []string `json:"image"`
		Size  string   `json:"size,omitempty"`
	}{[]string{call.Reference}, call.Size})
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", call.Model, err)
	}
	store := cos.Client{
		Credentials: cos.Credentials{SecretID: creds.SecretID, SecretKey: creds.SecretKey},
		HTTP:        imageStepUploadClient(),
	}
	submit, pass, err := asyncdriver.PrepareWith(ctx, asyncdriver.PrepareInput{
		Payload:              payload,
		Config:               asyncdriver.Config{Upstream: config.Upstream, UpstreamConfig: config.UpstreamConfig},
		Credentials:          creds,
		SkipPassThroughStage: true,
		Fetch: func(ctx context.Context, reference string) ([]byte, error) {
			raw, _, err := service.FetchArtifactBytesWith(ctx, reference, asyncdriver.SSRFProtectedFetcher)
			return raw, err
		},
		Put: func(ctx context.Context, bucket, region, objectKey string, body []byte, contentType string) error {
			err := store.Put(ctx, bucket, region, objectKey, body, contentType)
			if err == nil {
				return nil
			}
			// 池里那条连接可能已经被对端关掉（编排在基座生图的几十秒里没有
			// 任何 COS 请求）。PUT 同 key 同内容是幂等的，换一条连接再试一次。
			if errors.Is(err, net.ErrClosed) || errors.Is(err, syscall.ECONNRESET) {
				return store.Put(ctx, bucket, region, objectKey, body, contentType)
			}
			return err
		},
	}, prepared)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", call.Model, err)
	}
	var facts asyncdriver.ImageFacts
	if pass != nil {
		facts = asyncdriver.ImageFacts{Width: pass.Width, Height: pass.Height, TargetEdge: pass.TargetEdge}
	} else if submit != nil && submit.Image != nil {
		facts = *submit.Image
	}
	if deviation := facts.RatioDeviation(call.Size); deviation > 0.05 {
		// 只告警：percent 沿用实际输入比例，不为修比例裁剪、拉伸或重新生成。
		logger.LogWarn(ctx, common.LogText(
			"image enhance ratio_mismatch model=%s input=%dx%d target=%q deviation=%.4f",
			call.Model, facts.Width, facts.Height, call.Size, deviation,
		))
	}
	if pass != nil {
		// 编排内直出：不上传 MPS 桶、原样沿用输入引用。最终的载体归一
		// （落自家存储或转 b64）由外层入口在整条链结束后统一做一次，
		// 避免把同一张 4K/8K 图在对象存储之间来回搬运两遍。
		logger.LogInfo(ctx, common.LogText(
			"image enhance step model=%s pass-through input=%dpx target=%dpx reason=%s",
			call.Model, pass.InputEdge, pass.TargetEdge, pass.Reason,
		))
		return call.Reference, nil
	}
	// 真超分的输入已进任务桶，不会作为最终交付物；等待任务时不继续持有它。
	service.ClearArtifactFetchScope(ctx)

	client, err := service.GetHttpClientWithProxySettings(channel.GetSetting().Proxy, dto.ChannelSettings{})
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", call.Model, err)
	}
	raw, err := imageStepDriverRequest(ctx, client, submit)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", call.Model, err)
	}
	taskID, err := prepared.Driver.ParseSubmit(raw)
	if err != nil {
		return "", fmt.Errorf("image enhance step %q: %w", call.Model, err)
	}
	target := 0
	if submit.Image != nil {
		target = submit.Image.TargetEdge
	}
	logger.LogInfo(ctx, common.LogText(
		"image enhance step model=%s submitted task=%s channel=#%d target=%dpx",
		call.Model, taskID, channel.Id, target,
	))
	return imageStepWaitForTask(ctx, client, prepared.Driver, creds, call.Model, taskID)
}

// imageStepUploadClient 给编排的上传用：每次新建连接。
//
// 默认的共享池会在编排这里撞上 "use of closed network connection"：基座生图
// 的几十秒里没有任何 COS 请求，池里那条连接早被对端关掉，第一次上传正好
// 复用到它。每步最多传一张图，省下的 TLS 握手远不值得一次失败的代价。
func imageStepUploadClient() *http.Client {
	return &http.Client{
		Timeout: 90 * time.Second,
		Transport: &http.Transport{
			DisableKeepAlives: true,
		},
	}
}

// imageStepDriverRequest 发一个驱动构造的请求。与 adaptor 的差别只有载体：
// 这里没有 gin 上下文，也不需要把响应写回客户端。
func imageStepDriverRequest(ctx context.Context, client *http.Client, request *asyncdriver.Request) ([]byte, error) {
	httpRequest, err := http.NewRequestWithContext(ctx, request.Method, request.URL, bytes.NewReader(request.Body))
	if err != nil {
		return nil, err
	}
	for name, value := range request.Headers {
		httpRequest.Header.Set(name, value)
	}
	resp, err := client.Do(httpRequest)
	if err != nil {
		return nil, err
	}
	defer func() {
		if resp.Body != nil {
			_ = resp.Body.Close()
		}
	}()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, imageStepMaxResponseBytes+1))
	if err != nil {
		return nil, err
	}
	if len(raw) > imageStepMaxResponseBytes {
		return nil, errors.New("upstream response is too large")
	}
	if resp.StatusCode/100 != 2 {
		return nil, fmt.Errorf("upstream returned %d: %s", resp.StatusCode, imageStepErrorPreview(raw))
	}
	return raw, nil
}

// imageStepWaitForTask 轮询到终态并交付链接。预算来自编排链的 ctx：
// 超时是这条链自己的事，轮询不该另有一套时钟。
func imageStepWaitForTask(
	ctx context.Context,
	client *http.Client,
	driver asyncdriver.Driver,
	creds asyncdriver.Credentials,
	modelName string,
	taskID string,
) (string, error) {
	timer := time.NewTimer(imageStepPollInterval)
	defer timer.Stop()
	started := time.Now()
	for {
		select {
		case <-ctx.Done():
			return "", fmt.Errorf(
				"image enhance step %q: waiting for task %s: %w", modelName, taskID, ctx.Err(),
			)
		case <-timer.C:
		}
		query, err := driver.Query(ctx, taskID, creds)
		if err != nil {
			return "", fmt.Errorf("image enhance step %q: %w", modelName, err)
		}
		raw, err := imageStepDriverRequest(ctx, client, query)
		if err != nil {
			// 单次查询失败不等于任务失败：上游会短暂 5xx 或限流。
			// 继续下一轮，交给 ctx 的预算收尾。
			timer.Reset(imageStepPollInterval)
			continue
		}
		result, err := driver.ParseResult(raw)
		if err != nil {
			timer.Reset(imageStepPollInterval)
			continue
		}
		switch result.Status {
		case "SUCCESS":
			link, err := driver.DeliverableURL(ctx, result, creds)
			if err != nil || strings.TrimSpace(link) == "" {
				return "", fmt.Errorf(
					"image enhance step %q: upstream finished but no deliverable could be resolved",
					modelName,
				)
			}
			logger.LogInfo(ctx, common.LogText(
				"image enhance step model=%s task=%s done in %dms",
				modelName, taskID, time.Since(started).Milliseconds(),
			))
			return link, nil
		case "FAILURE":
			reason := strings.TrimSpace(result.Reason)
			if reason == "" {
				reason = "upstream reported failure"
			}
			return "", fmt.Errorf("image enhance step %q: task %s failed: %s", modelName, taskID, reason)
		}
		timer.Reset(imageStepPollInterval)
	}
}
