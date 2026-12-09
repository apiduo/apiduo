package advancedcustomasync

// 内置上游驱动的执行体：提交前准备、轮询、结果映射。
//
// 单独成文件而不是留在 adaptor.go：后者是上游文件，每一行都要进合并预算。
// 这里全是新增行为，搬到新文件后 adaptor.go 只剩三处 3–5 行的分支。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/cloud/cos"
	"github.com/QuantumNous/new-api/pkg/urlguard"
	"github.com/QuantumNous/new-api/relay/channel/asyncdriver"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// builtinPassThrough 是一次不调上游的交付：URL 指向刚转存的对象。
type builtinPassThrough struct {
	URL    string
	Reason string
	// InputEdge 是交付出去那张图的长边：直出没有目标尺寸，计费按它折算像素。
	InputEdge int
	// Width / Height 是交付出去那张图的实际尺寸，计费按 w*h 算，不再按长边平方估。
	Width  int
	Height int
}

// marker 是给下游看的一行记录，说明这次没有上游任务。
func (p *builtinPassThrough) marker() []byte {
	reason := p.Reason
	if reason == "" {
		reason = "pass_through"
	}
	return []byte(`{"pass_through":true,"reason":"` + reason + `"}`)
}

// prepareBuiltin 把客户端请求交给内置驱动，产出要发往上游的请求。
//
// 下载与上传都在这里发生，所以顺序被 Prepare 固定为"先算倍数、再下载、
// 最后上传"：一个注定 400 的 size 不会在桶里留下任何对象。
func (a *Adaptor) prepareBuiltin(c *gin.Context, body []byte, info *relaycommon.RelayInfo) *taskdto.TaskError {
	upstream := strings.TrimSpace(a.config.Upstream)
	creds, ok := asyncdriver.SplitCredentials(apiKey(info))
	if !ok {
		return taskError(
			fmt.Errorf("upstream %q needs a channel key of the form secretId|secretKey", upstream),
			"advanced_async_invalid", http.StatusBadRequest)
	}
	prepared, err := asyncdriver.PrepareOne(upstream, a.config.UpstreamConfig)
	if err != nil {
		return taskError(err, "advanced_async_invalid", http.StatusBadRequest)
	}
	store := cos.Client{Credentials: cos.Credentials{SecretID: creds.SecretID, SecretKey: creds.SecretKey}}
	ctx := context.Background()
	if c != nil && c.Request != nil {
		// 提交前用请求 ctx：此刻还没有产生上游任务，客户端断开就该停下。
		// 提交之后不能再用它（任务已在跑并计费），那一层在驱动外的轮询里。
		ctx = c.Request.Context()
	}
	request, pass, err := asyncdriver.PrepareWith(ctx, asyncdriver.PrepareInput{
		Payload:     body,
		Config:      asyncdriver.Config{Upstream: upstream, UpstreamConfig: a.config.UpstreamConfig},
		Credentials: creds,
		Put: func(ctx context.Context, bucket, region, key string, payload []byte, contentType string) error {
			return store.Put(ctx, bucket, region, key, payload, contentType)
		},
	}, prepared)
	if err != nil {
		return taskError(err, builtinErrorCode(err), builtinErrorStatus(err))
	}
	if pass != nil {
		// 输入已经落桶，这里只把链接签长（上游那种 1 小时链接不能交给客户）。
		url := store.PresignedURL(cos.Authority(pass.Bucket, pass.Region), cos.Request{
			Method: "GET",
			Path:   pass.ObjectKey,
			TTL:    24 * time.Hour,
			Now:    time.Now(),
		})
		if url == "" {
			return taskError(errors.New("could not sign the pass-through object"), "upstream_prepare_failed", http.StatusBadGateway)
		}
		a.builtinPassThrough = &builtinPassThrough{
			URL:       url,
			Reason:    pass.Reason,
			InputEdge: pass.InputEdge,
			Width:     pass.Width,
			Height:    pass.Height,
		}
		return nil
	}
	a.builtin = request
	a.builtinDriver = prepared.Driver
	a.builtinImage = request.Image
	return nil
}

func builtinErrorStatus(err error) int {
	switch {
	case errors.Is(err, asyncdriver.ErrSourceTooLarge),
		errors.Is(err, asyncdriver.ErrSizeRequired),
		errors.Is(err, asyncdriver.ErrSourceUnreachable):
		return http.StatusBadRequest
	default:
		return http.StatusBadGateway
	}
}

func builtinErrorCode(err error) string {
	switch {
	case errors.Is(err, asyncdriver.ErrSizeRequired):
		return "size_required"
	case errors.Is(err, asyncdriver.ErrSourceTooLarge):
		return "source_too_large"
	case errors.Is(err, asyncdriver.ErrSourceUnreachable):
		return "source_unreachable"
	case errors.Is(err, asyncdriver.ErrNoUpstream):
		return "advanced_async_invalid"
	default:
		return "upstream_prepare_failed"
	}
}

// fetchBuiltinTask 用驱动构造的查询请求去轮询。
// APIDUO:sync-bridge-budget:BEGIN
// ctx 由调用方决定：后台轮询传 Background（任务已提交并计费，不能因为一次
// 查询被取消就放弃），同步桥传自己的等待预算，让慢查询跟着截止时间结束。
func (a *Adaptor) fetchBuiltinTask(ctx context.Context, config *kitdto.AdvancedAsyncConfig, key, taskID, proxy string) (*http.Response, error) {
	// APIDUO:sync-bridge-budget:END
	prepared, err := asyncdriver.PrepareOne(config.Upstream, config.UpstreamConfig)
	if err != nil {
		return nil, err
	}
	creds, ok := asyncdriver.SplitCredentials(key)
	if !ok {
		return nil, fmt.Errorf("upstream %q needs a channel key of the form secretId|secretKey", config.Upstream)
	}
	request, err := prepared.Driver.Query(ctx, taskID, creds)
	if err != nil {
		return nil, err
	}
	httpRequest, err := http.NewRequestWithContext(ctx, request.Method, request.URL, bytes.NewReader(request.Body))
	if err != nil {
		return nil, err
	}
	for name, value := range request.Headers {
		httpRequest.Header.Set(name, value)
	}
	a.pollKey = key
	client, err := service.GetHttpClientWithProxySettings(proxy, kitdto.ChannelSettings{})
	if err != nil {
		return nil, err
	}
	return client.Do(httpRequest)
}

// parseBuiltinTaskResult 把驱动归一后的结果映射到任务状态机。
func (a *Adaptor) parseBuiltinTaskResult(config *kitdto.AdvancedAsyncConfig, respBody []byte) (*relaycommon.TaskInfo, error) {
	prepared, err := asyncdriver.PrepareOne(config.Upstream, config.UpstreamConfig)
	if err != nil {
		return nil, err
	}
	result, err := prepared.Driver.ParseResult(respBody)
	if err != nil {
		return nil, err
	}
	info := &relaycommon.TaskInfo{Status: result.Status, Reason: result.Reason}
	if result.Status != "SUCCESS" {
		return info, nil
	}
	creds, _ := asyncdriver.SplitCredentials(a.pollKey)
	link, err := prepared.Driver.DeliverableURL(context.Background(), result, creds)
	if err != nil || strings.TrimSpace(link) == "" {
		// 有产物却换不出链接，是网关这一侧的问题：判失败让退款流程走完，
		// 而不是把空 URL 交给客户端。
		return &relaycommon.TaskInfo{Status: "FAILURE", Reason: "upstream finished but no deliverable could be resolved"}, nil
	}
	validated, err := urlguard.ValidateTaskResultURL(link)
	if err != nil {
		return &relaycommon.TaskInfo{Status: "FAILURE", Reason: "upstream returned an unusable result url"}, nil
	}
	info.Url = validated
	return info, nil
}
