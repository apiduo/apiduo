package controller

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	channelconstraints "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/billingexpr"
	"github.com/QuantumNous/new-api/pkg/endpoint"
	relaydto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	// APIDUO:sync-bridge-budget:BEGIN
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"gorm.io/gorm"
	// APIDUO:sync-bridge-budget:END
)

func syncBridgeTestContext(t *testing.T, path string, channelType int, channelID int, bridge *relaydto.AdvancedAsyncSyncBridge) (*gin.Context, *httptest.ResponseRecorder) {
	t.Helper()
	gin.SetMode(gin.TestMode)
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, path, nil)
	common.SetContextKey(c, constant.ContextKeyChannelType, channelType)
	common.SetContextKey(c, constant.ContextKeyChannelId, channelID)
	config := &relaydto.AdvancedAsyncConfig{
		Protocol:   relaydto.AdvancedAsyncProtocolImages,
		Submit:     relaydto.AdvancedAsyncSubmit{UpstreamPath: "/v1/submit"},
		Query:      relaydto.AdvancedAsyncQuery{UpstreamPath: "/v1/query"},
		SyncBridge: bridge,
	}
	common.SetContextKey(c, constant.ContextKeyChannelOtherSetting, relaydto.ChannelOtherSettings{
		AdvancedAsync: config,
	})
	return c, recorder
}

// 桥的认领必须同时满足三件事：选中的是 8001、渠道开了桥、路径是同步图像入口。
// 少任何一条都会把「本来该有的 503」变成一次阻塞，或者反过来。
func TestApiduoSyncBridgeClaim(t *testing.T) {
	bridge := &relaydto.AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 30}

	c, _ := syncBridgeTestContext(t, "/v1/images/generations", constant.ChannelTypeOpenAI, 900401, bridge)
	_, claimed, rejected := apiduoSyncBridgeClaim(c)
	assert.False(t, claimed, "a synchronous channel has no task pipeline to wait in")
	assert.False(t, rejected)

	c, _ = syncBridgeTestContext(t, "/v1/images/generations", constant.ChannelTypeAdvancedAsync, 900402, nil)
	_, claimed, rejected = apiduoSyncBridgeClaim(c)
	assert.False(t, claimed, "a channel without the bridge keeps the sync entry closed")
	assert.False(t, rejected)

	c, _ = syncBridgeTestContext(t, "/v1/images/edits", constant.ChannelTypeAdvancedAsync, 900403, bridge)
	_, claimed, rejected = apiduoSyncBridgeClaim(c)
	assert.False(t, claimed, "edits never enters the bridge")
	assert.False(t, rejected)

	// 尾斜杠与异步入口都不是这条路径。逐字相等是这里唯一可靠的判据：前缀
	// 匹配会把 /v1/images/generations/async 也算进来，而那条路必须继续回 202。
	for _, path := range []string{
		"/v1/images/generations/",
		"/v1/images/generations/async",
		"/async/v1/images/generations",
		"/v1/images/generations/extra",
	} {
		c, _ = syncBridgeTestContext(t, path, constant.ChannelTypeAdvancedAsync, 900406, bridge)
		_, claimed, rejected = apiduoSyncBridgeClaim(c)
		assert.False(t, claimed, "path %q must not be claimed", path)
		assert.False(t, rejected)
	}

	c, _ = syncBridgeTestContext(t, "/v1/images/generations", constant.ChannelTypeAdvancedAsync, 900404, bridge)
	release, claimed, rejected := apiduoSyncBridgeClaim(c)
	require.True(t, claimed)
	assert.False(t, rejected)
	require.NotNil(t, release)
	release()
	assert.True(t, common.GetContextKeyBool(c, constant.ApiduoSyncBridgeKey))

	filters := service.GetChannelConstraints(c).Filters
	require.Len(t, filters, 1)
	assert.Equal(t, channelconstraints.FilterChannelTypes, filters[0].Kind)
	assert.Equal(t, []int{constant.ChannelTypeAdvancedAsync}, filters[0].ChannelTypes,
		"a bridge retry must stay on channels that have a task adaptor")
}

// APIDUO:sync-bridge-budget:BEGIN
type pendingBridgeAdaptor struct {
	terminalSettlementPollingAdaptor
	queries int
}

func (a *pendingBridgeAdaptor) ParseTaskResult(*model.Task, *http.Response, []byte) (*relaycommon.TaskInfo, error) {
	a.queries++
	return &relaycommon.TaskInfo{Status: model.TaskStatusInProgress}, nil
}

func TestSyncBridgeShortWaitReadsBackgroundCompletion(t *testing.T) {
	db, _ := openTaskDialectDatabase(t, &model.Channel{}, &model.Task{})
	oldDB, oldCache, oldFactory := model.DB, common.MemoryCacheEnabled, service.GetTaskAdaptorFunc
	model.DB, common.MemoryCacheEnabled = db, false
	t.Cleanup(func() { model.DB, common.MemoryCacheEnabled, service.GetTaskAdaptorFunc = oldDB, oldCache, oldFactory })
	channel := &model.Channel{Type: constant.ChannelTypeAdvancedAsync}
	require.NoError(t, db.Create(channel).Error)
	task := &model.Task{TaskID: "short-bridge", UserId: 1, ChannelId: channel.Id, Platform: "8001", Status: model.TaskStatusInProgress}
	require.NoError(t, db.Create(task).Error)
	adaptor := &pendingBridgeAdaptor{}
	service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor { return adaptor }

	firstRead := make(chan struct{})
	finished := make(chan error, 1)
	reads := 0
	require.NoError(t, db.Callback().Query().After("gorm:query").Register("observe_bridge_read", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.Task); ok {
			reads++
			if reads == 1 {
				close(firstRead)
			}
		}
	}))
	go func() {
		select {
		case <-firstRead:
			finished <- db.Model(&model.Task{}).Where("id = ?", task.ID).Updates(map[string]any{
				"status": model.TaskStatusSuccess, "private_data": `{"result_url":"https://cdn.test/done.png"}`,
			}).Error
		case <-t.Context().Done():
		}
	}()
	bridge := &relaydto.AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 1}
	c, recorder := syncBridgeTestContext(t, "/v1/images/generations", channel.Type, channel.Id, bridge)
	apiduoSyncBridgePresent(c, &taskSubmissionOutcome{Task: task})
	require.Equal(t, 1, adaptor.queries)
	require.Equal(t, http.StatusOK, recorder.Code)
	require.NoError(t, <-finished)
	assert.Contains(t, recorder.Body.String(), "https://cdn.test/done.png")
}

// APIDUO:sync-bridge-budget:END

// 桥只认一条路径，而这条路径在仓库里有定义两处：`pkg/endpoint` 的同步入口
// （路由与适配器用它）和 `relaykit/dto` 的常量（渠道配置判定用它）。relaykit
// 是独立模块，不能反过来依赖主模块，所以两个常量各写一份 —— 这条测试就是
// 防止它们漂移。漂移的表现是开关打开了、请求却永远不会被认领。
func TestSyncBridgePathMatchesEndpoint(t *testing.T) {
	assert.Equal(t, endpoint.AsyncImageSyncPath, relaydto.AdvancedAsyncSyncImagesPath)
}

// 槽位满了要在提交前拒绝。放到提交之后，客户端会拿到一个已经建好任务、已经被
// 预扣额度却永远没有结果的请求。
func TestApiduoSyncBridgeClaimRejectsWhenAllSlotsAreBusy(t *testing.T) {
	bridge := &relaydto.AdvancedAsyncSyncBridge{Enabled: true, MaxWaitSeconds: 30}
	channelID := 900405

	held := make([]func(), 0, apiduoSyncBridgeWaitSlots)
	for range apiduoSyncBridgeWaitSlots {
		release, ok := apiduoSyncBridgeAcquire(channelID)
		require.True(t, ok)
		held = append(held, release)
	}
	t.Cleanup(func() {
		for _, release := range held {
			release()
		}
	})

	c, recorder := syncBridgeTestContext(t, "/v1/images/generations", constant.ChannelTypeAdvancedAsync, channelID, bridge)
	_, claimed, rejected := apiduoSyncBridgeClaim(c)
	assert.False(t, claimed)
	assert.True(t, rejected)
	assert.Equal(t, http.StatusTooManyRequests, recorder.Code)
	assert.Equal(t, "5", recorder.Header().Get("Retry-After"))
	assert.Contains(t, recorder.Body.String(), "sync_bridge_busy")
}

func renderSyncBridge(t *testing.T, task *model.Task) *httptest.ResponseRecorder {
	t.Helper()
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	apiduoSyncBridgeRender(c, task)
	return recorder
}

// 同步入口的形状里没有 task_id，也没有 status：客户端就是靠这一点区分
// 「出图了」和「还在跑」。多塞字段等于把异步契约漏给同步客户端。
func TestApiduoSyncBridgeRender(t *testing.T) {
	gin.SetMode(gin.TestMode)

	success := &model.Task{
		TaskID:    "task_done",
		Status:    model.TaskStatusSuccess,
		CreatedAt: 1700000000,
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://cdn.example.com/a.png",
		},
	}
	recorder := renderSyncBridge(t, success)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.Equal(t, "task_done", recorder.Header().Get("X-Apiduo-Task-Id"))
	assert.JSONEq(t, `{"created":1700000000,"data":[{"url":"https://cdn.example.com/a.png"}]}`, recorder.Body.String())

	empty := &model.Task{TaskID: "task_empty", Status: model.TaskStatusSuccess, SubmitTime: 1700000001}
	recorder = renderSyncBridge(t, empty)
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "empty_result")

	failed := &model.Task{TaskID: "task_failed", Status: model.TaskStatusFailure, FailReason: "content policy"}
	recorder = renderSyncBridge(t, failed)
	assert.Equal(t, http.StatusBadGateway, recorder.Code)
	assert.Contains(t, recorder.Body.String(), "task_failed")
	assert.Contains(t, recorder.Body.String(), "content policy")

	running := &model.Task{TaskID: "task_running", Status: model.TaskStatusInProgress}
	recorder = renderSyncBridge(t, running)
	assert.Equal(t, http.StatusAccepted, recorder.Code)
	assert.Equal(t, "3", recorder.Header().Get("Retry-After"))
	assert.JSONEq(t, `{"task_id":"task_running","status":"in_progress"}`, recorder.Body.String())
}

// TestApiduoImageResponseCarriesUsage 钉住"图像响应体带 usage"。
//
// image-adapter §0.2：usage 是计费依据，响应里不许丢。超分上游不回报用量，
// tokens 是我们按像素折算的，所以回的就是"照什么收了钱"，与任务行的计费快照同源。
// 没有快照时不能补零——0 会让人以为这次没计费。
func TestApiduoImageResponseCarriesUsage(t *testing.T) {
	gin.SetMode(gin.TestMode)

	task := &model.Task{
		TaskID:    "task_paid",
		Status:    model.TaskStatusSuccess,
		CreatedAt: 1700000000,
		PrivateData: model.TaskPrivateData{
			ResultURL: "https://cdn.example.com/a.png",
			BillingContext: &model.TaskBillingContext{
				TieredSnapshot: &billingexpr.BillingSnapshot{
					TaskUsageBilling: true,
					UsageFacts:       map[string]any{"tokens": float64(9216)},
				},
			},
		},
	}

	recorder := renderSyncBridge(t, task)
	assert.Equal(t, http.StatusOK, recorder.Code)
	assert.JSONEq(t, `{"created":1700000000,"data":[{"url":"https://cdn.example.com/a.png"}],
		"usage":{"generated_images":1,"output_tokens":9216,"total_tokens":9216}}`, recorder.Body.String())

	status, body := apiduoImageAsyncView(task)
	assert.Equal(t, http.StatusOK, status)
	assert.Equal(t, "succeeded", body["status"])
	assert.Equal(t, gin.H{"generated_images": 1, "output_tokens": 9216, "total_tokens": 9216}, body["usage"])

	bare := &model.Task{TaskID: "task_bare", Status: model.TaskStatusSuccess, CreatedAt: 1,
		PrivateData: model.TaskPrivateData{ResultURL: "https://cdn.example.com/b.png"}}
	if _, got := apiduoImageAsyncView(bare); got["usage"] != nil {
		t.Fatalf("a task without a billing snapshot must not report usage: %v", got["usage"])
	}
}
