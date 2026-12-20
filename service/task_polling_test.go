package service

/* APIDUO:task-lifecycle:BEGIN */
import (
	"bytes"
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	taskdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/bytedance/gopkg/util/gopool"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

/* APIDUO:task-lifecycle:END */

type taskPollingFetchAdaptor struct {
	mu           sync.Mutex
	initInfo     *relaycommon.RelayInfo
	taskIDs      []string
	fetched      chan string
	blockTaskID  string
	blockStarted chan struct{}
	releaseBlock chan struct{}
	blockOnce    sync.Once
}

type batchPollingAdaptor struct {
	taskPollingFetchAdaptor
	batchCalls int
	batchIDs   []string
	results    map[string]*BatchTaskResult
}

func (a *batchPollingAdaptor) FetchMode() string { return "batch" }
func (a *batchPollingAdaptor) FetchBatchTasks(_ string, _ string, tasks []*model.Task, _ string) (*http.Response, error) {
	a.batchCalls++
	a.batchIDs = a.batchIDs[:0]
	for _, task := range tasks {
		a.batchIDs = append(a.batchIDs, task.GetUpstreamTaskID())
	}
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewReader([]byte(`{}`)))}, nil
}
func (a *batchPollingAdaptor) ParseBatchResult(_ []*model.Task, _ *http.Response, _ []byte) (map[string]*BatchTaskResult, error) {
	if a.results != nil {
		return a.results, nil
	}
	results := make(map[string]*BatchTaskResult, len(a.batchIDs))
	for _, taskID := range a.batchIDs {
		results[taskID] = &BatchTaskResult{TaskInfo: relaycommon.TaskInfo{TaskID: taskID, Status: model.TaskStatusInProgress, Url: "https://example.com/result"}}
	}
	return results, nil
}

func (a *taskPollingFetchAdaptor) Init(info *relaycommon.RelayInfo) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.initInfo = info
}
func (a *taskPollingFetchAdaptor) initChannelMeta() *relaycommon.ChannelMeta {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.initInfo == nil {
		return nil
	}
	return a.initInfo.ChannelMeta
}

func (a *taskPollingFetchAdaptor) FetchTask(_ string, _ string, task *model.Task, _ string) (*http.Response, error) {
	taskID := ""
	if task != nil {
		taskID = task.GetUpstreamTaskID()
	}
	if taskID == a.blockTaskID && a.releaseBlock != nil {
		a.blockOnce.Do(func() {
			if a.blockStarted != nil {
				close(a.blockStarted)
			}
		})
		<-a.releaseBlock
	}

	a.mu.Lock()
	a.taskIDs = append(a.taskIDs, taskID)
	a.mu.Unlock()
	if a.fetched != nil {
		select {
		case a.fetched <- taskID:
		default:
		}
	}

	response := taskdto.TaskResponse[model.Task]{
		Code: taskdto.TaskSuccessCode,
		Data: model.Task{
			TaskID:   taskID,
			Status:   model.TaskStatusInProgress,
			Progress: "30%",
		},
	}
	responseBody, err := common.Marshal(response)
	if err != nil {
		return nil, err
	}
	return &http.Response{
		StatusCode: http.StatusOK,
		Body:       io.NopCloser(bytes.NewReader(responseBody)),
	}, nil
}

func (a *taskPollingFetchAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}

func (a *taskPollingFetchAdaptor) AdjustBillingOnComplete(_ *model.Task, _ *relaycommon.TaskInfo) int {
	return 0
}

func (a *taskPollingFetchAdaptor) fetchCount() int {
	a.mu.Lock()
	defer a.mu.Unlock()
	return len(a.taskIDs)
}

func (a *taskPollingFetchAdaptor) fetchedTaskIDs() []string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]string(nil), a.taskIDs...)
}

func TestRedactVideoResponseBodyPreservesPollingPayloadShape(t *testing.T) {
	rawVideo := strings.Repeat("a", 300)
	body, err := common.Marshal(map[string]any{
		"done": true,
		"name": "operations/provider-task",
		"response": map[string]any{
			"bytesBase64Encoded": "secret-bytes",
			"video":              rawVideo,
			"videos": []any{
				map[string]any{
					"bytesBase64Encoded": "other-secret-bytes",
					"mimeType":           "video/mp4",
					"uri":                "https://media.example/video.mp4",
				},
			},
		},
	})
	require.NoError(t, err)

	var stored map[string]any
	require.NoError(t, common.Unmarshal(redactVideoResponseBody(body), &stored))
	assert.Equal(t, true, stored["done"])
	assert.Equal(t, "operations/provider-task", stored["name"])
	response, ok := stored["response"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, response, "bytesBase64Encoded")
	assert.Equal(t, strings.Repeat("a", 256)+"...", response["video"])
	videos, ok := response["videos"].([]any)
	require.True(t, ok)
	require.Len(t, videos, 1)
	video, ok := videos[0].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, video, "bytesBase64Encoded")
	assert.Equal(t, "video/mp4", video["mimeType"])
	assert.Equal(t, "https://media.example/video.mp4", video["uri"])
}

func TestRedactVideoResponseBodyDropsInteractionInlineVideo(t *testing.T) {
	body := []byte(`{"id":"int_1","status":"completed","steps":[{"type":"model_output","content":[{"type":"video","mime_type":"video/mp4","data":"` + strings.Repeat("a", 1024) + `"},{"type":"text","text":"done"}]}]}`)

	var stored map[string]any
	require.NoError(t, common.Unmarshal(redactVideoResponseBody(body), &stored))
	content := stored["steps"].([]any)[0].(map[string]any)["content"].([]any)
	assert.Equal(t, map[string]any{"type": "video", "mime_type": "video/mp4"}, content[0])
	assert.Equal(t, "done", content[1].(map[string]any)["text"])
}

func TestRedactVideoResponseBodyKeepsUntouchedBytes(t *testing.T) {
	body := []byte(`{"name":"op","response":{"videos":[{"uri":"u","bytesBase64Encoded":"x"}],"durationSeconds":8.0,"bytesBase64Encoded":"y"},"done":true}`)

	assert.Equal(t, `{"name":"op","response":{"videos":[{"uri":"u"}],"durationSeconds":8.0},"done":true}`, string(redactVideoResponseBody(body)))
}

func seedTaskPollingChannel(t *testing.T, id int, disableSleep bool) {
	t.Helper()
	ch := &model.Channel{
		Id:     id,
		Type:   constant.ChannelTypeKling,
		Name:   "polling_channel",
		Key:    "sk-test",
		Status: common.ChannelStatusEnabled,
	}
	if disableSleep {
		ch.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	}
	require.NoError(t, model.DB.Create(ch).Error)
}

func seedPollingTask(t *testing.T, channelID int, publicID string, upstreamID string) *model.Task {
	t.Helper()
	task := &model.Task{
		TaskID:    publicID,
		Platform:  constant.TaskPlatform("kling"),
		UserId:    1,
		ChannelId: channelID,
		Action:    constant.TaskActionImageToVideo,
		Status:    model.TaskStatusInProgress,
		Progress:  "30%",
		CreatedAt: time.Now().Unix(),
		UpdatedAt: time.Now().Unix(),
		PrivateData: model.TaskPrivateData{
			UpstreamTaskID: upstreamID,
		},
	}
	require.NoError(t, model.DB.Create(task).Error)
	return task
}

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateVideoTasksDefaultSleepWaitsBetweenTasks(t *testing.T) {
	truncate(t)

	const channelID = 101
	seedTaskPollingChannel(t, channelID, false)
	first := seedPollingTask(t, channelID, "task_public_1", "upstream_1")
	second := seedPollingTask(t, channelID, "task_public_2", "upstream_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]*model.Task{
		channelID: {first, second},
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.Equal(t, 1, adaptor.fetchCount())
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestPollingPassesExecutingChannelTypeToAdaptor(t *testing.T) {
	truncate(t)
	const channelID = 112
	baseURL := "https://gateway.example"
	gateway := &model.Channel{Id: channelID, Type: constant.ChannelTypeNewAPI, Name: "gateway", Key: "sk-gateway", Status: common.ChannelStatusEnabled, BaseURL: &baseURL}
	gateway.HeaderOverride = common.GetPointer(`{"X-API-Key":"{api_key}"}`)
	gateway.SetOtherSettings(dto.ChannelOtherSettings{DisableTaskPollingSleep: true})
	require.NoError(t, model.DB.Create(gateway).Error)
	task := seedPollingTask(t, channelID, "task_gateway", "upstream_gateway")
	taskChannels := map[int][]*model.Task{channelID: {task}}

	perTask := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return perTask }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })
	require.NoError(t, UpdateVideoTasks(context.Background(), constant.TaskPlatform("kling"), taskChannels))
	meta := perTask.initChannelMeta()
	require.NotNil(t, meta, "per-task polling initializes the adaptor with channel metadata")
	assert.Equal(t, constant.ChannelTypeNewAPI, meta.ChannelType, "the adaptor derives the upstream kind from the channel type")
	assert.Equal(t, channelID, meta.ChannelId)
	assert.Equal(t, baseURL, meta.ChannelBaseUrl)
	assert.Equal(t, map[string]any{"X-API-Key": "{api_key}"}, meta.HeadersOverride)

	batch := &batchPollingAdaptor{}
	require.NoError(t, UpdateBatchTasks(context.Background(), batch, taskChannels))
	meta = batch.initChannelMeta()
	require.NotNil(t, meta, "batch polling initializes the adaptor with channel metadata")
	assert.Equal(t, constant.ChannelTypeNewAPI, meta.ChannelType)
	assert.Equal(t, channelID, meta.ChannelId)
	assert.Equal(t, baseURL, meta.ChannelBaseUrl)
	assert.Equal(t, map[string]any{"X-API-Key": "{api_key}"}, meta.HeadersOverride)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestDispatchPlatformUpdateUsesFetchMode(t *testing.T) {
	truncate(t)
	const channelID = 109
	seedTaskPollingChannel(t, channelID, true)
	task := seedPollingTask(t, channelID, "task_batch", "upstream_batch")
	taskChannels := map[int][]*model.Task{channelID: {task}}

	batch := &batchPollingAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return batch }
	DispatchPlatformUpdate(context.Background(), "batch-plugin", taskChannels)
	assert.Equal(t, 1, batch.batchCalls)
	assert.Equal(t, 0, batch.fetchCount())
	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.Equal(t, "https://example.com/result", persisted.GetResultURL())

	perTask := &taskPollingFetchAdaptor{}
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return perTask }
	DispatchPlatformUpdate(context.Background(), "per-task-plugin", taskChannels)
	assert.Equal(t, 1, perTask.fetchCount())

	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return nil }
	assert.NotPanics(t, func() { DispatchPlatformUpdate(context.Background(), "missing-plugin", taskChannels) })
	GetTaskAdaptorFunc = previousFactory
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateBatchTasksSettlesTieredUsageForTerminalStates(t *testing.T) {
	testCases := []struct {
		name        string
		status      model.TaskStatus
		units       float64
		actualQuota int
	}{
		{name: "success with usage", status: model.TaskStatusSuccess, units: 3, actualQuota: 3_000},
		{name: "failure with usage", status: model.TaskStatusFailure, units: 3, actualQuota: 0},
		{name: "success with zero usage", status: model.TaskStatusSuccess, units: 0, actualQuota: 0},
		{name: "failure with zero usage", status: model.TaskStatusFailure, units: 0, actualQuota: 0},
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)

			const userID, tokenID, channelID = 41, 41, 141
			const initialQuota, preConsumedQuota = 10_000, 5_000
			const tokenRemain = 8_000
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-batch-tiered", tokenRemain)
			seedTaskPollingChannel(t, channelID, true)

			expression := `tier("actual", u("units"))`
			task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
			task.TaskID = "task_batch_tiered_" + string(testCase.status)
			task.Platform = "batch-plugin"
			task.PrivateData.UpstreamTaskID = "upstream_batch_tiered_" + string(testCase.status)
			task.SetData(map[string]any{"provider_payload": "must-be-preserved"})
			task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{
				ExprString:       expression,
				ExprHash:         billingexpr.ExprHashString(expression),
				GroupRatio:       1,
				QuotaPerUnit:     1_000,
				ExprVersion:      1,
				TaskUsageBilling: true,
			}
			require.NoError(t, model.DB.Create(task).Error)

			upstreamID := task.GetUpstreamTaskID()
			reason := ""
			if testCase.status == model.TaskStatusFailure {
				reason = "upstream failed"
			}
			result := &BatchTaskResult{TaskInfo: relaycommon.TaskInfo{
				TaskID:     upstreamID,
				Status:     string(testCase.status),
				Reason:     reason,
				UsageFacts: map[string]any{"units": testCase.units},
			}}
			adaptor := &batchPollingAdaptor{results: map[string]*BatchTaskResult{upstreamID: result}}
			taskChannels := map[int][]*model.Task{channelID: {task}}

			require.NoError(t, UpdateBatchTasks(context.Background(), adaptor, taskChannels))

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.Equal(t, testCase.status, persisted.Status)
			assert.Equal(t, testCase.actualQuota, persisted.Quota)
			var persistedData map[string]any
			require.NoError(t, common.Unmarshal(persisted.Data, &persistedData))
			assert.Equal(t, "must-be-preserved", persistedData["provider_payload"])
			assert.Equal(t, initialQuota+(preConsumedQuota-testCase.actualQuota), getUserQuota(t, userID))
			assert.Equal(t, tokenRemain+(preConsumedQuota-testCase.actualQuota), getTokenRemainQuota(t, tokenID))
			assert.Equal(t, int64(1), countLogs(t))
			if testCase.status == model.TaskStatusFailure {
				log := getLastLog(t)
				require.NotNil(t, log)
				assert.Equal(t, model.LogTypeRefund, log.Type)
			}

			// A duplicate terminal response must not settle the same task twice.
			require.NoError(t, UpdateBatchTasks(context.Background(), adaptor, taskChannels))
			assert.Equal(t, initialQuota+(preConsumedQuota-testCase.actualQuota), getUserQuota(t, userID))
			assert.Equal(t, int64(1), countLogs(t))
		})
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateBatchTasksRefundsFailedTieredTask(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 43, 43, 143
	const initialQuota, preConsumedQuota, tokenRemain = 10_000, 5_000, 8_000
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-batch-tiered-refund", tokenRemain)
	seedTaskPollingChannel(t, channelID, true)

	expression := `tier("actual", u("units"))`
	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_batch_tiered_refund"
	task.Platform = "batch-plugin"
	task.PrivateData.UpstreamTaskID = "upstream_batch_tiered_refund"
	task.PrivateData.BillingContext.TieredSnapshot = &billingexpr.BillingSnapshot{
		ExprString:       expression,
		ExprHash:         billingexpr.ExprHashString(expression),
		GroupRatio:       1,
		QuotaPerUnit:     1_000,
		ExprVersion:      1,
		TaskUsageBilling: true,
		UsageFacts:       map[string]any{"units": float64(5)},
		EstimatedTier:    "actual",
	}
	require.NoError(t, model.DB.Create(task).Error)

	upstreamID := task.GetUpstreamTaskID()
	adaptor := &batchPollingAdaptor{results: map[string]*BatchTaskResult{
		upstreamID: {TaskInfo: relaycommon.TaskInfo{
			TaskID:     upstreamID,
			Status:     model.TaskStatusFailure,
			Reason:     "upstream failed",
			UsageFacts: map[string]any{"units": float64(5)},
		}},
	}}
	require.NoError(t, UpdateBatchTasks(context.Background(), adaptor, map[int][]*model.Task{channelID: {task}}))

	var persisted model.Task
	require.NoError(t, model.DB.First(&persisted, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, persisted.Status)
	assert.Zero(t, persisted.Quota)
	assert.Equal(t, initialQuota+preConsumedQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+preConsumedQuota, getTokenRemainQuota(t, tokenID))

	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, preConsumedQuota, log.Quota)
	var other map[string]any
	require.NoError(t, common.UnmarshalJsonStr(log.Other, &other))
	assert.Equal(t, "tiered_expr", other["billing_mode"])
	assert.Equal(t, "actual", other["matched_tier"])
	facts, ok := other["usage_facts"].(map[string]any)
	require.True(t, ok)
	assert.Equal(t, map[string]any{"units": float64(5)}, facts)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateBatchTasksRefundsFailedTaskWithoutUsageSettlement(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 42, 42, 142
	const initialQuota, preConsumedQuota, tokenRemain = 10_000, 4_000, 7_000
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-batch-refund", tokenRemain)
	seedTaskPollingChannel(t, channelID, true)

	task := makeTask(userID, channelID, preConsumedQuota, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_batch_refund"
	task.Platform = "batch-plugin"
	task.Properties.OriginModelName = "missing-batch-token-price"
	task.PrivateData.UpstreamTaskID = "upstream_batch_refund"
	task.PrivateData.BillingContext.OriginModelName = "missing-batch-token-price"
	require.NoError(t, model.DB.Create(task).Error)

	upstreamID := task.GetUpstreamTaskID()
	adaptor := &batchPollingAdaptor{results: map[string]*BatchTaskResult{
		upstreamID: {TaskInfo: relaycommon.TaskInfo{TaskID: upstreamID, Status: model.TaskStatusFailure, Reason: "upstream failed", TotalTokens: 123}},
	}}
	require.NoError(t, UpdateBatchTasks(context.Background(), adaptor, map[int][]*model.Task{channelID: {task}}))

	assert.Equal(t, initialQuota+preConsumedQuota, getUserQuota(t, userID))
	assert.Equal(t, tokenRemain+preConsumedQuota, getTokenRemainQuota(t, tokenID))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateVideoTasksCanSkipPollingSleepPerChannel(t *testing.T) {
	truncate(t)

	const channelID = 102
	seedTaskPollingChannel(t, channelID, true)
	first := seedPollingTask(t, channelID, "task_public_3", "upstream_3")
	second := seedPollingTask(t, channelID, "task_public_4", "upstream_4")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 500*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]*model.Task{
		channelID: {first, second},
	})

	require.NoError(t, err)
	assert.Equal(t, 2, adaptor.fetchCount())
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateVideoTasksDefaultSleepDoesNotBlockOtherChannels(t *testing.T) {
	truncate(t)

	const firstChannelID = 201
	const secondChannelID = 202
	seedTaskPollingChannel(t, firstChannelID, false)
	seedTaskPollingChannel(t, secondChannelID, false)
	firstChannelFirst := seedPollingTask(t, firstChannelID, "task_public_5", "upstream_a_1")
	firstChannelSecond := seedPollingTask(t, firstChannelID, "task_public_6", "upstream_a_2")
	secondChannelFirst := seedPollingTask(t, secondChannelID, "task_public_7", "upstream_b_1")
	secondChannelSecond := seedPollingTask(t, secondChannelID, "task_public_8", "upstream_b_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]*model.Task{
		firstChannelID:  {firstChannelFirst, firstChannelSecond},
		secondChannelID: {secondChannelFirst, secondChannelSecond},
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ElementsMatch(t, []string{"upstream_a_1", "upstream_b_1"}, adaptor.fetchedTaskIDs())
}

/* APIDUO:task-lifecycle:END */

func TestUpdateVideoTasksSlowChannelDoesNotBlockOtherChannels(t *testing.T) {
	truncate(t)

	const slowChannelID = 251
	const fastChannelID = 252
	seedTaskPollingChannel(t, slowChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	slowTask := seedPollingTask(t, slowChannelID, "task_public_slow", "upstream_slow_1")
	fastFirst := seedPollingTask(t, fastChannelID, "task_public_fast_1", "upstream_fast_parallel_1")
	fastSecond := seedPollingTask(t, fastChannelID, "task_public_fast_2", "upstream_fast_parallel_2")

	adaptor := &taskPollingFetchAdaptor{
		fetched:      make(chan string, 4),
		blockTaskID:  slowTask.GetUpstreamTaskID(),
		blockStarted: make(chan struct{}),
		releaseBlock: make(chan struct{}),
	}
	var releaseOnce sync.Once
	releaseBlockedTask := func() {
		releaseOnce.Do(func() {
			close(adaptor.releaseBlock)
		})
	}
	t.Cleanup(releaseBlockedTask)
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	/* APIDUO:log-rotation-race:BEGIN */
	// 这些 ID 必须在 worker 启动前取好：UpdateVideoTasks 会把 terminal 结果
	// 写回这几个 *Task，之后再读它们的字段就是与被测代码并发访问同一块内存。
	slowID := slowTask.GetUpstreamTaskID()
	fastFirstID, fastSecondID := fastFirst.GetUpstreamTaskID(), fastSecond.GetUpstreamTaskID()

	errCh := make(chan error, 1)
	gopool.Go(func() {
		errCh <- UpdateVideoTasks(context.Background(), constant.TaskPlatform("kling"), map[int][]*model.Task{
			slowChannelID: {slowTask},
			fastChannelID: {fastFirst, fastSecond},
		})
	})
	/* APIDUO:log-rotation-race:END */

	select {
	case <-adaptor.blockStarted:
	case <-time.After(500 * time.Millisecond):
		t.Fatal("slow channel did not start blocking")
	}

	/* APIDUO:log-rotation-race:BEGIN */
	// worker 会回写这些 Task 指针的字段，这里只能比较事先取好的 ID。
	// 在 Eventually 里现调 GetUpstreamTaskID() 就是与被测代码并发读同一块内存。
	require.Eventually(t, func() bool {
		fetchedTaskIDs := adaptor.fetchedTaskIDs()
		return len(fetchedTaskIDs) == 2 &&
			fetchedTaskIDs[0] == fastFirstID &&
			fetchedTaskIDs[1] == fastSecondID
	}, 500*time.Millisecond, 10*time.Millisecond)

	releaseBlockedTask()
	require.NoError(t, <-errCh)
	assert.ElementsMatch(t, []string{
		slowID,
		fastFirstID,
		fastSecondID,
	}, adaptor.fetchedTaskIDs())
	/* APIDUO:log-rotation-race:END */
}

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateVideoTasksMixedChannelSleepSettings(t *testing.T) {
	truncate(t)

	const sleepyChannelID = 301
	const fastChannelID = 302
	seedTaskPollingChannel(t, sleepyChannelID, false)
	seedTaskPollingChannel(t, fastChannelID, true)
	sleepyFirst := seedPollingTask(t, sleepyChannelID, "task_public_9", "upstream_sleepy_1")
	sleepySecond := seedPollingTask(t, sleepyChannelID, "task_public_10", "upstream_sleepy_2")
	fastFirst := seedPollingTask(t, fastChannelID, "task_public_11", "upstream_fast_1")
	fastSecond := seedPollingTask(t, fastChannelID, "task_public_12", "upstream_fast_2")

	adaptor := &taskPollingFetchAdaptor{}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()

	err := UpdateVideoTasks(ctx, constant.TaskPlatform("kling"), map[int][]*model.Task{
		sleepyChannelID: {sleepyFirst, sleepySecond},
		fastChannelID:   {fastFirst, fastSecond},
	})

	require.ErrorIs(t, err, context.DeadlineExceeded)
	assert.ElementsMatch(t, []string{"upstream_sleepy_1", "upstream_fast_1", "upstream_fast_2"}, adaptor.fetchedTaskIDs())
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateSunoTasksStalePollsRefundExactlyOnce(t *testing.T) {
	truncate(t)

	const userID, tokenID, channelID = 401, 401, 401
	const initialUserQuota, initialTokenQuota, taskQuota = 10_000, 6_000, 2_500
	const publicTaskID, upstreamTaskID = "suno_public_refund_once", "suno_upstream_refund_once"

	seedUser(t, userID, initialUserQuota)
	seedToken(t, tokenID, userID, "sk-suno-refund-once", initialTokenQuota)
	baseURL := "https://suno.invalid"
	require.NoError(t, model.DB.Create(&model.Channel{
		Id:      channelID,
		Type:    constant.ChannelTypeSunoAPI,
		Name:    "suno_refund_once",
		Key:     "sk-suno-channel",
		Status:  common.ChannelStatusEnabled,
		BaseURL: &baseURL,
	}).Error)

	task := makeTask(userID, channelID, taskQuota, tokenID, BillingSourceWallet, 0)
	task.TaskID = publicTaskID
	task.Platform = constant.TaskPlatformSuno
	task.Status = model.TaskStatusInProgress
	task.Progress = "50%"
	task.SubmitTime = time.Now().Unix()
	task.PrivateData.UpstreamTaskID = upstreamTaskID
	require.NoError(t, model.DB.Create(task).Error)

	var firstPollTask model.Task
	var staleSecondPollTask model.Task
	require.NoError(t, model.DB.First(&firstPollTask, task.ID).Error)
	require.NoError(t, model.DB.First(&staleSecondPollTask, task.ID).Error)

	adaptor := &batchPollingAdaptor{results: map[string]*BatchTaskResult{
		upstreamTaskID: {TaskInfo: relaycommon.TaskInfo{
			TaskID: upstreamTaskID,
			Status: model.TaskStatusFailure,
			Reason: "upstream failed",
		}},
	}}
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	require.NoError(t, updateBatchTasks(context.Background(), adaptor, channelID, []*model.Task{&firstPollTask}))
	require.NoError(t, updateBatchTasks(context.Background(), adaptor, channelID, []*model.Task{&staleSecondPollTask}))

	var reloaded model.Task
	require.NoError(t, model.DB.First(&reloaded, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloaded.Status)
	assert.Zero(t, reloaded.Quota)
	assert.Equal(t, initialUserQuota+taskQuota, getUserQuota(t, userID))
	assert.Equal(t, initialTokenQuota+taskQuota, getTokenRemainQuota(t, tokenID))
	assert.Equal(t, int64(1), countLogs(t))
}

/* APIDUO:task-lifecycle:END */

func TestRunTaskPollingOnceDoesNotRefundHistoricalFailedTask(t *testing.T) {
	truncate(t)

	const userID, initialQuota, taskQuota = 402, 10_000, 1_200
	seedUser(t, userID, initialQuota)

	task := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	task.TaskID = "historical_failed_already_refunded"
	task.Status = model.TaskStatusFailure
	task.Progress = "100%"
	task.SubmitTime = time.Now().Add(-90 * 24 * time.Hour).Unix()
	task.UpdatedAt = time.Now().Add(-time.Minute).Unix()
	require.NoError(t, model.DB.Create(task).Error)

	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor {
		return &taskPollingFetchAdaptor{}
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	summary := RunTaskPollingOnce(context.Background(), nil)

	assert.Zero(t, summary.UnfinishedTasks)
	assert.Equal(t, initialQuota, getUserQuota(t, userID))
	assert.Equal(t, taskQuota, getTaskQuota(t, task.ID))
	assert.Equal(t, int64(0), countLogs(t))
}

/* APIDUO:task-lifecycle:BEGIN */
func TestPollingMissingUpstreamIDWithoutBillingContext(t *testing.T) {
	previousLimit, previousFactory := constant.TaskQueryLimit, GetTaskAdaptorFunc
	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 0 // Exercise the missing-ID path even for historical rows.
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })
	constant.TaskQueryLimit = 1
	GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return nil }
	t.Cleanup(func() { constant.TaskQueryLimit, GetTaskAdaptorFunc = previousLimit, previousFactory })

	for _, tc := range []struct {
		name       string
		submitTime int64
		reserved   int
		refund     int
		reason     string
	}{
		{"with precharge", model.TaskRefundLegacyCutoff, 100, 100, "Missing upstream task ID"},
		{"without precharge", common.GetTimestamp(), 0, 0, "Missing upstream task ID"},
		{"historical precharge", model.TaskRefundLegacyCutoff - 1, 100, 0, "Task timed out (a task left by the old system is not refunded; contact the administrator)"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			truncate(t)
			const userID, startingBalance = 529, 700
			seedUser(t, userID, startingBalance-tc.reserved)
			task := &model.Task{
				Platform:   "kling",
				Action:     constant.TaskActionTextToVideo,
				Status:     model.TaskStatusInProgress,
				SubmitTime: tc.submitTime,
				UserId:     userID,
				Quota:      tc.reserved,
			}
			require.NoError(t, model.DB.Create(task).Error)

			summary := RunTaskPollingOnce(t.Context(), nil)
			assert.Equal(t, 1, summary.NullTasksFailed)
			var stored model.Task
			require.NoError(t, model.DB.First(&stored, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusFailure, stored.Status)
			assert.Equal(t, tc.reason, stored.FailReason)
			assert.Zero(t, stored.Quota)
			assert.Equal(t, startingBalance-tc.reserved+tc.refund, getUserQuota(t, userID))
			if tc.refund == 0 {
				assert.Zero(t, countLogs(t))
				return
			}
			require.EqualValues(t, 1, countLogs(t))
			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, model.LogTypeRefund, log.Type)
			assert.Equal(t, tc.refund, log.Quota)
		})
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestPollingSettlementWithoutAdaptorKeepsPrecharge(t *testing.T) {
	task := &model.Task{Status: model.TaskStatusSuccess, Quota: 100}
	settled := settleTaskBillingOnComplete(t.Context(), nil, task, &relaycommon.TaskInfo{})
	assert.False(t, settled)
	assert.Equal(t, 100, task.Quota)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestReportedPollingFailureHonorsLegacyCutoff(t *testing.T) {
	for _, mode := range []string{"batch", "per_task"} {
		t.Run(mode, func(t *testing.T) {
			truncate(t)
			const userID, reserved = 540, 100
			seedUser(t, userID, 600)
			task := makeTask(userID, 100, reserved, 0, BillingSourceWallet, 0)
			task.SubmitTime = model.TaskRefundLegacyCutoff - 1
			task.PrivateData.PendingFailureAt = task.SubmitTime
			require.NoError(t, model.DB.Create(task).Error)
			result := relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "upstream failed"}
			if mode == "batch" {
				adaptor := &scriptedBatchPollingAdaptor{results: map[string]*BatchTaskResult{
					task.TaskID: {TaskInfo: result, SubmitTime: model.TaskRefundLegacyCutoff},
				}}
				require.NoError(t, pollTaskBatch(t.Context(), adaptor, task.ChannelId, "", "", "", []*model.Task{task}))
			} else {
				adaptor := &scriptedPollingAdaptor{parse: &result}
				ch := &model.Channel{Id: task.ChannelId, Type: constant.ChannelTypeKling}
				require.NoError(t, updateVideoSingleTask(t.Context(), adaptor, ch, task))
			}
			var stored model.Task
			require.NoError(t, model.DB.First(&stored, task.ID).Error)
			assert.EqualValues(t, model.TaskStatusFailure, stored.Status)
			assert.Contains(t, stored.FailReason, "old system")
			assert.Zero(t, stored.Quota)
			assert.Equal(t, 600, getUserQuota(t, userID))
			assert.Zero(t, countLogs(t))
		})
	}
}

/* APIDUO:task-lifecycle:END */

func TestRunTaskPollingOnceContinuesAtFullProgress(t *testing.T) {
	previousLimit := constant.TaskQueryLimit
	constant.TaskQueryLimit = 100
	t.Cleanup(func() { constant.TaskQueryLimit = previousLimit })
	for _, action := range []string{constant.TaskActionTextToVideo, constant.TaskActionImageToVideo} {
		for _, progress := range []string{"99%", "100%"} {
			for _, terminal := range []string{model.TaskStatusSuccess, model.TaskStatusFailure} {
				t.Run(action+"/"+progress+"/"+terminal, func(t *testing.T) {
					truncate(t)
					const channelID, userID, initialQuota, taskQuota = 405, 405, 10_000, 1_200
					seedUser(t, userID, initialQuota)
					seedTaskPollingChannel(t, channelID, true)
					task := seedPollingTask(t, channelID, "task_progress", "upstream_progress")
					task.Action = action
					task.UserId = userID
					task.Quota = taskQuota
					task.SubmitTime = time.Now().Unix()
					require.NoError(t, model.DB.Save(task).Error)
					adaptor := &scriptedPollingAdaptor{parse: &relaycommon.TaskInfo{
						TaskID: task.GetUpstreamTaskID(), Status: model.TaskStatusInProgress, Progress: progress,
					}}
					previousFactory := GetTaskAdaptorFunc
					GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return adaptor }
					t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

					assert.Equal(t, 1, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
					var persisted model.Task
					require.NoError(t, model.DB.First(&persisted, task.ID).Error)
					assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
					assert.Equal(t, progress, persisted.Progress)
					assert.Zero(t, persisted.FinishTime)
					assert.Equal(t, initialQuota, getUserQuota(t, userID))
					assert.Zero(t, countLogs(t))
					require.True(t, model.HasUnfinishedSyncTasks(), "the scheduler must run again even at 100%")

					adaptor.parse = &relaycommon.TaskInfo{TaskID: task.GetUpstreamTaskID(), Status: terminal, Progress: "100%"}
					if terminal == model.TaskStatusFailure {
						adaptor.parse.Reason = "upstream finalization failed"
						// APIDUO:poll-failure-confirm:BEGIN
						// 上游报 failure 不等于任务真的结束：包装层自己回源失败时也会
						// 回 failure，而背后的生成往往还在跑。第一次只记下理由并保持
						// 原状态，第二次仍报失败才落终态。
						assert.Equal(t, 1, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
						require.NoError(t, model.DB.First(&persisted, task.ID).Error)
						assert.EqualValues(t, model.TaskStatusInProgress, persisted.Status)
						assert.Zero(t, persisted.FinishTime)
						assert.Equal(t, initialQuota, getUserQuota(t, userID))
						assert.Zero(t, countLogs(t))
						require.True(t, model.HasUnfinishedSyncTasks(), "an unconfirmed failure keeps the scheduler running")
						// APIDUO:poll-failure-confirm:END
					}
					assert.Equal(t, 1, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
					require.NoError(t, model.DB.First(&persisted, task.ID).Error)
					assert.EqualValues(t, terminal, persisted.Status)
					assert.NotZero(t, persisted.FinishTime)
					if terminal == model.TaskStatusFailure {
						assert.Zero(t, persisted.Quota)
						assert.Equal(t, initialQuota+taskQuota, getUserQuota(t, userID))
						assert.EqualValues(t, 1, countLogs(t))
					} else {
						assert.Equal(t, taskQuota, persisted.Quota)
						assert.Equal(t, initialQuota, getUserQuota(t, userID))
						assert.Zero(t, countLogs(t))
					}
					quota, logs := getUserQuota(t, userID), countLogs(t)
					assert.False(t, model.HasUnfinishedSyncTasks())
					assert.Zero(t, RunTaskPollingOnce(context.Background(), nil).UnfinishedTasks)
					assert.Equal(t, quota, getUserQuota(t, userID))
					assert.Equal(t, logs, countLogs(t), "terminal tasks must not be settled or refunded again")
				})
			}
		}
	}
}

func TestSweepTimedOutTasksHonorsRefundRolloutBoundary(t *testing.T) {
	truncate(t)

	const (
		userID          = 403
		initialQuota    = 10_000
		legacyTaskQuota = 1_800
		modernTaskQuota = 1_200
	)
	seedUser(t, userID, initialQuota)

	legacyTask := makeTask(userID, 0, legacyTaskQuota, 0, BillingSourceWallet, 0)
	legacyTask.TaskID = "legacy_timeout_without_refund"
	legacyTask.Progress = "50%"
	legacyTask.SubmitTime = 1771718399 // 2026-02-21 23:59:59 UTC
	require.NoError(t, model.DB.Create(legacyTask).Error)

	modernTask := makeTask(userID, 0, modernTaskQuota, 0, BillingSourceWallet, 0)
	modernTask.TaskID = "modern_timeout_with_refund"
	modernTask.Progress = "50%"
	modernTask.SubmitTime = 1771718400 // 2026-02-22 00:00:00 UTC
	require.NoError(t, model.DB.Create(modernTask).Error)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })

	sweepTimedOutTasks(context.Background())

	var reloadedLegacy model.Task
	var reloadedModern model.Task
	require.NoError(t, model.DB.First(&reloadedLegacy, legacyTask.ID).Error)
	require.NoError(t, model.DB.First(&reloadedModern, modernTask.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedLegacy.Status)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedModern.Status)
	assert.Zero(t, reloadedLegacy.Quota)
	assert.Zero(t, reloadedModern.Quota)
	assert.Contains(t, reloadedLegacy.FailReason, "old system")
	assert.Equal(t, "Task timed out", reloadedModern.FailReason)
	assert.Equal(t, initialQuota+modernTaskQuota, getUserQuota(t, userID))
	assert.Equal(t, int64(1), countLogs(t))
}

// TASK_TIMEOUT_MINUTES defaults to 72 hours, the longest a vendor keeps a
// task running (Ark can be configured to 72h, Vidu off-peak runs 48h).
func TestSweepTimedOutTasksAtTheDefaultDeadline(t *testing.T) {
	truncate(t)

	const userID, initialQuota, taskQuota = 404, 10_000, 1_500
	seedUser(t, userID, initialQuota)
	running := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	running.TaskID = "running_for_60_hours"
	running.Progress = "50%"
	running.SubmitTime = time.Now().Add(-60 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(running).Error)
	stuck := makeTask(userID, 0, taskQuota, 0, BillingSourceWallet, 0)
	stuck.TaskID = "running_for_73_hours"
	stuck.Progress = "100%"
	stuck.SubmitTime = time.Now().Add(-73 * time.Hour).Unix()
	require.NoError(t, model.DB.Create(stuck).Error)

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 4320
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })

	sweepTimedOutTasks(context.Background())

	var reloadedRunning, reloadedStuck model.Task
	require.NoError(t, model.DB.First(&reloadedRunning, running.ID).Error)
	require.NoError(t, model.DB.First(&reloadedStuck, stuck.ID).Error)
	assert.NotEqualValues(t, model.TaskStatusFailure, reloadedRunning.Status)
	assert.Equal(t, taskQuota, reloadedRunning.Quota)
	assert.EqualValues(t, model.TaskStatusFailure, reloadedStuck.Status)
	assert.Equal(t, "Task timed out", reloadedStuck.FailReason)
	assert.Equal(t, initialQuota+taskQuota, getUserQuota(t, userID))
	assert.Zero(t, reloadedStuck.Quota)
	sweepTimedOutTasks(context.Background())
	assert.Equal(t, initialQuota+taskQuota, getUserQuota(t, userID))
	assert.EqualValues(t, 1, countLogs(t), "a timed out task is refunded only once")
}

type scriptedPollingAdaptor struct {
	statusCode int
	body       []byte
	fetchErr   error
	parse      *relaycommon.TaskInfo
	parseErr   error
	// APIDUO:multi-key-polling:BEGIN
	// gotKeys records the credential each FetchTask was called with, so a test
	// can assert which key a poll used.
	gotKeys []string
	// APIDUO:multi-key-polling:END
}

func (a *scriptedPollingAdaptor) Init(*relaycommon.RelayInfo) {}

// APIDUO:multi-key-polling:BEGIN
func (a *scriptedPollingAdaptor) FetchTask(_ string, key string, _ *model.Task, _ string) (*http.Response, error) {
	a.gotKeys = append(a.gotKeys, key)
	// APIDUO:multi-key-polling:END
	if a.fetchErr != nil {
		return nil, a.fetchErr
	}
	code := a.statusCode
	if code == 0 {
		code = http.StatusOK
	}
	body := a.body
	if body == nil {
		body = []byte(`{}`)
	}
	return &http.Response{StatusCode: code, Body: io.NopCloser(bytes.NewReader(body))}, nil
}
func (a *scriptedPollingAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	if a.parseErr != nil {
		return nil, a.parseErr
	}
	if a.parse != nil {
		return a.parse, nil
	}
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}
func (a *scriptedPollingAdaptor) AdjustBillingOnComplete(*model.Task, *relaycommon.TaskInfo) int {
	return 0
}

type scriptedBatchPollingAdaptor struct {
	scriptedPollingAdaptor
	results map[string]*BatchTaskResult
}

func (a *scriptedBatchPollingAdaptor) FetchMode() string { return "batch" }

/* APIDUO:task-lifecycle:BEGIN */
func (a *scriptedBatchPollingAdaptor) FetchBatchTasks(_ string, key string, _ []*model.Task, _ string) (*http.Response, error) {
	return a.FetchTask("", key, nil, "")
}

/* APIDUO:task-lifecycle:END */
func (a *scriptedBatchPollingAdaptor) ParseBatchResult([]*model.Task, *http.Response, []byte) (map[string]*BatchTaskResult, error) {
	if a.parseErr != nil {
		return nil, a.parseErr
	}
	return a.results, nil
}

/* APIDUO:task-lifecycle:BEGIN */
type channelResultPollingAdaptor struct {
	scriptedBatchPollingAdaptor
	mode string
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func (a *channelResultPollingAdaptor) FetchMode() string { return a.mode }

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func (a *channelResultPollingAdaptor) Init(info *relaycommon.RelayInfo) {
	result := relaycommon.TaskInfo{TaskID: "shared-id", Status: model.TaskStatusSuccess, Url: info.ChannelBaseUrl + "/result.mp4"}
	a.parse = &result
	a.results = map[string]*BatchTaskResult{result.TaskID: {TaskInfo: result}}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
type httpBatchPollingAdaptor struct{ batchPollingAdaptor }

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func (*httpBatchPollingAdaptor) FetchBatchTasks(baseURL, key string, tasks []*model.Task, _ string) (*http.Response, error) {
	ids := make([]string, 0, len(tasks))
	for _, task := range tasks {
		ids = append(ids, task.GetUpstreamTaskID())
	}
	req, err := http.NewRequest(http.MethodPost, baseURL, strings.NewReader(strings.Join(ids, ",")))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return http.DefaultClient.Do(req)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func (*httpBatchPollingAdaptor) ParseBatchResult(_ []*model.Task, _ *http.Response, body []byte) (map[string]*BatchTaskResult, error) {
	var results map[string]*BatchTaskResult
	err := common.Unmarshal(body, &results)
	return results, err
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestBatchPollingIsolatesSubmissionKeys(t *testing.T) {
	useTaskRefundDatabase(t)
	var headers []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		header := r.Header.Get("Authorization")
		headers = append(headers, header)
		ids, err := io.ReadAll(r.Body)
		assert.NoError(t, err)
		wantIDs := "shared"
		if header == "Bearer key-one" {
			wantIDs = "shared,another"
		}
		assert.Equal(t, wantIDs, string(ids))
		progress := map[string]string{"Bearer key-one": "40%", "Bearer key-two": "80%"}[header]
		body, err := common.Marshal(map[string]*BatchTaskResult{
			"shared": {TaskInfo: relaycommon.TaskInfo{Status: model.TaskStatusInProgress, Progress: progress}},
		})
		assert.NoError(t, err)
		_, _ = w.Write(body)
	}))
	t.Cleanup(server.Close)
	channel := &model.Channel{Type: constant.ChannelTypeSunoAPI, Key: "key-one\nkey-two", BaseURL: &server.URL}
	channel.ChannelInfo.IsMultiKey = true
	require.NoError(t, model.DB.Create(channel).Error)
	first := seedPollingTask(t, channel.Id, "public-one", "shared")
	first.PrivateData.UpstreamKey = "key-one"
	first.PrivateData.MultiKeyFingerprint = model.MultiKeyFingerprint("key-one")
	require.NoError(t, model.DB.Save(first).Error)
	second := seedPollingTask(t, channel.Id, "public-two", "shared")
	second.PrivateData.MultiKeyFingerprint = model.MultiKeyFingerprint("key-two")
	require.NoError(t, model.DB.Save(second).Error)
	third := seedPollingTask(t, channel.Id, "public-three", "another")
	third.PrivateData.UpstreamKey = "retired"
	third.PrivateData.UpstreamKeyAt = time.Now().Add(-25 * time.Hour).Unix()
	third.PrivateData.MultiKeyFingerprint = model.MultiKeyFingerprint("key-one")
	require.NoError(t, model.DB.Save(third).Error)

	require.NoError(t, updateBatchTasks(t.Context(), &httpBatchPollingAdaptor{}, channel.Id, model.GetAllUnFinishSyncTasks(3)))
	server.Close()
	assert.ElementsMatch(t, []string{"Bearer key-one", "Bearer key-two"}, headers)
	for task, progress := range map[*model.Task]string{first: "40%", second: "80%"} {
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, task.ID).Error)
		assert.Equal(t, progress, stored.Progress, task.TaskID)
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestBatchPollingKeepsAccountAndFallbackCredentials(t *testing.T) {
	truncate(t)
	channel := &model.Channel{Key: "account-one-config\naccount-two-config"}
	require.NoError(t, model.DB.Create(channel).Error)
	var tasks []*model.Task
	for _, row := range []struct{ id, account, key string }{
		{"one", "account-one", "old-one"}, {"two", "account-two", "old-two"},
		{"three", "account-one", "new-one"}, {"unbound", "", ""},
	} {
		task := seedPollingTask(t, channel.Id, row.id, row.id)
		task.PrivateData.CredentialAccount = row.account
		task.PrivateData.UpstreamKey = row.key
		tasks = append(tasks, task)
	}
	adaptor := &scriptedBatchPollingAdaptor{}
	require.NoError(t, updateBatchTasks(t.Context(), adaptor, channel.Id, tasks))
	assert.Equal(t, []string{channel.Key, channel.Key, channel.Key}, adaptor.gotKeys)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestBatchPollingUnavailableCredentials(t *testing.T) {
	db := useTaskRefundDatabase(t)
	const quota = 900
	ch := &model.Channel{Key: "active-one\nactive-two"}
	ch.ChannelInfo.IsMultiKey = true
	require.NoError(t, db.Create(ch).Error)
	seedUser(t, 1, 5000)
	seedChargedAccounting(t, 1, ch.Id, 0, quota*2, 2)
	adaptor := &scriptedBatchPollingAdaptor{}
	for i, key := range []string{"expired", ""} {
		task := makeTask(1, ch.Id, quota, 0, BillingSourceWallet, 0)
		task.SubmitTime = model.TaskRefundLegacyCutoff - int64(i)
		task.PrivateData.UpstreamKey = key
		task.PrivateData.UpstreamKeyAt = time.Now().Add(-25 * time.Hour).Unix()
		require.NoError(t, db.Create(task).Error)
		require.NoError(t, updateBatchTasks(t.Context(), adaptor, ch.Id, []*model.Task{task}))
		var stored model.Task
		require.NoError(t, db.First(&stored, task.ID).Error)
		assert.EqualValues(t, model.TaskStatusFailure, stored.Status)
		if i == 0 {
			assert.Contains(t, stored.FailReason, "credential")
		}
		assert.Zero(t, stored.Quota)
	}
	assert.Empty(t, adaptor.gotKeys)
	assert.Equal(t, 5000+quota, getUserQuota(t, 1))
	assert.EqualValues(t, quota, getChannelUsedQuota(t, ch.Id))
	assert.EqualValues(t, 1, countLogs(t))
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestSingleTaskPollingRefusesSubstitutedCredential(t *testing.T) {
	db := useTaskRefundDatabase(t)
	const quota = 900
	ch := &model.Channel{Key: "active-one\nactive-two"}
	ch.ChannelInfo.IsMultiKey = true
	require.NoError(t, db.Create(ch).Error)
	seedUser(t, 1, 5000)
	seedChargedAccounting(t, 1, ch.Id, 0, quota, 1)

	task := makeTask(1, ch.Id, quota, 0, BillingSourceWallet, 0)
	task.Status = model.TaskStatusInProgress
	// The credential that submitted this task is no longer in the list. Falling
	// back to "some other key" would query another account's namespace and then
	// fail the task on a 404.
	task.PrivateData.MultiKeyFingerprint = model.MultiKeyFingerprint("retired-key")
	require.NoError(t, db.Create(task).Error)

	adaptor := &scriptedPollingAdaptor{}
	require.NoError(t, updateVideoSingleTask(t.Context(), adaptor, ch, task))
	assert.Empty(t, adaptor.gotKeys, "must not substitute another credential")

	var stored model.Task
	require.NoError(t, db.First(&stored, task.ID).Error)
	assert.EqualValues(t, model.TaskStatusFailure, stored.Status)
	assert.Contains(t, stored.FailReason, "credential")
	assert.Zero(t, stored.Quota)
	assert.Equal(t, 5000+quota, getUserQuota(t, 1))
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestBatchPollPreservesLocalRefundDate(t *testing.T) {
	db := useTaskRefundDatabase(t)
	const quota = 900
	seedUser(t, 1, 5000)
	seedChannel(t, 1)
	seedChargedAccounting(t, 1, 1, 0, quota*3, 3)
	for _, tc := range []struct {
		local, upstream, want int64
	}{
		{model.TaskRefundLegacyCutoff - 1, model.TaskRefundLegacyCutoff, model.TaskRefundLegacyCutoff - 1},
		{model.TaskRefundLegacyCutoff, model.TaskRefundLegacyCutoff - 1, model.TaskRefundLegacyCutoff},
		{0, model.TaskRefundLegacyCutoff - 1, model.TaskRefundLegacyCutoff - 1},
	} {
		task := makeTask(1, 1, quota, 0, BillingSourceWallet, 0)
		task.SubmitTime = tc.local
		require.NoError(t, db.Create(task).Error)
		result := &BatchTaskResult{SubmitTime: tc.upstream, TaskInfo: relaycommon.TaskInfo{Status: model.TaskStatusInProgress}}
		adaptor := &batchPollingAdaptor{results: map[string]*BatchTaskResult{task.GetUpstreamTaskID(): result}}
		before := getUserQuota(t, 1)
		stale := *task
		for _, status := range []string{model.TaskStatusInProgress, model.TaskStatusFailure} {
			result.TaskInfo.Status = status
			require.NoError(t, pollTaskBatch(t.Context(), adaptor, 1, "", "", "", []*model.Task{task}))
			require.NoError(t, db.First(task, task.ID).Error)
			assert.Equal(t, tc.want, task.SubmitTime)
			if tc.local == 0 && status == model.TaskStatusInProgress {
				// A second poll started before the first one filled the local date.
				racing := &batchPollingAdaptor{results: map[string]*BatchTaskResult{task.GetUpstreamTaskID(): {
					SubmitTime: model.TaskRefundLegacyCutoff, TaskInfo: relaycommon.TaskInfo{Status: model.TaskStatusFailure},
				}}}
				require.NoError(t, pollTaskBatch(t.Context(), racing, 1, "", "", "", []*model.Task{&stale}))
				require.NoError(t, db.First(task, task.ID).Error)
				assert.Equal(t, tc.want, task.SubmitTime)
				assert.EqualValues(t, model.TaskStatusInProgress, task.Status)
			}
		}
		wantQuota := before
		if tc.want >= model.TaskRefundLegacyCutoff {
			wantQuota += quota
		}
		assert.Equal(t, wantQuota, getUserQuota(t, 1))
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestBatchPollingKeepsFirstDuplicate(t *testing.T) {
	for _, statusCode := range []int{http.StatusOK, http.StatusNotFound} {
		t.Run(http.StatusText(statusCode), func(t *testing.T) {
			truncate(t)
			first := seedPollingTask(t, 100, "public-first", "shared")
			second := seedPollingTask(t, 100, "public-dropped", "shared")
			adaptor := &scriptedBatchPollingAdaptor{scriptedPollingAdaptor: scriptedPollingAdaptor{statusCode: statusCode},
				results: map[string]*BatchTaskResult{"shared": {TaskInfo: relaycommon.TaskInfo{Status: model.TaskStatusSuccess}}}}

			var logs bytes.Buffer
			common.LogWriterMu.Lock()
			oldWriter := gin.DefaultErrorWriter
			gin.DefaultErrorWriter = &logs
			common.LogWriterMu.Unlock()
			t.Cleanup(func() {
				common.LogWriterMu.Lock()
				gin.DefaultErrorWriter = oldWriter
				common.LogWriterMu.Unlock()
			})
			require.NoError(t, pollTaskBatch(t.Context(), adaptor, 100, "", "key", "", []*model.Task{first, second}))
			assert.Regexp(t, `\[WARN\][^\n]*duplicate[^\n]*public-dropped`, logs.String())
			var storedFirst, storedSecond model.Task
			require.NoError(t, model.DB.First(&storedFirst, first.ID).Error)
			require.NoError(t, model.DB.First(&storedSecond, second.ID).Error)
			if statusCode == http.StatusOK {
				assert.EqualValues(t, model.TaskStatusSuccess, storedFirst.Status)
			} else {
				assert.EqualValues(t, model.TaskStatusFailure, storedFirst.Status)
			}
			assert.EqualValues(t, model.TaskStatusInProgress, storedSecond.Status)
			assert.Equal(t, "30%", storedSecond.Progress)
		})
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestRunTaskPollingOnceIsolatesSharedUpstreamID(t *testing.T) {
	previousLimit, previousFactory := constant.TaskQueryLimit, GetTaskAdaptorFunc
	constant.TaskQueryLimit = 2
	t.Cleanup(func() { constant.TaskQueryLimit, GetTaskAdaptorFunc = previousLimit, previousFactory })
	for _, mode := range []string{"batch", "per_task"} {
		t.Run(mode, func(t *testing.T) {
			truncate(t)
			GetTaskAdaptorFunc = func(constant.TaskPlatform) TaskPollingAdaptor { return &channelResultPollingAdaptor{mode: mode} }
			expectedURLs := make(map[int64]string)
			for _, name := range []string{"first", "second"} {
				base := "https://" + name + ".example"
				channel := &model.Channel{Type: constant.ChannelTypeKling, BaseURL: &base, Key: "sk-change-me", Status: common.ChannelStatusEnabled}
				require.NoError(t, model.DB.Create(channel).Error)
				task := &model.Task{
					TaskID: "public-" + name, Platform: "kling", ChannelId: channel.Id,
					Status: model.TaskStatusSubmitted, SubmitTime: time.Now().Unix(),
					PrivateData: model.TaskPrivateData{UpstreamTaskID: "shared-id"},
				}
				require.NoError(t, model.DB.Create(task).Error)
				expectedURLs[task.ID] = base + "/result.mp4"
			}

			summary := RunTaskPollingOnce(t.Context(), nil)
			require.Equal(t, 2, summary.UnfinishedTasks)
			require.Equal(t, 1, summary.PlatformsScanned)
			for id, url := range expectedURLs {
				var stored model.Task
				require.NoError(t, model.DB.First(&stored, id).Error)
				assert.EqualValues(t, model.TaskStatusSuccess, stored.Status, stored.TaskID)
				assert.Equal(t, url, stored.GetResultURL(), stored.TaskID)
			}
		})
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateVideoSingleTaskPollClassification(t *testing.T) {
	testCases := []struct {
		name          string
		statusCode    int
		fetchErr      error
		parse         *relaycommon.TaskInfo
		parseErr      error
		priorFailures int
		priorState    string
		maxFailures   int
		wantStatus    model.TaskStatus
		wantFailures  int
		wantRefund    bool
		wantReason    string
		wantState     string
		wantUnchanged bool
	}{
		{
			name:          "404 fails immediately and refunds",
			statusCode:    http.StatusNotFound,
			wantStatus:    model.TaskStatusFailure,
			wantRefund:    true,
			wantReason:    "Upstream task not found",
			wantUnchanged: false,
		},
		{
			name:          "401 increments without changing status",
			statusCode:    http.StatusUnauthorized,
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  1,
			wantUnchanged: true,
		},
		{
			name:          "429 reaches threshold and refunds",
			statusCode:    http.StatusTooManyRequests,
			priorFailures: 2,
			maxFailures:   3,
			wantStatus:    model.TaskStatusFailure,
			wantFailures:  3,
			wantRefund:    true,
			wantReason:    "Failed to query the upstream task status",
		},
		// APIDUO:task-poll-unrecognized:BEGIN
		{
			// 上游在 2xx 里没写状态、或写了个我们不认识的词：它没说失败，
			// 只是这条状态还读不懂。不累计、不改状态，等系统超时兜底。
			name:          "UNKNOWN on 2xx waits for the timeout sweep",
			statusCode:    http.StatusOK,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusUnknown, Reason: "weird"},
			priorFailures: 3,
			maxFailures:   5,
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  3,
			wantUnchanged: true,
		},
		{
			// 4xx 配 non-terminal 状态不一样：那是上游明确拒绝了这次查询。
			name:          "UNKNOWN on 4xx still counts",
			statusCode:    http.StatusBadRequest,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusUnknown},
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  1,
			wantUnchanged: true,
		},
		// APIDUO:task-poll-unrecognized:END
		{
			name:          "valid 2xx resets the failure counter",
			statusCode:    http.StatusOK,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusInProgress},
			priorFailures: 5,
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  0,
		},
		{
			name:       "omit state preserves previous plugin state",
			statusCode: http.StatusOK,
			parse:      &relaycommon.TaskInfo{Status: model.TaskStatusInProgress},
			priorState: `{"req_key":"keep"}`,
			wantStatus: model.TaskStatusInProgress,
			wantState:  `{"req_key":"keep"}`,
		},
		{
			name:       "returned state replaces plugin state",
			statusCode: http.StatusOK,
			parse: &relaycommon.TaskInfo{
				Status:      model.TaskStatusInProgress,
				PluginState: []byte(`{"req_key":"new"}`),
			},
			priorState: `{"req_key":"old"}`,
			wantStatus: model.TaskStatusInProgress,
			wantState:  `{"req_key":"new"}`,
		},
		{
			name:          "other 4xx non-terminal is unrecognized",
			statusCode:    http.StatusBadRequest,
			parse:         &relaycommon.TaskInfo{Status: model.TaskStatusInProgress},
			wantStatus:    model.TaskStatusInProgress,
			wantFailures:  1,
			wantUnchanged: true,
		},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID = 510, 510, 510
			const initialQuota, preConsumed, tokenRemain = 10_000, 4_000, 7_000
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-poll-class", tokenRemain)
			ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeKling, Name: "poll", Key: "sk-test", Status: common.ChannelStatusEnabled}

			if testCase.maxFailures > 0 {
				previous := constant.TaskPollMaxFailures
				constant.TaskPollMaxFailures = testCase.maxFailures
				t.Cleanup(func() { constant.TaskPollMaxFailures = previous })
			}

			task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
			task.TaskID = "task_poll_class"
			task.PrivateData.UpstreamTaskID = "upstream_poll_class"
			task.PrivateData.PollFailures = testCase.priorFailures
			if testCase.priorState != "" {
				task.PrivateData.PluginState = []byte(testCase.priorState)
			}
			require.NoError(t, model.DB.Create(task).Error)

			adaptor := &scriptedPollingAdaptor{statusCode: testCase.statusCode, fetchErr: testCase.fetchErr, parse: testCase.parse, parseErr: testCase.parseErr}
			require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task))

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.EqualValues(t, testCase.wantStatus, persisted.Status)
			assert.Equal(t, testCase.wantFailures, persisted.PrivateData.PollFailures)
			if testCase.wantUnchanged {
				assert.Empty(t, persisted.FailReason)
			}
			if testCase.wantReason != "" {
				assert.Equal(t, testCase.wantReason, persisted.FailReason)
			}
			if testCase.wantState != "" {
				assert.JSONEq(t, testCase.wantState, string(persisted.PrivateData.PluginState))
			}
			if testCase.wantRefund {
				assert.Equal(t, initialQuota+preConsumed, getUserQuota(t, userID))
				assert.Equal(t, tokenRemain+preConsumed, getTokenRemainQuota(t, tokenID))
				assert.Zero(t, persisted.Quota)
				log := getLastLog(t)
				require.NotNil(t, log)
				assert.Equal(t, model.LogTypeRefund, log.Type)
			} else {
				assert.Equal(t, initialQuota, getUserQuota(t, userID))
				assert.Equal(t, tokenRemain, getTokenRemainQuota(t, tokenID))
			}
		})
	}
}

/* APIDUO:task-lifecycle:END */

// APIDUO:multi-key-polling:BEGIN
// 多 key 渠道的 Channel.Key 是所有 key 换行拼起来的，直接拿去请求上游只会 401。
// 轮询必须用提交任务时记下的那把 key（这里是按 fingerprint 反查到的第二把）。
func TestUpdateVideoSingleTaskUsesBoundMultiKey(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 511, 511, 511
	const initialQuota, preConsumed, tokenRemain = 10_000, 4_000, 7_000
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-poll-bound", tokenRemain)

	ch := &model.Channel{
		Id:     channelID,
		Type:   constant.ChannelTypeKling,
		Name:   "poll-multi",
		Key:    "sk-key-one\nsk-key-two",
		Status: common.ChannelStatusEnabled,
	}
	ch.ChannelInfo.IsMultiKey = true
	ch.ChannelInfo.MultiKeySize = 2
	ch.ChannelInfo.MultiKeyMode = constant.MultiKeyModePolling

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_poll_bound"
	task.PrivateData.UpstreamTaskID = "upstream_poll_bound"
	task.PrivateData.MultiKeyIndex = 1
	task.PrivateData.MultiKeyFingerprint = model.MultiKeyFingerprint("sk-key-two")
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &scriptedPollingAdaptor{statusCode: http.StatusOK}
	require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task))

	require.Len(t, adaptor.gotKeys, 1)
	assert.Equal(t, "sk-key-two", adaptor.gotKeys[0])
}

// 单 key 渠道不能因为这次修复改变行为：GetTaskKey 会原样返回 Channel.Key。
func TestUpdateVideoSingleTaskKeepsSingleKey(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 512, 512, 512
	const initialQuota, preConsumed, tokenRemain = 10_000, 4_000, 7_000
	seedUser(t, userID, initialQuota)
	seedToken(t, tokenID, userID, "sk-poll-single", tokenRemain)

	ch := &model.Channel{
		Id:     channelID,
		Type:   constant.ChannelTypeKling,
		Name:   "poll-single",
		Key:    "sk-only-key",
		Status: common.ChannelStatusEnabled,
	}

	task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
	task.TaskID = "task_poll_single"
	task.PrivateData.UpstreamTaskID = "upstream_poll_single"
	require.NoError(t, model.DB.Create(task).Error)

	adaptor := &scriptedPollingAdaptor{statusCode: http.StatusOK}
	require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task))

	require.Len(t, adaptor.gotKeys, 1)
	assert.Equal(t, "sk-only-key", adaptor.gotKeys[0])
}

// APIDUO:multi-key-polling:END

/* APIDUO:task-lifecycle:BEGIN */
func TestUpdateBatchTasksPollClassification(t *testing.T) {
	testCases := []struct {
		name         string
		statusCode   int
		resultStatus model.TaskStatus
		wantStatus   model.TaskStatus
		wantFailures int
		wantRefund   bool
		wantReason   string
	}{
		{
			name:       "404 fails the batch and refunds",
			statusCode: http.StatusNotFound,
			wantStatus: model.TaskStatusFailure,
			wantRefund: true,
			wantReason: "Upstream task not found",
		},
		{
			name:         "401 increments every task",
			statusCode:   http.StatusUnauthorized,
			wantStatus:   model.TaskStatusInProgress,
			wantFailures: 1,
		},
		// APIDUO:task-poll-unrecognized:BEGIN
		{
			// 与 TestUpdateVideoSingleTaskPollClassification 同一条规则：上游在 2xx
			// 里给了一个读不懂（或没写）的状态，它并没有说失败。不累计、不改状态，
			// 由 TASK_TIMEOUT_MINUTES 的超时清扫兜底。这个用例在 4eef95c4 里漏改了。
			name:         "UNKNOWN on 2xx waits for the timeout sweep",
			statusCode:   http.StatusOK,
			resultStatus: model.TaskStatusUnknown,
			wantStatus:   model.TaskStatusInProgress,
			wantFailures: 0,
		},
		// APIDUO:task-poll-unrecognized:END
	}
	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			truncate(t)
			const userID, tokenID, channelID = 610, 610, 610
			const initialQuota, preConsumed, tokenRemain = 10_000, 4_000, 7_000
			seedUser(t, userID, initialQuota)
			seedToken(t, tokenID, userID, "sk-batch-class", tokenRemain)
			seedTaskPollingChannel(t, channelID, true)

			task := makeTask(userID, channelID, preConsumed, tokenID, BillingSourceWallet, 0)
			task.TaskID = "task_batch_class"
			task.PrivateData.UpstreamTaskID = "upstream_batch_class"
			require.NoError(t, model.DB.Create(task).Error)
			upstreamID := task.GetUpstreamTaskID()

			adaptor := &scriptedBatchPollingAdaptor{
				scriptedPollingAdaptor: scriptedPollingAdaptor{statusCode: testCase.statusCode},
			}
			if testCase.resultStatus != "" {
				adaptor.results = map[string]*BatchTaskResult{
					upstreamID: {TaskInfo: relaycommon.TaskInfo{TaskID: upstreamID, Status: string(testCase.resultStatus), Reason: "weird"}},
				}
			}

			require.NoError(t, UpdateBatchTasks(context.Background(), adaptor, map[int][]*model.Task{channelID: {task}}))

			var persisted model.Task
			require.NoError(t, model.DB.First(&persisted, task.ID).Error)
			assert.EqualValues(t, testCase.wantStatus, persisted.Status)
			assert.Equal(t, testCase.wantFailures, persisted.PrivateData.PollFailures)
			if testCase.wantReason != "" {
				assert.Equal(t, testCase.wantReason, persisted.FailReason)
			}
			if testCase.wantRefund {
				assert.Equal(t, initialQuota+preConsumed, getUserQuota(t, userID))
				assert.Zero(t, persisted.Quota)
			} else {
				assert.Equal(t, initialQuota, getUserQuota(t, userID))
			}
		})
	}
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
// A task reports once, when it reaches its final state: not per poll, not
// when another poller lost the race, never when no instance may report it.
func TestTaskReportsOnceAtTheFinalState(t *testing.T) {
	truncate(t)
	const userID, tokenID, channelID = 520, 520, 520
	seedUser(t, userID, 10_000)
	seedToken(t, tokenID, userID, "sk-poll-report", 7_000)
	ch := &model.Channel{Id: channelID, Type: constant.ChannelTypeKling, Name: "poll", Key: "sk-test", Status: common.ChannelStatusEnabled}

	var reported []string
	previous := ReportTaskFunc
	ReportTaskFunc = func(task *model.Task) { reported = append(reported, task.TaskID+":"+string(task.Status)) }
	t.Cleanup(func() { ReportTaskFunc = previous })

	newTask := func(id string, plugins bool) *model.Task {
		task := makeTask(userID, channelID, 1_000, tokenID, BillingSourceWallet, 0)
		task.TaskID = id
		task.PrivateData.UpstreamTaskID = "upstream_" + id
		if plugins {
			task.PrivateData.RequestPlugins = &model.TaskRequestPlugins{Instances: []string{"audit"}}
		}
		require.NoError(t, model.DB.Create(task).Error)
		return task
	}
	reload := func(task *model.Task) *model.Task {
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, task.ID).Error)
		return &stored
	}
	poll := func(task *model.Task, status model.TaskStatus) {
		adaptor := &scriptedPollingAdaptor{parse: &relaycommon.TaskInfo{Status: string(status), Url: "https://cdn.example.com/v.mp4"}}
		require.NoError(t, updateVideoSingleTask(context.Background(), adaptor, ch, task))
	}

	task := newTask("report_once", true)
	stale := reload(task)
	poll(task, model.TaskStatusInProgress)
	poll(reload(task), model.TaskStatusInProgress)
	assert.Empty(t, reported)

	poll(reload(task), model.TaskStatusSuccess)
	assert.Equal(t, []string{"report_once:SUCCESS"}, reported)
	// Another poller that read the row before it finished loses the update.
	poll(stale, model.TaskStatusSuccess)
	assert.Len(t, reported, 1)

	plain := newTask("no_plugins", false)
	poll(plain, model.TaskStatusSuccess)
	assert.Len(t, reported, 1)

	failed := newTask("fails", true)
	/* APIDUO:poll-failure-confirm:BEGIN */
	// 上游报失败要两次确认才落终态（见 TestPollReportedFailureNeedsSecondSighting）。
	poll(failed, model.TaskStatusFailure)
	assert.Len(t, reported, 1)
	poll(reload(failed), model.TaskStatusFailure)
	/* APIDUO:poll-failure-confirm:END */
	assert.Equal(t, "fails:FAILURE", reported[1])

	previousTimeout := constant.TaskTimeoutMinutes
	constant.TaskTimeoutMinutes = 1
	t.Cleanup(func() { constant.TaskTimeoutMinutes = previousTimeout })
	timedOut := newTask("times_out", true)
	require.NoError(t, model.DB.Model(&model.Task{}).Where("id = ?", timedOut.ID).Update("submit_time", time.Now().Add(-time.Hour).Unix()).Error)
	sweepTimedOutTasks(context.Background())
	sweepTimedOutTasks(context.Background())
	assert.Equal(t, []string{"report_once:SUCCESS", "fails:FAILURE", "times_out:FAILURE"}, reported)
}

/* APIDUO:task-lifecycle:END */

// APIDUO:sync-bridge-budget:BEGIN
// 桥的等待结束或客户端断开都会取消 ctx。把它记成一次查询失败，会让一个
// 仍在出图的任务被提前判死；预算到期只该结束本次等待。
func TestRecordPollFailureIgnoresCallerCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	task := &model.Task{TaskID: "task_cancel", Status: model.TaskStatusInProgress}
	task.PrivateData.PollFailures = 2

	err := recordPollFailure(ctx, nil, task, model.TaskStatusInProgress, pollClassTransport, 0, "context canceled")
	require.NoError(t, err)
	require.Equal(t, 2, task.PrivateData.PollFailures, "调用方取消不能推进失败计数")
}

// APIDUO:sync-bridge-budget:END

/* APIDUO:task-lifecycle:BEGIN */
func TestPollingMissingIDsRefundOnlyCASWinner(t *testing.T) {
	truncate(t)
	previousLimit := constant.TaskQueryLimit
	constant.TaskQueryLimit = 4
	t.Cleanup(func() { constant.TaskQueryLimit = previousLimit })
	const userID, reserved = 528, 100
	seedUser(t, userID, 600)
	seedTaskPollingChannel(t, 9876, true)
	previousFactory := GetTaskAdaptorFunc
	GetTaskAdaptorFunc = func(platform constant.TaskPlatform) TaskPollingAdaptor {
		if platform == "batch" {
			return &batchPollingAdaptor{}
		}
		return &scriptedPollingAdaptor{}
	}
	t.Cleanup(func() { GetTaskAdaptorFunc = previousFactory })

	var tasks []*model.Task
	for _, entry := range []struct{ platform, upstreamID string }{
		{"single", ""}, {"single", ""}, {"single", "single-id"}, {"batch", "batch-id"},
	} {
		task := makeTask(userID, 9876, reserved, 0, BillingSourceWallet, 0)
		task.Platform = constant.TaskPlatform(entry.platform)
		task.TaskID = entry.upstreamID
		task.SubmitTime = common.GetTimestamp()
		require.NoError(t, model.DB.Create(task).Error)
		tasks = append(tasks, task)
	}
	// The progress callback runs after the poller reads its unfinished rows.
	summary := RunTaskPollingOnce(t.Context(), func(processed, total int) {
		if processed == 0 {
			tasks[1].Status = model.TaskStatusSuccess
			won, err := tasks[1].UpdateWithStatus(model.TaskStatusInProgress)
			require.NoError(t, err)
			require.True(t, won)
		}
	})

	assert.Equal(t, 1, summary.NullTasksFailed)
	for i, want := range []model.TaskStatus{model.TaskStatusFailure, model.TaskStatusSuccess, model.TaskStatusInProgress, model.TaskStatusInProgress} {
		var stored model.Task
		require.NoError(t, model.DB.First(&stored, tasks[i].ID).Error)
		assert.Equal(t, want, stored.Status)
		if want == model.TaskStatusFailure {
			assert.Zero(t, stored.Quota)
		} else {
			assert.Equal(t, reserved, stored.Quota)
		}
	}
	assert.Equal(t, 700, getUserQuota(t, userID))
	assert.Equal(t, int64(1), countLogs(t))
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestPollingConfirmsChannelDeletionBeforeRefund(t *testing.T) {
	for _, mode := range []string{"batch", "per_task"} {
		t.Run(mode, func(t *testing.T) {
			db := useProviderPluginDatabase(t)
			// APIDUO:task-log:BEGIN
			require.NoError(t, db.AutoMigrate(&model.Task{}, &model.Log{}, &model.TaskBillingLogOutbox{}))
			t.Cleanup(func() {
				require.NoError(t, db.Migrator().DropTable(&model.Task{}, &model.Log{}, &model.TaskBillingLogOutbox{}))
			})
			// APIDUO:task-log:END
			const userID, channelID, reserved = 630, 4630, 75
			seedUser(t, userID, 600)
			seedTaskPollingChannel(t, channelID, true)
			seedTaskPollingChannel(t, channelID+1, true)
			var tasks []*model.Task
			for _, name := range []string{"current", "historical", "stale"} {
				task := makeTask(userID, channelID, reserved, 0, BillingSourceWallet, 0)
				task.TaskID = name
				task.SubmitTime = model.TaskRefundLegacyCutoff
				if name == "historical" {
					task.SubmitTime--
				}
				require.NoError(t, db.Create(task).Error)
				tasks = append(tasks, task)
			}
			healthy := seedPollingTask(t, channelID+1, "healthy", "healthy-upstream")
			firstWindow := model.GetAllUnFinishSyncTasks(3)
			require.Len(t, firstWindow, 3)
			assert.Equal(t, tasks[2].ID, firstWindow[2].ID)

			common.MemoryCacheEnabled = true // The database has the channel but the cache does not.
			poll := func() error {
				if mode == "batch" {
					return updateBatchTasks(t.Context(), nil, channelID, firstWindow)
				}
				return updateVideoTasks(t.Context(), "kling", channelID, firstWindow)
			}
			require.Error(t, poll(), "a cache miss alone must be retried")
			ctx, cancel := context.WithCancel(t.Context())
			cancel()
			model.DB = db.WithContext(ctx)
			err := poll()
			model.DB = db
			assert.ErrorIs(t, err, context.Canceled, "return the database probe error")
			assert.EqualValues(t, 0, countLogs(t))
			assert.Equal(t, 600, getUserQuota(t, userID))
			retry := model.GetAllUnFinishSyncTasks(1)
			require.Len(t, retry, 1)
			assert.Equal(t, tasks[0].ID, retry[0].ID)

			require.NoError(t, db.Delete(&model.Channel{}, channelID).Error)
			tasks[2].Status = model.TaskStatusSuccess
			won, err := tasks[2].UpdateWithStatus(model.TaskStatusInProgress)
			require.NoError(t, err)
			require.True(t, won)
			require.NoError(t, poll())
			for i, task := range tasks {
				var stored model.Task
				require.NoError(t, db.First(&stored, task.ID).Error)
				if i == 2 {
					assert.EqualValues(t, model.TaskStatusSuccess, stored.Status)
					assert.Equal(t, reserved, stored.Quota)
					continue
				}
				assert.EqualValues(t, model.TaskStatusFailure, stored.Status)
				assert.Zero(t, stored.Quota)
				if i == 0 {
					assert.Equal(t, "the channel was deleted", stored.FailReason)
				} else {
					assert.Contains(t, stored.FailReason, "old system")
				}
			}
			assert.Equal(t, 600+reserved, getUserQuota(t, userID))
			require.EqualValues(t, 1, countLogs(t))
			log := getLastLog(t)
			require.NotNil(t, log)
			assert.Equal(t, model.LogTypeRefund, log.Type)
			assert.Equal(t, reserved, log.Quota)
			next := model.GetAllUnFinishSyncTasks(3)
			require.Len(t, next, 1)
			assert.Equal(t, healthy.ID, next[0].ID)
		})
	}
}

/* APIDUO:task-lifecycle:END */
