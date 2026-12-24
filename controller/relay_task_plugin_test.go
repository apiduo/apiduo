package controller

/* APIDUO:task-lifecycle:BEGIN */
import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/i18n"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay"
	"github.com/QuantumNous/new-api/relay/channel/advancedcustomasync"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	kitdto "github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/QuantumNous/new-api/types"
	"github.com/gin-gonic/gin"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

/* APIDUO:task-lifecycle:END */

type taskSubmissionTestBilling struct {
	events     *[]string
	settleErr  error
	reserveErr error
	onSettle   func()
	refunds    int
}

func (b *taskSubmissionTestBilling) Settle(int) error {
	*b.events = append(*b.events, "settle")
	if b.onSettle != nil {
		b.onSettle()
	}
	return b.settleErr
}

func (b *taskSubmissionTestBilling) Refund(*gin.Context) {
	*b.events = append(*b.events, "refund")
	b.refunds++
}

func (b *taskSubmissionTestBilling) NeedsRefund() bool        { return b.refunds == 0 }
func (b *taskSubmissionTestBilling) GetPreConsumedQuota() int { return 0 }
func (b *taskSubmissionTestBilling) Reserve(int) error {
	*b.events = append(*b.events, "reserve")
	return b.reserveErr
}

func (b *taskSubmissionTestBilling) ReserveBeforeSubmit(quota int) error { return b.Reserve(quota) }

func TestPresentTaskSubmissionUsesNativePresenterAfterPersistence(t *testing.T) {
	plugin, err := pluginruntime.CompilePlugin(`
export const meta = {apiVersion:1,key:"presenter-test",name:"Presenter",version:"1.0.0",author:{name:"Test"},models:["model"],fetchMode:"per_task",routes:[{method:"POST",path:"/vendor/jobs",type:"submit",decode:"decode",render:"created"}]};
export const native = {decode:function(ctx){return {kind:"submit",model:"model",requestBody:ctx.body.value};},created:function(ctx,task){return {data:{task_id:task.task_id},upstream:task.data};}};
export function buildSubmitRequest(){return {}} export function parseSubmitResponse(){return {taskId:"upstream"}} export function buildQueryRequest(){return {}} export function parseTaskResult(){return {status:"SUCCESS"}}
`, pluginruntime.Options{})
	require.NoError(t, err)
	priceData := types.PriceData{}
	priceData.AddOtherRatio("seconds", 5)
	task := &model.Task{TaskID: "task_public", SubmitTime: 123}
	task.SetData(map[string]any{"task_id": "upstream_private"})
	outcome := &taskSubmissionOutcome{
		Result:    &relay.TaskSubmitResult{},
		Task:      task,
		RelayInfo: &relaycommon.RelayInfo{PriceData: priceData},
	}
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/vendor/jobs", strings.NewReader(`{"model":"model"}`))
	c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Plugin: plugin, Route: plugin.Meta.Routes[0]})
	c.Set(pluginruntime.ContextKeyRouteRequest, pluginruntime.RouteRequestContext{Path: "/vendor/jobs", Method: http.MethodPost, Body: map[string]any{"kind": "json", "value": map[string]any{"model": "model"}}})

	presentTaskSubmission(c, outcome)

	assert.JSONEq(t, `{
		"data":{"task_id":"task_public"},
		"upstream":{"task_id":"upstream_private"}
	}`, recorder.Body.String())
	assert.JSONEq(t, `{"seconds":5}`, recorder.Header().Get("X-New-Api-Other-Ratios"))
}

// The submit presenter may answer with the vendor's status; a native route that
// already relayed the vendor's event stream gets nothing more.
func TestPresentTaskSubmissionHonorsReplyWrapperAndRelayedStreams(t *testing.T) {
	plugin, err := pluginruntime.CompilePlugin(`
export const meta = {apiVersion:1,key:"accepted-test",name:"Accepted",version:"1.0.0",author:{name:"Test"},models:["model"],fetchMode:"per_task",routes:[{method:"POST",path:"/vendor/jobs",type:"submit",decode:"decode",render:"created"}]};
export const native = {decode:function(ctx){return {kind:"submit",model:"model",requestBody:ctx.body.value};},created:function(ctx,task){return {__status:202,__body:{id:task.task_id}};}};
export function buildSubmitRequest(){return {}} export function parseSubmitResponse(){return {taskId:"upstream"}} export function buildQueryRequest(){return {}} export function parseTaskResult(){return {status:"SUCCESS"}}
`, pluginruntime.Options{})
	require.NoError(t, err)
	present := func(recorder *httptest.ResponseRecorder, written bool) {
		c, _ := gin.CreateTestContext(recorder)
		c.Request = httptest.NewRequest(http.MethodPost, "/vendor/jobs", strings.NewReader(`{"model":"model"}`))
		c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Plugin: plugin, Route: plugin.Meta.Routes[0]})
		c.Set(pluginruntime.ContextKeyRouteRequest, pluginruntime.RouteRequestContext{Path: "/vendor/jobs", Method: http.MethodPost, Body: map[string]any{"kind": "json", "value": map[string]any{"model": "model"}}})
		if written {
			_, _ = c.Writer.WriteString("data: {}\n\n")
		}
		presentTaskSubmission(c, &taskSubmissionOutcome{Result: &relay.TaskSubmitResult{}, Task: &model.Task{TaskID: "task_public"}, RelayInfo: &relaycommon.RelayInfo{}})
	}

	accepted := httptest.NewRecorder()
	present(accepted, false)
	assert.Equal(t, http.StatusAccepted, accepted.Code)
	assert.JSONEq(t, `{"id":"task_public"}`, accepted.Body.String())

	streamed := httptest.NewRecorder()
	present(streamed, true)
	assert.Equal(t, "data: {}\n\n", streamed.Body.String())
}

func TestPresentTaskSubmissionFallbackUsesPersistedPublicID(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	outcome := &taskSubmissionOutcome{
		Result:    &relay.TaskSubmitResult{},
		Task:      &model.Task{TaskID: "task_persisted", SubmitTime: 456},
		RelayInfo: &relaycommon.RelayInfo{OriginModelName: "video-model"},
	}

	presentTaskSubmission(c, outcome)

	assert.JSONEq(t, `{
		"id":"task_persisted",
		"task_id":"task_persisted",
		"status":"queued",
		"model":"video-model",
		"created_at":456
	}`, recorder.Body.String())
}

func TestPresentTaskSubmissionUsesHostOpenAIVideoCreateReceipt(t *testing.T) {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Set(pluginruntime.ContextKeyPinnedEndpoint, pluginruntime.PinnedEndpoint{
		Protocol:  "openai_video",
		Operation: pluginruntime.HostProtocolOperation{Name: "create"},
	})
	task := &model.Task{
		TaskID:     "task_public",
		Status:     model.TaskStatusSubmitted,
		Progress:   "0%",
		CreatedAt:  456,
		Properties: model.Properties{OriginModelName: "video-model"},
	}
	outcome := &taskSubmissionOutcome{Result: &relay.TaskSubmitResult{}, Task: task, RelayInfo: &relaycommon.RelayInfo{}}

	presentTaskSubmission(c, outcome)

	assert.JSONEq(t, `{"id":"task_public","object":"video","model":"video-model","status":"queued","progress":0,"created_at":456}`, recorder.Body.String())
	assert.NotContains(t, recorder.Body.String(), "task_id")
}

func TestExecuteTaskSubmissionRefundsWhenInsertFails(t *testing.T) {
	events := make([]string, 0, 3)
	database := setupTaskSubmissionDatabase(t, false, &events)
	_ = database
	billing := &taskSubmissionTestBilling{events: &events}
	c := taskSubmissionTestContext()
	info := taskSubmissionRelayInfo(billing)

	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{
			UpstreamTaskID: "upstream_private",
			Platform:       constant.TaskPlatform("plugin"),
		}, nil
	})

	assert.Nil(t, outcome)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_insert_failed", taskErr.Code)
	assert.Equal(t, []string{"reserve", "insert", "refund"}, events)
	assert.Equal(t, 1, billing.refunds)
	assert.False(t, c.Writer.Written())
}

func TestExecuteTaskSubmissionSettlementFailureStaysDurableAndWritesNothing(t *testing.T) {
	events := make([]string, 0, 3)
	database := setupTaskSubmissionDatabase(t, true, &events)
	billing := &taskSubmissionTestBilling{events: &events, settleErr: errors.New("settlement failed")}
	c := taskSubmissionTestContext()
	info := taskSubmissionRelayInfo(billing)

	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{
			UpstreamTaskID: "upstream_private",
			Platform:       constant.TaskPlatform("plugin"),
		}, nil
	})

	assert.Nil(t, outcome)
	require.NotNil(t, taskErr)
	assert.Equal(t, "task_billing_settlement_failed", taskErr.Code)
	assert.Equal(t, []string{"reserve", "insert", "settle"}, events)
	assert.Zero(t, billing.refunds)
	var count int64
	require.NoError(t, database.Model(&model.Task{}).Where("task_id = ?", "task_public").Count(&count).Error)
	assert.Equal(t, int64(1), count)
	assert.False(t, c.Writer.Written())
}

func TestExecuteTaskSubmissionPersistsPinnedPluginProvenance(t *testing.T) {
	events := make([]string, 0, 3)
	database := setupTaskSubmissionDatabase(t, true, &events)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })

	c := taskSubmissionTestContext()
	c.Set(common.RequestIdKey, "request-public")
	// APIDUO:coding-plan-scope:BEGIN
	c.Set(model.CodingPlanSeatContextKey, 12)
	c.Set(model.CodingPlanTokenContextKey, 34)
	// APIDUO:coding-plan-scope:END
	c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{
		Generation: &pluginruntime.RoutingGeneration{Number: 42},
		Plugin: &pluginruntime.LoadedPlugin{Meta: pluginruntime.Meta{
			Key:        "document-parser",
			Name:       "Document Parser",
			Version:    "1.2.3",
			APIVersion: 1,
			Author: pluginruntime.AuthorMeta{
				Name: "Community Author",
				URL:  "https://plugins.example/author",
			},
		}},
	})
	billing := &taskSubmissionTestBilling{events: &events}
	info := taskSubmissionRelayInfo(billing)

	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{
			UpstreamTaskID: "upstream-private",
			Platform:       constant.TaskPlatform("document-parser"),
		}, nil
	})

	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	require.NotNil(t, outcome.Task.PrivateData.Execution)
	require.NotNil(t, outcome.Task.PrivateData.Execution.TaskPlugin)
	assert.Equal(t, "request-public", outcome.Task.PrivateData.Execution.RequestID)
	assert.Equal(t, "/plugin/submit", outcome.Task.PrivateData.Execution.RequestPath)
	assert.Equal(t, "1.2.3", outcome.Task.PrivateData.Execution.TaskPlugin.Version)
	assert.Equal(t, uint64(42), outcome.Task.PrivateData.Execution.TaskPlugin.Generation)
	require.NotNil(t, outcome.Task.PrivateData.Execution.TaskPlugin.Author)
	assert.Equal(t, "Community Author", outcome.Task.PrivateData.Execution.TaskPlugin.Author.Name)
	assert.Equal(t, "https://plugins.example/author", outcome.Task.PrivateData.Execution.TaskPlugin.Author.URL)

	var stored model.Task
	require.NoError(t, database.Where("task_id = ?", "task_public").First(&stored).Error)
	require.NotNil(t, stored.PrivateData.Execution)
	require.NotNil(t, stored.PrivateData.Execution.TaskPlugin)
	assert.Equal(t, "document-parser", stored.PrivateData.Execution.TaskPlugin.Key)
	// APIDUO:coding-plan-scope:BEGIN
	assert.Equal(t, 12, stored.PrivateData.CodingSeatId)
	assert.Equal(t, 34, stored.PrivateData.CodingTokenId)
	// APIDUO:coding-plan-scope:END
	require.NotNil(t, stored.PrivateData.Execution.TaskPlugin.Author)
	assert.Equal(t, "Community Author", stored.PrivateData.Execution.TaskPlugin.Author.Name)
	assert.Equal(t, "upstream-private", stored.PrivateData.UpstreamTaskID)
}

// A submit route declaring retainResult: false persists the task row for
// billing but never writes the upstream snapshot for an immediate terminal
// result, while the in-memory task still carries it for the presenter. An
// asynchronous result on the same route is retained because polling and
// retrieval depend on it.
func TestExecuteTaskSubmissionHonorsRouteRetainResult(t *testing.T) {
	retainFalse := false
	for _, tc := range []struct {
		name          string
		immediate     *relaycommon.TaskInfo
		wantDiscarded bool
	}{
		{"immediate success is discarded", &relaycommon.TaskInfo{Status: model.TaskStatusSuccess, Progress: "100%"}, true},
		{"immediate failure is discarded", &relaycommon.TaskInfo{Status: model.TaskStatusFailure, Reason: "rejected"}, true},
		{"asynchronous result is retained", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			events := make([]string, 0, 3)
			database, _ := openTaskDialectDatabase(t, &model.Task{}, &model.User{}, &model.Channel{})
			previousDB := model.DB
			model.DB = database
			t.Cleanup(func() { model.DB = previousDB })
			previousLogConsumeEnabled := common.LogConsumeEnabled
			common.LogConsumeEnabled = false
			t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })

			c := taskSubmissionTestContext()
			c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
				Plugin: &pluginruntime.LoadedPlugin{Meta: pluginruntime.Meta{Key: "sync-images"}},
				Route:  pluginruntime.Route{Method: http.MethodPost, Path: "/sync/images", Type: pluginruntime.RouteTypeSubmit, RetainResult: &retainFalse},
			})
			info := taskSubmissionRelayInfo(&taskSubmissionTestBilling{events: &events})
			upstream := []byte(`{"data":[{"url":"https://cdn.example/a.png"}]}`)

			outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
				return &relay.TaskSubmitResult{
					UpstreamTaskID: "task_public",
					Platform:       constant.TaskPlatform("sync-images"),
					TaskData:       upstream,
					Immediate:      tc.immediate,
				}, nil
			})
			require.Nil(t, taskErr)
			require.NotNil(t, outcome)
			assert.JSONEq(t, string(upstream), string(outcome.Task.Data), "presenter keeps the in-memory snapshot")
			assert.Equal(t, tc.wantDiscarded, outcome.Task.PrivateData.ResultDiscarded)
			assert.Equal(t, !tc.wantDiscarded, outcome.Task.ResultRetrievable())

			var stored model.Task
			require.NoError(t, database.Where("task_id = ?", "task_public").First(&stored).Error)
			assert.Equal(t, tc.wantDiscarded, stored.PrivateData.ResultDiscarded)
			var nullCount int64
			require.NoError(t, database.Model(&model.Task{}).Where("task_id = ? AND data IS NULL", "task_public").Count(&nullCount).Error)
			if tc.wantDiscarded {
				assert.Equal(t, int64(1), nullCount, "snapshot column must stay NULL")
				artifacts, err := projectTaskArtifacts(&stored)
				require.NoError(t, err)
				assert.Empty(t, artifacts)
			} else {
				assert.Equal(t, int64(0), nullCount)
				assert.JSONEq(t, string(upstream), string(stored.Data))
			}
			listed := model.TaskGetAllUserTask(1, 0, 10, model.SyncTaskQueryParams{})
			require.Len(t, listed, 1)
			assert.Empty(t, listed[0].Data, "task lists never select the snapshot column")
		})
	}
}

/* APIDUO:task-lifecycle:BEGIN */
func TestExecuteTaskSubmissionKeepsAndSettlesTaskWhenClientCancelsAfterAcceptance(t *testing.T) {
	events := make([]string, 0, 3)
	database := setupTaskSubmissionDatabase(t, true, &events)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })
	billing := &taskSubmissionTestBilling{events: &events}
	c := taskSubmissionTestContext()
	requestContext, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(requestContext)
	info := taskSubmissionRelayInfo(billing)

	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		cancel()
		return &relay.TaskSubmitResult{
			UpstreamTaskID: "upstream_private",
			Platform:       constant.TaskPlatform("plugin"),
		}, nil
	})

	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	assert.Equal(t, "task_public", outcome.Task.TaskID)
	assert.Equal(t, []string{"reserve", "insert", "settle"}, events)
	assert.Zero(t, billing.refunds)
	var count int64
	require.NoError(t, database.Model(&model.Task{}).Where("task_id = ?", "task_public").Count(&count).Error)
	assert.Equal(t, int64(1), count)
	assert.False(t, c.Writer.Written())
}

/* APIDUO:task-lifecycle:END */

func TestExecuteTaskSubmissionDisconnectBeforeUpstreamAcceptanceSkipsSubmitAndRefunds(t *testing.T) {
	events := make([]string, 0, 1)
	setupTaskSubmissionDatabase(t, true, &events)
	billing := &taskSubmissionTestBilling{events: &events}
	c := taskSubmissionTestContext()
	requestContext, cancel := context.WithCancel(c.Request.Context())
	cancel()
	c.Request = c.Request.WithContext(requestContext)
	info := taskSubmissionRelayInfo(billing)
	submitted := false

	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		submitted = true
		return nil, nil
	})

	assert.Nil(t, outcome)
	require.NotNil(t, taskErr)
	assert.Equal(t, "request_cancelled", taskErr.Code)
	assert.False(t, submitted)
	assert.Equal(t, []string{"refund"}, events)
	assert.Equal(t, 1, billing.refunds)
	assert.False(t, c.Writer.Written())
}

func TestExecuteTaskSubmissionCallerCancellationDuringSubmitRefundsBeforeDurableBarrier(t *testing.T) {
	events := make([]string, 0, 1)
	setupTaskSubmissionDatabase(t, true, &events)
	billing := &taskSubmissionTestBilling{events: &events}
	c := taskSubmissionTestContext()
	requestContext, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(requestContext)
	info := taskSubmissionRelayInfo(billing)
	submitStarted := make(chan struct{})
	done := make(chan struct{})
	var outcome *taskSubmissionOutcome
	var taskErr *dto.TaskError

	go func() {
		defer close(done)
		outcome, taskErr = executeTaskSubmissionWith(c, info, func(c *gin.Context, _ *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
			close(submitStarted)
			<-c.Request.Context().Done()
			return nil, service.TaskErrorWrapperLocal(c.Request.Context().Err(), "do_request_failed", http.StatusInternalServerError)
		})
	}()
	select {
	case <-submitStarted:
	case <-time.After(2 * time.Second):
		require.FailNow(t, "submission did not start")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		require.FailNow(t, "submission did not stop after disconnect")
	}

	assert.Nil(t, outcome)
	require.NotNil(t, taskErr)
	assert.Equal(t, "request_cancelled", taskErr.Code)
	assert.Equal(t, []string{"refund"}, events)
	assert.Equal(t, 1, billing.refunds)
	assert.False(t, c.Writer.Written())
}

func TestExecuteTaskSubmissionDisconnectAfterDurableInsertDoesNotRefund(t *testing.T) {
	events := make([]string, 0, 3)
	database := setupTaskSubmissionDatabase(t, true, &events)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })
	c := taskSubmissionTestContext()
	requestContext, cancel := context.WithCancel(c.Request.Context())
	c.Request = c.Request.WithContext(requestContext)
	billing := &taskSubmissionTestBilling{
		events:   &events,
		onSettle: cancel,
	}
	info := taskSubmissionRelayInfo(billing)

	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{
			UpstreamTaskID: "upstream_private",
			Platform:       constant.TaskPlatform("plugin"),
		}, nil
	})

	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	assert.Equal(t, "task_public", outcome.Task.TaskID)
	assert.Equal(t, []string{"reserve", "insert", "settle"}, events)
	assert.Zero(t, billing.refunds)
	var count int64
	require.NoError(t, database.Model(&model.Task{}).Where("task_id = ?", "task_public").Count(&count).Error)
	assert.Equal(t, int64(1), count)
	assert.False(t, c.Writer.Written())
}

// setupTaskSubmissionDatabase opens the dialect selected by
// TEST_TASK_DB_DIALECT (SQLite in memory by default) and records every task
// INSERT in events so tests can assert the reserve → insert → settle order.
// Without migrate the task table does not exist and inserts fail.
func setupTaskSubmissionDatabase(t *testing.T, migrate bool, events *[]string) *gorm.DB {
	t.Helper()
	// APIDUO:task-log:BEGIN
	oldRedis, oldLog := common.RedisEnabled, model.LOG_DB
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled, model.LOG_DB = oldRedis, oldLog })
	previousDB := model.DB
	var models []any
	if migrate {
		models = append(models, &model.Task{}, &model.TaskBillingLogOutbox{}, &model.User{}, &model.Channel{}, &model.Log{})
	}
	database, _ := openTaskDialectDatabase(t, models...)
	require.NoError(t, database.Callback().Create().Before("gorm:create").Register("test:task-submit-order", func(tx *gorm.DB) {
		if _, ok := tx.Statement.Dest.(*model.Task); !ok {
			return
		}
		*events = append(*events, "insert")
	}))
	model.DB, model.LOG_DB = database, database
	// APIDUO:task-log:END
	t.Cleanup(func() { model.DB = previousDB })
	return database
}

func taskSubmissionTestContext() *gin.Context {
	recorder := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(recorder)
	c.Request = httptest.NewRequest(http.MethodPost, "/plugin/submit", strings.NewReader(`{}`))
	return c
}

func taskSubmissionRelayInfo(billing relaycommon.BillingSettler) *relaycommon.RelayInfo {
	return &relaycommon.RelayInfo{
		UserId:          1,
		UsingGroup:      "default",
		OriginModelName: "plugin-model",
		Billing:         billing,
		TaskRelayInfo: &relaycommon.TaskRelayInfo{
			PublicTaskID:  "task_public",
			LockedChannel: &model.Channel{Id: 1, Type: constant.ChannelTypeTaskPlugin, Name: "plugin"},
		},
		ChannelMeta: &relaycommon.ChannelMeta{ChannelId: 1, ChannelType: constant.ChannelTypeTaskPlugin},
	}
}

// Uses the real submit adaptor, expression evaluator, BillingSession, task row
// and consume log. Set TEST_TASK_DB_DIALECT plus TEST_MYSQL_DSN or
// TEST_POSTGRES_DSN to exercise the same contract on an external test database.
// Unique table prefixes keep the fixture isolated from all existing tables.
// openTaskDialectDatabase opens the engine selected by TEST_TASK_DB_DIALECT
// (default SQLite in memory; MySQL and PostgreSQL through TEST_MYSQL_DSN and
// TEST_POSTGRES_DSN) with a unique table prefix, migrates the given models and
// drops them on cleanup. It logs the engine version so database verification
// runs leave a record.
func openTaskDialectDatabase(t *testing.T, models ...any) (*gorm.DB, common.DatabaseType) {
	t.Helper()
	dialect := common.DatabaseType(os.Getenv("TEST_TASK_DB_DIALECT"))
	var driver gorm.Dialector
	switch dialect {
	case "", common.DatabaseTypeSQLite:
		dialect = common.DatabaseTypeSQLite
		driver = sqlite.Open(":memory:")
	case common.DatabaseTypeMySQL:
		require.NotEmpty(t, os.Getenv("TEST_MYSQL_DSN"))
		driver = mysql.Open(os.Getenv("TEST_MYSQL_DSN"))
	case common.DatabaseTypePostgreSQL:
		require.NotEmpty(t, os.Getenv("TEST_POSTGRES_DSN"))
		driver = postgres.New(postgres.Config{DSN: os.Getenv("TEST_POSTGRES_DSN"), PreferSimpleProtocol: true})
	default:
		t.Fatalf("unsupported test dialect %q", dialect)
	}
	db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: fmt.Sprintf("tsubmit_%d_", time.Now().UnixNano())}})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	if dialect == common.DatabaseTypeSQLite {
		// SQLite :memory: databases are private to each connection.
		sqlDB.SetMaxOpenConns(1)
	}
	t.Cleanup(func() { _ = sqlDB.Close() })
	require.NoError(t, db.AutoMigrate(models...))
	t.Cleanup(func() { require.NoError(t, db.Migrator().DropTable(models...)) })
	var version string
	if dialect == common.DatabaseTypeSQLite {
		require.NoError(t, db.Raw("SELECT sqlite_version()").Scan(&version).Error)
	} else {
		require.NoError(t, db.Raw("SELECT version()").Scan(&version).Error)
	}
	t.Logf("database: %s %s", dialect, version)
	return db, dialect
}

/* APIDUO:task-lifecycle:BEGIN */
func setupTaskBillingDatabase(t *testing.T) *gorm.DB {
	t.Helper()
	db, dialect := openTaskDialectDatabase(
		t,
		&model.User{},
		&model.Channel{},
		&model.Task{},
		&model.Log{},
		&model.Token{},
		&model.SubscriptionPlan{},
		&model.UserSubscription{},
		&model.SubscriptionPreConsumeRecord{},
		&model.TaskBillingLogOutbox{},
	)
	oldDB, oldLogDB := model.DB, model.LOG_DB
	oldMain, oldLog := common.MainDatabaseType(), common.LogDatabaseType()
	oldRedis, oldMemory, oldBatch, oldConsume, oldExport := common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(dialect, dialect)
	common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = false, false, false, true, false
	t.Cleanup(func() {
		model.DB, model.LOG_DB = oldDB, oldLogDB
		common.SetDatabaseTypes(oldMain, oldLog)
		common.RedisEnabled, common.MemoryCacheEnabled, common.BatchUpdateEnabled, common.LogConsumeEnabled, common.DataExportEnabled = oldRedis, oldMemory, oldBatch, oldConsume, oldExport
		_ = model.PurgeSubscriptionPlanCache()
	})
	return db
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestExecuteTaskSubmissionCodingPlanIntentBeforeSettlement(t *testing.T) {
	db, _ := openTaskDialectDatabase(t, &model.Task{}, &model.CodingPlanReservation{}, &model.UserSubscription{}, &model.TaskBillingLogOutbox{}, &model.User{}, &model.Channel{})
	oldRedis := common.RedisEnabled
	common.RedisEnabled = false
	t.Cleanup(func() { common.RedisEnabled = oldRedis })
	previous := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previous })
	require.NoError(t, db.Create(&model.UserSubscription{Id: 2, UserId: 1, CodingEnabled: true}).Error)
	r := &model.CodingPlanReservation{RequestId: "billing-request", UserId: 1, UserSubscriptionId: 2, TokenId: 3, ReservedQuota: 100}
	require.NoError(t, db.Create(r).Error)
	c, _ := newPluginProtocolTestContext(false, false)
	setProtocolRequestBackground(c, true)
	c.Set(model.CodingPlanTokenContextKey, r.TokenId)
	previousLogConsumeEnabled := common.LogConsumeEnabled
	common.LogConsumeEnabled = false
	t.Cleanup(func() { common.LogConsumeEnabled = previousLogConsumeEnabled })
	var events []string
	billing := &taskSubmissionTestBilling{events: &events, settleErr: errors.New("interrupted")}
	billing.onSettle = func() {
		var task model.Task
		require.NoError(t, db.First(&task).Error)
		require.True(t, task.PrivateData.ResponsesBackground)
		require.Equal(t, r.RequestId, task.PrivateData.Execution.RequestID)
		require.Equal(t, 60, task.Quota)
		require.NoError(t, db.First(r, r.Id).Error)
		require.True(t, r.SettlementPending)
		require.EqualValues(t, -40, r.SettlementDelta)
	}
	info := taskSubmissionRelayInfo(billing)
	info.RequestId, info.SubscriptionId, info.BillingSource = r.RequestId, r.UserSubscriptionId, service.BillingSourceSubscription
	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{UpstreamTaskID: "upstream", Platform: "plugin", Quota: 60}, nil
	})
	require.Nil(t, taskErr)
	require.NotNil(t, outcome)
	assert.Equal(t, []string{"reserve", "settle"}, events)
	assert.Zero(t, billing.refunds)
	var count int64
	require.NoError(t, db.Model(&model.Task{}).Where("task_id = ?", "task_public").Count(&count).Error)
	assert.Equal(t, int64(1), count)
}

// APIDUO:billing-recovery:BEGIN
const settlementTestPlugin = `
export const meta={apiVersion:1,key:"generic-settlement",name:"Generic settlement",version:"1.0.0",author:{name:"Test"},models:["document-model"],fetchMode:"per_task",usageSchema:{units:{type:"number",unit:"count"}}};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/compile",body:ctx.requestBody};}
export function parseSubmitResponse(ctx,resp){return {taskId:"vendor-job",taskData:resp.body,immediate:{status:resp.body.status,reason:"provider rejected job"}};}
export function extractUsage(){return {units:4};}
export function extractUsageOnComplete(ctx,result,body){return body.usage;}
export function parseTaskResult(){throw new Error("completed submissions must not poll");}
export function buildQueryRequest(){throw new Error("completed submissions must not poll");}
`

// APIDUO:billing-recovery:END
func TestImmediateTaskSettlementDatabase(t *testing.T) {
	db := setupTaskBillingDatabase(t)
	const expression = `u("units") == 7 ? tier("missing", u("missing") * 1.0) : u("units") == 8 ? tier("invalid", -1.0) : u("units") > 3 ? tier("bulk", u("units") * 0.01) : tier("small", u("units") * 0.01)`
	withTieredBillingConfig(t, map[string]string{"document-model": "tiered_expr"}, map[string]string{"document-model": expression})
	// APIDUO:billing-recovery:BEGIN
	plugin, err := pluginruntime.CompilePlugin(settlementTestPlugin, pluginruntime.Options{})
	// APIDUO:billing-recovery:END
	require.NoError(t, err)
	for index, tc := range []struct {
		name, status string
		actual       any
		count        float64
	}{
		{"partial", "SUCCESS", 2, 2}, {"zero", "SUCCESS", 0, 0}, {"larger", "SUCCESS", 6, 6},
		{"invalid usage", "SUCCESS", -1, 4}, {"expression failure", "SUCCESS", 7, 4}, {"negative result", "SUCCESS", 8, 4}, {"missing usage", "SUCCESS", nil, 4}, {"failed", "FAILURE", 9, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("Content-Type", "application/json")
				body := map[string]any{"status": tc.status}
				if tc.actual != nil {
					body["usage"] = map[string]any{"units": tc.actual}
				}
				encoded, err := common.Marshal(body)
				if err != nil {
					panic(err)
				}
				_, _ = w.Write(encoded)
			}))
			defer server.Close()
			initial := int(20 * common.QuotaPerUnit)
			user := model.User{Username: fmt.Sprintf("task_user_%d", index), AffCode: fmt.Sprintf("task_aff_%d", index), Quota: initial}
			require.NoError(t, db.Create(&user).Error)
			ch := model.Channel{Name: "test provider", Type: constant.ChannelTypeTaskPlugin}
			require.NoError(t, db.Create(&ch).Error)
			c := taskSubmissionTestContext()
			c.Set("group", "default")
			c.Set("username", user.Username)
			c.Set("task_request", map[string]any{"model": "document-model"})
			c.Set(pluginruntime.ContextKeyPinnedPlugin, pluginruntime.PinnedPlugin{Plugin: plugin})
			common.SetContextKey(c, constant.ContextKeyOriginalModel, "document-model")
			common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
			common.SetContextKey(c, constant.ContextKeyChannelId, ch.Id)
			common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
			info := taskSubmissionRelayInfo(nil)
			info.UserId = user.Id
			info.OriginModelName = "document-model"
			info.UserGroup = "default"
			info.UsingGroup = "default"
			info.IsPlayground = true
			info.UserSetting.BillingPreference = "wallet_only"
			info.PublicTaskID = model.GenerateTaskID()
			info.LockedChannel = &ch
			outcome, taskErr := executeTaskSubmission(c, info)
			require.Nil(t, taskErr)
			require.NotNil(t, outcome)
			want := common.QuotaRound(tc.count * 0.01 * common.QuotaPerUnit)
			assert.Equal(t, want, outcome.Result.Quota)
			assert.Equal(t, want, info.PriceData.Quota)
			var stored model.Task
			require.NoError(t, db.Where("task_id = ?", info.PublicTaskID).First(&stored).Error)
			assert.Equal(t, want, stored.Quota)
			assert.Equal(t, model.TaskStatus(tc.status), stored.Status)
			assert.Positive(t, stored.FinishTime)
			assert.Equal(t, float64(4), info.TieredBillingSnapshot.EstimatedQuotaBeforeGroup/(0.01*common.QuotaPerUnit))
			if tc.status == "SUCCESS" {
				assert.Equal(t, tc.count, stored.PrivateData.BillingContext.TieredSnapshot.UsageFacts["units"])
			}
			var updated model.User
			require.NoError(t, db.First(&updated, user.Id).Error)
			assert.Equal(t, initial-want, updated.Quota)
			assert.Equal(t, want, updated.UsedQuota)
			var logs []model.Log
			require.NoError(t, db.Where("user_id = ?", user.Id).Find(&logs).Error)
			require.Len(t, logs, 1)
			assert.Equal(t, want, logs[0].Quota)
			var other map[string]any
			require.NoError(t, common.UnmarshalJsonStr(logs[0].Other, &other))
			if tc.status == "SUCCESS" {
				assert.Equal(t, tc.count, other["usage_facts"].(map[string]any)["units"])
			}
			assert.False(t, c.Writer.Written(), "presentation must follow persistence and settlement")
			require.NoError(t, info.Billing.Settle(want))
			info.Billing.Refund(c)
			require.NoError(t, db.First(&updated, user.Id).Error)
			assert.Equal(t, initial-want, updated.Quota, "terminal settlement is idempotent")
		})
	}
}

/* APIDUO:task-lifecycle:END */
// Exercise real route preparation, channel re-pinning and wallet/token/
// subscription accounting. Only selection of the second channel is
// deterministic here.
func TestStructuredTaskRetryDatabase(t *testing.T) {
	db := setupTaskBillingDatabase(t)
	previousRetries, previousDisable, previousLog := common.RetryTimes, common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled
	common.RetryTimes, common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled = 1, false, false
	t.Cleanup(func() {
		common.RetryTimes, common.AutomaticDisableChannelEnabled, constant.ErrorLogEnabled = previousRetries, previousDisable, previousLog
	})
	service.InitHttpClient()
	withTieredBillingConfig(t, map[string]string{"document-model": "tiered_expr"}, map[string]string{"document-model": `tier("fixed",0.01)`})
	const source = `
export const meta={apiVersion:1,key:"KEY",name:"Retry test",version:"1.0.0",author:{name:"Test"},models:["document-model"],fetchMode:"per_task",
routes:[{method:"POST",path:"/plugin/submit",type:"submit",decode:"create",render:"show"OPT}]};
export const native={
  create(ctx){return {kind:"submit",model:ctx.body.value.model,requestBody:ctx.body.value};},
  show(ctx,task){return {id:task.task_id};},
  error(ctx,e){return {by:meta.key,upstream:e.upstream || null,message:e.message};}
};
export function buildSubmitRequest(ctx){return {url:ctx.baseUrl+"/"+meta.key,body:ctx.requestBody};}
export function parseSubmitResponse(ctx,resp){return {taskId:resp.body.id,taskData:resp.body};}
export function buildQueryRequest(){return {};}
export function parseTaskResult(){return {status:"SUCCESS"};}
`
	registry := pluginruntime.NewRegistry()
	for _, spec := range []struct {
		key string
		opt string
	}{
		{"retry-alpha", `,upstreamError:"structured"`},
		{"retry-beta", `,upstreamError:"structured"`},
		{"retry-plain", ""},
	} {
		code := strings.Replace(strings.Replace(source, "KEY", spec.key, 1), "OPT", spec.opt, 1)
		_, err := registry.Register(code, pluginruntime.Options{})
		require.NoError(t, err)
	}
	gen := registry.Generation()
	candidates := gen.LookupDeclaredRoutes("POST", "/plugin/submit")
	require.Len(t, candidates, 3)
	for i, tc := range []struct {
		name        string
		secondIdx   int
		status      int
		billingPref string
		want        string
	}{
		{"final HTTP failure", 1, 400, "wallet_only", `{"by":"retry-beta","upstream":{"status":400,"code":2101,"retryAfter":"2"},"message":"Invalid request"}`},
		{"retry switches to non-structured plugin", 2, 400, "wallet_only", `{"by":"retry-plain","upstream":null,"message":"{\"error\":{\"code\":2101,\"message\":\"last-private\"}}"}`},
		{"local failure", 1, 0, "wallet_only", `{"by":"retry-beta","upstream":null,"message":"Task request failed"}`},
		{"retry succeeds", 1, 200, "wallet_only", ""},
		{"subscription final failure refunds", 1, 503, "subscription_only", `{"by":"retry-beta","upstream":{"status":503,"retryAfter":"2"},"message":"Task request failed"}`},
		{"subscription retry succeeds and settles idempotently", 1, 200, "subscription_only", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if tc.billingPref == "subscription_only" && tc.status != 200 && common.UsingMainDatabase(common.DatabaseTypeSQLite) {
				// model.RefundSubscriptionPreConsume opens a nested DB.Transaction,
				// which deadlocks on a single-connection SQLite :memory: pool.
				t.Skip("subscription refund requires multi-connection DB (verified on MySQL and PostgreSQL)")
			}
			initial := int(20 * common.QuotaPerUnit)
			charge := common.QuotaRound(0.01 * common.QuotaPerUnit)
			user := model.User{Username: fmt.Sprintf("retry_user_%d", i), AffCode: fmt.Sprintf("retry_%d", i), Quota: initial}
			require.NoError(t, db.Create(&user).Error)
			token := model.Token{UserId: user.Id, Key: fmt.Sprintf("retry-token-%d", i), RemainQuota: initial}
			require.NoError(t, db.Create(&token).Error)
			var sub *model.UserSubscription
			if tc.billingPref == "subscription_only" {
				plan := model.SubscriptionPlan{
					Title:               fmt.Sprintf("RetryPlan-%d", i),
					DurationUnit:        model.SubscriptionDurationDay,
					DurationValue:       1,
					TotalAmount:         int64(initial),
					QuotaResetPeriod:    model.SubscriptionResetNever,
					AllowWalletOverflow: common.GetPointer(false),
					Enabled:             true,
				}
				require.NoError(t, db.Create(&plan).Error)
				now := model.GetDBTimestamp()
				created := model.UserSubscription{
					UserId:              user.Id,
					PlanId:              plan.Id,
					AmountTotal:         int64(initial),
					AmountUsed:          0,
					StartTime:           now,
					EndTime:             now + 3600,
					Status:              "active",
					AllowWalletOverflow: false,
				}
				require.NoError(t, db.Create(&created).Error)
				sub = &created
			}
			secondKey := candidates[tc.secondIdx].Plugin.Meta.Key
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if sub != nil {
					var heldSub model.UserSubscription
					assert.NoError(t, db.First(&heldSub, sub.Id).Error)
					assert.Equal(t, int64(charge), heldSub.AmountUsed)
				} else {
					var held model.User
					assert.NoError(t, db.First(&held, user.Id).Error)
					assert.Equal(t, initial-charge, held.Quota)
				}
				w.Header().Set("Content-Type", "application/json")
				if calls.Add(1) == 1 {
					assert.Equal(t, "/retry-alpha", r.URL.Path)
					w.Header().Set("Retry-After", "9")
					w.WriteHeader(http.StatusUnauthorized)
					_, _ = w.Write([]byte(`{"code":123,"message":"first-private"}`))
					return
				}
				assert.Equal(t, "/"+secondKey, r.URL.Path)
				w.Header().Set("Retry-After", "2")
				w.WriteHeader(tc.status)
				if tc.status == 200 {
					_, _ = w.Write([]byte(`{"id":"vendor-job"}`))
					return
				}
				_, _ = w.Write([]byte(`{"error":{"code":2101,"message":"last-private"}}`))
			}))
			defer server.Close()
			channels := make([]model.Channel, len(candidates))
			for j, candidate := range candidates {
				channels[j] = model.Channel{Name: candidate.Plugin.Meta.Key, Type: constant.ChannelTypeTaskPlugin, Key: "test", BaseURL: &server.URL}
				channels[j].SetSetting(kitdto.ChannelSettings{TaskPluginKey: candidate.Plugin.Meta.Key})
				require.NoError(t, db.Create(&channels[j]).Error)
			}
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Request = httptest.NewRequest("POST", "/plugin/submit", strings.NewReader(`{"model":"document-model"}`))
			c.Request.Header.Set("Content-Type", "application/json")
			c.Set("group", "default")
			c.Set("username", user.Username)
			c.Set("id", user.Id)
			c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{Generation: gen, Plugin: candidates[0].Plugin, Route: candidates[0].Route, Candidates: candidates})
			middleware.PrepareTaskPluginRoute()(c)
			require.False(t, c.IsAborted(), rec.Body.String())
			require.Nil(t, middleware.SetupContextForSelectedChannel(c, &channels[0], "document-model"))
			info := taskSubmissionRelayInfo(nil)
			info.RequestId = fmt.Sprintf("retry-req-%d", i)
			info.UserId, info.TokenId, info.TokenKey = user.Id, token.Id, token.Key
			info.UserGroup, info.OriginModelName = "default", "document-model"
			info.UserSetting.BillingPreference = tc.billingPref
			info.PublicTaskID, info.LockedChannel = model.GenerateTaskID(), &channels[0]
			outcome, taskErr := executeTaskSubmissionWith(c, info, func(ctx *gin.Context, ri *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
				if ri.RetryIndex == 1 && tc.status == 0 {
					return nil, service.TaskErrorWrapperLocal(errors.New("local failure"), "local", 500)
				}
				result, err := relay.RelayTaskSubmit(ctx, ri)
				if err != nil && tc.secondIdx != 2 {
					assert.NotContains(t, fmt.Sprint(err.Error, err.Message), "private")
				}
				ri.LockedChannel = &channels[tc.secondIdx]
				return result, err
			})
			require.False(t, c.Writer.Written())
			expectedCalls := int32(2)
			if tc.status == 0 {
				expectedCalls = 1
			}
			require.Equal(t, expectedCalls, calls.Load(), "%+v", taskErr)
			var tasks int64
			require.NoError(t, db.Model(&model.Task{}).Where("user_id = ?", user.Id).Count(&tasks).Error)
			if tc.status == 200 {
				require.Nil(t, taskErr)
				require.NotNil(t, outcome)
				assert.Equal(t, int64(1), tasks)
				require.NoError(t, info.Billing.Settle(charge))
				info.Billing.Refund(c)
			} else {
				require.NotNil(t, taskErr)
				assert.Nil(t, outcome)
				assert.Zero(t, tasks)
				respondTaskSubmissionError(c, taskErr)
				assert.Equal(t, taskErr.StatusCode, rec.Code)
				assert.JSONEq(t, tc.want, rec.Body.String())
				charge = 0
			}
			require.Eventually(t, func() bool {
				var u model.User
				var tok model.Token
				if db.First(&u, user.Id).Error != nil || db.First(&tok, token.Id).Error != nil {
					return false
				}
				if sub != nil {
					var s model.UserSubscription
					if db.First(&s, sub.Id).Error != nil {
						return false
					}
					if tc.status != 200 {
						var recRow model.SubscriptionPreConsumeRecord
						if db.Where("request_id = ?", info.RequestId).First(&recRow).Error != nil || recRow.Status != "refunded" {
							return false
						}
					}
					return s.AmountUsed == int64(charge) && u.Quota == initial && u.UsedQuota == charge && tok.RemainQuota == initial-charge && tok.UsedQuota == charge
				}
				return u.Quota == initial-charge && u.UsedQuota == charge && tok.RemainQuota == initial-charge && tok.UsedQuota == charge
			}, 3*time.Second, 10*time.Millisecond)
		})
	}
}

func TestStructuredSubmitPreservesRetryPolicy(t *testing.T) {
	c := taskSubmissionTestContext()
	c.Set(pluginruntime.ContextKeyPinnedRoute, pluginruntime.PinnedRoute{
		Route: pluginruntime.Route{Type: pluginruntime.RouteTypeSubmit, UpstreamError: pluginruntime.RouteUpstreamErrorStructured},
	})
	for _, tc := range []struct {
		status int
		want   string
	}{
		{400, "stop"}, {408, "stop"}, {504, "stop"}, {524, "stop"},
		{401, "retry"}, {403, "retry"}, {429, "retry"}, {503, "retry"},
	} {
		taskErr := &dto.TaskError{StatusCode: tc.status, Upstream: &dto.TaskUpstreamError{Status: tc.status}}
		assert.Equal(t, tc.want, decideTaskRetry(c, taskErr, 1).Action, tc.status)
		assert.Equal(t, "stop", decideTaskRetry(c, taskErr, 0).Action, tc.status)
	}
}

func TestAcceptedSubmitStreamNeverRetries(t *testing.T) {
	c := taskSubmissionTestContext()
	assert.Equal(t, service.PolicyDecision{Action: "stop", Reason: "task_accepted", Source: "system"}, decideTaskRetry(c, &dto.TaskError{StatusCode: 502, LocalError: true, NoRetry: true}, 3))
}

// Local task rejections carry a message but no cause; the response and the
// decision record must still be produced.
func TestRespondTaskSubmissionErrorWithoutCause(t *testing.T) {
	previousErrorLog := constant.ErrorLogEnabled
	constant.ErrorLogEnabled = false
	t.Cleanup(func() { constant.ErrorLogEnabled = previousErrorLog })
	c := taskSubmissionTestContext()
	taskErr := &dto.TaskError{Code: "get_channel_failed", Message: "no channel", StatusCode: http.StatusServiceUnavailable, LocalError: true}
	require.NotPanics(t, func() { respondTaskSubmissionError(c, taskErr) })
	assert.Equal(t, http.StatusServiceUnavailable, c.Writer.Status())
	events := service.RequestPolicy(c).Events()
	require.Len(t, events, 1)
	assert.Equal(t, service.PolicyDecision{Action: "stop", Reason: "request_failed", Source: "system"}, events[0].Decision)
	assert.Equal(t, http.StatusServiceUnavailable, events[0].Status)
	assert.Equal(t, service.PolicyDecision{Action: "stop", Reason: "local_rejection", Source: "system"}, decideTaskRetry(c, &dto.TaskError{StatusCode: http.StatusForbidden, LocalError: true, Message: "billing"}, 2), "local errors stop once the status rules do not force a retry")
}

func TestExecuteTaskSubmissionRefundsWhenFinalReserveFails(t *testing.T) {
	events := []string{}
	setupTaskSubmissionDatabase(t, true, &events)
	billing := &taskSubmissionTestBilling{events: &events, reserveErr: errors.New("insufficient funds")}
	c := taskSubmissionTestContext()
	info := taskSubmissionRelayInfo(billing)
	outcome, taskErr := executeTaskSubmissionWith(c, info, func(*gin.Context, *relaycommon.RelayInfo) (*relay.TaskSubmitResult, *dto.TaskError) {
		return &relay.TaskSubmitResult{Platform: "plugin", Quota: 600, Immediate: &relaycommon.TaskInfo{Status: "SUCCESS"}}, nil
	})
	require.Nil(t, outcome)
	require.NotNil(t, taskErr)
	assert.Equal(t, http.StatusForbidden, taskErr.StatusCode)
	assert.Equal(t, []string{"reserve", "refund"}, events)
	assert.Equal(t, 1, billing.refunds)
	assert.False(t, c.Writer.Written())
}

/* APIDUO:task-lifecycle:BEGIN */
func TestLocalImageSubmissionReservesSubscription(t *testing.T) {
	// The dispatcher lives for the process lifetime and uses model.DB on every wake-up.
	if os.Getenv("TEST_LOCAL_IMAGE_BILLING_WORKER") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestLocalImageSubmissionReservesSubscription$")
		cmd.Env = append(os.Environ(), "TEST_LOCAL_IMAGE_BILLING_WORKER=1", "LOCAL_IMAGE_ASYNC_ENABLED=true")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	require.NoError(t, i18n.Init())
	db, dialect := openTaskDialectDatabase(t, &model.User{}, &model.Channel{}, &model.Task{}, &model.Log{}, &model.TaskBillingLogOutbox{}, &model.SubscriptionPlan{}, &model.UserSubscription{}, &model.SubscriptionPreConsumeRecord{})
	model.DB, model.LOG_DB = db, db
	common.SetDatabaseTypes(dialect, dialect)
	common.MemoryCacheEnabled, common.RedisEnabled, common.BatchUpdateEnabled = false, false, false
	require.NoError(t, ratio_setting.UpdateModelPriceByJSONString(`{"local-image":0.02}`))
	release := make(chan struct{})
	finish := sync.OnceFunc(func() { close(release) })
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		<-release
		var body struct{ Prompt, Model string }
		if err := common.DecodeJson(r.Body, &body); err != nil || body.Prompt != "local-success" || body.Model != "vendor-image" {
			http.Error(w, "generation failed", http.StatusBadRequest)
			return
		}
		_, _ = w.Write([]byte(`{"data":[{"url":"https://cdn.example.com/image.png"}]}`))
	}))
	t.Cleanup(server.Close)
	t.Cleanup(finish)
	const wallet = 100_000
	cost := common.QuotaFromFloat(0.02 * common.QuotaPerUnit * 0.5)
	user := model.User{Username: "subscriber", Quota: wallet}
	plan := model.SubscriptionPlan{Title: "image quota"}
	require.NoError(t, db.Create(&user).Error)
	require.NoError(t, db.Create(&plan).Error)
	sub := model.UserSubscription{UserId: user.Id, PlanId: plan.Id, Status: "active", EndTime: time.Now().Add(time.Hour).Unix(), AmountTotal: int64(2 * cost)}
	require.NoError(t, db.Create(&sub).Error)
	ch := model.Channel{Type: constant.ChannelTypeOpenAI, Name: "images", BaseURL: &server.URL, ModelMapping: new(`{"local-image":"vendor-image"}`)}
	require.NoError(t, db.Create(&ch).Error)

	submit := func(t *testing.T, id string, options map[string]any) (*taskSubmissionOutcome, *dto.TaskError) {
		t.Helper()
		c := taskSubmissionTestContext()
		body := map[string]any{"model": "local-image", "prompt": id}
		maps.Copy(body, options)
		raw, err := common.Marshal(body)
		require.NoError(t, err)
		c.Request = httptest.NewRequest(http.MethodPost, "/v1/images/generations/async", bytes.NewReader(raw))
		c.Set("model_mapping", ch.GetModelMapping())
		common.SetContextKey(c, constant.ContextKeyChannelType, ch.Type)
		common.SetContextKey(c, constant.ContextKeyChannelId, ch.Id)
		common.SetContextKey(c, constant.ContextKeyChannelBaseUrl, server.URL)
		info := taskSubmissionRelayInfo(nil)
		info.UserId, info.UserGroup, info.OriginModelName = user.Id, "default", "local-image"
		info.PublicTaskID, info.RequestId, info.LockedChannel = id, id, &ch
		info.IsPlayground = true
		info.UserSetting.BillingPreference = "subscription_only"
		info.UserSetting.QuotaWarningEnabled = new(false)
		info.UserSetting.ApiduoDiscounts = []byte(`[{"groups":"default","models":"local-image","rate":0.5}]`)
		return executeTaskSubmission(c, info)
	}

	for _, tc := range []struct {
		field string
		value any
	}{
		{"n", 2},
		{"sequential_image_generation", map[string]string{"type": "auto"}},
		{"sequential_image_generation", "auto"},
		{"sequential_image_generation", common.RawMessage(`{"type":"disabled","type":"auto"}`)},
		{"max_images", 4},
		{"num_images", " 3 "},
		{"best_of", 2},
		{"parameters", map[string]int{"n": 2}},
		{"sequential_image_generation_options", map[string]int{"max_images": 4}},
		{"layer_decomposition_options", map[string]int{"max_images": 3}},
		{"layer_decomposition", true},
		{"layer_decomposition_options", map[string]any{}},
	} {
		t.Run("reject_"+tc.field+"_before_reservation", func(t *testing.T) {
			outcome, taskErr := submit(t, t.Name(), map[string]any{tc.field: tc.value})
			var rows, reservations int64
			require.NoError(t, db.Model(&model.Task{}).Count(&rows).Error)
			require.NoError(t, db.Model(&model.SubscriptionPreConsumeRecord{}).Count(&reservations).Error)
			require.NoError(t, db.First(&sub, sub.Id).Error)
			assert.Zero(t, rows)
			assert.Zero(t, reservations)
			assert.Zero(t, sub.AmountUsed)
			assert.Nil(t, outcome)
			require.NotNil(t, taskErr)
			assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
			assert.Equal(t, "invalid_request", taskErr.Code)
			assert.Equal(t, "locally executed asynchronous image requests can generate only one image at a time", taskErr.Message)
		})
	}
	t.Run("reject_explicit_base64_before_submission", func(t *testing.T) {
		outcome, taskErr := submit(t, "base64-rejected", map[string]any{"response_format": "b64_json"})
		var rows int64
		require.NoError(t, db.Model(&model.Task{}).Count(&rows).Error)
		assert.Zero(t, rows)
		assert.Nil(t, outcome)
		require.NotNil(t, taskErr)
		assert.Equal(t, http.StatusBadRequest, taskErr.StatusCode)
		assert.Equal(t, "invalid_request", taskErr.Code)
		assert.Equal(t, "asynchronous image requests only deliver URLs; use the synchronous image endpoint for base64 responses", taskErr.Message)
	})
	if t.Failed() {
		return
	}

	for i, tc := range []struct {
		id      string
		options map[string]any
	}{
		{"local-success", map[string]any{"n": 1, "sequential_image_generation": "disabled", "layer_decomposition_options": map[string]string{"type": "disabled"}}},
		{"local-failure", map[string]any{"sequential_image_generation": map[string]string{"type": "disabled"}, "num_images": "unknown"}},
	} {
		outcome, taskErr := submit(t, tc.id, tc.options)
		require.Nil(t, taskErr)
		require.NotNil(t, outcome.RelayInfo.Billing)
		assert.Equal(t, cost, outcome.RelayInfo.Billing.GetPreConsumedQuota())
		var stored model.Task
		require.NoError(t, db.First(&stored, outcome.Task.ID).Error)
		assert.Equal(t, service.BillingSourceSubscription, stored.PrivateData.BillingSource)
		assert.Equal(t, sub.Id, stored.PrivateData.SubscriptionId)
		assert.Equal(t, cost, stored.Quota)
		require.NotNil(t, stored.PrivateData.BillingContext)
		assert.Equal(t, new(0.5), stored.PrivateData.BillingContext.GroupRatio)
		assert.Equal(t, new(0.0), stored.PrivateData.BillingContext.ModelRatio)
		assert.True(t, stored.PrivateData.BillingContext.HasSpecialRatio)
		assert.Equal(t, 0.5, stored.PrivateData.BillingContext.GroupSpecialRatio)
		require.NoError(t, db.First(&sub, sub.Id).Error)
		assert.Equal(t, int64((i+1)*cost), sub.AmountUsed)
	}
	rejected, taskErr := submit(t, "local-rejected", map[string]any{"n": "unknown"})
	require.NotNil(t, taskErr)
	assert.Equal(t, http.StatusForbidden, taskErr.StatusCode)
	assert.Nil(t, rejected)
	var rows int64
	require.NoError(t, db.Model(&model.Task{}).Count(&rows).Error)
	assert.Equal(t, int64(2), rows)

	finish()
	require.EventuallyWithT(t, func(check *assert.CollectT) {
		var success, failed model.Task
		require.NoError(check, db.Where("task_id = ?", "local-success").First(&success).Error)
		require.NoError(check, db.Where("task_id = ?", "local-failure").First(&failed).Error)
		assert.Equal(check, model.TaskStatus(model.TaskStatusSuccess), success.Status)
		assert.Equal(check, cost, success.Quota)
		assert.Equal(check, model.TaskStatus(model.TaskStatusFailure), failed.Status)
		assert.Zero(check, failed.Quota)
	}, 5*time.Second, 10*time.Millisecond)
	require.NoError(t, db.First(&sub, sub.Id).Error)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, int64(cost), sub.AmountUsed)
	assert.Equal(t, wallet, user.Quota)
	assert.Equal(t, cost, user.UsedQuota)
}

/* APIDUO:task-lifecycle:END */

/* APIDUO:task-lifecycle:BEGIN */
func TestFailedTaskRefundsDespiteTokenFallbackPrice(t *testing.T) {
	db := setupTaskBillingDatabase(t)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"status":"failed"}`))
	}))
	t.Cleanup(server.Close)
	cfg := &kitdto.AdvancedAsyncConfig{
		Submit:  kitdto.AdvancedAsyncSubmit{UpstreamPath: "/submit"},
		Query:   kitdto.AdvancedAsyncQuery{UpstreamPath: "/query"},
		Fields:  kitdto.AdvancedAsyncFields{TaskIDPath: []string{"id"}, StatusPath: []string{"status"}},
		Billing: kitdto.AdvancedAsyncBilling{TokenFallbackPrice: 0.5},
	}
	require.NoError(t, cfg.Validate())
	ch := model.Channel{Type: constant.ChannelTypeAdvancedAsync, BaseURL: &server.URL}
	ch.SetOtherSettings(kitdto.ChannelOtherSettings{AdvancedAsync: cfg})
	require.NoError(t, db.Create(&ch).Error)
	oldFactory := service.GetTaskAdaptorFunc
	service.GetTaskAdaptorFunc = func(constant.TaskPlatform) service.TaskPollingAdaptor { return &advancedcustomasync.Adaptor{} }
	t.Cleanup(func() { service.GetTaskAdaptorFunc = oldFactory })
	const initial, reserved = 500_000, 10_000
	user := model.User{Username: "fallback", Quota: initial - reserved, UsedQuota: reserved}
	require.NoError(t, db.Create(&user).Error)
	task := model.Task{TaskID: "no-tokens", Status: model.TaskStatusInProgress, UserId: user.Id, ChannelId: ch.Id, Quota: reserved}
	require.NoError(t, db.Create(&task).Error)
	for range 2 {
		require.NoError(t, service.PollTaskOnce(t.Context(), &task))
		require.NoError(t, db.First(&task, task.ID).Error)
	}
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), task.Status)
	assert.Zero(t, task.Quota)
	require.NoError(t, db.First(&user, user.Id).Error)
	assert.Equal(t, initial, user.Quota)
	assert.Zero(t, user.UsedQuota)
}

/* APIDUO:task-lifecycle:END */
