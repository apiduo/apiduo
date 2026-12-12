package service

/* APIDUO:task-lifecycle:BEGIN */
import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/model"
	perfmetrics "github.com/QuantumNous/new-api/pkg/perf_metrics"
	/* APIDUO:async:BEGIN */
	"github.com/QuantumNous/new-api/pkg/urlguard"
	/* APIDUO:async:END */
	"github.com/QuantumNous/new-api/relay/channel/task/taskcommon"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/MoeForge/moego/ojson"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/samber/lo"
	"gorm.io/gorm"
)

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// TaskPollingAdaptor 定义轮询所需的最小适配器接口，避免 service -> relay 的循环依赖
type TaskPollingAdaptor interface {
	Init(info *relaycommon.RelayInfo)
	FetchTask(baseURL string, key string, task *model.Task, proxy string) (*http.Response, error)
	ParseTaskResult(task *model.Task, resp *http.Response, body []byte) (*relaycommon.TaskInfo, error)
	// AdjustBillingOnComplete 在任务成功时由轮询循环调用。
	// 返回正数触发差额结算（补扣/退还），返回 0 保持预扣费金额不变。
	AdjustBillingOnComplete(task *model.Task, taskResult *relaycommon.TaskInfo) int
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:sync-bridge-budget:BEGIN */
// ContextTaskPollingAdaptor is an optional extension for adaptor implementations
// that can carry the caller's context into the outbound query.
//
// The synchronous bridge waits for a task inside a client request. Without a
// context the query keeps running after the wait budget expired, so the response
// and the channel slot are released later than the configured deadline. An
// adaptor that does not implement this interface keeps the old behavior; the
// caller cannot cancel a query it has no way to reach.
type ContextTaskPollingAdaptor interface {
	FetchTaskWithContext(ctx context.Context, baseURL string, key string, task *model.Task, proxy string) (*http.Response, error)
}

/* APIDUO:sync-bridge-budget:END */

type BatchTaskPollingAdaptor interface {
	TaskPollingAdaptor
	FetchMode() string
	FetchBatchTasks(baseURL, key string, tasks []*model.Task, proxy string) (*http.Response, error)
	ParseBatchResult(tasks []*model.Task, resp *http.Response, body []byte) (map[string]*BatchTaskResult, error)
}

const (
	pollClassOK           = "ok"
	pollClassOtherClient  = "other_client"
	pollClassNotFound     = "not_found"
	pollClassAuth         = "auth"
	pollClassTransient    = "transient"
	pollClassUnrecognized = "unrecognized"
	pollClassHookError    = "hook_error"
	pollClassTransport    = "transport_error"
)

type BatchTaskResult struct {
	TaskInfo   relaycommon.TaskInfo
	Action     string
	SubmitTime int64
	StartTime  int64
	FinishTime int64
	Data       any
}

// GetTaskAdaptorFunc 由 main 包注入，用于获取指定平台的任务适配器。
// 打破 service -> relay -> relay/channel -> service 的循环依赖。
var GetTaskAdaptorFunc func(platform constant.TaskPlatform) TaskPollingAdaptor

// ReportTaskFunc is injected by main: it hands a task that reached its final
// state to the request plugins' report hooks (requestplugin.ReportTask).
var ReportTaskFunc func(task *model.Task)

// reportFinalTask reports a task once, after its final state is stored and
// settled. A task no instance may report costs nothing.
func reportFinalTask(task *model.Task) {
	if ReportTaskFunc != nil && task.PrivateData.RequestPlugins != nil {
		ReportTaskFunc(task)
	}
}

/* APIDUO:task-lifecycle:BEGIN */
// Save refund eligibility in the same CAS as the terminal status.
func prepareTaskFailureRefund(task *model.Task) {
	if task.SubmitTime > 0 && task.SubmitTime < model.TaskRefundLegacyCutoff {
		task.Quota = 0
		task.FailReason = "Task timed out (a task left by the old system is not refunded; contact the administrator)"
	}
	task.PrivateData.RefundPending = task.Quota > 0
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// sweepTimedOutTasks 在主轮询之前独立清理超时任务。
// 每次最多处理 100 条，剩余的下个周期继续处理。
// 使用 per-task CAS (UpdateWithStatus) 防止覆盖被正常轮询已推进的任务。
func sweepTimedOutTasks(ctx context.Context) {
	if constant.TaskTimeoutMinutes <= 0 {
		return
	}
	cutoff := time.Now().Unix() - int64(constant.TaskTimeoutMinutes)*60
	tasks := model.GetTimedOutUnfinishedTasks(cutoff, 100)
	if len(tasks) == 0 {
		return
	}

	reason := "Task timed out"
	now := time.Now().Unix()
	timedOutCount := 0

	for _, task := range tasks {
		oldStatus := task.Status
		task.Status = model.TaskStatusFailure
		task.Progress = "100%"
		task.FinishTime = now
		task.FailReason = reason
		prepareTaskFailureRefund(task)

		won, err := task.UpdateWithStatus(oldStatus)
		if err != nil {
			logger.LogError(ctx, common.LogText("sweepTimedOutTasks CAS update error for task %s: %v", task.TaskID, err))
			continue
		}
		if !won {
			logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: task %s already transitioned, skip", task.TaskID))
			continue
		}
		timedOutCount++
		if task.Quota != 0 {
			RefundTaskQuota(ctx, task, reason)
		}
		reportFinalTask(task)
	}

	if timedOutCount > 0 {
		logger.LogInfo(ctx, common.LogText("sweepTimedOutTasks: timed out %d tasks", timedOutCount))
	}
}

/* APIDUO:task-lifecycle:END */

// TaskPollSummary is the result recorded on an async_task_poll system task row,
// summarizing one polling pass.
type TaskPollSummary struct {
	UnfinishedTasks  int `json:"unfinished_tasks"`
	PlatformsScanned int `json:"platforms_scanned"`
	NullTasksFailed  int `json:"null_tasks_failed"`
}

/* APIDUO:task-lifecycle:BEGIN */
// Rotate past permanently failing refunds so later tasks also get a turn.
var lastPendingRefundID atomic.Int64

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func retryPendingTaskRefunds(ctx context.Context) {
	const limit = 100
	afterID := lastPendingRefundID.Load()
	tasks, err := model.GetPendingTaskRefunds(ctx, afterID, limit)
	if err == nil && len(tasks) == 0 && afterID != 0 {
		tasks, err = model.GetPendingTaskRefunds(ctx, 0, limit)
	}
	if err != nil {
		logger.LogError(ctx, common.LogText("failed to scan pending task refunds: %v", err))
		return
	}
	for _, task := range tasks {
		if ctx.Err() != nil {
			return
		}
		RefundTaskQuota(ctx, task, task.FailReason)
		lastPendingRefundID.Store(task.ID)
	}
	if len(tasks) < limit {
		lastPendingRefundID.Store(0)
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// RunTaskPollingOnce performs one async-task (Suno/video) polling pass
// synchronously. It honors ctx cancellation (the system-task runner cancels it
// when the lease is lost) and, when report is non-nil, reports progress as
// (processedPlatforms, totalPlatforms). It returns immediately if the task
// adaptor factory has not been wired yet, to avoid a nil call during startup.
func RunTaskPollingOnce(ctx context.Context, report func(processed, total int)) TaskPollSummary {
	summary := TaskPollSummary{}
	if ctx == nil {
		ctx = context.Background()
	}
	retryPendingTaskRefunds(ctx)
	/* APIDUO:async:BEGIN */
	// APIDUO:local-image-async:BEGIN
	// Local tasks run here but are not gated by GetTaskAdaptorFunc: they have no
	// adaptor, because there is no upstream task to adapt. Skipping them when
	// the task-plugin system is off would strand every one of them.
	if executed := RunLocalImageAsyncPass(ctx, apiduoLocalImageAsyncBatch); executed > 0 {
		logger.LogInfo(ctx, common.LogText("local image async: executed %d task(s)", executed))
	}
	// APIDUO:local-image-async:END
	if GetTaskAdaptorFunc == nil {
		return summary
	}
	/* APIDUO:async:END */

	common.SysLog(common.LogText("task progress polling started"))
	sweepTimedOutTasks(ctx)
	allTasks := model.GetAllUnFinishSyncTasks(constant.TaskQueryLimit)
	summary.UnfinishedTasks = len(allTasks)
	platformTask := make(map[constant.TaskPlatform][]*model.Task)
	for _, t := range allTasks {
		platformTask[t.Platform] = append(platformTask[t.Platform], t)
	}

	totalPlatforms := len(platformTask)
	processedPlatforms := 0
	for platform, tasks := range platformTask {
		if ctx.Err() != nil {
			break
		}
		if report != nil {
			report(processedPlatforms, totalPlatforms)
		}
		processedPlatforms++
		if len(tasks) == 0 {
			continue
		}
		summary.PlatformsScanned++
		tasksByChannel := make(map[int][]*model.Task)
		for _, task := range tasks {
			if task.GetUpstreamTaskID() == "" {
				won, err := failTaskFromPoll(ctx, nil, task, task.Status, "Missing upstream task ID")
				if err != nil {
					logger.LogError(ctx, common.LogText("Fix null task_id task error: %v", err))
				} else if won {
					summary.NullTasksFailed++
				}
				continue
			}
			tasksByChannel[task.ChannelId] = append(tasksByChannel[task.ChannelId], task)
		}
		if len(tasksByChannel) == 0 {
			continue
		}

		DispatchPlatformUpdate(ctx, platform, tasksByChannel)
	}
	if report != nil && ctx.Err() == nil {
		report(totalPlatforms, totalPlatforms)
	}
	common.SysLog(common.LogText("task progress polling finished"))
	return summary
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// DispatchPlatformUpdate 按平台分发轮询更新
func DispatchPlatformUpdate(ctx context.Context, platform constant.TaskPlatform, tasksByChannel map[int][]*model.Task) {
	if ctx == nil {
		ctx = context.Background()
	}
	if platform == constant.TaskPlatformMidjourney {
		// MJ 轮询由其自身处理，这里预留入口
		return
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if batchAdaptor, ok := adaptor.(BatchTaskPollingAdaptor); ok && batchAdaptor.FetchMode() == "batch" {
		if err := UpdateBatchTasks(ctx, batchAdaptor, tasksByChannel); err != nil {
			common.SysLog(common.LogText("UpdateBatchTasks fail: %s", err))
		}
		return
	}
	if err := UpdateVideoTasks(ctx, platform, tasksByChannel); err != nil {
		common.SysLog(common.LogText("UpdateVideoTasks fail: %s", err))
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func UpdateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, tasksByChannel map[int][]*model.Task) error {
	for channelId, tasks := range tasksByChannel {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		err := updateBatchTasks(ctx, adaptor, channelId, tasks)
		if err != nil {
			logger.LogError(ctx, common.LogText("channel #%d failed to update async tasks: %s", channelId, err.Error()))
		}
	}
	return nil
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// A cache miss can precede a cache refresh. Only a confirmed deletion ends the tasks.
func getTaskPollingChannel(ctx context.Context, channelID int, tasks []*model.Task) (*model.Channel, error) {
	ch, cacheErr := model.CacheGetChannel(channelID)
	if cacheErr == nil {
		return ch, nil
	}
	_, err := model.GetChannelById(channelID, false)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, failTasksFromPoll(ctx, nil, tasks, "the channel was deleted")
	}
	if err != nil {
		return nil, fmt.Errorf("check channel #%d after cache miss: %w", channelID, err)
	}
	return nil, fmt.Errorf("CacheGetChannel failed: %w", cacheErr)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func updateBatchTasks(ctx context.Context, adaptor BatchTaskPollingAdaptor, channelId int, tasks []*model.Task) error {
	logger.LogInfo(ctx, common.LogText("channel #%d has %d unfinished tasks", channelId, len(tasks)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(tasks) == 0 {
		return nil
	}
	ch, err := getTaskPollingChannel(ctx, channelId, tasks)
	if err != nil || ch == nil {
		return err
	}
	proxy := ch.GetSetting().Proxy
	baseURL := ch.GetBaseURL()
	if baseURL == "" {
		baseURL = constant.GetChannelBaseURL(ch.Type)
	}
	// The channel type tells plugin adaptors whether the upstream is another
	// New API gateway, the same signal submission derives from the request.
	info := &relaycommon.RelayInfo{}
	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelType:     ch.Type,
		ChannelId:       ch.Id,
		ChannelBaseUrl:  baseURL,
		ChannelSetting:  ch.GetSetting(),
		HeadersOverride: ch.GetHeaderOverride(),
	}
	type credential struct{ account, key string }
	var credentials []credential
	var errs []error
	batches := make(map[credential][]*model.Task)
	for _, task := range tasks {
		id := credential{account: task.PrivateData.CredentialAccount, key: ch.Key}
		if id.account == "" {
			key, ok := model.GetBatchTaskKey(ch, task)
			if !ok {
				_, err := failTaskFromPoll(ctx, nil, task, task.Status, "Cannot poll task: submission credential is unavailable")
				if err != nil {
					errs = append(errs, err)
				}
				continue
			}
			id.key = key
		}
		if _, ok := batches[id]; !ok {
			credentials = append(credentials, id)
		}
		batches[id] = append(batches[id], task)
	}
	for _, id := range credentials {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		info.ApiKey = id.key
		adaptor.Init(info)
		if err := pollTaskBatch(ctx, adaptor, channelId, baseURL, id.key, proxy, batches[id]); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// pollTaskBatch sends one batch query for tasks and applies the results it
// returns for them.
func pollTaskBatch(ctx context.Context, adaptor BatchTaskPollingAdaptor, channelId int, baseURL, key, proxy string, tasks []*model.Task) error {
	batch := make(map[string]*model.Task, len(tasks))
	uniqueTasks := make([]*model.Task, 0, len(tasks))
	for _, task := range tasks {
		upstreamID := task.GetUpstreamTaskID()
		if _, exists := batch[upstreamID]; exists {
			logger.LogWarn(ctx, common.LogText("Batch poll ignored duplicate upstream ID: task_id=%s", task.TaskID))
			continue
		}
		batch[upstreamID] = task
		uniqueTasks = append(uniqueTasks, task)
	}
	tasks = uniqueTasks
	resp, err := adaptor.FetchBatchTasks(baseURL, key, tasks, proxy)
	if err != nil {
		common.SysLog(common.LogText("Get Task Do req error: %v", err))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, 0, err.Error())
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		common.SysLog(common.LogText("Get Suno Task parse body error: %v", err))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransport, resp.StatusCode, err.Error())
	}
	switch classifyPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		for _, task := range tasks {
			if task != nil {
				logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, pollClassNotFound, task.PrivateData.PollFailures, resp.StatusCode, unrecognizedPollDetail("", responseBody)))
			}
		}
		return failTasksFromPoll(ctx, adaptor, tasks, "Upstream task not found")
	case pollClassAuth:
		logger.LogWarn(ctx, common.LogText("task poll auth failure channel_id=%d http=%d", channelId, resp.StatusCode))
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassTransient, resp.StatusCode, "")
	}
	responseItems, err := adaptor.ParseBatchResult(tasks, resp, responseBody)
	if err != nil {
		return recordPollFailureForTasks(ctx, adaptor, tasks, pollClassHookError, resp.StatusCode, err.Error())
	}
	/* APIDUO:task-image-artifact:BEGIN */
	// 本批里刚刚完成结算的图片任务：整批状态与账务先落定，再统一尝试转存，
	// 避免一张慢图把同批其它任务的终态与退款堵在后面。
	var imageResults []*model.Task
	/* APIDUO:task-image-artifact:END */
	for upstreamID, responseItem := range responseItems {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		task := batch[upstreamID]
		if task == nil {
			logger.LogWarn(ctx, common.LogText("Batch task response ignored: unknown task_id=%s", upstreamID))
			continue
		}
		snap := task.Snapshot()
		/* APIDUO:task-image-artifact:BEGIN */
		// 已终态的图片行不再参与后续状态机：它的 URL 已经交付过，重跑一次
		// 只会把已转存的地址按旧回包覆盖回上游链接。
		if snap.Status == model.TaskStatusSuccess || snap.Status == model.TaskStatusFailure {
			continue
		}
		/* APIDUO:task-image-artifact:END */
		httpClass := classifyPollHTTP(resp.StatusCode)
		parsedStatus := model.TaskStatus(responseItem.TaskInfo.Status)
		if parsedStatus == model.TaskStatusUnknown || parsedStatus == "" || !knownPollStatus(parsedStatus) {
			if err := recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, responseItem.TaskInfo.Reason); err != nil {
				common.SysLog(common.LogText("UpdateSunoTask task error: %s", err.Error()))
			}
			continue
		}
		if httpClass == pollClassOtherClient && isNonTerminalPollStatus(parsedStatus) {
			if err := recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, responseItem.TaskInfo.Reason); err != nil {
				common.SysLog(common.LogText("UpdateSunoTask task error: %s", err.Error()))
			}
			continue
		}
		if isNonTerminalPollStatus(parsedStatus) {
			task.PrivateData.PollFailures = 0
		}
		if len(responseItem.TaskInfo.PluginState) > 0 {
			task.PrivateData.PluginState = responseItem.TaskInfo.PluginState
		}
		task.Status = lo.If(parsedStatus != "", parsedStatus).Else(task.Status)
		task.FailReason = lo.If(responseItem.TaskInfo.Reason != "", responseItem.TaskInfo.Reason).Else(task.FailReason)
		task.StartTime = lo.If(responseItem.StartTime != 0, responseItem.StartTime).Else(task.StartTime)
		task.FinishTime = lo.If(responseItem.FinishTime != 0, responseItem.FinishTime).Else(task.FinishTime)
		if responseItem.TaskInfo.Progress != "" {
			task.Progress = responseItem.TaskInfo.Progress
		}
		if task.SubmitTime == 0 && responseItem.SubmitTime > 0 {
			task.SubmitTime = responseItem.SubmitTime
		}
		if responseItem.TaskInfo.Reason != "" || task.Status == model.TaskStatusFailure {
			logger.LogInfo(ctx, common.LogText("%s failed: %s", task.TaskID, task.FailReason))
			task.Status = model.TaskStatusFailure
			task.Progress = "100%"
			prepareTaskFailureRefund(task)
		}
		if responseItem.TaskInfo.Status == model.TaskStatusSuccess {
			task.Progress = "100%"
		}
		if responseItem.Data != nil {
			task.SetData(responseItem.Data)
		} else if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
			logger.LogWarn(ctx, common.LogText(
				"Batch task %s reached terminal status without data; preserving existing task data",
				task.TaskID,
			))
		}
		if responseItem.TaskInfo.Url != "" {
			task.PrivateData.ResultURL = responseItem.TaskInfo.Url
		}

		isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
		terminalTransition := isDone && snap.Status != task.Status
		won, updateErr := task.UpdateWithStatus(snap.Status)
		if updateErr != nil {
			common.SysLog(common.LogText("UpdateSunoTask task error: %s", updateErr.Error()))
			continue
		}
		if !won {
			logger.LogWarn(ctx, common.LogText("Batch task %s already transitioned by another process, skip billing", task.TaskID))
			continue
		}
		if terminalTransition {
			finalizeTerminalTask(ctx, adaptor, task, &responseItem.TaskInfo)
			/* APIDUO:task-image-artifact:BEGIN */
			if task.Status == model.TaskStatusSuccess &&
				task.Action == constant.TaskActionImageGeneration &&
				task.PrivateData.ResultURL != "" {
				imageResults = append(imageResults, task)
			}
		}
	}
	// 一批一个总预算：批量查询通常一次拿回多行，逐行给满预算会让一次性
	// 100 张图的重建排队以分钟计。超出的行保留原链，下一轮不会再试 ——
	// 它们已经终态，不会再次出现在候选集里。
	if len(imageResults) > 0 {
		artifactCtx, cancel := context.WithTimeout(ctx, 12*time.Second)
		defer cancel()
		for _, task := range imageResults {
			if artifactCtx.Err() != nil {
				break
			}
			PersistImageTaskResultURL(artifactCtx, task)
		}
	}
	/* APIDUO:task-image-artifact:END */
	return nil
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// UpdateVideoTasks 按渠道更新所有视频任务
func UpdateVideoTasks(ctx context.Context, platform constant.TaskPlatform, tasksByChannel map[int][]*model.Task) error {
	channelIDs := make([]int, 0, len(tasksByChannel))
	for channelID := range tasksByChannel {
		channelIDs = append(channelIDs, channelID)
	}
	sort.Ints(channelIDs)

	var wg sync.WaitGroup
	for _, channelId := range channelIDs {
		tasks := tasksByChannel[channelId]
		if len(tasks) == 0 {
			continue
		}

		wg.Add(1)
		gopool.Go(func() {
			defer wg.Done()
			if err := updateVideoTasks(ctx, platform, channelId, tasks); err != nil {
				logger.LogError(ctx, common.LogText("Channel #%d failed to update video async tasks: %s", channelId, err.Error()))
			}
		})
	}
	wg.Wait()
	if ctx.Err() != nil {
		return ctx.Err()
	}
	return nil
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func updateVideoTasks(ctx context.Context, platform constant.TaskPlatform, channelId int, tasks []*model.Task) error {
	logger.LogInfo(ctx, common.LogText("Channel #%d pending video tasks: %d", channelId, len(tasks)))
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if len(tasks) == 0 {
		return nil
	}
	cacheGetChannel, err := getTaskPollingChannel(ctx, channelId, tasks)
	if err != nil || cacheGetChannel == nil {
		return err
	}
	adaptor := GetTaskAdaptorFunc(platform)
	if adaptor == nil {
		return fmt.Errorf("video adaptor not found")
	}
	info := &relaycommon.RelayInfo{}
	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelType:     cacheGetChannel.Type,
		ChannelId:       cacheGetChannel.Id,
		ChannelBaseUrl:  cacheGetChannel.GetBaseURL(),
		ChannelSetting:  cacheGetChannel.GetSetting(),
		HeadersOverride: cacheGetChannel.GetHeaderOverride(),
	}
	info.ApiKey = cacheGetChannel.Key
	adaptor.Init(info)
	disablePollingSleep := cacheGetChannel.GetOtherSettings().DisableTaskPollingSleep
	for i, task := range tasks {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if err := updateVideoSingleTask(ctx, adaptor, cacheGetChannel, task); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update video task %s: %s", task.GetUpstreamTaskID(), err.Error()))
		}
		if disablePollingSleep || i == len(tasks)-1 {
			continue
		}

		// sleep 1 second between tasks for this channel only.
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(1 * time.Second):
		}
	}
	return nil
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:sync-bridge:BEGIN */
// PollTaskOnce advances one task with a single upstream query and settles it
// when it reaches a terminal state.
//
// A synchronous bridge calls this in a loop while the client waits; the
// background poller calls the same function on its own schedule. Sharing the
// path is what keeps the two from inventing a second state machine: the CAS in
// updateVideoSingleTask decides which caller finalizes, so a bridge and the
// poller may race without ever settling the same task twice.
func PollTaskOnce(ctx context.Context, task *model.Task) error {
	if task == nil {
		return fmt.Errorf("task is nil")
	}
	if task.GetUpstreamTaskID() == "" {
		return fmt.Errorf("task %s has no upstream task id", task.TaskID)
	}
	if GetTaskAdaptorFunc == nil {
		return fmt.Errorf("task adaptor factory is not wired")
	}
	ch, err := model.CacheGetChannel(task.ChannelId)
	if err != nil {
		return fmt.Errorf("load channel for task %s: %w", task.TaskID, err)
	}
	adaptor := GetTaskAdaptorFunc(task.Platform)
	if adaptor == nil {
		return fmt.Errorf("no task adaptor for platform %s", task.Platform)
	}
	// Same metadata the batch poller builds: an adaptor reads the channel from
	// here, and handing it nil would make every adaptor a special case.
	info := &relaycommon.RelayInfo{}
	info.ChannelMeta = &relaycommon.ChannelMeta{
		ChannelType:     ch.Type,
		ChannelId:       ch.Id,
		ChannelBaseUrl:  ch.GetBaseURL(),
		ChannelSetting:  ch.GetSetting(),
		HeadersOverride: ch.GetHeaderOverride(),
	}
	info.ApiKey = ch.Key
	adaptor.Init(info)
	return updateVideoSingleTask(ctx, adaptor, ch, task)
}

/* APIDUO:sync-bridge:END */

/* APIDUO:task-lifecycle:BEGIN */
func updateVideoSingleTask(ctx context.Context, adaptor TaskPollingAdaptor, ch *model.Channel, task *model.Task) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	baseURL := constant.GetChannelBaseURL(ch.Type)
	if ch.GetBaseURL() != "" {
		baseURL = ch.GetBaseURL()
	}
	proxy := ch.GetSetting().Proxy

	if task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure {
		return nil
	}
	key := ch.Key

	privateData := task.PrivateData
	if privateData.Key != "" {
		key = privateData.Key
	}
	/* APIDUO:async:BEGIN */
	// APIDUO:multi-key-task-binding:BEGIN
	// 多 key 渠道的 Channel.Key 是所有 key 用换行拼起来的：拿它当一把 key
	// 发出去，上游只会回 401，任务永远停在 NOT_START。轮询必须用提交这个
	// 任务时的那把 key（UpstreamKey / fingerprint 反查），单 key 渠道
	// GetBatchTaskKey 会原样返回 Channel.Key，行为不变。
	//
	// 绑定解析不出来时不能换一把 key 顶上：上游按凭据隔离任务，用别人的 key
	// 查只会得到「任务不存在」，随后把别人的任务判失败。宁可本次判失败并退款。
	if privateData.Key == "" {
		bound, ok := model.GetBatchTaskKey(ch, task)
		if !ok {
			if _, err := failTaskFromPoll(ctx, adaptor, task, task.Status, "Cannot poll task: submission credential is unavailable"); err != nil {
				return err
			}
			return nil
		}
		key = bound
	}
	// APIDUO:multi-key-task-binding:END
	/* APIDUO:async:END */
	snap := task.Snapshot()
	/* APIDUO:sync-bridge-budget:BEGIN */
	// 预算已经用完就不再发起查询：桥的截止时间必须覆盖「正在执行的查询」，
	// 否则最后一个 timer 到期后仍会多打一次上游，响应与槽位也随之延后。
	if err := ctx.Err(); err != nil {
		return err
	}
	var resp *http.Response
	var err error
	if withContext, ok := adaptor.(ContextTaskPollingAdaptor); ok {
		resp, err = withContext.FetchTaskWithContext(ctx, baseURL, key, task, proxy)
	} else {
		resp, err = adaptor.FetchTask(baseURL, key, task, proxy)
	}
	/* APIDUO:sync-bridge-budget:END */
	if err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, 0, err.Error())
	}
	defer resp.Body.Close()
	responseBody, err := io.ReadAll(resp.Body)
	if err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransport, resp.StatusCode, err.Error())
	}

	logger.LogDebug(ctx, "updateVideoSingleTask response: %s", responseBody)

	switch classifyPollHTTP(resp.StatusCode) {
	case pollClassNotFound:
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, pollClassNotFound, task.PrivateData.PollFailures, resp.StatusCode, unrecognizedPollDetail("", responseBody)))
		/* APIDUO:poll-failure-confirm:BEGIN */
		// 已经有一次失败在等确认，而上游现在连任务都查不到了：用那次的理由
		// 落终态，比给客户端一句「task not found」有用。
		if task.PrivateData.PendingFailureAt != 0 {
			reason := task.PrivateData.PendingFailure
			if reason == "" {
				reason = "upstream reported failure"
			}
			_, err := failTaskFromPoll(ctx, adaptor, task, snap.Status, reason)
			return err
		}
		/* APIDUO:poll-failure-confirm:END */
		_, err := failTaskFromPoll(ctx, adaptor, task, snap.Status, "Upstream task not found")
		return err
	case pollClassAuth:
		logger.LogWarn(ctx, common.LogText("task poll auth failure channel_id=%d task=%s http=%d", ch.Id, task.TaskID, resp.StatusCode))
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassAuth, resp.StatusCode, "")
	case pollClassTransient:
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassTransient, resp.StatusCode, "")
	}

	taskResult := &relaycommon.TaskInfo{}
	// try parse as New API response format
	var responseItems taskdto.TaskResponse[model.Task]
	if err = common.Unmarshal(responseBody, &responseItems); err == nil && responseItems.IsSuccess() {
		logger.LogDebug(ctx, "updateVideoSingleTask parsed as new api response format: %+v", responseItems)
		t := responseItems.Data
		taskResult.TaskID = t.TaskID
		taskResult.Status = string(t.Status)
		taskResult.Url = t.GetResultURL()
		taskResult.Progress = t.Progress
		taskResult.Reason = t.FailReason
		task.Data = t.Data
	} else if taskResult, err = adaptor.ParseTaskResult(task, resp, responseBody); err != nil {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassHookError, resp.StatusCode, err.Error())
	}

	logger.LogDebug(ctx, "updateVideoSingleTask taskResult: %+v", taskResult)

	parsedStatus := model.TaskStatus(taskResult.Status)
	if parsedStatus == model.TaskStatusUnknown || parsedStatus == "" || !knownPollStatus(parsedStatus) {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, unrecognizedPollDetail(taskResult.Reason, responseBody))
	}
	if classifyPollHTTP(resp.StatusCode) == pollClassOtherClient && isNonTerminalPollStatus(parsedStatus) {
		return recordPollFailure(ctx, adaptor, task, snap.Status, pollClassUnrecognized, resp.StatusCode, unrecognizedPollDetail(taskResult.Reason, responseBody))
	}

	task.Data = redactVideoResponseBody(responseBody)
	if len(taskResult.PluginState) > 0 {
		task.PrivateData.PluginState = taskResult.PluginState
	}
	if isNonTerminalPollStatus(parsedStatus) {
		task.PrivateData.PollFailures = 0
	}

	now := time.Now().Unix()
	shouldFinalizeBilling := false

	/* APIDUO:poll-failure-confirm:BEGIN */
	// 上游在查询里说 failure，不等于任务真的结束：包装层自己回源失败时也会
	// 回 {status:"failure", error:{message:"上游 502：<html>…"}}，而它背后
	// 的生成往往还在跑。第一次看到失败只记下来、保持原状态，第二次仍报失败
	// 才落终态 —— 客户端多等一个轮询周期，换掉一次误判退款。
	if parsedStatus == model.TaskStatusFailure && task.PrivateData.PendingFailureAt == 0 {
		task.PrivateData.PendingFailure = SanitizeUpstreamReason(taskResult.Reason, resp.StatusCode)
		task.PrivateData.PendingFailureAt = now
		task.PrivateData.PollFailures = 0
		task.Data = redactVideoResponseBody(responseBody)
		logger.LogWarn(ctx, common.LogText("task %s poll reported failure (%s), waiting for confirmation", task.TaskID, task.PrivateData.PendingFailure))
		if _, err := task.UpdateWithStatus(snap.Status); err != nil {
			return err
		}
		return nil
	}
	if parsedStatus != model.TaskStatusFailure {
		task.PrivateData.PendingFailure = ""
		task.PrivateData.PendingFailureAt = 0
	}
	/* APIDUO:poll-failure-confirm:END */

	task.Status = parsedStatus
	switch parsedStatus {
	case model.TaskStatusSubmitted:
		task.Progress = taskcommon.ProgressSubmitted
	case model.TaskStatusQueued:
		task.Progress = taskcommon.ProgressQueued
	case model.TaskStatusInProgress:
		task.Progress = taskcommon.ProgressInProgress
		if task.StartTime == 0 {
			task.StartTime = now
		}
	case model.TaskStatusSuccess:
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		if strings.HasPrefix(taskResult.Url, "data:") {
			// data: URI (e.g. Vertex base64 encoded video) — keep in Data, not in ResultURL
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		} else if taskResult.Url != "" {
			/* APIDUO:async:BEGIN */
			// APIDUO:result-url:BEGIN
			// Direct upstream URL (e.g. Kling, Ali, Doubao, etc.). The client may
			// render it as a link, so a scheme it would execute must not be
			// stored as this task's result. Shape only — the artifact fetcher
			// applies its own rule before it reaches out.
			validated, urlErr := urlguard.ValidateTaskResultURL(taskResult.Url)
			if urlErr != nil {
				task.Status = model.TaskStatusFailure
				task.FailReason = "upstream returned an unusable result url"
				logger.LogWarn(ctx, common.LogText("task %s result url rejected: %v", task.TaskID, urlErr))
				shouldFinalizeBilling = true
				break
			}
			task.PrivateData.ResultURL = validated
			// APIDUO:result-url:END
			/* APIDUO:async:END */
		} else {
			// No URL from adaptor — construct proxy URL using public task ID
			task.PrivateData.ResultURL = taskcommon.BuildProxyURL(task.TaskID)
		}
		shouldFinalizeBilling = true
	case model.TaskStatusFailure:
		logger.LogJson(ctx, common.LogText("Task %s failed", task.GetUpstreamTaskID()), task)
		task.Status = model.TaskStatusFailure
		task.Progress = taskcommon.ProgressComplete
		if task.FinishTime == 0 {
			task.FinishTime = now
		}
		/* APIDUO:poll-failure-confirm:BEGIN */
		task.FailReason = SanitizeUpstreamReason(taskResult.Reason, resp.StatusCode)
		if task.FailReason == "" {
			task.FailReason = task.PrivateData.PendingFailure
		}
		if task.FailReason == "" {
			task.FailReason = "upstream reported failure"
		}
		/* APIDUO:poll-failure-confirm:END */
		logger.LogInfo(ctx, common.LogText("Task %s failed: %s", task.TaskID, task.FailReason))
		taskResult.Progress = taskcommon.ProgressComplete
		shouldFinalizeBilling = true
	}
	if taskResult.Progress != "" {
		task.Progress = taskResult.Progress
	}

	isDone := task.Status == model.TaskStatusSuccess || task.Status == model.TaskStatusFailure
	if isDone && snap.Status != task.Status {
		if task.Status == model.TaskStatusFailure {
			prepareTaskFailureRefund(task)
		}
		won, err := task.UpdateWithStatus(snap.Status)
		if err != nil {
			logger.LogError(ctx, common.LogText("UpdateWithStatus failed for task %s: %s", task.TaskID, err.Error()))
			shouldFinalizeBilling = false
		} else if !won {
			logger.LogWarn(ctx, common.LogText("Task %s CAS lost or no-op update, skip billing", task.TaskID))
			shouldFinalizeBilling = false
		}
	} else if !snap.Equal(task.Snapshot()) {
		if _, err := task.UpdateWithStatus(snap.Status); err != nil {
			logger.LogError(ctx, common.LogText("Failed to update task %s: %s", task.TaskID, err.Error()))
		}
	} else {
		// No changes, skip update
		logger.LogDebug(ctx, "No update needed for task %s", task.TaskID)
	}

	if shouldFinalizeBilling {
		/* APIDUO:sync-bridge-budget:BEGIN */
		// 查询预算只该截断查询。终态已经拿到，结算（差额补扣/退还）与产物
		// 转存必须继续：同步桥的 ctx 带截止时间，若直接在结算上复用，恰好
		// 在 deadline 前返回的终态会留下「任务成功、差额没结」的账。
		terminalCtx := context.WithoutCancel(ctx)
		finalizeTerminalTask(terminalCtx, adaptor, task, taskResult)
		/* APIDUO:sync-bridge-budget:END */
		/* APIDUO:task-image-artifact:BEGIN */
		// 转存移到独立协程，绝不能占住同步桥的等待栈（内部自带 4 槽限流与 10s 预算）。
		//
		// 快照只抄转存真正读的字段，不共享原对象：`*task` 会连 PrivateData 里的
		// Execution / BillingContext（含 map）/ RequestPlugins 一起浅拷贝成同一块
		// 内存，而本函数之后仍会写 task 的字段，转存协程就成了对共享结构的并发
		// 访问。JSON 往返也不可用：PrivateData 带 `json:"-"`，会把 ResultURL 丢掉。
		if task.Status == model.TaskStatusSuccess && constant.NormalizeTaskAction(task.Action) == constant.TaskActionImageGeneration {
			snapshot := &model.Task{ID: task.ID, TaskID: task.TaskID, ChannelId: task.ChannelId, Action: task.Action, Status: task.Status}
			snapshot.PrivateData.ResultURL = task.PrivateData.ResultURL
			snapshot.PrivateData.ResultDiscarded = task.PrivateData.ResultDiscarded
			/* APIDUO:sync-bridge-artifact:BEGIN */
			// 同步桥要在返回 200 之前拿到存储地址，所以这里同步等完；后台
			// 轮询没有这个约束，继续异步，避免整批被一张跨境大图拖住。
			if syncBridgeArtifactWait(ctx) {
				PersistImageTaskResultURL(context.WithoutCancel(ctx), snapshot)
				task.PrivateData.ResultURL = snapshot.PrivateData.ResultURL
			} else {
				go PersistImageTaskResultURL(context.Background(), snapshot)
			}
			/* APIDUO:sync-bridge-artifact:END */
		}
		/* APIDUO:task-image-artifact:END */
	}

	return nil
}

/* APIDUO:task-lifecycle:END */

// finalizeTerminalTask 终态统一收尾（状态 CAS 赢家调用，恰好一次）：采样 + 结算 + 失败兜底退款。
func finalizeTerminalTask(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) {
	perfmetrics.RecordTaskResult(task, taskResult)
	billingSettled := settleTaskBillingOnComplete(ctx, adaptor, task, taskResult)
	if task.Status == model.TaskStatusFailure && !billingSettled && task.Quota != 0 {
		RefundTaskQuota(ctx, task, task.FailReason)
	}
	reportFinalTask(task)
}

func redactVideoResponseBody(body []byte) []byte {
	// Only the redacted members change; the rest keeps the upstream bytes.
	if !ojson.ValidBytes(body) || !ojson.GetBytesNoCopy(body, "@this").IsObject() {
		return body
	}
	doc := ojson.NewDoc(body)
	if resp := ojson.GetBytesNoCopy(body, "response"); resp.IsObject() {
		_ = doc.Delete("response.bytesBase64Encoded")
		if video := resp.Get("video"); video.Type == ojson.String {
			_ = doc.Set("response.video", truncateBase64(video.Str))
		}
		if videos := resp.Get("videos"); videos.IsArray() {
			for i, video := range videos.Array() {
				if video.IsObject() {
					_ = doc.Delete(fmt.Sprintf("response.videos.%d.bytesBase64Encoded", i))
				}
			}
		}
	}
	if steps := ojson.GetBytesNoCopy(body, "steps"); steps.IsArray() {
		for i, step := range steps.Array() {
			parts := step.Get("content")
			if !parts.IsArray() {
				continue
			}
			for j, part := range parts.Array() {
				if part.Get("type").String() == "video" {
					_ = doc.Delete(fmt.Sprintf("steps.%d.content.%d.data", i, j))
				}
			}
		}
	}
	return doc.Bytes()
}

func truncateBase64(s string) string {
	const maxKeep = 256
	if len(s) <= maxKeep {
		return s
	}
	return s[:maxKeep] + "..."
}

/* APIDUO:task-lifecycle:BEGIN */
// settleTaskBillingOnComplete 任务完成时的统一计费调整。
// 返回 true 表示用量结算路径已接管最终计费；失败任务仅在返回 false 时补做全额退款。
// 优先级：1. tiered snapshot → 2. adaptor 调整 → 3. token 重算。
//
// 表达式求值失败会保留预扣额度，因此也视为已接管，避免错误全退。
func settleTaskBillingOnComplete(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, taskResult *relaycommon.TaskInfo) bool {
	// 缺少 adaptor 时保留预扣，失败任务由调用方全额退款。
	if adaptor == nil || task.Status == model.TaskStatusFailure {
		return false
	}
	if bc := task.PrivateData.BillingContext; bc != nil && bc.TieredSnapshot != nil {
		result, usageFacts, err := EvaluateTaskCompletionUsage(bc.TieredSnapshot, taskResult.UsageFacts)
		if err != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement failed, keeping the pre-consumed quota: %v", task.TaskID, err))
			return true
		}
		if result.Clamp != nil {
			logger.LogWarn(ctx, common.LogText("task %s expression settlement quota was clamped: %+v", task.TaskID, result.Clamp))
		}
		bc.TieredSnapshot.UsageFacts = usageFacts
		bc.TieredSnapshot.EstimatedTier = result.MatchedTier
		// APIDUO:task-usage-audit:BEGIN
		// Audit before the quota moves: the row reports what was reserved and
		// what the fallback tier settled on. A no-op when tokens were reported.
		RecordTaskUsageFallbackAudit(ctx, task, task.Quota, result.ActualQuotaAfterGroup)
		// APIDUO:task-usage-audit:END
		RecalculateTaskQuota(ctx, task, result.ActualQuotaAfterGroup, common.NewMessage("Settled by the task usage expression"), result.Clamp)
		return true
	}
	// 按次计费的成功任务保持预扣；失败任务由调用方全额退款。
	if bc := task.PrivateData.BillingContext; bc != nil && bc.PerCallBilling {
		logger.LogInfo(ctx, common.LogText("task %s is billed per request, skipping difference settlement", task.TaskID))
		return false
	}
	// 优先让 adaptor 决定最终额度。
	if actualQuota := adaptor.AdjustBillingOnComplete(task, taskResult); actualQuota > 0 {
		RecalculateTaskQuota(ctx, task, actualQuota, common.NewMessage("Adjusted by the channel adaptor"))
		return true
	}
	// 回退到 token 重算。
	tokens := taskResult.TotalTokens
	if tokens == 0 && taskResult.CompletionTokens > 0 {
		tokens = taskResult.CompletionTokens
	}
	if tokens > 0 {
		return RecalculateTaskQuotaByTokens(ctx, task, tokens)
	}
	return false
}

/* APIDUO:task-lifecycle:END */

func classifyPollHTTP(statusCode int) string {
	switch {
	case statusCode >= 200 && statusCode < 300:
		return pollClassOK
	case statusCode == http.StatusNotFound || statusCode == http.StatusGone:
		return pollClassNotFound
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		return pollClassAuth
	case statusCode == http.StatusTooManyRequests || statusCode >= 500:
		return pollClassTransient
	case statusCode >= 400 && statusCode < 500:
		return pollClassOtherClient
	default:
		return pollClassTransient
	}
}

func knownPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress, model.TaskStatusSuccess, model.TaskStatusFailure:
		return true
	default:
		return false
	}
}

func isNonTerminalPollStatus(status model.TaskStatus) bool {
	switch status {
	case model.TaskStatusNotStart, model.TaskStatusSubmitted, model.TaskStatusQueued, model.TaskStatusInProgress:
		return true
	default:
		return false
	}
}

// unrecognizedPollDetail pairs the plugin's reason with a bounded copy of the
// upstream body so the WARN line is enough to diagnose a parser gap.
func unrecognizedPollDetail(reason string, body []byte) string {
	const maxBodyChars = 512
	redacted := string(redactVideoResponseBody(body))
	if len(redacted) > maxBodyChars {
		redacted = redacted[:maxBodyChars] + "…"
	}
	if strings.TrimSpace(reason) == "" {
		return "body=" + redacted
	}
	return reason + "; body=" + redacted
}

/* APIDUO:task-lifecycle:BEGIN */
func recordPollFailure(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, class string, statusCode int, detail string) error {
	/* APIDUO:sync-bridge-budget:BEGIN */
	// 调用方自己的取消不是上游失败。桥的等待结束、客户端断开都会取消 ctx；
	// 把这它计入连续失败，会让一个仍在出图的任务被提前判死。
	if ctx.Err() != nil {
		return nil
	}
	/* APIDUO:sync-bridge-budget:END */
	/* APIDUO:async:BEGIN */
	// APIDUO:task-poll-unrecognized:BEGIN
	// 上游在 2xx 里给了一个我们读不懂（或根本没写）的状态：它**没有说失败**，
	// 只是这条状态我们还认不出来。这种「不知道」不该累计成失败 —— 二十次就把
	// 一个其实还在出图的任务判死，比让它多转一会儿更糟。不计数、不改状态，
	// 由 TASK_TIMEOUT_MINUTES 的超时清扫兜底；WARN 保留，否则没人知道它在原地转。
	// 4xx 配 non-terminal 状态不走这条：那是上游明确拒绝了这次查询。
	if class == pollClassUnrecognized && classifyPollHTTP(statusCode) == pollClassOK {
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, class, task.PrivateData.PollFailures, statusCode, detail))
		return nil
	}
	// APIDUO:task-poll-unrecognized:END
	/* APIDUO:async:END */
	task.PrivateData.PollFailures++
	// TASK_POLL_MAX_FAILURES <= 0 disables the consecutive-failure cutoff, matching
	// TASK_TIMEOUT_MINUTES semantics; the 72h sweep (TASK_TIMEOUT_MINUTES default
	// 4320) remains the only backstop.
	giveUp := constant.TaskPollMaxFailures > 0 && task.PrivateData.PollFailures >= constant.TaskPollMaxFailures
	if giveUp || class == pollClassUnrecognized || class == pollClassHookError {
		// The redacted body is intentionally not persisted to Task.Data on these
		// paths, and the fail reason of a task that is given up is a fixed
		// sentence, so the WARN line is the only operator-visible copy of the
		// class, the status and what the plugin could not interpret.
		logger.LogWarn(ctx, common.LogText("task %s poll %s (failures=%d, http=%d): %s", task.TaskID, class, task.PrivateData.PollFailures, statusCode, detail))
	}
	if giveUp {
		_, err := failTaskFromPoll(ctx, adaptor, task, fromStatus, "Failed to query the upstream task status")
		return err
	}
	if _, err := task.UpdateWithStatus(fromStatus); err != nil {
		return err
	}
	return nil
}

/* APIDUO:task-lifecycle:END */

func recordPollFailureForTasks(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, class string, statusCode int, detail string) error {
	var firstErr error
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if err := recordPollFailure(ctx, adaptor, task, task.Status, class, statusCode, detail); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

/* APIDUO:task-lifecycle:BEGIN */
func failTaskFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, task *model.Task, fromStatus model.TaskStatus, reason string) (bool, error) {
	if fromStatus == model.TaskStatusSuccess || fromStatus == model.TaskStatusFailure {
		return false, nil
	}
	now := time.Now().Unix()
	task.Status = model.TaskStatusFailure
	task.Progress = taskcommon.ProgressComplete
	if task.FinishTime == 0 {
		task.FinishTime = now
	}
	task.FailReason = reason
	prepareTaskFailureRefund(task)
	won, err := task.UpdateWithStatus(fromStatus)
	if err != nil || !won {
		return false, err
	}
	finalizeTerminalTask(ctx, adaptor, task, relaycommon.FailTaskInfo(task.FailReason))
	return true, nil
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func failTasksFromPoll(ctx context.Context, adaptor TaskPollingAdaptor, tasks []*model.Task, reason string) error {
	var firstErr error
	for _, task := range tasks {
		if task == nil {
			continue
		}
		if _, err := failTaskFromPoll(ctx, adaptor, task, task.Status, reason); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	return firstErr
}

/* APIDUO:task-lifecycle:END */
