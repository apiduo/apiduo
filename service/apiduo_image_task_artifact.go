package service

import (
	"context"
	"net/http"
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
// 预算要覆盖一次跨境下载。实测 MPS 的 COS 预签名（576 KB）在 ai-prod 上下载
// 需要 13 秒，10 秒预算会让每一次 2K 超分都停在「保留原链」。转存运行在独立
// 协程里（槽位 4，满了直接放弃），所以这个值不再拖住轮询或同步桥的响应。
// 8K 大图可能仍然超出，此时保留 24 小时预签名链接，不影响任务成功。
const apiduoImageTaskArtifactTimeout = 45 * time.Second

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
	// 槽位也覆盖渠道配置查询，让存储阻塞时的新任务直接放弃转存。
	if ArtifactStorageCovers(task.ChannelId, original) {
		return
	}
	// 目标声明的单对象上限比固定下载上限更小时，按更小的值限读：超限的字节
	// 存不进去，下载它们只是白花带宽。
	ceiling := int64(artifactRewriteMaxObject)
	if chain := ResolveArtifactStorageChainForChannelID(task.ChannelId); chain != nil {
		for _, target := range chain.Targets {
			if target != nil && target.MaxObjectBytes > 0 && target.MaxObjectBytes < ceiling {
				ceiling = target.MaxObjectBytes
			}
		}
	}
	// 一次请求定结果：失败就保留原链。不在这里回退到 FetchArtifactBytes ——
	// 那会绕过上面按目标声明的 ceiling 再读一次，同一 URL 也白请求第二遍。
	response, err := artifactFetchResponse(bounded, source)
	if err != nil || bounded.Err() != nil {
		return
	}
	if response.ContentLength > ceiling {
		response.Body.Close()
		logger.LogWarn(ctx, common.LogText(
			"task %s kept its upstream image url because the artifact exceeds the configured size limit", task.TaskID,
		))
		return
	}
	response.Body = http.MaxBytesReader(nil, response.Body, ceiling)
	data, contentType, readErr := readArtifactResponse(response, ceiling)
	if readErr != nil || len(data) == 0 || bounded.Err() != nil || !isImageTaskArtifact(data, contentType) {
		return
	}
	persistDownloadedImageTaskArtifact(bounded, task, original, data, contentType)
}

// persistDownloadedImageTaskArtifact 把已下载的图片写入存储并条件回写交付地址。
func persistDownloadedImageTaskArtifact(ctx context.Context, task *model.Task, original string, data []byte, contentType string) {
	key, storedType := ResponseArtifactObjectKey(data, contentType, ArtifactKindImage)
	stored, err := PersistArtifactBytes(ctx, task.ChannelId, key, storedType, data)
	if err != nil || stored == nil || stored.URL == "" || ctx.Err() != nil {
		return
	}
	if stored.Expiring {
		logger.LogWarn(ctx, common.LogText("task %s kept its upstream image url because the storage link expires", task.TaskID))
		return
	}
	target, err := urlguard.ValidateTaskResultURL(stored.URL)
	if err != nil || target == original {
		return
	}
	// 条件更新而不是整行覆盖：同一任务可能被同步桥、后台 poller 或本地 worker
	// 同时推进，旧快照写回会把别的字段一起回滚。只替换同一个旧地址下的 URL。
	won, err := model.CompareAndSwapImageTaskResultURL(ctx, task.ID, task.ChannelId, original, target)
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

// APIDUO:sync-bridge-artifact:BEGIN
// syncBridgeArtifactKey marks a poll whose caller renders the response from the
// task right after it returns. Such a caller accepts waiting for the transfer:
// the first success response then carries the stored address instead of an
// upstream link that expires.
//
// 后台轮询不带这个标记，继续异步转存 —— 整批任务不该被一张跨境大图拖住。
type syncBridgeArtifactKey struct{}

// WithSyncBridgeArtifactWait asks the poller to finish the image transfer before
// it returns. Only the synchronous bridge uses it.
func WithSyncBridgeArtifactWait(ctx context.Context) context.Context {
	return context.WithValue(ctx, syncBridgeArtifactKey{}, true)
}

func syncBridgeArtifactWait(ctx context.Context) bool {
	wait, _ := ctx.Value(syncBridgeArtifactKey{}).(bool)
	return wait
}

// APIDUO:sync-bridge-artifact:END
