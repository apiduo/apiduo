package service

import (
	"context"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/urlguard"
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
)

// APIDUO:task-image-artifact:BEGIN
//
// 异步任务的产物转存。
//
// 同步链路的转存挂在三个 handler 的响应体上（RewriteResponseArtifactsInPlace），
// 任务链路没有响应对象可改写：结果在落库时已经被降维成 PrivateData.ResultURL
// 一个字符串。这里在任务确认成功、完成结算之后补上同一件事——下载上游产物、
// 写入本渠道的对象存储、用存储地址替换交付 URL。
//
// 三条硬约束，与同步链路一致：
//   - 转存是副作用。下载、上传、签名、回写任何一步失败都保留上游原链，任务
//     已经是 SUCCESS，原链接在它自己的有效期内仍然可用。
//   - 渠道没有 opt-in（artifact_storage 未开启）时零开销：不解析、不发请求。
//   - 只处理图片生成。视频产物可能是几百 MB，回源一次的成本与收益不成比例。
//
// 预算刻意偏短：转存发生在一个已经完成的任务上，它不该拖住轮询或同步桥的
// 响应。超时即放弃，交付原链。
const apiduoImageTaskArtifactTimeout = 10 * time.Second

// apiduoImageTaskArtifactSlots 限制同一进程同时在途的转存数量。槽满直接
// 放弃而不是排队：排队会让一次轮询等待一串与它无关的下载。
var apiduoImageTaskArtifactSlots = make(chan struct{}, 4)

// PersistImageTaskResultURL 在任务成功落库后尝试把产物转存到渠道配置的
// 对象存储，并把交付 URL 换成存储地址。
//
// 调用方必须在终态 CAS 与结算完成之后调用；它只修改 private_data.result_url
// 一个字段，且只在库里仍是同一个上游地址时生效。
func PersistImageTaskResultURL(ctx context.Context, task *model.Task) {
	if ctx == nil || task == nil || task.ID <= 0 {
		return
	}
	if task.Status != model.TaskStatusSuccess || task.PrivateData.ResultDiscarded {
		return
	}
	if constant.NormalizeTaskAction(task.Action) != constant.TaskActionImageGeneration {
		return
	}
	if ctx.Err() != nil {
		return
	}
	original := task.PrivateData.ResultURL
	// 空地址和网关代理回退都不是上游产物：前者没有东西可转存，后者本来就是
	// 本网关的长期地址，再套一层存储只会绕远路。
	if original == "" || original == taskcommon.BuildProxyURL(task.TaskID) {
		return
	}
	// 已在本存储（公开前缀或预签名都认得）时跳过：不必自己下载自己。
	if ArtifactStorageCovers(task.ChannelId, original) {
		return
	}
	source, err := urlguard.ValidateTaskResultURL(original)
	if err != nil {
		return
	}

	select {
	case apiduoImageTaskArtifactSlots <- struct{}{}:
		defer func() { <-apiduoImageTaskArtifactSlots }()
	default:
		return
	}

	// 一次已开始的任务转存不应该因为一次 panic 带走轮询协程。
	defer func() {
		if recovered := recover(); recovered != nil {
			logger.LogWarn(ctx, common.LogText(
				"task %s image artifact storage panicked", task.TaskID,
			))
		}
	}()

	bounded, cancel := context.WithTimeout(ctx, apiduoImageTaskArtifactTimeout)
	defer cancel()
	data, contentType, err := FetchArtifactBytes(bounded, source)
	if err != nil || len(data) == 0 || bounded.Err() != nil {
		return
	}
	key, storedType := ResponseArtifactObjectKey(data, contentType, ArtifactKindImage)
	stored, err := PersistArtifactBytes(bounded, task.ChannelId, key, storedType, data)
	if err != nil || stored == nil || stored.URL == "" || bounded.Err() != nil {
		return
	}
	target, err := urlguard.ValidateTaskResultURL(stored.URL)
	if err != nil || target == original {
		return
	}
	// 条件更新而不是整行覆盖：同一任务可能被同步桥、后台 poller 或本地 worker
	// 同时推进，旧快照写回会把别的字段一起回滚。只替换同一个旧地址下的 URL。
	won, err := model.CompareAndSwapImageTaskResultURL(bounded, task.ID, task.ChannelId, original, target)
	if err != nil {
		logger.LogWarn(ctx, common.LogText(
			"task %s could not save its stored image url", task.TaskID,
		))
		return
	}
	if won {
		task.PrivateData.ResultURL = target
	}
}

// APIDUO:task-image-artifact:END
