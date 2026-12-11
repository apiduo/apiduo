package controller

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	channelconstraints "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
)

// ApiduoSyncBridgeServe answers the synchronous Images entry from the task API
// when the selected channel enabled the sync bridge, and reports whether it
// did.
//
// The bridge exists for clients that only speak the synchronous contract: they
// call POST /v1/images/generations and expect {data:[{url}]}, so the gateway
// submits the work, waits for the task it created, and renders the result. The
// task row, the billing and the async entry all stay as they are — only the
// party that waits changes.
//
// A channel without the bridge keeps today's behaviour: it never reaches the
// synchronous entry, so the request falls through to the ordinary relay and
// gets "no available channel".
func ApiduoSyncBridgeServe(c *gin.Context) bool {
	release, claimed, rejected := apiduoSyncBridgeClaim(c)
	if rejected {
		return true
	}
	if !claimed {
		return false
	}
	defer release()
	RelayTask(c)
	return true
}

// apiduoSyncBridgeWaitSlots bounds how many requests one channel may keep
// waiting at the same time. A slot is held from the claim until the response is
// written.
//
// Without a bound a slow upstream turns a burst of image requests into a burst
// of goroutines plus one upstream query each — the failure mode is an exhausted
// process, not a slow response. Rejecting before submission is deliberate: a
// 429 after the task exists would charge for work the client never received.
const apiduoSyncBridgeWaitSlots = 32

var apiduoSyncBridgeSlots = struct {
	sync.Mutex
	byChannel map[int]chan struct{}
}{byChannel: make(map[int]chan struct{})}

func apiduoSyncBridgeAcquire(channelID int) (release func(), ok bool) {
	apiduoSyncBridgeSlots.Lock()
	slots, exists := apiduoSyncBridgeSlots.byChannel[channelID]
	if !exists {
		slots = make(chan struct{}, apiduoSyncBridgeWaitSlots)
		apiduoSyncBridgeSlots.byChannel[channelID] = slots
	}
	apiduoSyncBridgeSlots.Unlock()
	select {
	case slots <- struct{}{}:
		return func() { <-slots }, true
	default:
		return nil, false
	}
}

// apiduoSyncBridgeClaim reports whether this request must be served by the task
// pipeline as a sync bridge.
//
// It runs after distribution, so the winning channel is already known: the
// decision cannot be made earlier, because the same model may also be served by
// a synchronous channel and that path must not be diverted.
func apiduoSyncBridgeClaim(c *gin.Context) (release func(), claimed bool, rejected bool) {
	config := apiduoSyncBridgeConfig(c)
	if config == nil || c.Request == nil || c.Request.URL == nil {
		return nil, false, false
	}
	if !config.SyncBridgeServes(c.Request.URL.Path) {
		return nil, false, false
	}
	// A bridge retry must stay on channels that have a task adaptor. A
	// synchronous channel selected on the retry has none, and the image body
	// would be handed to whatever plugin claims that channel type.
	service.GetChannelConstraints(c).AddFilter(channelconstraints.ChannelFilter{
		Kind:         channelconstraints.FilterChannelTypes,
		ChannelTypes: []int{constant.ChannelTypeAdvancedAsync},
	})
	channelID := common.GetContextKeyInt(c, constant.ContextKeyChannelId)
	release, ok := apiduoSyncBridgeAcquire(channelID)
	if !ok {
		c.Header("Retry-After", "5")
		c.JSON(http.StatusTooManyRequests, gin.H{"error": gin.H{
			"message": "too many requests are waiting for their result on this channel",
			"type":    "new_api_error",
			"code":    "sync_bridge_busy",
		}})
		return nil, false, true
	}
	common.SetContextKey(c, constant.ApiduoSyncBridgeKey, true)
	return release, true, false
}

// apiduoSyncBridgeConfig reads the advanced-async block of the winning channel.
// A request served by any other channel type has no bridge, which is what keeps
// the synchronous entry untouched for everything else.
func apiduoSyncBridgeConfig(c *gin.Context) *relaydto.AdvancedAsyncConfig {
	if common.GetContextKeyInt(c, constant.ContextKeyChannelType) != constant.ChannelTypeAdvancedAsync {
		return nil
	}
	settings, ok := common.GetContextKeyType[relaydto.ChannelOtherSettings](c, constant.ContextKeyChannelOtherSetting)
	if !ok {
		return nil
	}
	return settings.AdvancedAsync
}

// apiduoSyncBridgePresent answers a claimed request from the task it created.
func apiduoSyncBridgePresent(c *gin.Context, outcome *taskSubmissionOutcome) {
	config := apiduoSyncBridgeConfig(c)
	// The channel can lose its bridge between the claim and this point (a
	// concurrent save). The work is already accepted and paid for, so answer
	// with the task instead of blocking on a configuration that is gone.
	if config == nil || config.SyncBridgeWait() <= 0 {
		apiduoSyncBridgeRender(c, outcome.Task)
		return
	}
	apiduoSyncBridgeRender(c, apiduoSyncBridgeWait(c, outcome.Task, config))
}

// apiduoSyncBridgeWait polls the task until it is terminal or the budget runs
// out. Every poll goes through service.PollTaskOnce, so the bridge cannot
// invent a state transition the background poller does not know about.
func apiduoSyncBridgeWait(c *gin.Context, task *model.Task, config *relaydto.AdvancedAsyncConfig) *model.Task {
	ctx := c.Request.Context()
	deadline := time.Now().Add(config.SyncBridgeWait())
	interval := config.SyncBridgePollInterval()
	started := time.Now()
	polls := 0
	latest := task
	// APIDUO:sync-bridge-budget:BEGIN
	for latest.Status != model.TaskStatusSuccess && latest.Status != model.TaskStatusFailure {
		if polls > 0 {
			timer := time.NewTimer(min(interval, time.Until(deadline)))
			select {
			case <-ctx.Done():
				timer.Stop()
				logger.LogInfo(ctx, common.LogText(
					"sync bridge task=%s abandoned by client after %d ms (%d polls)",
					latest.TaskID, time.Since(started).Milliseconds(), polls,
				))
				return latest
			case <-timer.C:
			}
		}
		if ctx.Err() != nil {
			return latest
		}
		if time.Until(deadline) > 0 {
			pollCtx, cancelPoll := context.WithDeadline(ctx, deadline)
			/* APIDUO:sync-bridge-artifact:BEGIN */
			// 渲染紧跟在这次 poll 之后：让它把图片转存做完，200 才会带存储地址。
			pollCtx = service.WithSyncBridgeArtifactWait(pollCtx)
			/* APIDUO:sync-bridge-artifact:END */
			polls++
			pollErr := service.PollTaskOnce(pollCtx, latest)
			ctxErr := pollCtx.Err()
			cancelPoll()
			if pollErr != nil && ctxErr == nil {
				logger.LogWarn(ctx, common.LogText(
					"sync bridge task=%s poll %d failed: %s", latest.TaskID, polls, pollErr.Error(),
				))
			}
		}
		// 到期后只读一次本地状态，数据库不可用时也要释放等待槽位。
		remaining := time.Until(deadline)
		readBudget := 250 * time.Millisecond
		if remaining > 0 {
			readBudget = min(readBudget, remaining)
		}
		readCtx, cancelRead := context.WithTimeout(ctx, readBudget)
		fresh, exists, err := model.GetTaskForProtocolObservation(readCtx, latest.UserId, latest.Platform, latest.TaskID)
		cancelRead()
		if err == nil && exists {
			latest = fresh
		}
		if remaining <= 0 {
			break
		}
	}
	// APIDUO:sync-bridge-budget:END
	logger.LogInfo(ctx, common.LogText(
		"sync bridge task=%s waited %d ms with %d polls, status=%s",
		latest.TaskID, time.Since(started).Milliseconds(), polls, latest.Status,
	))
	return latest
}

// apiduoSyncBridgeRender writes the synchronous Images shape, which has no task
// id and no status on success. It is kept apart from apiduoImageAsyncView on
// purpose: that view is the async contract, and folding two shapes into one
// function is how a client starts receiving fields its contract does not have.
func apiduoSyncBridgeRender(c *gin.Context, task *model.Task) {
	created := task.CreatedAt
	if created == 0 {
		created = task.SubmitTime
	}
	c.Header("X-Apiduo-Task-Id", task.TaskID)
	switch task.Status {
	case model.TaskStatusSuccess:
		url := strings.TrimSpace(task.GetResultURL())
		if url == "" {
			apiduoSyncBridgeError(c, http.StatusBadGateway, "empty_result", "upstream reported success without a result url")
			return
		}
		body := gin.H{
			"created": created,
			"data":    []gin.H{{"url": url}},
		}
		// 同步出口与异步终态回同一份 usage：两条路对客户端应当一样。
		if usage := apiduoImageUsage(task); usage != nil {
			body["usage"] = usage
		}
		c.JSON(http.StatusOK, body)
	case model.TaskStatusFailure:
		reason := strings.TrimSpace(task.FailReason)
		if reason == "" {
			reason = "the task failed"
		}
		// Terminal failure is settled and refunded before this point, so a
		// client retry is a new, legitimate attempt rather than a second
		// charge for the same work.
		apiduoSyncBridgeError(c, http.StatusBadGateway, "task_failed", reason)
	default:
		// Still running when the budget ran out. Not an error and not a
		// result: 202 is the only answer that keeps the task id without
		// inviting the SDK to retry, which a 5xx would.
		c.Header("Retry-After", "3")
		c.JSON(http.StatusAccepted, gin.H{
			"task_id": task.TaskID,
			"status":  "in_progress",
		})
	}
}

func apiduoSyncBridgeError(c *gin.Context, status int, code string, message string) {
	c.JSON(status, gin.H{"error": gin.H{
		"message": message,
		"type":    "new_api_error",
		"code":    code,
	}})
}
