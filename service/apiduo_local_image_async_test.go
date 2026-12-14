package service

import (
	"context"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"

	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestApiduoLocalImageAsyncRotation(t *testing.T) {
	// Run one dispatch pass without starting the process-wide background dispatcher.
	if os.Getenv("TEST_LOCAL_IMAGE_ROTATION") != "1" {
		cmd := exec.CommandContext(t.Context(), os.Args[0], "-test.run=^TestApiduoLocalImageAsyncRotation$")
		cmd.Env = append(os.Environ(), "TEST_LOCAL_IMAGE_ROTATION=1", "LOCAL_IMAGE_ASYNC_ENABLED=true")
		output, err := cmd.CombinedOutput()
		require.NoError(t, err, "%s", output)
		return
	}
	apiduoLocalImageAsyncKickOnce.Do(func() {})

	var requests atomic.Int32
	useTaskRefundDatabase(t)
	channels := []model.Channel{
		{Name: "A", Type: constant.ChannelTypeOpenAI, BaseURL: common.GetPointer("http://upstream.invalid")},
		{Name: "B", Type: constant.ChannelTypeOpenAI, BaseURL: common.GetPointer("http://upstream.invalid/b")},
	}
	for i := range channels {
		ch := &channels[i]
		ch.Models, ch.Group, ch.Status = "image", "default", common.ChannelStatusEnabled
		ch.OtherSettings = `{"local_worker":{"concurrency":1}}`
		require.NoError(t, model.DB.Create(ch).Error)
		require.NoError(t, ch.AddAbilities(model.DB))
	}
	common.MemoryCacheEnabled = true
	model.InitChannelCache()
	a, b := &channels[0], &channels[1]
	LocalImageURLResolver = func(ch *model.Channel, _ string) (string, error) { return ch.GetBaseURL(), nil }
	// 执行器由 relay 注入；这里按渠道给答案：A 恒 429（换道），B 恒 400（失败）。
	LocalImageReplayExecutor = func(_ context.Context, ch *model.Channel, _ string, _ int, _ string, _ []byte) (string, int, time.Duration, error) {
		requests.Add(1)
		if ch.Id == channels[1].Id {
			return "", http.StatusBadRequest, 0, errors.New("upstream returned 400: generation failed")
		}
		return "", http.StatusTooManyRequests, 0, errors.New("upstream returned 429: slow down")
	}
	t.Cleanup(func() { LocalImageReplayExecutor = nil })
	const quota = 300
	seedUser(t, 7, 100)
	info := &relaycommon.RelayInfo{
		UserId: 7, UsingGroup: a.Group, OriginModelName: "image",
		ChannelMeta:   &relaycommon.ChannelMeta{ChannelId: a.Id, UpstreamModelName: "image-a"},
		TaskRelayInfo: &relaycommon.TaskRelayInfo{Action: constant.TaskActionImageGeneration},
	}
	info.PriceData.Quota = quota
	task := model.InitTask("local", info)
	task.Quota, task.ExecutionMode = quota, model.TaskExecutionModeLocal
	task.PrivateData.UpstreamKey, task.PrivateData.MultiKeyIndex = "sk-change-me", 2
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{OriginRequest: []byte(`{"model":"image"}`), UpstreamURL: channels[0].GetBaseURL()}
	require.NoError(t, task.Insert())
	callLogTaskConsumption(t, info, task)
	assert.EqualValues(t, quota, getChannelUsedQuota(t, a.Id))

	t.Run("lost CAS preserves the worker's channel", func(t *testing.T) {
		worker := *task
		worker.Status, worker.StartTime = model.TaskStatusInProgress, 123
		before := worker
		before.PrivateData.Execution = new(*worker.PrivateData.Execution)
		require.False(t, apiduoRotateLocalTask(t.Context(), &worker, a))
		assert.Equal(t, before, worker)
	})

	require.True(t, apiduoLocalImageAsyncHoldChannel(b.Id, 2))
	require.Equal(t, 1, RunLocalImageAsyncPass(t.Context(), 2))
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		apiduoLocalImageAsyncInFlightMu.Lock()
		defer apiduoLocalImageAsyncInFlightMu.Unlock()
		assert.Zero(c, apiduoLocalImageAsyncInFlight[a.Id])
		assert.Equal(c, 1, apiduoLocalImageAsyncInFlight[b.Id])
	}, 3*time.Second, time.Millisecond)
	var stored model.Task
	require.NoError(t, model.DB.First(&stored, task.ID).Error)
	assert.EqualValues(t, 1, requests.Load())
	assert.Equal(t, b.Id, stored.ChannelId)
	assert.Equal(t, a.Id, stored.PrivateData.BillingChannelId)
	assert.Equal(t, model.TaskStatusNotStart, stored.Status)
	require.NotNil(t, stored.PrivateData.Execution)
	assert.Equal(t, []int{a.Id}, stored.PrivateData.Execution.TriedChannels)
	assert.Equal(t, b.GetBaseURL(), stored.PrivateData.Execution.UpstreamURL)
	require.True(t, apiduoClaimLocalTask(&stored))
	apiduoRunLocalTask(t.Context(), &stored)
	assert.EqualValues(t, 2, requests.Load())
	assert.Equal(t, model.TaskStatus(model.TaskStatusFailure), stored.Status)
	assert.Zero(t, getTaskQuota(t, task.ID))
	assert.Equal(t, 100+quota, getUserQuota(t, info.UserId))
	assert.Zero(t, getChannelUsedQuota(t, a.Id))
	assert.Zero(t, getChannelUsedQuota(t, b.Id))
	log := getLastLog(t)
	require.NotNil(t, log)
	assert.Equal(t, model.LogTypeRefund, log.Type)
	assert.Equal(t, a.Id, log.ChannelId)
}

// Worker 里的一次 panic 不能带走进程：这条 goroutine 处理的是上游报文，
// 一个 nil 解引用会连带打死网关上所有无关请求。
func TestApiduoRunLocalTaskGuardedContainsPanic(t *testing.T) {
	task := &model.Task{TaskID: "task_guarded"}

	recovered := apiduoRunLocalTaskGuarded(context.Background(), task, func() {
		panic("boom")
	})
	if recovered == nil {
		t.Fatal("panic 必须被捕获并返回")
	}

	// 正常执行不应报告 panic。
	if recovered := apiduoRunLocalTaskGuarded(context.Background(), task, func() {}); recovered != nil {
		t.Fatalf("正常执行被误判成 panic: %v", recovered)
	}

	// nil 任务也不能让日志那一行炸掉。
	if recovered := apiduoRunLocalTaskGuarded(context.Background(), nil, func() { panic("nil task") }); recovered == nil {
		t.Fatal("panic 必须被捕获")
	}
}

// 并发度是配置项：默认 8，非法值回落默认，超大值被上限截断。
func TestApiduoLocalImageAsyncConcurrency(t *testing.T) {
	cases := map[string]int{
		"":    apiduoLocalImageAsyncDefaultConcurrency,
		"16":  16,
		"0":   apiduoLocalImageAsyncDefaultConcurrency,
		"-3":  apiduoLocalImageAsyncDefaultConcurrency,
		"abc": apiduoLocalImageAsyncDefaultConcurrency,
		"999": apiduoLocalImageAsyncMaxConcurrency,
	}
	for raw, want := range cases {
		t.Setenv("LOCAL_IMAGE_ASYNC_CONCURRENCY", raw)
		if got := apiduoLocalImageAsyncConcurrency(); got != want {
			t.Errorf("LOCAL_IMAGE_ASYNC_CONCURRENCY=%q => %d, want %d", raw, got, want)
		}
	}
}

// 认领与回收必须共用一个时钟：一边写「我开始于」，另一边问「这是不是太旧了」。
// 两边读不同的钟，几分钟偏移就能把活任务判死。
func TestApiduoClaimLocalTaskUsesTheSharedClock(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "tasks.db")), &gorm.Config{})
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	if err := db.AutoMigrate(&model.Task{}); err != nil {
		t.Fatalf("migrate: %v", err)
	}
	previousDB := model.DB
	model.DB = db
	t.Cleanup(func() { model.DB = previousDB })

	task := &model.Task{TaskID: "task_clock", Status: model.TaskStatusNotStart, ExecutionMode: model.TaskExecutionModeLocal}
	if err := db.Create(task).Error; err != nil {
		t.Fatalf("create: %v", err)
	}

	previousClock := apiduoLocalImageAsyncClock
	apiduoLocalImageAsyncClock = func() int64 { return 1000 }
	t.Cleanup(func() { apiduoLocalImageAsyncClock = previousClock })

	if !apiduoClaimLocalTask(task) {
		t.Fatal("claim should win on a fresh row")
	}
	var stored model.Task
	if err := db.Where("task_id = ?", "task_clock").First(&stored).Error; err != nil {
		t.Fatalf("reload: %v", err)
	}
	if stored.StartTime != 1000 {
		t.Fatalf("start_time = %d, want the injected clock value 1000", stored.StartTime)
	}
	if stored.Status != model.TaskStatusInProgress {
		t.Fatalf("status = %s", stored.Status)
	}
	// 本地执行没有真实进度，领取时不该编一个数字出来。
	if stored.Progress != "" {
		t.Fatalf("progress = %q, want empty while the gateway cannot measure it", stored.Progress)
	}
}

// 回收截止点由同一个时钟推出：超时 5 分钟 + 1 分钟余量。
func TestApiduoLocalImageAsyncReapCutoff(t *testing.T) {
	const now = int64(1_000_000)
	if got := apiduoLocalImageAsyncReapCutoff(now); got != now-360 {
		t.Fatalf("cutoff = %d, want %d", got, now-360)
	}
}

// 轮转只改顺序，不改每个渠道内部的先后，也不丢任务。
func TestApiduoLocalImageAsyncInterleaved(t *testing.T) {
	build := func(channelID int, ids ...string) []*model.Task {
		out := make([]*model.Task, 0, len(ids))
		for _, id := range ids {
			out = append(out, &model.Task{TaskID: id, ChannelId: channelID})
		}
		return out
	}

	// 单渠道：顺序原样（单供应商不该被降速）。
	single := build(1, "a1", "a2", "a3")
	got := apiduoLocalImageAsyncInterleaved(single)
	for i := range single {
		if got[i].TaskID != single[i].TaskID {
			t.Fatalf("single channel order changed: %v", got)
		}
	}

	// 双渠道：交替，且各自保序。
	mixed := append(build(1, "a1", "a2", "a3"), build(2, "b1", "b2")...)
	got = apiduoLocalImageAsyncInterleaved(mixed)
	want := []string{"a1", "b1", "a2", "b2", "a3"}
	if len(got) != len(want) {
		t.Fatalf("length %d, want %d", len(got), len(want))
	}
	for i, id := range want {
		if got[i].TaskID != id {
			t.Fatalf("position %d = %s, want %s (%v)", i, got[i].TaskID, id, got)
		}
	}
}

// 请求体按「执行时那条渠道」重新映射：运营配映射就是为了让这条渠道能参与，
// 把它排除在轮换之外正好相反。
func TestApiduoLocalImageBodyPreparesPerChannel(t *testing.T) {
	mapping := `{"client-model":"vendor-model"}`
	channel := &model.Channel{Id: 7}
	channel.ModelMapping = &mapping

	task := &model.Task{TaskID: "task_body"}
	task.Properties.OriginModelName = "client-model"
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{
		OriginRequest: []byte(`{"model":"client-model","seed":9007199254740993,"prompt":"x"}`),
		Request:       []byte(`{"model":"submitting-channel-name"}`),
	}

	body, upstream, err := apiduoLocalImageBody(channel, task)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if upstream != "vendor-model" {
		t.Fatalf("upstream = %q, want vendor-model", upstream)
	}
	if !strings.Contains(string(body), `"model":"vendor-model"`) {
		t.Fatalf("body was not re-mapped: %s", body)
	}
	// 大整数不能被 float64 舍入：换种子就是换图。
	if !strings.Contains(string(body), "9007199254740993") {
		t.Fatalf("seed lost precision: %s", body)
	}
	// 同步 Images 入口把缺省格式归一到 url；重放必须同口径，否则上游按
	// 自己的默认回 b64_json，本地任务没有 URL 可交付。
	if !strings.Contains(string(body), `"response_format":"url"`) {
		t.Fatalf("response_format was not normalized: %s", body)
	}
}

// 客户端明确要 b64_json 时保留：改写格式等于替客户端换契约。
func TestApiduoLocalImageBodyKeepsExplicitBase64Format(t *testing.T) {
	channel := &model.Channel{Id: 7}
	task := &model.Task{TaskID: "task_b64"}
	task.Properties.OriginModelName = "client-model"
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{
		OriginRequest: []byte(`{"model":"client-model","response_format":"b64_json"}`),
	}

	body, _, err := apiduoLocalImageBody(channel, task)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if !strings.Contains(string(body), `"response_format":"b64_json"`) {
		t.Fatalf("explicit b64_json was changed: %s", body)
	}
}

// 原生 Gemini 形状不是 OpenAI Images 端点，不能塞 OpenAI 专有字段。
func TestApiduoLocalImageBodySkipsFormatForNativeShape(t *testing.T) {
	channel := &model.Channel{Id: 9, Type: constant.ChannelTypeGemini}
	task := &model.Task{TaskID: "task_gemini"}
	task.Properties.OriginModelName = "client-model"
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{
		OriginRequest: []byte(`{"model":"client-model","contents":[]}`),
	}

	body, _, err := apiduoLocalImageBody(channel, task)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if strings.Contains(string(body), "response_format") {
		t.Fatalf("native shape received an OpenAI-only field: %s", body)
	}
}

// 老行没有 origin：保留已决议的模型，只补同步入口同口径的格式。
func TestApiduoLocalImageBodyFallsBackToStoredRequest(t *testing.T) {
	channel := &model.Channel{Id: 8}
	task := &model.Task{TaskID: "task_legacy"}
	task.PrivateData.Execution = &model.TaskExecutionSnapshot{Request: []byte(`{"model":"already-mapped"}`)}

	body, _, err := apiduoLocalImageBody(channel, task)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if string(body) != `{"model":"already-mapped","response_format":"url"}` {
		t.Fatalf("legacy body changed: %s", body)
	}
}
