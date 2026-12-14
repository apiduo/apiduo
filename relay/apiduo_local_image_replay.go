package relay

// APIDUO:local-image-replay BEGIN
//
// 本地异步任务的重放必须走渠道自己的 adaptor。
//
// 图片协议渠道（image_protocol.upstream = gemini / ark / vertex）只有经过
// prepareImageProtocol 才会被翻译成上游真正提供的那条路径；直接 POST 原始
// OpenAI Images body 到 base_url + primary_endpoint，打到的是上游从未提供
// 的地址（实测 zenmux：302 -> /500 "missing csrf token"）。
//
// 这里复用同步图片链路的 ConvertImageRequest / DoRequest / DoResponse，把
// 结果写进一个捕获 writer，再从标准 Images 响应里取 URL —— 与客户端从同步
// 入口拿到的形状完全一致，包括 b64 -> 存储地址的对齐。

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	"github.com/QuantumNous/new-api/pkg/urlguard"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relaykit/dto"
)

// apiduoLocalImageRetryAfter parses the upstream's Retry-After hint.
//
// Only the delta-seconds form is honoured: a rate-limited image request is
// answered in seconds, and an HTTP-date would need a clock this worker does
// not share with the vendor.
func apiduoLocalImageRetryAfter(value string) time.Duration {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0
	}
	var seconds int
	if _, err := fmt.Sscanf(value, "%d", &seconds); err != nil || seconds <= 0 {
		return 0
	}
	if seconds > 600 {
		seconds = 600
	}
	return time.Duration(seconds) * time.Second
}

// apiduoLocalImageReplayWriter captures the synchronous presenter's output.
//
// The image handlers answer through the gin context, so a replay needs a
// response writer that keeps what was written instead of sending it. Header and
// status are recorded for the same reason: a channel that answers with a
// non-200 body must be able to say which status it was.
type apiduoLocalImageReplayWriter struct {
	header http.Header
	body   bytes.Buffer
	status int
}

func (w *apiduoLocalImageReplayWriter) Header() http.Header {
	if w.header == nil {
		w.header = http.Header{}
	}
	return w.header
}

func (w *apiduoLocalImageReplayWriter) Write(p []byte) (int, error) {
	if w.status == 0 {
		w.status = http.StatusOK
	}
	return w.body.Write(p)
}

func (w *apiduoLocalImageReplayWriter) WriteHeader(status int) {
	if w.status == 0 {
		w.status = status
	}
}

// Flush exists because gin's Flush asserts http.Flusher on the underlying
// writer and panics when it is absent. Nothing is streamed here: the body is
// buffered so it can be read back as one Images response.
func (w *apiduoLocalImageReplayWriter) Flush() {}

// imageURL reads the single link the task contract can deliver.
//
// A base64 body stays a configuration error, exactly as the direct replay
// treated it: the task row and every poll response would otherwise carry the
// bytes. Channels whose synchronous presenter already stores b64 answer with a
// URL here, because the presenter, not this reader, owns that conversion.
func (w *apiduoLocalImageReplayWriter) imageURL() (string, error) {
	var decoded struct {
		Data []struct {
			URL string `json:"url"`
			B64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := common.Unmarshal(w.body.Bytes(), &decoded); err != nil {
		return "", errors.New("upstream returned an unreadable image response")
	}
	hasInline := false
	for _, item := range decoded.Data {
		if url := strings.TrimSpace(item.URL); url != "" {
			// 与改动前的解析同一个校验：http(s)、绝对地址、不带凭据。
			// 少了它，上游回什么样的字符串都会原样写进任务结果并交给客户端。
			return urlguard.ValidateTaskResultURL(url)
		}
		hasInline = hasInline || strings.TrimSpace(item.B64) != ""
	}
	if hasInline {
		return "", errors.New("upstream returned inline base64; this channel needs a URL response")
	}
	return "", errors.New("upstream reported success without an image url")
}

// newAPIDUOLocalImageReplayContext builds the minimal gin context a replay
// needs.
//
// It mirrors the internal image-step context but keeps the caller's writer: the
// presenter writes the Images response there, and that response is the only
// place the product URL exists.
func newAPIDUOLocalImageReplayContext(
	ctx context.Context,
	writer http.ResponseWriter,
	channel *model.Channel,
	key string,
	keyIndex int,
	modelName string,
	body []byte,
) *gin.Context {
	c, _ := gin.CreateTestContext(writer)
	request := &http.Request{
		Method:        http.MethodPost,
		URL:           &url.URL{Path: "/v1/images/generations"},
		Header:        http.Header{"Content-Type": []string{"application/json"}},
		Body:          io.NopCloser(bytes.NewReader(body)),
		ContentLength: int64(len(body)),
	}
	c.Request = request.WithContext(ctx)

	common.SetContextKey(c, constant.ContextKeyChannelId, channel.Id)
	common.SetContextKey(c, constant.ContextKeyChannelType, channel.Type)
	common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, channel.GetBaseURL())
	common.SetContextKey(c, constant.ContextKeyChannelKey, key)
	common.SetContextKey(c, constant.ContextKeyChannelIsMultiKey, channel.ChannelInfo.IsMultiKey)
	common.SetContextKey(c, constant.ContextKeyChannelMultiKeyIndex, keyIndex)
	common.SetContextKey(c, constant.ContextKeyChannelSetting, channel.GetSetting())
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, channel.GetOtherSettings())
	common.SetContextKey(c, constant.ContextKeyChannelModelMapping, channel.GetModelMapping())
	common.SetContextKey(c, constant.ContextKeyChannelParamOverride, channel.GetParamOverride())
	common.SetContextKey(c, constant.ContextKeyChannelHeaderOverride, channel.GetHeaderOverride())
	common.SetContextKey(c, constant.ContextKeyOriginalModel, modelName)
	return c
}

// ReplayLocalImageForTask executes one synchronous image request through the
// channel's own adaptor and returns the product URL.
//
// The status code and the Retry-After hint are returned alongside the error so
// the caller keeps its existing rate-limit behaviour (move the task to another
// channel, otherwise wait). Every other failure is terminal for the attempt.
func ReplayLocalImageForTask(
	ctx context.Context,
	channel *model.Channel,
	key string,
	keyIndex int,
	modelName string,
	body []byte,
) (string, int, time.Duration, error) {
	if channel == nil {
		return "", 0, 0, errors.New("the channel is missing")
	}
	var request dto.ImageRequest
	if err := common.Unmarshal(body, &request); err != nil {
		return "", 0, 0, fmt.Errorf("the stored request is not an image request: %w", err)
	}

	writer := &apiduoLocalImageReplayWriter{}
	c := newAPIDUOLocalImageReplayContext(ctx, writer, channel, key, keyIndex, modelName, body)

	info := &relaycommon.RelayInfo{
		OriginModelName: modelName,
		RelayMode:       relayconstant.RelayModeImagesGenerations,
		// 同步入口的 adaptor 用这个字段决定打哪条路径；不设的话普通渠道会
		// 退化成 base_url 根路径（实测 path="/"）。
		RequestURLPath: endpoint.AsyncImageSyncPath,
		Request:        &request,
	}
	// InitChannelMeta rebuilds ChannelMeta from the keys set above: the replay
	// must use the channel that accepted the task, not whatever the process
	// last relayed.
	info.InitChannelMeta(c)
	adaptor := GetAdaptor(info.ApiType)
	if adaptor == nil {
		return "", 0, 0, fmt.Errorf("channel type %d has no synchronous image adaptor", channel.Type)
	}
	adaptor.Init(info)

	converted, err := adaptor.ConvertImageRequest(c, info, request)
	if err != nil {
		return "", 0, 0, fmt.Errorf("the channel cannot build the image request: %w", err)
	}
	requestBody, err := imageStepBody(converted)
	if err != nil {
		return "", 0, 0, fmt.Errorf("the channel cannot encode the image request: %w", err)
	}

	resp, err := adaptor.DoRequest(c, info, requestBody)
	if err != nil {
		return "", 0, 0, err
	}
	httpResp, ok := resp.(*http.Response)
	if !ok || httpResp == nil {
		return "", 0, 0, fmt.Errorf("unexpected upstream response type %T", resp)
	}
	if httpResp.Body != nil {
		defer func() { _ = httpResp.Body.Close() }()
	}

	if httpResp.StatusCode/100 != 2 {
		raw, _ := io.ReadAll(io.LimitReader(httpResp.Body, imageStepMaxResponseBytes))
		return "", httpResp.StatusCode, apiduoLocalImageRetryAfter(httpResp.Header.Get("Retry-After")),
			fmt.Errorf("upstream returned %d: %s", httpResp.StatusCode, imageStepErrorPreview(raw))
	}
	if _, apiErr := adaptor.DoResponse(c, httpResp, info); apiErr != nil {
		return "", httpResp.StatusCode, 0, errors.New(apiErr.Error())
	}
	url, err := writer.imageURL()
	if err != nil {
		return "", httpResp.StatusCode, 0, err
	}
	return url, httpResp.StatusCode, 0, nil
}

// APIDUO:local-image-replay END
